/** What a share link gives access to. */
export interface Invite {
  sessionId: string;
  token: string;
  /** Only in private sessions. */
  key?: string;
}

/**
 * The invite goes after the "#", which browsers never send to servers, so it stays out of logs.
 */
export function shareLink(origin: string, { sessionId, token, key }: Invite): string {
  return `${origin}/#${sessionId}.${token}${key ? `.${key}` : ""}`;
}

/** Reads the invite from a page address, or returns null if it has none. */
export function parseInvite(hash: string): Invite | null {
  const match = /^#([0-9a-f]+)\.([0-9a-f]+)(?:\.([0-9a-f]+))?$/i.exec(hash);
  return match ? { sessionId: match[1], token: match[2], ...(match[3] && { key: match[3] }) } : null;
}

export function isOnlyThisComputer(hostname: string): boolean {
  return hostname === "localhost" || hostname === "[::1]" || hostname.startsWith("127.");
}

/** Opens the Mac app, which asks the user before it shares the screen. */
export function appLink(origin: string, sessionId: string, agentToken: string, allowInput: boolean, key?: string): string {
  const query = new URLSearchParams({
    server: origin, session: sessionId, token: agentToken, ...(key && { key }), ...(allowInput && { control: "true" }),
  });
  return `streamforge://share?${query}`;
}

export type System = "mac" | "windows";

/** The command that shares the screen, to run in the project folder. */
export function shareCommand(
  system: System, origin: string, sessionId: string, agentToken: string, allowInput: boolean, key?: string,
): string {
  const settings: Array<[string, string]> = [
    ["SERVER_URL", origin],
    ["SESSION_ID", sessionId],
    ["AGENT_TOKEN", agentToken],
    ...(key ? [["SESSION_KEY", key] as [string, string]] : []),
    // Always set: the terminal may still hold "true" from an earlier command.
    ["ALLOW_INPUT", String(allowInput)],
  ];
  return system === "mac"
    ? `${settings.map(([name, value]) => `${name}=${value}`).join(" ")} cargo run --release --manifest-path agent-rs/Cargo.toml`
    : `${settings.map(([name, value]) => `$env:${name}="${value}"`).join("; ")}; go run ./cmd/agent`;
}
