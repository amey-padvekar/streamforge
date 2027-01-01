import {
  type DisplayInfo,
  type InputEnvelope,
  decodeAuthAck,
  decodeControl,
  INPUT_EVENT_MONITOR_SELECT,
  INPUT_EVENT_MOUSE_MOVE,
  extractJpegPayload,
  PACKET_TYPE_FRAME,
  PACKET_TYPE_FRAME_UPDATE,
  parseFrameHeader,
  parseFrameUpdate,
  encodeHello,
  encodeAuth,
  encodeHeartbeat,
  encodeInput,
  encodeRtcAnswer,
  decodeErrorPayload,
  PACKET_TYPE_ACK,
  PACKET_TYPE_CONTROL,
  PACKET_TYPE_ERROR,
  PACKET_TYPE_HEARTBEAT,
  PROTOCOL_HEADER_SIZE,
  type RelayAccess,
} from "./protocol";
import { proveAnswer, verifyOffer } from "./private";
import { Renderer } from "./renderer";
import { type DirectOptions, VideoReceiver } from "./video";

const BASE_RECONNECT_DELAY_MS = 500;
const MAX_RECONNECT_DELAY_MS = 8000;
const HEARTBEAT_INTERVAL_MS = 5000;
const HEARTBEAT_TIMEOUT_MS = 15000;
const MAX_INPUT_QUEUE_SIZE = 64;
// The server allows 120 events a second and revokes control from viewers that keep exceeding it.
const MOUSE_MOVE_INTERVAL_MS = 16;

const VALID_TRANSITIONS: Record<ViewerConnectionState, ViewerConnectionState[]> = {
  disconnected: ["connecting"],
  connecting: ["authenticated", "stale", "disconnected"],
  authenticated: ["streaming", "stale", "disconnected"],
  streaming: ["stale", "disconnected"],
  stale: ["connecting", "disconnected"],
};

export type ViewerConnectionState =
  | "disconnected"
  | "connecting"
  | "authenticated"
  | "streaming"
  | "stale";

export interface ViewerOptions {
  serverUrl: string;
  sessionId: string;
  viewerToken: string;
  /** Set for a private session: then the viewer talks to nobody but an agent that proves it knows this key. */
  key?: string;
  renderer: Renderer;
  onStateChange?: (state: ViewerConnectionState) => void;
  onControlAllowedChange?: (allowed: boolean) => void;
  onDisplaysChange?: (displays: DisplayInfo[]) => void;
  /** Called once when trying again cannot help, for example with "token_expired". */
  onRejected?: (reason: string) => void;
}

export class Viewer {
  private readonly serverUrl: string;
  private readonly sessionId: string;
  private readonly viewerToken: string;
  private readonly key?: string;
  private readonly renderer: Renderer;

  private socket: WebSocket | null = null;
  private reconnectTimer: number | null = null;
  private reconnectAttempt = 0;
  private heartbeatSeq = 0;
  private heartbeatIntervalTimer: number | null = null;
  private heartbeatTimeoutTimer: number | null = null;
  private inputSequence = 0;
  private inputQueue: InputEnvelope[] = [];
  private shouldReconnect = true;
  private stateChangeHandler?: (state: ViewerConnectionState) => void;
  private state: ViewerConnectionState = "disconnected";
  private authed = false;
  private viewerId = "";
  private canControl = false;
  private waitingMove: InputEnvelope | null = null;
  private moveTimer: number | null = null;
  private readonly onControlAllowedChange?: (allowed: boolean) => void;
  private readonly onDisplaysChange?: (displays: DisplayInfo[]) => void;
  private readonly onRejected?: (reason: string) => void;
  private ready = false;
  private video: VideoReceiver | null = null;
  private channel: RTCDataChannel | null = null; // To the agent, in private sessions.

  private logFields(overrides: Partial<Record<string, unknown>> = {}): Record<string, unknown> {
    return {
      sessionId: this.sessionId,
      role: "viewer",
      frameId: 0,
      packetType: 0,
      queueDepth: 0,
      framesDropped: this.renderer.getDroppedFrames(),
      errorCategory: "internal",
      ...overrides,
    };
  }

  constructor(options: ViewerOptions) {
    this.serverUrl = options.serverUrl;
    this.sessionId = options.sessionId;
    this.viewerToken = options.viewerToken;
    this.key = options.key;
    this.renderer = options.renderer;
    this.stateChangeHandler = options.onStateChange;
    this.onControlAllowedChange = options.onControlAllowedChange;
    this.onDisplaysChange = options.onDisplaysChange;
    this.onRejected = options.onRejected;
  }

  connect(): void {
    this.shouldReconnect = true;
    this.clearReconnectTimer();
    this.openSocket(this.reconnectAttempt > 0);
  }

  enqueueInput(input: InputEnvelope): void {
    if (!this.ready || !this.canControl || (this.key && !this.channel)) {
      return;
    }

    if (input.eventType === INPUT_EVENT_MOUSE_MOVE) {
      if (this.moveTimer !== null) {
        this.waitingMove = input; // Only the newest position matters.
        return;
      }
      this.moveTimer = window.setTimeout(() => {
        this.moveTimer = null;
        const move = this.waitingMove;
        this.waitingMove = null;
        if (move) {
          this.enqueueInput(move);
        }
      }, MOUSE_MOVE_INTERVAL_MS);
    } else if (this.waitingMove) {
      this.sendInput(this.waitingMove);
      this.waitingMove = null;
    }
    this.sendInput(input);
  }

  selectDisplay(id: string): void {
    this.enqueueInput({
      eventType: INPUT_EVENT_MONITOR_SELECT,
      eventId: 1,
      timestampNs: Math.max(1, Math.round(performance.now() * 1_000_000)),
      viewerId: this.viewerId,
      display: { targetMonitorId: id, viewportWidth: window.innerWidth || 1, viewportHeight: window.innerHeight || 1 },
    });
  }

  private sendInput(input: InputEnvelope): void {
    this.bufferInput({ ...input, viewerId: this.viewerId }, "burst-buffer");
    this.flushInputQueue();
  }

  private setCanControl(allowed: boolean): void {
    this.canControl = allowed;
    this.onControlAllowedChange?.(allowed);
  }

  disconnect(): void {
    this.shouldReconnect = false;
    this.clearReconnectTimer();
    this.clearHeartbeatTimers();
    this.dropAllQueuedInput("disconnect");
    this.stopVideo();

    if (this.socket) {
      this.socket.close();
      this.socket = null;
    }

    this.reconnectAttempt = 0;
    this.authed = false;
    this.ready = false;
    this.inputSequence = 0;
    this.setState("disconnected");
  }

  setStateChangeHandler(handler: (state: ViewerConnectionState) => void): void {
    this.stateChangeHandler = handler;
  }

  getState(): ViewerConnectionState {
    return this.state;
  }

  private openSocket(isReconnect: boolean): void {
    if (this.socket) {
      this.socket.close();
      this.socket = null;
    }

    this.authed = false;
    this.ready = false;
    this.dropAllQueuedInput(isReconnect ? "reconnect" : "new-connection");
    this.stopVideo();
    this.setState("connecting");

    const socket = new WebSocket(this.buildSessionUrl());
    socket.binaryType = "arraybuffer";
    this.socket = socket;

    let opened = false;
    socket.onopen = () => {
      if (socket !== this.socket) {
        return;
      }
      opened = true;

      // Send HELLO packet
      try {
        const helloPacket = encodeHello("viewer", 1, 0);
        socket.send(helloPacket.buffer as ArrayBuffer);
      } catch (err) {
        console.error("failed to encode HELLO", this.logFields({ packetType: "hello", errorCategory: "protocol", error: err }));
        this.setState("stale");
        socket.close();
      }
    };

    socket.onerror = () => {
      if (socket !== this.socket) {
        return;
      }

      this.setState("stale");
    };

    socket.onclose = () => {
      if (socket !== this.socket) {
        return;
      }

      this.socket = null;
      this.stopVideo();

      if (!this.shouldReconnect) {
        this.clearHeartbeatTimers();
        this.setState("disconnected");
        return;
      }

      this.scheduleReconnect();
      if (!opened) {
        void this.checkSessionExists();
      }
    };

    socket.onmessage = (event) => {
      if (typeof event.data === "string") {
        return;
      }

      if (event.data instanceof ArrayBuffer) {
        this.bumpHeartbeatTimeout();
        this.handleBinaryMessage(event.data);
      }
    };
  }

  private reject(reason: string): void {
    this.disconnect();
    this.onRejected?.(reason);
  }

  /** Browsers hide why a WebSocket did not open, so ask with a normal request. */
  private async checkSessionExists(): Promise<void> {
    try {
      const { status } = await fetch(this.buildSessionUrl().replace(/^ws/, "http"));
      if (status === 404 && this.shouldReconnect && !this.ready) {
        this.reject("session_not_found");
      }
    } catch {
      // The server cannot be reached. The next attempt is already planned.
    }
  }

  private handleBinaryMessage(buffer: ArrayBuffer): void {
    if (buffer.byteLength < PROTOCOL_HEADER_SIZE) {
      console.error("message too short for header", this.logFields({ errorCategory: "protocol" }));
      return;
    }

    const view = new DataView(buffer);
    const packetType = view.getUint8(1);

    // If we haven't sent AUTH yet, expect ACK to HELLO
    if (this.state === "connecting" && !this.authed) {
      if (packetType === PACKET_TYPE_ACK) {
        // ACK to HELLO received, now send AUTH
        this.authed = true;
        try {
          const authPacket = encodeAuth("viewer", this.viewerToken);
          if (this.socket) {
            this.socket.send(authPacket.buffer as ArrayBuffer);
          }
        } catch (err) {
          console.error("failed to encode AUTH", this.logFields({ packetType: "auth", errorCategory: "protocol", error: err }));
          this.setState("stale");
          if (this.socket) {
            this.socket.close();
          }
        }
      } else if (packetType === PACKET_TYPE_ERROR) {
        const payload = new Uint8Array(buffer, PROTOCOL_HEADER_SIZE);
        const error = decodeErrorPayload(payload);
        console.error("server rejected HELLO", this.logFields({ packetType, errorCategory: "auth", reason: error?.reason, detail: error?.detail }));
        this.setState("stale");
        if (this.socket) {
          this.socket.close();
        }
      } else {
        console.warn("ignoring unsupported handshake packet before AUTH", this.logFields({ packetType, errorCategory: "protocol" }));
      }
      return;
    }

    // If we sent AUTH, expect ACK or ERROR response
    if (this.authed && !this.ready) {
      if (packetType === PACKET_TYPE_ACK) {
        const ack = decodeAuthAck(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE));
        this.viewerId = ack.viewerId;
        this.setState("authenticated");
        this.ready = true;
        this.setCanControl(ack.canControl);
        this.startHeartbeatLoop();
        this.flushInputQueue();
        return;
      } else if (packetType === PACKET_TYPE_ERROR) {
        const payload = new Uint8Array(buffer, PROTOCOL_HEADER_SIZE);
        const error = decodeErrorPayload(payload);
        console.error("server rejected AUTH", this.logFields({ packetType, errorCategory: "auth", reason: error?.reason, detail: error?.detail }));
        if (error?.reason === "token_expired" || error?.reason === "auth_rejected") {
          this.reject(error.reason);
          return;
        }
        this.setState("stale");
        if (this.socket) {
          this.socket.close();
        }
      } else {
        console.warn("ignoring unsupported handshake packet after AUTH", this.logFields({ packetType, errorCategory: "protocol" }));
      }
      return;
    }

    // After handshake, expect FRAME packets
    if (this.ready) {
      if (packetType === PACKET_TYPE_HEARTBEAT) {
        return;
      }

      if (packetType === PACKET_TYPE_CONTROL) {
        const message = decodeControl(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE));
        if (message?.type === "displays") {
          if (!this.key) {
            this.onDisplaysChange?.(message.displays ?? []);
          } else if (!message.displays?.length) {
            this.stopVideo(); // The agent left. Everything else about displays comes from the agent itself.
            this.onDisplaysChange?.([]);
          }
        } else if (message?.type === "rtc-offer") {
          if (this.key || message.proofs) {
            void this.startDirectVideo(message.sdp, message.proofs, message.relay);
          } else {
            void this.startVideo(message.sdp);
          }
        }
        return;
      }

      if (packetType === PACKET_TYPE_ERROR) {
        const error = decodeErrorPayload(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE));
        console.warn("server reported an error", this.logFields({ packetType, errorCategory: "protocol", reason: error?.reason, detail: error?.detail }));
        if (error?.reason === "control_revoked_abuse") {
          this.setCanControl(false);
        }
        return;
      }

      if (packetType !== PACKET_TYPE_FRAME && packetType !== PACKET_TYPE_FRAME_UPDATE) {
        console.warn("ignoring unsupported packet", this.logFields({ packetType, errorCategory: "protocol" }));
        return;
      }

      if (this.key) {
        this.reject("verification_failed"); // Private pictures never come from the server.
        return;
      }

      this.setState("streaming");
      if (packetType === PACKET_TYPE_FRAME) {
        this.enqueueFrame(buffer);
      } else {
        this.enqueueUpdate(buffer);
      }
    }
  }

  private async startDirectVideo(offer: string, proofs: string[] | undefined, relay: RelayAccess | undefined): Promise<void> {
    const { key, socket } = this;
    if (key && !crypto.subtle) {
      this.reject("insecure_page");
      return;
    }
    const verified = key !== undefined && (await verifyOffer(key, offer, proofs));
    if (socket !== this.socket) {
      return;
    }
    if (!verified) {
      this.reject("verification_failed");
      return;
    }
    let connected = false;
    await this.startVideo(offer, (answer) => proveAnswer(key, offer, answer), {
      iceServers: relay ? [this.relayServer(relay)] : [],
      onChannel: (channel) => {
        channel.binaryType = "arraybuffer";
        channel.onmessage = ({ data }) => this.handleAgentMessage(data as ArrayBuffer);
        this.channel = channel;
      },
      onStateChange: (state) => {
        connected ||= state === "connected";
        if (state !== "failed" || socket !== this.socket) {
          return;
        }
        if (connected) {
          socket?.close(); // Joining again gets a new offer.
        } else {
          this.reject("no_direct_connection");
        }
      },
    });
  }

  private relayServer({ port, username, password }: RelayAccess): RTCIceServer {
    const address = `${new URL(this.buildSessionUrl()).hostname}:${port}`;
    // Networks that block UDP may still allow TCP.
    return { urls: [`stun:${address}`, `turn:${address}?transport=udp`, `turn:${address}?transport=tcp`], username, credential: password };
  }

  private handleAgentMessage(buffer: ArrayBuffer): void {
    if (buffer.byteLength < PROTOCOL_HEADER_SIZE || new DataView(buffer).getUint8(1) !== PACKET_TYPE_CONTROL) {
      console.warn("ignoring unsupported message from the agent", this.logFields({ errorCategory: "protocol" }));
      return;
    }
    const message = decodeControl(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE));
    if (message?.type === "displays") {
      this.onDisplaysChange?.(message.displays ?? []);
    }
  }

  private async startVideo(offer: string, prove?: (answer: string) => Promise<string>, direct?: DirectOptions): Promise<void> {
    this.stopVideo();
    const socket = this.socket;
    const video = new VideoReceiver(this.renderer, () => {
      this.reconnectAttempt = 0;
      this.setState("streaming");
    }, direct);
    this.video = video;
    try {
      const answer = await video.answer(offer);
      const proof = await prove?.(answer);
      if (video === this.video) {
        socket?.send(encodeRtcAnswer(answer, proof).buffer as ArrayBuffer);
      }
    } catch (error) {
      if (video === this.video) {
        console.warn("video offer failed; reconnecting", this.logFields({ packetType: PACKET_TYPE_CONTROL, errorCategory: "protocol", error }));
        socket?.close();
      }
    }
  }

  private stopVideo(): void {
    this.video?.close();
    this.video = null;
    this.channel = null;
  }

  private enqueueFrame(buffer: ArrayBuffer): void {
    const receivedAt = performance.now();
    const header = parseFrameHeader(buffer);
    if (!header) {
      console.warn("failed to parse frame header", this.logFields({ packetType: "frame", errorCategory: "protocol" }));
      return;
    }

    const jpeg = extractJpegPayload(buffer, header);
    this.restartOnFailure(this.renderer.render(jpeg, header.width, header.height, receivedAt), header.frameId);
  }

  private enqueueUpdate(buffer: ArrayBuffer): void {
    const receivedAt = performance.now();
    const update = parseFrameUpdate(buffer);
    if (!update) {
      this.restartOnFailure(Promise.reject(new Error("malformed frame update")), 0);
      return;
    }

    this.restartOnFailure(this.renderer.renderBlocks(update.blocks, update.width, update.height, receivedAt), update.frameId);
  }

  /** Reconnects after a failed render, because the server then sends the whole screen again. */
  private restartOnFailure(render: Promise<boolean>, frameId: number): void {
    const socket = this.socket;
    render.then((drawn) => {
      // An image that always fails must keep slowing down the retries.
      if (drawn && socket === this.socket) {
        this.reconnectAttempt = 0;
      }
    }, (error: unknown) => {
      if (socket !== this.socket) {
        return;
      }

      console.warn("viewer render failed; reconnecting", this.logFields({ frameId, packetType: "frame", errorCategory: "internal", error }));
      this.setState("stale");
      socket?.close();
    });
  }

  private scheduleReconnect(): void {
    this.reconnectAttempt += 1;

    const delay = Math.min(
      BASE_RECONNECT_DELAY_MS * Math.pow(2, this.reconnectAttempt - 1),
      MAX_RECONNECT_DELAY_MS,
    );

    this.setState("stale");
    this.clearHeartbeatTimers();
    this.clearReconnectTimer();

    this.reconnectTimer = window.setTimeout(() => {
      this.openSocket(true);
    }, delay);
  }

  private buildSessionUrl(): string {
    const trimmed = this.serverUrl.trim().replace(/\/+$/, "");

    if (trimmed.startsWith("ws://") || trimmed.startsWith("wss://")) {
      return `${trimmed}/ws/session/${encodeURIComponent(this.sessionId)}`;
    }

    if (trimmed.startsWith("http://")) {
      return `ws://${trimmed.slice("http://".length)}/ws/session/${encodeURIComponent(this.sessionId)}`;
    }

    if (trimmed.startsWith("https://")) {
      return `wss://${trimmed.slice("https://".length)}/ws/session/${encodeURIComponent(this.sessionId)}`;
    }

    return `ws://${trimmed}/ws/session/${encodeURIComponent(this.sessionId)}`;
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  private startHeartbeatLoop(): void {
    this.clearHeartbeatTimers();
    this.bumpHeartbeatTimeout();

    this.heartbeatIntervalTimer = window.setInterval(() => {
      if (!this.socket || this.socket.readyState !== WebSocket.OPEN || !this.ready) {
        return;
      }

      this.heartbeatSeq += 1;
      try {
        const heartbeatPacket = encodeHeartbeat(this.heartbeatSeq);
        this.socket.send(heartbeatPacket.buffer as ArrayBuffer);
      } catch (err) {
        console.error("failed to send heartbeat", this.logFields({ frameId: this.heartbeatSeq, packetType: "heartbeat", errorCategory: "transport", error: err }));
        this.setState("stale");
        this.socket.close();
      }
    }, HEARTBEAT_INTERVAL_MS);
  }

  private bumpHeartbeatTimeout(): void {
    if (!this.ready) {
      return;
    }

    if (this.heartbeatTimeoutTimer !== null) {
      window.clearTimeout(this.heartbeatTimeoutTimer);
    }

    this.heartbeatTimeoutTimer = window.setTimeout(() => {
      if (!this.socket || this.socket.readyState !== WebSocket.OPEN) {
        return;
      }

      console.warn("viewer heartbeat timeout; reconnecting", this.logFields({ packetType: "heartbeat", errorCategory: "timeout" }));
      this.setState("stale");
      this.socket.close();
    }, HEARTBEAT_TIMEOUT_MS);
  }

  private clearHeartbeatTimers(): void {
    if (this.heartbeatIntervalTimer !== null) {
      window.clearInterval(this.heartbeatIntervalTimer);
      this.heartbeatIntervalTimer = null;
    }

    if (this.heartbeatTimeoutTimer !== null) {
      window.clearTimeout(this.heartbeatTimeoutTimer);
      this.heartbeatTimeoutTimer = null;
    }
  }

  private bufferInput(input: InputEnvelope, reason: string): void {
    if (this.inputQueue.length >= MAX_INPUT_QUEUE_SIZE) {
      const dropped = this.inputQueue.shift();
      console.warn("viewer input dropped", this.logFields({
        packetType: "input",
        errorCategory: "backpressure",
        reason: "queue-overflow",
        droppedEventId: dropped?.eventId,
        droppedEventType: dropped?.eventType,
        queueDepth: this.inputQueue.length,
      }));
    }

    this.inputQueue.push(input);
    console.debug("viewer input queued", this.logFields({
      packetType: "input",
      errorCategory: "internal",
      reason,
      eventId: input.eventId,
      eventType: input.eventType,
      queueDepth: this.inputQueue.length,
    }));
  }

  private flushInputQueue(): void {
    const link = this.key ? this.channel : this.socket;
    if (!this.ready || !link || (link.readyState !== WebSocket.OPEN && link.readyState !== "open")) {
      return;
    }

    while (this.inputQueue.length > 0) {
      const input = this.inputQueue[0];
      this.inputSequence += 1;

      try {
        const packet = encodeInput(input, this.inputSequence);
        link.send(packet.buffer as ArrayBuffer);
        this.inputQueue.shift();

        console.info("viewer input sent", this.logFields({
          packetType: "input",
          errorCategory: "internal",
          eventId: input.eventId,
          eventType: input.eventType,
          sequenceId: this.inputSequence,
          queueDepth: this.inputQueue.length,
        }));
      } catch (error) {
        this.inputSequence -= 1;
        console.error("viewer input send failed", this.logFields({
          packetType: "input",
          errorCategory: "transport",
          reason: "send-failed",
          eventId: input.eventId,
          eventType: input.eventType,
          sequenceId: this.inputSequence + 1,
          queueDepth: this.inputQueue.length,
          error,
        }));
        break;
      }
    }
  }

  private dropAllQueuedInput(reason: string): void {
    this.waitingMove = null;
    if (this.inputQueue.length === 0) {
      return;
    }

    const droppedCount = this.inputQueue.length;
    this.inputQueue = [];
    console.warn("viewer input dropped", this.logFields({
      packetType: "input",
      errorCategory: "backpressure",
      reason,
      droppedCount,
      queueDepth: 0,
    }));
  }

  private setState(state: ViewerConnectionState): void {
    if (this.state !== state) {
      const allowed = VALID_TRANSITIONS[this.state] ?? [];
      if (!allowed.includes(state)) {
        console.warn("viewer state transition rejected", this.logFields({
          errorCategory: "internal",
          from: this.state,
          to: state,
        }));
        return;
      }

      console.info("viewer state transitioned", this.logFields({
        errorCategory: "internal",
        from: this.state,
        to: state,
      }));
    }

    this.state = state;
    this.stateChangeHandler?.(state);
  }
}
