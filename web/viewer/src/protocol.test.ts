import { describe, expect, it } from "vitest";
import { parseFrameUpdate } from "./protocol";

function packet(payload: number[]): ArrayBuffer {
  const bytes = new Uint8Array(20 + payload.length);
  const view = new DataView(bytes.buffer);
  view.setUint8(0, 1);
  view.setUint8(1, 0x09);
  view.setUint32(4, 42);
  view.setUint32(16, payload.length);
  bytes.set(payload, 20);
  return bytes.buffer;
}

// A 300 x 200 screen with blocks (0,0,128,128) and (256,128,44,72).
const HEADER = [1, 44, 0, 200, 75];
const FIRST = [0, 0, 0, 0, 0, 128, 0, 128, 0, 0, 0, 3, 1, 2, 3];
const SECOND = [1, 0, 0, 128, 0, 44, 0, 72, 0, 0, 0, 1, 4];

describe("parseFrameUpdate", () => {
  it("parses a frame update", () => {
    expect(parseFrameUpdate(packet([...HEADER, 0, 2, ...FIRST, ...SECOND]))).toEqual({
      frameId: 42,
      width: 300,
      height: 200,
      quality: 75,
      blocks: [
        { x: 0, y: 0, width: 128, height: 128, jpeg: new Uint8Array([1, 2, 3]) },
        { x: 256, y: 128, width: 44, height: 72, jpeg: new Uint8Array([4]) },
      ],
    });
  });

  it.each([
    ["truncated image", [...HEADER, 0, 1, ...FIRST.slice(0, -1)]],
    ["truncated block", [...HEADER, 0, 1, ...FIRST.slice(0, 6)]],
    ["trailing bytes", [...HEADER, 0, 1, ...FIRST, 0]],
    ["no blocks", [...HEADER, 0, 0]],
    ["block outside the screen", [...HEADER, 0, 1, 1, 128, ...FIRST.slice(2)]],
    ["empty payload", []],
  ])("rejects malformed updates: %s", (_name, payload) => {
    expect(parseFrameUpdate(packet(payload))).toBeNull();
  });
});
