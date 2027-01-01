/** The public API of @streamforge/viewer: shows a shared screen in a canvas on any website. */
// The imports end in ".js" so that the published types work in every project.
import { type InputCaptureHandle, startInputCapture } from "./input.js";
import type { DisplayInfo } from "./protocol.js";
import { Renderer, type RendererLatencySnapshot } from "./renderer.js";
import { Viewer as Connection, type ViewerConnectionState } from "./viewer.js";

export type { DisplayInfo };
export { deriveWatchKey, newKey } from "./private.js";

/**
 * - `connecting`: first attempt to reach the server.
 * - `waiting`: connected, but nobody shares a screen yet or sharing stopped.
 * - `live`: the canvas shows the screen.
 * - `reconnecting`: the connection was lost. The viewer keeps trying by itself.
 * - `ended`: stopped for good, by `disconnect()` or for the given `EndReason`.
 */
export type ViewerStatus = "connecting" | "waiting" | "live" | "reconnecting" | "ended";

/**
 * Private sessions add three:
 * - `verification_failed`: the other side did not prove that it knows the key.
 * - `no_direct_connection`: the networks do not let the two computers connect directly.
 * - `insecure_page`: browsers only verify on pages served over HTTPS or from localhost.
 */
export type EndReason =
  | "token_expired"
  | "auth_rejected"
  | "session_not_found"
  | "verification_failed"
  | "no_direct_connection"
  | "insecure_page";

export interface ControlState {
  /** The token permits control. */
  allowed: boolean;
  /** Mouse and keyboard input is being sent now. Esc switches it off. */
  active: boolean;
}

export interface ViewerStats {
  width: number;
  height: number;
  fps: number;
  framesDropped: number;
  latency: RendererLatencySnapshot;
}

export interface ViewerOptions {
  /** Address of the StreamForge server, for example "https://stream.example.com". */
  serverUrl: string;
  sessionId: string;
  /** The session's viewerToken to watch, or its controlToken to also control. */
  token: string;
  /**
   * Set for a private session: the key given to the agent as SESSION_KEY, or its `deriveWatchKey` for people who may
   * only watch. Never send it to the StreamForge server.
   */
  key?: string;
  canvas: HTMLCanvasElement;
  /** `reason` is set when the server ended it, and not after `disconnect()`. */
  onStatusChange?: (status: ViewerStatus, reason?: EndReason) => void;
  onControlChange?: (control: ControlState) => void;
  /** The displays to choose from. Empty when no screen is shared. */
  onDisplaysChange?: (displays: DisplayInfo[]) => void;
}

export class Viewer {
  private readonly options: ViewerOptions;
  private readonly renderer: Renderer;
  private readonly connection: Connection;
  private capture: InputCaptureHandle | null = null;
  private status: ViewerStatus | null = null;
  private control: ControlState = { allowed: false, active: false };
  private connectionState: ViewerConnectionState = "disconnected";
  private screenShared = true; // Until the server says otherwise.

  constructor(options: ViewerOptions) {
    this.options = options;
    this.renderer = new Renderer(options.canvas);
    this.connection = new Connection({
      serverUrl: options.serverUrl,
      sessionId: options.sessionId,
      viewerToken: options.token,
      key: options.key,
      renderer: this.renderer,
      onStateChange: (state) => {
        this.connectionState = state;
        this.updateStatus();
      },
      onControlAllowedChange: (allowed) => {
        if (!allowed) {
          this.setControl(false);
        }
        this.updateControl({ allowed });
      },
      onDisplaysChange: (displays) => {
        this.screenShared = displays.length > 0;
        if (!this.screenShared) {
          this.setControl(false);
        }
        options.onDisplaysChange?.(displays);
        this.updateStatus();
      },
      onRejected: (reason) => this.end(reason as EndReason),
    });
  }

  connect(): void {
    this.capture ??= startInputCapture({
      canvas: this.options.canvas,
      viewerId: "viewer",
      getRenderedFrameSize: () => this.renderer.getLastFrameSize(),
      onInput: (input) => this.connection.enqueueInput(input),
      onControlEnabledChange: (active) => this.updateControl({ active }),
    });
    this.screenShared = true;
    this.connection.connect();
  }

  disconnect(): void {
    this.connection.disconnect();
    this.end();
  }

  /** Starts or stops sending mouse and keyboard input. Does nothing if the token does not permit control. */
  setControl(active: boolean): void {
    if (active && !this.control.allowed) {
      return;
    }
    const wasActive = this.control.active;
    this.capture?.setControlEnabled(active);
    if (active) {
      this.options.canvas.focus();
    } else if (wasActive) {
      this.options.canvas.blur();
    }
  }

  /** Switches to another display. Needs a token that permits control. */
  selectDisplay(id: string): void {
    this.connection.selectDisplay(id);
  }

  /** Returns null until the first picture is shown. */
  getStats(): ViewerStats | null {
    const size = this.renderer.getLastFrameSize();
    return size && {
      ...size,
      fps: this.renderer.getFps(),
      framesDropped: this.renderer.getDroppedFrames(),
      latency: this.renderer.getLatencySnapshot(),
    };
  }

  private end(reason?: EndReason): void {
    this.setControl(false);
    this.capture?.stop();
    this.capture = null;
    this.updateControl({ allowed: false });
    this.setStatus("ended", reason);
  }

  private updateStatus(): void {
    switch (this.connectionState) {
      case "connecting":
        this.setStatus(this.status === "reconnecting" ? "reconnecting" : "connecting");
        break;
      case "stale":
        this.setStatus("reconnecting");
        break;
      case "authenticated":
        this.setStatus("waiting");
        break;
      case "streaming":
        this.setStatus(this.screenShared ? "live" : "waiting");
        break;
      case "disconnected":
        break; // end() reports this, with the reason.
    }
  }

  private setStatus(status: ViewerStatus, reason?: EndReason): void {
    if (this.status !== status) {
      this.status = status;
      this.options.onStatusChange?.(status, reason);
    }
  }

  private updateControl(change: Partial<ControlState>): void {
    const next = { ...this.control, ...change };
    if (next.allowed !== this.control.allowed || next.active !== this.control.active) {
      this.control = next;
      this.options.onControlChange?.(next);
    }
  }
}
