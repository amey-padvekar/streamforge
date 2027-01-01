import { describe, expect, it } from "vitest";
import { isOnlyThisComputer, parseInvite, shareCommand, shareLink } from "./link";

describe("share links", () => {
  it("carry the invite where servers do not see it", () => {
    const link = shareLink("https://host", { sessionId: "ab1", token: "cd2" });
    const url = new URL(link);
    expect(url.pathname + url.search).toBe("/");
    expect(parseInvite(url.hash)).toEqual({ sessionId: "ab1", token: "cd2" });
  });

  it("carry the key of a private session", () => {
    const invite = { sessionId: "ab1", token: "cd2", key: "ef3" };
    expect(parseInvite(new URL(shareLink("https://host", invite)).hash)).toEqual(invite);
  });

  it("are ignored when they are not invites", () => {
    for (const hash of ["", "#", "#ab1", "#ab1.", "#../x.cd", "#ab.cd.", "#ab.cd.xy", "#ab.cd.ef.01"]) {
      expect(parseInvite(hash)).toBeNull();
    }
  });

  it("know when they only work here", () => {
    expect(["localhost", "127.0.0.1", "[::1]"].every(isOnlyThisComputer)).toBe(true);
    expect(isOnlyThisComputer("192.168.1.5")).toBe(false);
  });

  it("only allow input when asked", () => {
    expect(shareCommand("mac", "https://h", "s", "a", false)).toBe(
      "SERVER_URL=https://h SESSION_ID=s AGENT_TOKEN=a cargo run --release --manifest-path agent-rs/Cargo.toml");
    expect(shareCommand("windows", "https://h", "s", "a", true)).toBe(
      '$env:SERVER_URL="https://h"; $env:SESSION_ID="s"; $env:AGENT_TOKEN="a"; $env:ALLOW_INPUT="true"; go run ./cmd/agent');
    expect(shareCommand("mac", "https://h", "s", "a", false, "k")).toBe(
      "SERVER_URL=https://h SESSION_ID=s AGENT_TOKEN=a SESSION_KEY=k cargo run --release --manifest-path agent-rs/Cargo.toml");
  });
});
