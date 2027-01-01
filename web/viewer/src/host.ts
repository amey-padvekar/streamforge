import { element } from "./dom";
import { deriveWatchKey, newKey } from "./private";
import { appLink, isOnlyThisComputer, shareCommand, shareLink, type System } from "./link";

const STORAGE_KEY = "streamforge-share";
const STATUS_INTERVAL_MS = 2000;
const COPIED_MS = 2000;

interface Share {
  sessionId: string;
  agentToken: string;
  viewerToken: string;
  controlToken: string;
  expiresAt: string;
  allowInput: boolean;
  apiKey: string;
  /** Only in private sessions. The server never sees them. */
  key?: string;
  watchKey?: string;
}

/** The page where someone creates links to their own screen. */
export function startHostPage(): void {
  const form = element<HTMLFormElement>("create-form");
  const allowInput = element<HTMLInputElement>("allow-input");
  const privateMode = element<HTMLInputElement>("mode-private");
  const apiKeyField = element("api-key-field");
  const apiKey = element<HTMLInputElement>("api-key");
  const createButton = element<HTMLButtonElement>("create-button");
  const createError = element("create-error");
  const command = element<HTMLTextAreaElement>("command");
  const systemButtons = document.querySelectorAll<HTMLButtonElement>("[data-system]");

  let system: System = /win/i.test(navigator.platform) ? "windows" : "mac";
  let share: Share | null = null;
  let statusTimer: number | undefined;

  const authorization = (key: string): HeadersInit => (key ? { Authorization: `Bearer ${key}` } : {});

  const endButton = element<HTMLButtonElement>("end-button");
  const endError = element("end-error");

  const setStatus = (text: string, live: boolean): void => {
    const status = element("host-status");
    if (status.textContent !== text) {
      status.textContent = text; // Screen readers announce every write.
    }
    element("host-card").classList.toggle("live", live);
  };

  const showCommand = (): void => {
    element("systems").hidden = Boolean(share?.key);
    systemButtons.forEach((button) => button.setAttribute("aria-pressed", String(button.dataset.system === system)));
    element("app").hidden = system !== "mac" && !share?.key;
    if (share) {
      element<HTMLAnchorElement>("app-link").href = appLink(window.location.origin, share.sessionId, share.agentToken, share.allowInput, share.key);
      command.value = shareCommand(share.key ? "mac" : system, window.location.origin, share.sessionId, share.agentToken, share.allowInput, share.key);
    }
  };

  const checkStatus = async (current: Share): Promise<void> => {
    let next = { text: "The server cannot be reached. Trying again", live: false };
    try {
      const response = await fetch(`/api/sessions/${current.sessionId}/metrics`, { headers: authorization(current.apiKey) });
      if (response.status === 404) {
        next = { text: "This session has ended. Create a new link", live: false };
      } else if (response.ok) {
        const { hasAgent, viewerCount } = (await response.json()) as { hasAgent: boolean; viewerCount: number };
        const people = viewerCount === 1 ? "1 person is here" : `${viewerCount} people are here`;
        next = hasAgent
          ? { text: viewerCount ? `Your screen is live. ${people}` : "Your screen is live. Nobody is watching", live: true }
          : { text: viewerCount ? `No screen shared yet. ${people}` : "No screen shared yet", live: false };
      }
    } catch {
      // Shown as unreachable.
    }
    if (share === current) {
      setStatus(next.text, next.live);
      statusTimer = window.setTimeout(() => void checkStatus(current), STATUS_INTERVAL_MS);
    }
  };

  const show = (next: Share | null): void => {
    share = next;
    endError.textContent = "";
    window.clearTimeout(statusTimer);
    form.hidden = next !== null;
    element("share").hidden = next === null;
    if (!next) {
      setStatus("No screen shared yet", false);
      return;
    }
    const { origin, hostname } = window.location;
    element<HTMLInputElement>("watch-link").value = shareLink(origin, { sessionId: next.sessionId, token: next.viewerToken, key: next.watchKey });
    element<HTMLInputElement>("control-link").value = shareLink(origin, { sessionId: next.sessionId, token: next.controlToken, key: next.key });
    element("control-row").hidden = !next.allowInput;
    element("local-warning").hidden = !isOnlyThisComputer(hostname);
    element("expires").textContent = new Date(next.expiresAt).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    showCommand();
    void checkStatus(next);
  };

  const create = async (): Promise<void> => {
    createButton.disabled = true;
    createError.textContent = "";
    try {
      const key = apiKey.value.trim();
      const response = await fetch("/api/sessions", {
        method: "POST",
        headers: authorization(key),
        body: JSON.stringify({ private: privateMode.checked }),
      });
      if (response.status === 401) {
        createError.textContent = apiKeyField.hidden ? "Enter the API key to create a link." : "That API key is not right.";
        apiKeyField.hidden = false;
        apiKey.focus();
        return;
      }
      if (!response.ok) {
        throw new Error(`HTTP ${response.status}`);
      }
      const created: Share = { ...((await response.json()) as Share), allowInput: allowInput.checked, apiKey: key };
      if (privateMode.checked) {
        created.key = newKey();
        created.watchKey = await deriveWatchKey(created.key);
      }
      // Survives a reload, and is gone when the tab closes.
      window.sessionStorage.setItem(STORAGE_KEY, JSON.stringify(created));
      show(created);
      element("share-heading").focus();
    } catch (error) {
      console.error("creating a session failed", { errorCategory: "transport", error });
      createError.textContent = "The link was not created because the server did not answer. Check that it is running, then try again.";
    } finally {
      createButton.disabled = false;
    }
  };

  form.addEventListener("submit", (event) => {
    event.preventDefault();
    void create();
  });

  const startOver = (): void => {
    window.sessionStorage.removeItem(STORAGE_KEY);
    show(null);
    createButton.focus();
  };

  const end = async (current: Share): Promise<void> => {
    endButton.disabled = true;
    endError.textContent = "";
    try {
      const response = await fetch(`/api/sessions/${current.sessionId}`, { method: "DELETE", headers: authorization(current.apiKey) });
      if (!response.ok && response.status !== 404) { // 404: it had already ended.
        throw new Error(`HTTP ${response.status}`);
      }
      startOver();
      setStatus("Session ended. Nobody can see your screen", false);
    } catch (error) {
      console.error("ending a session failed", { errorCategory: "transport", error });
      endError.textContent = "The session was not ended because the server did not answer. To stop sharing now, choose Stop sharing in the app, or press Ctrl+C where the command runs.";
    } finally {
      endButton.disabled = false;
    }
  };

  element("new-button").addEventListener("click", startOver);
  endButton.addEventListener("click", () => {
    if (share) {
      void end(share);
    }
  });

  systemButtons.forEach((button) =>
    button.addEventListener("click", () => {
      system = button.dataset.system as System;
      showCommand();
    }));

  document.querySelectorAll<HTMLButtonElement>("[data-copy]").forEach((button) => {
    const label = button.textContent;
    button.addEventListener("click", async () => {
      const field = element<HTMLInputElement>(button.dataset.copy ?? "");
      try {
        await navigator.clipboard.writeText(field.value);
        button.textContent = "Copied";
      } catch {
        field.select(); // Browsers only allow copying on HTTPS and localhost.
        button.textContent = "Press Ctrl+C or ⌘C";
      }
      window.setTimeout(() => { button.textContent = label; }, COPIED_MS);
    });
  });

  privateMode.disabled = !window.isSecureContext; // Browsers only have the needed cryptography there.
  element("private-needs-https").hidden = window.isSecureContext;
  element("host").hidden = false;
  const saved = window.sessionStorage.getItem(STORAGE_KEY);
  show(saved ? (JSON.parse(saved) as Share) : null);
}
