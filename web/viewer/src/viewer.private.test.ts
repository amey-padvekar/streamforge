import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FakeSocket, text } from "./fake-socket";
import { newKey, proveAnswer } from "./private";
import {
  decodeInputPayload, encodeInput, INPUT_EVENT_MOUSE_DOWN, type InputEnvelope, PACKET_TYPE_CONTROL, PACKET_TYPE_FRAME, PROTOCOL_HEADER_SIZE,
} from "./protocol";
import type { Renderer } from "./renderer";
import { Viewer } from "./viewer";

/** The browser's end of a direct connection, played by the test. */
class FakePeer {
  static all: FakePeer[] = [];
  iceGatheringState = "complete";
  connectionState = "new";
  localDescription = { sdp: "the answer" };
  ondatachannel?: (event: { channel: FakeChannel }) => void;
  onconnectionstatechange?: () => void;
  closed = false;
  offer = "";
  constructor(readonly configuration?: RTCConfiguration) { FakePeer.all.push(this); }
  async setRemoteDescription(d: { sdp: string }): Promise<void> { this.offer = d.sdp; }
  async createAnswer(): Promise<object> { return {}; }
  async setLocalDescription(): Promise<void> {}
  close(): void { this.closed = true; }
  become(state: string): void {
    this.connectionState = state;
    this.onconnectionstatechange?.();
  }
}

class FakeChannel {
  binaryType = "";
  readyState = "open";
  sent: ArrayBuffer[] = [];
  onmessage?: (event: { data: ArrayBuffer }) => void;
  send(data: ArrayBuffer): void { this.sent.push(data); }
}

const KEY = newKey();
const DISPLAYS = [{ id: "1", name: "Display 1", width: 8, height: 8, selected: true }];
const click: InputEnvelope = {
  eventType: INPUT_EVENT_MOUSE_DOWN, eventId: 1, timestampNs: 1, viewerId: "viewer", mouse: { xNorm: 0.5, yNorm: 0.5, button: 1, buttonsMask: 1 },
};
const control = (message: object): number[] => text(JSON.stringify(message));
const renderer = { render: vi.fn(), drawVideo: vi.fn(), getDroppedFrames: () => 0 };
const onRejected = vi.fn();
const onDisplaysChange = vi.fn();
let viewer: Viewer;

const start = (key: string | undefined): FakeSocket => {
  viewer = new Viewer({
    serverUrl: "https://host:8443/base", sessionId: "s", viewerToken: "t", key, renderer: renderer as unknown as Renderer, onRejected, onDisplaysChange,
  });
  viewer.connect();
  const socket = FakeSocket.all.at(-1)!;
  socket.start(true);
  return socket;
};
// Any holder of the key can make this proof: it signs the same way as an answer, over different text.
const proofOf = async (offer: string, key = KEY): Promise<string> => {
  const bytes = Uint8Array.from(key.match(/../g)!, (pair) => parseInt(pair, 16));
  const hmac = await crypto.subtle.importKey("raw", bytes, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  const signature = await crypto.subtle.sign("HMAC", hmac, new TextEncoder().encode(`streamforge offer\0${offer}`));
  return [...new Uint8Array(signature)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
};
const connectDirectly = async (socket: FakeSocket): Promise<[FakePeer, FakeChannel]> => {
  socket.receive(PACKET_TYPE_CONTROL, control({ type: "rtc-offer", sdp: "the offer", proofs: [await proofOf("the offer")], relay: { port: 3478, username: "viewer-1", password: "p" } }));
  await vi.waitFor(() => expect(socket.controls).toHaveLength(1));
  const channel = new FakeChannel();
  FakePeer.all[0].ondatachannel?.({ channel });
  return [FakePeer.all[0], channel];
};

beforeEach(() => {
  vi.clearAllMocks();
  for (const level of ["info", "warn", "debug", "error"] as const) {
    vi.spyOn(console, level).mockImplementation(() => {});
  }
  FakeSocket.all.length = 0;
  FakePeer.all.length = 0;
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("RTCPeerConnection", FakePeer);
});

afterEach(() => {
  viewer.disconnect();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("private session", () => {
  it("connects to an agent that proves it knows the key", async () => {
    const socket = start(KEY);
    const [peer] = await connectDirectly(socket);
    expect(peer.offer).toBe("the offer");
    expect(peer.configuration).toEqual({
      iceServers: [{
        urls: ["stun:host:3478", "turn:host:3478?transport=udp", "turn:host:3478?transport=tcp"],
        username: "viewer-1",
        credential: "p",
      }],
    });
    expect(socket.controls).toEqual([{ type: "rtc-answer", sdp: "the answer", proofs: [await proveAnswer(KEY, "the offer", "the answer")] }]);
  });

  it.each([
    ["has no proof", KEY, async () => undefined],
    ["was signed with another key", KEY, async () => [await proofOf("the offer", newKey())]],
    ["was changed on the way", KEY, async () => [await proofOf("another offer")]],
    ["arrives while the link has no key", undefined, async () => [await proofOf("the offer")]],
  ])("ends without connecting when the offer %s", async (_, key, proofs) => {
    const socket = start(key);
    socket.receive(PACKET_TYPE_CONTROL, control({ type: "rtc-offer", sdp: "the offer", proofs: await proofs() }));
    await vi.waitFor(() => expect(onRejected).toHaveBeenCalledWith("verification_failed"));
    expect(FakePeer.all).toHaveLength(0);
    expect(socket.controls).toEqual([]);
  });

  it("ends when the server sends the picture itself", async () => {
    const socket = start(KEY);
    socket.receive(PACKET_TYPE_FRAME, [0, 128, 0, 128, 75, 1]);
    expect(onRejected).toHaveBeenCalledWith("verification_failed");
    expect(renderer.render).not.toHaveBeenCalled();
  });

  it("sends input and gets the displays without the server", async () => {
    const socket = start(KEY);
    viewer.enqueueInput(click); // Not connected directly yet, so it goes nowhere.
    socket.receive(PACKET_TYPE_CONTROL, control({ type: "displays", displays: DISPLAYS }));
    expect(onDisplaysChange).not.toHaveBeenCalled();

    const [, channel] = await connectDirectly(socket);
    viewer.enqueueInput(click);
    expect(socket.inputs).toEqual([]);
    expect(channel.sent).toHaveLength(1);
    expect(decodeInputPayload(new Uint8Array(channel.sent[0], PROTOCOL_HEADER_SIZE)).eventType).toBe(INPUT_EVENT_MOUSE_DOWN);

    const packet = new Uint8Array(encodeInput(click, 1)); // Any packet has the header to reuse.
    const body = control({ type: "displays", displays: DISPLAYS });
    const message = new Uint8Array([...packet.slice(0, PROTOCOL_HEADER_SIZE), ...body]);
    message[1] = PACKET_TYPE_CONTROL;
    channel.onmessage?.({ data: message.buffer });
    expect(onDisplaysChange).toHaveBeenLastCalledWith(DISPLAYS);

    socket.receive(PACKET_TYPE_CONTROL, control({ type: "displays" })); // The agent left.
    expect(onDisplaysChange).toHaveBeenLastCalledWith([]);
  });

  it("says so when the computers cannot reach each other", async () => {
    const [peer] = await connectDirectly(start(KEY));
    peer.become("failed");
    expect(onRejected).toHaveBeenCalledWith("no_direct_connection");
  });

  it("tries again when a working connection is lost", async () => {
    const [peer] = await connectDirectly(start(KEY));
    peer.become("connected");
    peer.become("failed");
    expect(onRejected).not.toHaveBeenCalled();
    await vi.waitFor(() => expect(FakeSocket.all).toHaveLength(2), { timeout: 2000 });
    expect(peer.closed).toBe(true);
  });
});
