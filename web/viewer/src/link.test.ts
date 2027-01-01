import { describe, expect, it } from "vitest";
import { appLink, isOnlyThisComputer, parseInvite, shareCommand, shareLink } from "./link";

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
      "SERVER_URL=https://h SESSION_ID=s AGENT_TOKEN=a ALLOW_INPUT=false cargo run --release --manifest-path agent-rs/Cargo.toml");
    expect(shareCommand("windows", "https://h", "s", "a", true)).toBe(
      '$env:SERVER_URL="https://h"; $env:SESSION_ID="s"; $env:AGENT_TOKEN="a"; $env:ALLOW_INPUT="true"; go run ./cmd/agent');
    // PowerShell keeps settings, so a "true" from an earlier command must be overwritten.
    expect(shareCommand("windows", "https://h", "s", "a", false)).toContain('$env:ALLOW_INPUT="false"');
    expect(shareCommand("mac", "https://h", "s", "a", false, "k")).toBe(
      "SERVER_URL=https://h SESSION_ID=s AGENT_TOKEN=a SESSION_KEY=k ALLOW_INPUT=false cargo run --release --manifest-path agent-rs/Cargo.toml");
  });

  // The Mac app reads this link. apps/mac/Tests checks the same text.
  it("opens the Mac app with everything it needs", () => {
    expect(appLink("https://stream.example.com", "ab12", "cd34", true, "000102030405060708090a0b0c0d0e0f")).toBe(
      "streamforge://share?server=https%3A%2F%2Fstream.example.com&session=ab12&token=cd34&key=000102030405060708090a0b0c0d0e0f&control=true",
    );
    expect(appLink("http://localhost:8080", "ab12", "cd34", false)).toBe(
      "streamforge://share?server=http%3A%2F%2Flocalhost%3A8080&session=ab12&token=cd34",
    );
  });
});
