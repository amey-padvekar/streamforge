import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { FrameBlock } from "./protocol";
import { Renderer } from "./renderer";

// Each image is one byte; a decoded bitmap carries it as `id`.
interface FakeBitmap { id: number; width: number; height: number; close: () => void }

let canvas: { width: number; height: number; getContext: () => unknown };
let drawn: Array<[id: number, x: number, y: number]>;
let decodes: Array<() => void>;
let closed: number;
let holdDecodes: boolean;

const FULL = new Uint8Array([1]);
const BAD = 255;

function block(x: number, id: number): FrameBlock {
  return { x, y: 0, width: 128, height: 128, jpeg: new Uint8Array([id]) };
}

function releaseDecodes(): void {
  holdDecodes = false;
  decodes.splice(0).forEach((release) => release());
}

beforeEach(() => {
  drawn = [];
  decodes = [];
  closed = 0;
  holdDecodes = false;
  canvas = {
    width: 0,
    height: 0,
    getContext: () => ({
      drawImage: (bitmap: FakeBitmap, x: number, y: number) => drawn.push([bitmap.id, x, y]),
    }),
  };
  class FakeBlob {
    constructor(readonly parts: Uint8Array[]) {}
  }
  vi.stubGlobal("Blob", FakeBlob);
  vi.stubGlobal("createImageBitmap", async (blob: FakeBlob): Promise<FakeBitmap> => {
    if (holdDecodes) {
      await new Promise<void>((resolve) => decodes.push(resolve));
    }
    const id = blob.parts[0][0];
    if (id === BAD) {
      throw new Error("bad image");
    }
    return { id, width: 128, height: 128, close: () => { closed += 1; } };
  });
});

afterEach(() => vi.unstubAllGlobals());

function newRenderer(): Renderer {
  return new Renderer(canvas as unknown as HTMLCanvasElement);
}

it("draws video pictures at their own size", () => {
  const renderer = newRenderer();
  renderer.drawVideo({ id: 7, videoWidth: 64, videoHeight: 48 } as unknown as HTMLVideoElement);
  expect(drawn).toEqual([[7, 0, 0]]);
  expect([canvas.width, canvas.height]).toEqual([64, 48]);
  expect(renderer.getLastFrameSize()).toEqual({ width: 64, height: 48 });
  expect(renderer.getFps()).toBe(1);
});

describe("Renderer", () => {
  it("draws blocks at their position", async () => {
    const renderer = newRenderer();
    await renderer.render(FULL, 512, 128);
    expect(await renderer.renderBlocks([block(128, 2), block(384, 3)], 512, 128)).toBe(true);
    expect(drawn).toEqual([[1, 0, 0], [2, 128, 0], [3, 384, 0]]);
    expect([canvas.width, canvas.height]).toEqual([512, 128]);
    expect(closed).toBe(3);
  });

  it("draws a block at its declared size", async () => {
    const drawImage = vi.fn();
    canvas.getContext = () => ({ drawImage });
    const renderer = newRenderer();
    await renderer.render(FULL, 512, 128);
    await renderer.renderBlocks([{ ...block(384, 2), width: 64, height: 32 }], 512, 128);
    expect(drawImage).toHaveBeenLastCalledWith(expect.anything(), 384, 0, 64, 32);
  });

  it("keeps the newest waiting block", async () => {
    const renderer = newRenderer();
    holdDecodes = true;
    const calls = [
      renderer.render(FULL, 512, 128),
      renderer.renderBlocks([block(0, 2), block(128, 3)], 512, 128),
      renderer.renderBlocks([block(0, 4)], 512, 128),
    ];
    releaseDecodes();
    expect(await Promise.all(calls)).toEqual([true, true, true]);
    expect(drawn).toEqual([[1, 0, 0], [4, 0, 0], [3, 128, 0]]);
  });

  it("a waiting full frame replaces older blocks", async () => {
    const renderer = newRenderer();
    holdDecodes = true;
    const calls = [
      renderer.render(FULL, 512, 128),
      renderer.renderBlocks([block(0, 2)], 512, 128),
      renderer.render(new Uint8Array([5]), 512, 128),
      renderer.renderBlocks([block(128, 6)], 512, 128),
    ];
    releaseDecodes();
    expect(await Promise.all(calls)).toEqual([true, false, true, true]);
    expect(drawn).toEqual([[1, 0, 0], [5, 0, 0], [6, 128, 0]]);
    expect(renderer.getDroppedFrames()).toBe(1);
  });

  it("ignores blocks for another screen size", async () => {
    const renderer = newRenderer();
    expect(await renderer.renderBlocks([block(0, 2)], 512, 128)).toBe(false);
    await renderer.render(FULL, 512, 128);
    expect(await renderer.renderBlocks([block(0, 2)], 256, 128)).toBe(false);
    holdDecodes = true;
    const resized = renderer.render(new Uint8Array([3]), 256, 128);
    expect(await renderer.renderBlocks([block(0, 4)], 512, 128)).toBe(false);
    releaseDecodes();
    await resized;
    expect(drawn).toEqual([[1, 0, 0], [3, 0, 0]]);
  });

  it("draws the last full frame received while busy", async () => {
    const renderer = newRenderer();
    holdDecodes = true;
    const calls = [1, 2, 3].map((id) => renderer.render(new Uint8Array([id]), 512, 128));
    releaseDecodes();
    expect(await Promise.all(calls)).toEqual([true, false, true]);
    expect(drawn.map(([id]) => id)).toEqual([1, 3]);
    expect(renderer.getDroppedFrames()).toBe(1);
  });

  it("recovers after a decode failure", async () => {
    const renderer = newRenderer();
    await renderer.render(FULL, 512, 128);
    await expect(renderer.renderBlocks([block(0, 2), block(128, BAD)], 512, 128)).rejects.toThrow("bad image");
    expect(closed).toBe(2);
    expect(await renderer.renderBlocks([block(0, 2)], 512, 128)).toBe(false);
    expect(await renderer.render(new Uint8Array([7]), 512, 128)).toBe(true);
    expect(drawn).toEqual([[1, 0, 0], [7, 0, 0]]);
  });
});
