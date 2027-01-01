import { element } from "./dom";
import { setControlEnabled, startInputCapture, stopInputCapture } from "./input";
import type { Invite } from "./link";
import type { DisplayInfo } from "./protocol";
import { Renderer } from "./renderer";
import { Viewer, type ViewerConnectionState } from "./viewer";

const REJECTIONS: Record<string, [title: string, detail: string]> = {
  token_expired: ["This link has expired", "Ask the person who sent it for a new one."],
  auth_rejected: ["This link does not work", "Check that you copied all of it, or ask for a new one."],
  session_not_found: ["This session has ended", "Ask the person who sent the link for a new one."],
};

/** The page that a share link opens. */
export function startWatchPage(invite: Invite): void {
  const canvas = element<HTMLCanvasElement>("viewer-canvas");
  const card = element("watch-card");
  const controlButton = element<HTMLButtonElement>("control-button");
  const displaySelect = element<HTMLSelectElement>("display-select");
  const fullscreenButton = element<HTMLButtonElement>("fullscreen-button");
  const hint = element("control-hint");
  const renderer = new Renderer(canvas);

  let state: ViewerConnectionState = "connecting";
  let screenShared = true; // Until the server says otherwise.
  let rejection: string | null = null;
  let controlAllowed = false;
  let controlling = false;

  const message = (): [title: string, detail: string] | null => {
    if (rejection) {
      return REJECTIONS[rejection];
    }
    if (state === "stale") {
      return ["Connection lost", "Trying again."];
    }
    if (state === "authenticated" || (state === "streaming" && !screenShared)) {
      return ["Waiting for the screen", "It appears here as soon as sharing starts."];
    }
    return state === "streaming" ? null : ["Connecting", ""];
  };

  const render = (): void => {
    const text = message();
    card.hidden = text === null;
    element("watch-status").textContent = text?.[0] ?? "";
    element("watch-detail").textContent = text?.[1] ?? "";
    controlButton.hidden = !controlAllowed || text !== null;
    controlButton.textContent = controlling ? "Stop controlling" : "Take control";
    controlButton.setAttribute("aria-pressed", String(controlling));
    displaySelect.disabled = !controlAllowed;
    const typing = document.activeElement === canvas;
    hint.textContent = !controlling || text ? "" : typing ? "You are in control. Press Esc to stop" : "Click the screen to type";
  };

  const capture = startInputCapture({
    canvas,
    viewerId: "viewer",
    getRenderedFrameSize: () => renderer.getLastFrameSize(),
    onInput: (input) => viewer.enqueueInput(input),
    onControlEnabledChange: (enabled) => {
      controlling = enabled;
      render();
    },
  });

  const control = (enabled: boolean): void => {
    controlling = enabled;
    setControlEnabled(capture, enabled);
    if (enabled) {
      canvas.focus();
    } else {
      canvas.blur();
    }
    render();
  };

  const viewer = new Viewer({
    serverUrl: window.location.origin,
    sessionId: invite.sessionId,
    viewerToken: invite.token,
    renderer,
    onStateChange: (next) => {
      state = next;
      render();
    },
    onControlAllowedChange: (allowed) => {
      controlAllowed = allowed;
      if (!allowed) {
        control(false);
      }
      render();
    },
    onDisplaysChange: (displays: DisplayInfo[]) => {
      screenShared = displays.length > 0;
      if (!screenShared) {
        control(false);
      }
      displaySelect.replaceChildren(...displays.map((d) => new Option(`${d.name}, ${d.width} × ${d.height}`, d.id, false, d.selected)));
      displaySelect.hidden = displays.length < 2;
      render();
    },
    onRejected: (reason) => {
      rejection = reason;
      control(false);
    },
  });

  controlButton.addEventListener("click", () => control(!controlling));
  canvas.addEventListener("focus", render);
  canvas.addEventListener("blur", render);
  displaySelect.addEventListener("change", () => viewer.selectDisplay(displaySelect.value));
  fullscreenButton.hidden = !document.fullscreenEnabled;
  fullscreenButton.addEventListener("click", () => void element("stage").requestFullscreen());

  window.setInterval(() => {
    const size = renderer.getLastFrameSize();
    element("stats").textContent = size && !message() ? `${size.width} × ${size.height}, ${renderer.getFps()} fps` : "";
  }, 1000);
  window.setInterval(() => {
    console.info("viewer latency telemetry", {
      sessionId: invite.sessionId,
      role: "viewer",
      framesDropped: renderer.getDroppedFrames(),
      latency: renderer.getLatencySnapshot(),
    });
  }, 5000);

  window.addEventListener("beforeunload", () => {
    stopInputCapture(capture);
    viewer.disconnect();
  });

  document.title = "Shared screen";
  element("watch").hidden = false;
  render();
  viewer.connect();
}
