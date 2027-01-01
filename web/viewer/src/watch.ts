import { element } from "./dom";
import type { Invite } from "./link";
import { type ControlState, type EndReason, Viewer, type ViewerStatus } from "./sdk";

const REJECTIONS: Record<EndReason, [title: string, detail: string]> = {
  token_expired: ["This link has expired", "Ask the person who sent it for a new one."],
  auth_rejected: ["This link does not work", "Check that you copied all of it, or ask for a new one."],
  verification_failed: ["This private session cannot be verified", "Check that you copied the whole link. If you did, do not use it and ask for a new one."],
  no_direct_connection: ["These two computers cannot connect", "A network in between blocks it. Try another network, or ask for a group link."],
  insecure_page: ["Private sessions need a secure page", "Open the link with https://."],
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

  let status: ViewerStatus = "connecting";
  let endReason: EndReason | undefined;
  let control: ControlState = { allowed: false, active: false };

  const message = (): [title: string, detail: string] | null => {
    switch (status) {
      case "connecting":
        return ["Connecting", ""];
      case "waiting":
        return ["Waiting for the screen", "It appears here as soon as sharing starts."];
      case "live":
        return null;
      case "reconnecting":
        return ["Connection lost", "Trying again."];
      case "ended":
        return endReason ? REJECTIONS[endReason] : ["Disconnected", ""];
    }
  };

  const render = (): void => {
    const text = message();
    card.hidden = text === null;
    element("watch-status").textContent = text?.[0] ?? "";
    element("watch-detail").textContent = text?.[1] ?? "";
    controlButton.hidden = !control.allowed || text !== null;
    controlButton.textContent = control.active ? "Stop controlling" : "Take control";
    controlButton.setAttribute("aria-pressed", String(control.active));
    displaySelect.disabled = !control.allowed;
    const typing = document.activeElement === canvas;
    hint.textContent = !control.active || text ? "" : typing ? "You are in control. Press Esc to stop" : "Click the screen to type";
  };

  const viewer = new Viewer({
    serverUrl: window.location.origin,
    sessionId: invite.sessionId,
    token: invite.token,
    key: invite.key,
    canvas,
    onStatusChange: (next, reason) => {
      status = next;
      endReason = reason;
      render();
    },
    onControlChange: (next) => {
      control = next;
      render();
    },
    onDisplaysChange: (displays) => {
      displaySelect.replaceChildren(...displays.map((d) => new Option(`${d.name}, ${d.width} × ${d.height}`, d.id, false, d.selected)));
      displaySelect.hidden = displays.length < 2;
    },
  });

  controlButton.addEventListener("click", () => viewer.setControl(!control.active));
  canvas.addEventListener("focus", render);
  canvas.addEventListener("blur", render);
  displaySelect.addEventListener("change", () => viewer.selectDisplay(displaySelect.value));
  fullscreenButton.hidden = !document.fullscreenEnabled;
  fullscreenButton.addEventListener("click", () => void element("stage").requestFullscreen());

  window.setInterval(() => {
    const stats = viewer.getStats();
    element("stats").textContent = stats && !message() ? `${stats.width} × ${stats.height}, ${stats.fps} fps${invite.key ? ", private" : ""}` : "";
  }, 1000);
  window.setInterval(() => {
    console.info("viewer latency telemetry", {
      sessionId: invite.sessionId,
      role: "viewer",
      framesDropped: viewer.getStats()?.framesDropped ?? 0,
      latency: viewer.getStats()?.latency,
    });
  }, 5000);

  window.addEventListener("beforeunload", () => viewer.disconnect());

  document.title = "Shared screen";
  element("watch").hidden = false;
  render();
  viewer.connect();
}
