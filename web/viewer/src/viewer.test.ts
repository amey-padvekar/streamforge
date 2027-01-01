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
  send(buffer: ArrayBuffer): void {
    if (new DataView(buffer).getUint8(1) === PACKET_TYPE_INPUT) {
      this.inputs.push(decodeInputPayload(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE)));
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

const FRAME = [0, 128, 0, 128, 75, 1];
const sockets = FakeSocket.all;
let render: ReturnType<typeof vi.fn>;
let viewer: Viewer;
const onControlAllowedChange = vi.fn();
const onDisplaysChange = vi.fn();

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.spyOn(console, "info").mockImplementation(() => {});
  vi.spyOn(console, "debug").mockImplementation(() => {});
  onControlAllowedChange.mockClear();
  onDisplaysChange.mockClear();
  sockets.length = 0;
  render = vi.fn();
  viewer = new Viewer({
    serverUrl: "http://host",
    sessionId: "s",
    viewerToken: "t",
    renderer: { render, getDroppedFrames: () => 0 } as unknown as Renderer,
    onControlAllowedChange,
    onDisplaysChange,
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
