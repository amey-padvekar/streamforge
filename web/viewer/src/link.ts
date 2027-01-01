/** What a share link gives access to. */
export interface Invite {
  sessionId: string;
  token: string;
}

/**
 * The invite goes after the "#", which browsers never send to servers, so it stays out of logs.
 */
export function shareLink(origin: string, { sessionId, token }: Invite): string {
  return `${origin}/#${sessionId}.${token}`;
}

/** Reads the invite from a page address, or returns null if it has none. */
export function parseInvite(hash: string): Invite | null {
  const match = /^#([0-9a-f]+)\.([0-9a-f]+)$/i.exec(hash);
  return match ? { sessionId: match[1], token: match[2] } : null;
}

export function isOnlyThisComputer(hostname: string): boolean {
  return hostname === "localhost" || hostname === "[::1]" || hostname.startsWith("127.");
}

export type System = "mac" | "windows";

/** The command that shares the screen, to run in the project folder. */
export function shareCommand(system: System, origin: string, sessionId: string, agentToken: string, allowInput: boolean): string {
  const settings: Array<[string, string]> = [
    ["SERVER_URL", origin],
    ["SESSION_ID", sessionId],
    ["AGENT_TOKEN", agentToken],
    ...(allowInput ? [["ALLOW_INPUT", "true"] as [string, string]] : []),
  ];
  return system === "mac"
    ? `${settings.map(([name, value]) => `${name}=${value}`).join(" ")} cargo run --release --manifest-path agent-rs/Cargo.toml`
    : `${settings.map(([name, value]) => `$env:${name}="${value}"`).join("; ")}; go run ./cmd/agent`;
}
