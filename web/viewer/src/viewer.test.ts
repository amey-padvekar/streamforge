import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  decodeInputPayload,
  INPUT_EVENT_MONITOR_SELECT,
  INPUT_EVENT_MOUSE_DOWN,
  INPUT_EVENT_MOUSE_MOVE,
  type InputEnvelope,
  PACKET_TYPE_ACK,
  PACKET_TYPE_CONTROL,
  PACKET_TYPE_ERROR,
  PACKET_TYPE_FRAME,
  PACKET_TYPE_INPUT,
  PROTOCOL_HEADER_SIZE,
} from "./protocol";
import type { Renderer } from "./renderer";
import { Viewer } from "./viewer";

const text = (value: string): number[] => [...new TextEncoder().encode(value)];

class FakeSocket {
  static readonly OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 1;
  onopen?: () => void;
  onclose?: () => void;
  onmessage?: (event: { data: ArrayBuffer }) => void;
  constructor() { FakeSocket.all.push(this); }
  inputs: InputEnvelope[] = [];
  controls: unknown[] = [];
  send(buffer: ArrayBuffer): void {
    if (new DataView(buffer).getUint8(1) === PACKET_TYPE_INPUT) {
      this.inputs.push(decodeInputPayload(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE)));
    }
    if (new DataView(buffer).getUint8(1) === PACKET_TYPE_CONTROL) {
      this.controls.push(JSON.parse(new TextDecoder().decode(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE))));
    }
  }
  close(): void {
    if (this.readyState === 1) {
      this.readyState = 3;
      this.onclose?.();
    }
  }
  receive(type: number, payload: number[] = []): void {
    const buffer = new ArrayBuffer(PROTOCOL_HEADER_SIZE + payload.length);
    const view = new DataView(buffer);
    view.setUint8(0, 1);
    view.setUint8(1, type);
    view.setUint32(16, payload.length);
    new Uint8Array(buffer).set(payload, PROTOCOL_HEADER_SIZE);
    this.onmessage?.({ data: buffer });
  }
  start(canControl = false): void {
    this.onopen?.();
    this.receive(PACKET_TYPE_ACK, [1]);
    this.receive(PACKET_TYPE_ACK, [1, canControl ? 1 : 0, ...text("viewer-7")]);
  }
}

/** A peer connection that answers every offer with "answer to <offer>". */
class FakePeer {
  static all: FakePeer[] = [];
  iceGatheringState = "complete";
  localDescription: { sdp: string } | null = null;
  ontrack?: (event: unknown) => void;
  closed = false;
  private offer = "";
  constructor() { FakePeer.all.push(this); }
  async setRemoteDescription(d: { sdp: string }): Promise<void> {
    if (d.sdp === "bad") {
      throw new Error("bad offer");
    }
    this.offer = d.sdp;
  }
  async createAnswer(): Promise<{ sdp: string }> { return { sdp: `answer to ${this.offer}` }; }
  async setLocalDescription(d: { sdp: string }): Promise<void> { this.localDescription = d; }
  close(): void { this.closed = true; }
}

/** A video element whose pictures arrive when the test says so. */
class FakeVideo {
  videoWidth = 64;
  videoHeight = 48;
  private callback: (() => void) | null = null;
  play(): Promise<void> { return Promise.resolve(); }
  requestVideoFrameCallback(callback: () => void): void { this.callback = callback; }
  picture(): void {
    const callback = this.callback;
    this.callback = null;
    callback?.();
  }
}

const FRAME = [0, 128, 0, 128, 75, 1];
const sockets = FakeSocket.all;
let render: ReturnType<typeof vi.fn>;
let drawVideo: ReturnType<typeof vi.fn>;
let video: FakeVideo;
let viewer: Viewer;
const onControlAllowedChange = vi.fn();
const onDisplaysChange = vi.fn();
const onRejected = vi.fn();

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.spyOn(console, "info").mockImplementation(() => {});
  vi.spyOn(console, "debug").mockImplementation(() => {});
  onControlAllowedChange.mockClear();
  onDisplaysChange.mockClear();
  onRejected.mockClear();
  sockets.length = 0;
  FakePeer.all.length = 0;
  vi.stubGlobal("RTCPeerConnection", FakePeer);
  vi.stubGlobal("MediaStream", class {});
  video = new FakeVideo();
  vi.stubGlobal("document", { createElement: () => video });
  drawVideo = vi.fn();
  render = vi.fn();
  viewer = new Viewer({
    serverUrl: "http://host",
    sessionId: "s",
    viewerToken: "t",
    renderer: { render, drawVideo, getDroppedFrames: () => 0 } as unknown as Renderer,
    onControlAllowedChange,
    onDisplaysChange,
    onRejected,
  });
  viewer.connect();
});

afterEach(() => {
  viewer.disconnect();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const settle = () => vi.advanceTimersByTimeAsync(0);

describe("Viewer", () => {
  const offer = (sdp: string): number[] => text(JSON.stringify({ type: "rtc-offer", sdp }));

  it("answers a video offer and draws the pictures", async () => {
    sockets[0].start();
    sockets[0].receive(PACKET_TYPE_CONTROL, offer("one"));
    await settle();
    expect(sockets[0].controls).toEqual([{ type: "rtc-answer", sdp: "answer to one" }]);
    expect(viewer.getState()).toBe("authenticated");

    FakePeer.all[0].ontrack?.({ track: {}, receiver: {} });
    video.picture();
    video.picture();
    expect(drawVideo).toHaveBeenCalledTimes(2);
    expect(viewer.getState()).toBe("streaming");
  });

  it("replaces the video on a new offer and drops it with the connection", async () => {
    sockets[0].start();
    sockets[0].receive(PACKET_TYPE_CONTROL, offer("one"));
    await settle();
    FakePeer.all[0].ontrack?.({ track: {}, receiver: {} });
    sockets[0].receive(PACKET_TYPE_CONTROL, offer("two"));
    await settle();
    expect(FakePeer.all.map((p) => p.closed)).toEqual([true, false]);
    video.picture();
    expect(drawVideo).not.toHaveBeenCalled();

    sockets[0].close();
    expect(FakePeer.all[1].closed).toBe(true);
  });

  it("stops and says why when the server refuses the token", async () => {
    sockets[0].onopen?.();
    sockets[0].receive(PACKET_TYPE_ACK, [1]);
    sockets[0].receive(PACKET_TYPE_ERROR, [13, ...text("token_expired"), 0, 0]);
    await vi.advanceTimersByTimeAsync(20_000);
    expect(onRejected).toHaveBeenCalledWith("token_expired");
    expect(sockets).toHaveLength(1);
  });

  it("stops when the session does not exist", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ({ status: 404 })));
    sockets[0].close();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(onRejected).toHaveBeenCalledWith("session_not_found");
    expect(sockets).toHaveLength(1);
  });

  it("keeps trying when the server is down", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("failed"))));
    sockets[0].close();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(onRejected).not.toHaveBeenCalled();
    expect(sockets).toHaveLength(2);
  });

  it("reconnects when an offer cannot be used", async () => {
    sockets[0].start();
    sockets[0].receive(PACKET_TYPE_CONTROL, offer("bad"));
    await vi.advanceTimersByTimeAsync(1_000);
    expect(sockets).toHaveLength(2);
  });

  it("ignores a failed render from a replaced connection", async () => {
    let fail = (_: Error): void => {};
    render.mockReturnValue(new Promise((_, reject) => { fail = reject; }));
    sockets[0].start();
    sockets[0].receive(PACKET_TYPE_FRAME, FRAME);
    sockets[0].close();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(sockets).toHaveLength(2);

    fail(new Error("bad image"));
    await settle();
    expect(viewer.getState()).toBe("connecting");
    sockets[1].start();
    expect(viewer.getState()).toBe("authenticated");
  });

  it("waits longer after each failed render and resets after a good one", async () => {
    const delayAfterFrame = async (): Promise<number> => {
      const count = sockets.length;
      const socket = sockets[count - 1];
      socket.start();
      socket.receive(PACKET_TYPE_FRAME, FRAME);
      await settle();
      socket.close();
      let waited = 0;
      while (sockets.length === count) {
        await vi.advanceTimersByTimeAsync(50);
        waited += 50;
      }
      return waited;
    };

    render.mockImplementation(() => Promise.reject(new Error("bad image")));
    const first = await delayAfterFrame();
    expect(await delayAfterFrame()).toBeGreaterThan(first);
    render.mockImplementation(() => Promise.resolve(true));
    expect(await delayAfterFrame()).toBe(first);
  });

  const mouse = (eventType: number, xNorm: number): InputEnvelope => ({
    eventType, eventId: 1, timestampNs: 1, viewerId: "local", mouse: { xNorm, yNorm: 0, button: 0, buttonsMask: 0 },
  });

  it("reports permission and uses the ID the server gave it", () => {
    sockets[0].start(true);
    expect(onControlAllowedChange).toHaveBeenLastCalledWith(true);
    viewer.enqueueInput(mouse(INPUT_EVENT_MOUSE_DOWN, 0));
    expect(sockets[0].inputs.map((input) => input.viewerId)).toEqual(["viewer-7"]);

    sockets[0].receive(PACKET_TYPE_ERROR, [21, ...text("control_revoked_abuse"), 0, 0]);
    expect(onControlAllowedChange).toHaveBeenLastCalledWith(false);
  });

  it("sends no input without permission", () => {
    sockets[0].start(false);
    expect(onControlAllowedChange).toHaveBeenLastCalledWith(false);
    viewer.enqueueInput(mouse(INPUT_EVENT_MOUSE_DOWN, 0));
    expect(sockets[0].inputs).toEqual([]);
  });

  it("limits mouse moves but keeps the last one and the order", async () => {
    sockets[0].start(true);
    for (let i = 1; i <= 5; i += 1) {
      viewer.enqueueInput(mouse(INPUT_EVENT_MOUSE_MOVE, i / 10));
    }
    const sent = () => sockets[0].inputs.map((input) => [input.eventType, input.mouse?.xNorm]);
    expect(sent()).toEqual([[INPUT_EVENT_MOUSE_MOVE, 0.1]]);
    await vi.advanceTimersByTimeAsync(20);
    expect(sent()).toEqual([[INPUT_EVENT_MOUSE_MOVE, 0.1], [INPUT_EVENT_MOUSE_MOVE, 0.5]]);

    viewer.enqueueInput(mouse(INPUT_EVENT_MOUSE_MOVE, 0.6));
    viewer.enqueueInput(mouse(INPUT_EVENT_MOUSE_DOWN, 0.7));
    expect(sent().slice(2)).toEqual([[INPUT_EVENT_MOUSE_MOVE, 0.6], [INPUT_EVENT_MOUSE_DOWN, 0.7]]);
  });

  it("lists displays and asks for another one", () => {
    sockets[0].start(true);
    const displays = [{ id: "2", name: "Display 2", width: 800, height: 600, selected: true }];
    sockets[0].receive(PACKET_TYPE_CONTROL, text(JSON.stringify({ type: "displays", displays })));
    expect(onDisplaysChange).toHaveBeenLastCalledWith(displays);

    viewer.selectDisplay("2");
    expect(sockets[0].inputs[0]).toMatchObject({
      eventType: INPUT_EVENT_MONITOR_SELECT, viewerId: "viewer-7", display: { targetMonitorId: "2" },
    });
  });
});
