import type { FrameBlock } from "./protocol.js";

const FPS_WINDOW_MS = 1000;
const LATENCY_BUCKETS_MS = [1, 2, 5, 10, 20, 50, 100, 200, 500] as const;

type HistogramSnapshot = Record<string, number>;

class LatencyHistogram {
  private readonly buckets: readonly number[];
  private readonly counts: number[];

  constructor(buckets: readonly number[]) {
    this.buckets = buckets;
    this.counts = Array.from({ length: buckets.length + 1 }, () => 0);
  }

  observe(valueMs: number): void {
    const normalized = Number.isFinite(valueMs) && valueMs > 0 ? valueMs : 0;

    for (let i = 0; i < this.buckets.length; i += 1) {
      if (normalized <= this.buckets[i]) {
        this.counts[i] += 1;
        return;
      }
    }

    this.counts[this.counts.length - 1] += 1;
  }

  snapshot(): HistogramSnapshot {
    const out: HistogramSnapshot = {};

    for (let i = 0; i < this.buckets.length; i += 1) {
      out[`le_${this.buckets[i]}ms`] = this.counts[i];
    }
    out[`gt_${this.buckets[this.buckets.length - 1]}ms`] = this.counts[this.counts.length - 1];

    return out;
  }
}

export interface RendererLatencySnapshot {
  decodeMs: HistogramSnapshot;
  renderMs: HistogramSnapshot;
  decodeRenderMs: HistogramSnapshot;
}

export interface RendererFrameSize {
  width: number;
  height: number;
}

interface WaitingFrame {
  jpeg: Uint8Array;
  width: number;
  height: number;
}

interface WaitingCall {
  receivedAtMs: number;
  resolve: (drawn: boolean) => void;
  reject: (error: unknown) => void;
}

export class Renderer {
  private readonly canvas: HTMLCanvasElement;
  private readonly ctx: CanvasRenderingContext2D;
  private readonly frameTimestamps: number[] = [];
  private isRendering = false;
  private waitingFull: WaitingFrame | null = null;
  private readonly waitingBlocks = new Map<string, FrameBlock>();
  private waiting: WaitingCall[] = [];
  private droppedFrames = 0;
  private lastFrameWidth = 0;
  private lastFrameHeight = 0;
  private readonly decodeLatency = new LatencyHistogram(LATENCY_BUCKETS_MS);
  private readonly renderLatency = new LatencyHistogram(LATENCY_BUCKETS_MS);
  private readonly decodeRenderLatency = new LatencyHistogram(LATENCY_BUCKETS_MS);

  constructor(canvas: HTMLCanvasElement) {
    this.canvas = canvas;

    const context = this.canvas.getContext("2d");
    if (!context) {
      throw new Error("2d canvas context is unavailable");
    }

    this.ctx = context;
  }

  /**
   * Draws a full frame. While another picture is being decoded, only the newest
   * full frame waits. Resolves to false if a newer one replaced it.
   */
  render(
    jpeg: Uint8Array,
    frameWidth: number,
    frameHeight: number,
    receivedAtMs: number = performance.now(),
  ): Promise<boolean> {
    this.droppedFrames += this.waiting.length;
    this.discardWaiting();
    this.waitingFull = { jpeg, width: frameWidth, height: frameHeight };
    this.lastFrameWidth = frameWidth;
    this.lastFrameHeight = frameHeight;
    return this.enqueue(receivedAtMs);
  }

  /**
   * Draws changed blocks over the current picture. While another picture is being
   * decoded, only the newest version of each block waits. Resolves to false if the
   * blocks do not fit the current screen or a newer full frame replaced them.
   */
  renderBlocks(
    blocks: FrameBlock[],
    frameWidth: number,
    frameHeight: number,
    receivedAtMs: number = performance.now(),
  ): Promise<boolean> {
    if (frameWidth !== this.lastFrameWidth || frameHeight !== this.lastFrameHeight) {
      return Promise.resolve(false);
    }
    for (const block of blocks) {
      this.waitingBlocks.set(`${block.x},${block.y}`, block);
    }
    return this.enqueue(receivedAtMs);
  }

  private enqueue(receivedAtMs: number): Promise<boolean> {
    return new Promise((resolve, reject) => {
      this.waiting.push({ receivedAtMs, resolve, reject });
      if (!this.isRendering) {
        void this.drain();
      }
    });
  }

  private discardWaiting(): void {
    this.waitingFull = null;
    this.waitingBlocks.clear();
    this.waiting.splice(0).forEach((call) => call.resolve(false));
  }

  private async drain(): Promise<void> {
    this.isRendering = true;
    while (this.waiting.length > 0) {
      const full = this.waitingFull;
      const blocks = [...this.waitingBlocks.values()];
      const calls = this.waiting.splice(0);
      this.waitingFull = null;
      this.waitingBlocks.clear();

      try {
        await this.draw(full, blocks);
        const renderedAt = performance.now();
        calls.forEach((call) => this.decodeRenderLatency.observe(renderedAt - call.receivedAtMs));
        this.recordFrameRendered();
        calls.forEach((call) => call.resolve(true));
      } catch (error) {
        // The picture is now incomplete, so only a full frame can continue it.
        if (!this.waitingFull) {
          this.discardWaiting();
          this.lastFrameWidth = 0;
          this.lastFrameHeight = 0;
        }
        calls.forEach((call) => call.reject(error));
      }
    }
    this.isRendering = false;
  }

  private async draw(full: WaitingFrame | null, blocks: FrameBlock[]): Promise<void> {
    const decodeStart = performance.now();
    const images = [...(full ? [full.jpeg] : []), ...blocks.map((block) => block.jpeg)];
    const decoded = await Promise.allSettled(
      images.map((jpeg) => createImageBitmap(new Blob([jpeg.slice()], { type: "image/jpeg" }))),
    );
    const bitmaps = decoded.flatMap((result) => (result.status === "fulfilled" ? [result.value] : []));

    try {
      const failed = decoded.find((result) => result.status === "rejected");
      if (failed) {
        throw failed.reason;
      }

      const renderStart = performance.now();
      this.decodeLatency.observe(renderStart - decodeStart);
      const blockBitmaps = full ? bitmaps.slice(1) : bitmaps;
      if (full) {
        this.resizeCanvasIfNeeded(full.width || bitmaps[0].width, full.height || bitmaps[0].height);
        this.ctx.drawImage(bitmaps[0], 0, 0, this.canvas.width, this.canvas.height);
      }
      blockBitmaps.forEach((bitmap, i) => this.ctx.drawImage(bitmap, blocks[i].x, blocks[i].y, blocks[i].width, blocks[i].height));
      this.renderLatency.observe(performance.now() - renderStart);
    } finally {
      bitmaps.forEach((bitmap) => bitmap.close());
    }
  }

  /** Draws the current picture of a video. */
  drawVideo(video: HTMLVideoElement): void {
    const renderStart = performance.now();
    this.lastFrameWidth = video.videoWidth;
    this.lastFrameHeight = video.videoHeight;
    this.resizeCanvasIfNeeded(video.videoWidth, video.videoHeight);
    this.ctx.drawImage(video, 0, 0);
    this.renderLatency.observe(performance.now() - renderStart);
    this.recordFrameRendered();
  }

  getFps(): number {
    this.pruneOldFrameTimestamps();
    return this.frameTimestamps.length;
  }

  getFrameDimensions(): string {
    if (this.lastFrameWidth <= 0 || this.lastFrameHeight <= 0) {
      return "0 x 0";
    }

    return `${this.lastFrameWidth} x ${this.lastFrameHeight}`;
  }

  getLastFrameSize(): RendererFrameSize | null {
    if (this.lastFrameWidth <= 0 || this.lastFrameHeight <= 0) {
      return null;
    }

    return {
      width: this.lastFrameWidth,
      height: this.lastFrameHeight,
    };
  }

  getLatencySnapshot(): RendererLatencySnapshot {
    return {
      decodeMs: this.decodeLatency.snapshot(),
      renderMs: this.renderLatency.snapshot(),
      decodeRenderMs: this.decodeRenderLatency.snapshot(),
    };
  }

  getDroppedFrames(): number {
    return this.droppedFrames;
  }

  private resizeCanvasIfNeeded(width: number, height: number): void {
    if (this.canvas.width === width && this.canvas.height === height) {
      return;
    }

    this.canvas.width = width;
    this.canvas.height = height;
  }

  private recordFrameRendered(): void {
    this.frameTimestamps.push(performance.now());
    this.pruneOldFrameTimestamps();
  }

  private pruneOldFrameTimestamps(): void {
    const cutoff = performance.now() - FPS_WINDOW_MS;

    while (this.frameTimestamps.length > 0 && this.frameTimestamps[0] < cutoff) {
      this.frameTimestamps.shift();
    }
  }
}
