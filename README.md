# Streamforge

Streamforge is a low-latency remote display streaming platform focused on real-time desktop capture, transport, browser viewing, and remote interaction.

## Repository layout

- `cmd/agent` — Go agent entrypoint (Windows and macOS, JPEG over WebSocket)
- `agent-rs` — Rust agent (macOS and Windows, H.264 over WebRTC)
- `apps/mac` — [Mac app](apps/mac/README.md) for the person who shares
- `cmd/server` — streaming server entrypoint
- `internal/agent` — capture, encoding, scheduling, input, and transport internals
- `internal/server` — auth, metrics, routing, sessions, and transport internals
- `internal/protocol` — shared binary protocol definitions and helpers
- `web/viewer` — browser viewer application and the [`streamforge-viewer` SDK](web/viewer/README.md)
- `examples/helpco` — example product that embeds a shared screen in its own page
- `docs/design` — architecture and implementation documents
- `docs/adr` — architectural decision records
- `docs/explanations` — supporting explanatory docs

## Status

Works today:
- a Mac app that shares the screen with one click from the share page
- share links: people watch in a browser with nothing to install, until the host ends the session
- live screen streaming from Windows or macOS 14+ to any browser
- hardware-encoded H.264 over WebRTC, 30 fps, with the Rust agent on macOS
- with the Go agent: changed-block updates, adaptive speed and quality, reconnects, and catch-up for slow viewers
- remote mouse and keyboard, for viewers with the control token and agents started with `ALLOW_INPUT=true`
- private sessions: the two computers connect directly and verify each other, so the server cannot see the screen ([how it works](docs/adr/ADR-004-private-sessions.md), macOS agent only)
- switching between displays
- a [browser SDK](web/viewer/README.md) to show a shared screen inside another website, with a [working example](examples/helpco)
- API key, TLS, structured logs and Prometheus metrics

Not tested on real hardware yet: the Windows agent, and switching between two monitors.

The Rust agent for Windows is written and compiles, but has never run on a Windows computer. Until someone tests it, the share page offers the Go agent there, and private sessions only on Macs.

Not built: audio. Group sessions need UDP between the server and both sides.

## Quick start

```bash
(cd web/viewer && npm install && npm run build)
go run ./cmd/server
```

Open http://localhost:8080 and choose "Create link". The page shows the command that shares your screen and the links to send. There is one link to watch and, if you allow it, another that also controls your mouse and keyboard. Links let new people join for 30 minutes.

To share with other computers, run the server where they can reach it, with `API_KEY` and TLS set. [README_USAGE.md](README_USAGE.md) has the details.

<!-- portfolio:start -->
<!-- portfolio-data
title: StreamForge
order: 1
blurb: JPEG over plain WebSockets, chosen deliberately — every browser decodes it and there is no codec to debug. Only the parts of the screen that changed are sent, every stage drops stale work rather than queue it, and the server catches slow viewers up from the latest screen.
tags: [Go, WebSocket, TypeScript, In progress]
meta:
  - { icon: monitor-play, label: 20 fps target · JPEG q75 }
  - { icon: binary, label: 20 B header · 8 packet types }
  - { icon: users, label: 10 viewers · p95 routing 2 ms }
flow:
  - name: Capture
    cost: GDI · ScreenCaptureKit
    heading: Grab the desktop on a fixed tick
    note: The agent captures the full screen at a 20 fps target, through GDI on Windows and ScreenCaptureKit on macOS.
  - name: Encode
    cost: JPEG q75 → q45
    heading: Give up quality before freshness
    note: Changed 128-pixel blocks are sent as JPEGs at quality 75, or the full frame when over half the screen changed, behind a 2-slot queue. Under sustained pressure the agent cuts frame rate by 15% and quality by 5 points, down to 5 fps and quality 45.
  - name: Route
    cost: 10 viewers · 2 ms
    heading: One slow viewer never stalls the rest
    note: The server hands each frame to every viewer's queue with a non-blocking send. A full queue skips ahead for that viewer only, then catches it up with the newest version of what it missed; routing p95 stays near 2 ms at 10 viewers.
  - name: Render
    cost: 1 decode in flight
    heading: Skip what the browser can't keep up with
    note: The viewer decodes with createImageBitmap and draws to a canvas. While one picture is decoding, only the newest full frame and the newest version of each block wait.
-->

## Drop frames, don't queue them

A remote desktop is only useful if what you see is what is on the screen now. A
queue that never drops turns a brief network stall into seconds of replayed,
stale frames. StreamForge picks freshness over completeness at every hop, and
counts every frame it gives up so the trade stays visible.

- **Agent.** Capture, encode and send are separate stages joined by bounded
  queues of 2 frames each. When a queue is full the oldest work is dropped, and
  any changed blocks in it are sent again with the next capture. If
  pressure lasts — queue over 75% full, more than 2 drops a second, or send
  latency over 100 ms — the agent lowers frame rate by 15% and JPEG quality by
  5 points per window, to a floor of 5 fps and quality 45. It recovers slowly:
  2% frame rate and 1 quality point per healthy window.
- **Server.** Each viewer has its own outbound queue. Fan-out uses a
  non-blocking send, so a full queue drops a frame for that viewer only and
  records it as `viewer_queue_full`. The server remembers the latest screen, so
  once that viewer's queue drains it gets the newest version of everything it
  missed. New viewers get the whole screen the same way.
- **Viewer.** Only one picture decodes at a time. Meanwhile only the newest full
  frame and the newest version of each block wait.

The integration stability suite checks the policy holds. With 10 viewers, all
800 frames arrived and routing p95 was 2.0 ms. In the slow-viewer scenario,
215 of 750 frame deliveries (29%) were dropped instead of backing up the
stream. A reconnect storm passed 25 of 25 reconnects.

The cost is visual completeness: under load a viewer sees fewer, softer frames.

## Send only what changed

The agent compares each capture with the last one on a 128-pixel grid and sends
only the changed blocks. A still screen sends nothing. If more than half the
blocks changed, it sends a full frame. `FRAME_MODE=full` turns this off.

Average per frame for generated 1920 x 1080 text pages, on an Apple M5:

| Screen | Full frames | Changed blocks | Encode time |
|---|---|---|---|
| Still | 1,236 KB | 0 KB | 33.5 ms → 0.02 ms |
| Typing | 1,236 KB | 26 KB | 34.1 ms → 1.1 ms |
| Scrolling the whole screen | 1,235 KB | 1,235 KB | no change |
| Everything changing | 1,235 KB | 1,235 KB | no change |

Run it with `go test ./internal/agent/scheduler -run '^$' -bench FrameModes -benchtime 30x`.

```mermaid
flowchart LR
    C["Capture · GDI"] -->|"2-slot queue"| E["Encode · JPEG"]
    E -->|"2-slot queue"| S["Send · WebSocket"]
    S --> R["Server fan-out"]
    R -->|"non-blocking"| V1["Viewer 1"]
    R -->|"non-blocking"| V2["Viewer 2"]
    R -.->|"queue full: drop"| V3["Slow viewer"]
    S -. "pressure" .-> A["Adapt · fps and quality down"]
    A -.-> C
```
<!-- portfolio:end -->

## License

[Apache 2.0](LICENSE)
