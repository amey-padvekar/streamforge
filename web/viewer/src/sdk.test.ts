import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { FakeSocket, text } from "./fake-socket";
import { INPUT_EVENT_MOUSE_DOWN, PACKET_TYPE_ACK, PACKET_TYPE_CONTROL, PACKET_TYPE_ERROR, PACKET_TYPE_FRAME } from "./protocol";
import { Viewer } from "./sdk";

const FRAME = [0, 128, 0, 128, 75, 1];
const DISPLAY = { id: "1", name: "Display 1", width: 128, height: 128, selected: true };
const sockets = FakeSocket.all;
const onStatusChange = vi.fn();
const onControlChange = vi.fn();
const onDisplaysChange = vi.fn();
let canvas: HTMLCanvasElement;
let viewer: Viewer;

const sendDisplays = (displays: unknown[]): void =>
  sockets.at(-1)!.receive(PACKET_TYPE_CONTROL, text(JSON.stringify({ type: "displays", displays })));
const showPicture = async (): Promise<void> => {
  sockets.at(-1)!.receive(PACKET_TYPE_FRAME, FRAME);
  await vi.advanceTimersByTimeAsync(0);
};
const statuses = (): unknown[] => onStatusChange.mock.calls.map(([status]) => status);
const click = (): void => void canvas.dispatchEvent(new MouseEvent("pointerdown", { clientX: 5, clientY: 5 }));

beforeEach(() => {
  vi.useFakeTimers();
  for (const level of ["info", "warn", "debug", "error"] as const) {
    vi.spyOn(console, level).mockImplementation(() => {});
  }
  vi.clearAllMocks();
  sockets.length = 0;
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("createImageBitmap", async () => ({ width: 128, height: 128, close() {} }));
  canvas = document.createElement("canvas");
  canvas.getContext = (() => ({ drawImage() {} })) as unknown as typeof canvas.getContext;
  canvas.getBoundingClientRect = () => ({ left: 0, top: 0, width: 10, height: 10 }) as DOMRect;
  document.body.replaceChildren(canvas);
  viewer = new Viewer({ serverUrl: "http://host", sessionId: "s", token: "t", canvas, onStatusChange, onControlChange, onDisplaysChange });
  viewer.connect();
});

afterEach(() => {
  viewer.disconnect();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("reports waiting until a picture arrives and again when sharing stops", async () => {
  sockets[0].start();
  expect(viewer.getStats()).toBeNull();
  await showPicture();
  expect(viewer.getStats()).toMatchObject({ width: 128, height: 128 });
  sendDisplays([]);
  sendDisplays([DISPLAY]);
  expect(statuses()).toEqual(["connecting", "waiting", "live", "waiting", "live"]);
  expect(onDisplaysChange).toHaveBeenLastCalledWith([DISPLAY]);
});

it("stays reconnecting until the server answers again", async () => {
  sockets[0].start();
  await showPicture();
  sockets[0].close();
  await vi.advanceTimersByTimeAsync(2000);
  expect(sockets.length).toBe(2);
  expect(statuses()).toEqual(["connecting", "waiting", "live", "reconnecting"]);
  sockets[1].start();
  expect(statuses().at(-1)).toBe("waiting");
});

it("ends once, with the reason, when the server refuses the token", () => {
  sockets[0].start();
  sockets[0].close();
  vi.advanceTimersByTime(2000);
  sockets[1].onopen?.();
  sockets[1].receive(PACKET_TYPE_ACK, [1]);
  sockets[1].receive(PACKET_TYPE_ERROR, [13, ...text("token_expired"), 0, 0]);
  expect(onStatusChange.mock.calls.filter(([status]) => status === "ended")).toEqual([["ended", "token_expired"]]);
});

it("sends input only while control is allowed and switched on", () => {
  viewer.setControl(true);
  expect(onControlChange).not.toHaveBeenCalled();

  sockets[0].start(true);
  expect(onControlChange).toHaveBeenLastCalledWith({ allowed: true, active: false });
  click();
  expect(sockets[0].inputs).toEqual([]);

  viewer.setControl(true);
  expect(onControlChange).toHaveBeenLastCalledWith({ allowed: true, active: true });
  expect(document.activeElement).toBe(canvas);
  click();
  expect(sockets[0].inputs.map((input) => input.eventType)).toEqual([INPUT_EVENT_MOUSE_DOWN]);

  sendDisplays([]);
  expect(onControlChange).toHaveBeenLastCalledWith({ allowed: true, active: false });
});

it("can connect again after disconnect", () => {
  sockets[0].start(true);
  viewer.disconnect();
  expect(onStatusChange).toHaveBeenLastCalledWith("ended", undefined);
  expect(onControlChange).toHaveBeenLastCalledWith({ allowed: false, active: false });

  viewer.connect();
  sockets[1].start(true);
  viewer.setControl(true);
  click();
  expect(sockets[1].inputs).toHaveLength(1);
});
