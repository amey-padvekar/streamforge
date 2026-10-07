# Streamforge

Streamforge is a low-latency remote display streaming platform focused on real-time desktop capture, transport, browser viewing, and remote interaction.

## Repository layout

- `cmd/agent` — agent entrypoint
- `cmd/server` — streaming server entrypoint
- `internal/agent` — capture, encoding, scheduling, input, and transport internals
- `internal/server` — auth, metrics, routing, sessions, and transport internals
- `internal/protocol` — shared binary protocol definitions and helpers
- `web/viewer` — browser viewer application and future SDK extraction point
- `docs/design` — architecture and implementation documents
- `docs/adr` — architectural decision records
- `docs/explanations` — supporting explanatory docs

## Phase 0 status

Current scaffolding provides:
- initial Go module setup
- minimal agent and server binaries
- frontend viewer workspace scaffold
- ADR/documentation structure
- baseline ignore and editor conventions

## Next steps

Follow [docs/design/streamforge-implementation-plan.md](docs/design/streamforge-implementation-plan.md) starting with Phase 1 to implement session bootstrap, WebSocket streaming, Windows capture, and browser rendering.

<!-- portfolio:start -->
<!-- portfolio-data
title: StreamForge
order: 1
blurb: Full-frame JPEG over plain WebSockets, chosen deliberately for the first working version — every browser decodes it and there is no codec to debug. The cost is bandwidth, since unchanged pixels are re-sent every frame, so every stage drops stale frames rather than queue them.
tags: [Go, WebSocket, TypeScript, In progress]
meta:
  - { icon: monitor-play, label: 20 fps target · JPEG q75 }
  - { icon: binary, label: 20 B header · 8 packet types }
  - { icon: users, label: 10 viewers · p95 routing 2 ms }
flow:
  - name: Capture
    cost: GDI · Windows only
    heading: Grab the desktop on a fixed tick
    note: The agent captures the full screen through GDI at a 20 fps target. Windows only for now, which kept the first capture path small.
  - name: Encode
    cost: JPEG q75 → q45
    heading: Give up quality before freshness
    note: Each frame is a full JPEG at quality 75 behind a 2-slot queue. Under sustained pressure the agent cuts frame rate by 15% and quality by 5 points, down to 5 fps and quality 45.
  - name: Route
    cost: 10 viewers · 2 ms
    heading: One slow viewer never stalls the rest
    note: The server hands each frame to every viewer's queue with a non-blocking send. A full queue drops that viewer's frame instead of holding up the others; routing p95 stays near 2 ms at 10 viewers.
  - name: Render
    cost: 1 decode in flight
    heading: Skip what the browser can't keep up with
    note: The viewer decodes with createImageBitmap and draws to a canvas. If the previous frame is still decoding, the new one is dropped and counted.
-->

## Drop frames, don't queue them

A remote desktop is only useful if what you see is what is on the screen now. A
queue that never drops turns a brief network stall into seconds of replayed,
stale frames. StreamForge picks freshness over completeness at every hop, and
counts every frame it gives up so the trade stays visible.

- **Agent.** Capture, encode and send are separate stages joined by bounded
  queues of 2 frames each. When a queue is full the oldest work is dropped. If
  pressure lasts — queue over 75% full, more than 2 drops a second, or send
  latency over 100 ms — the agent lowers frame rate by 15% and JPEG quality by
  5 points per window, to a floor of 5 fps and quality 45. It recovers slowly:
  2% frame rate and 1 quality point per healthy window.
- **Server.** Each viewer has its own outbound queue. Fan-out uses a
  non-blocking send, so a full queue drops a frame for that viewer only and
  records it as `viewer_queue_full`.
- **Viewer.** Only one frame decodes at a time. A frame that arrives while the
  previous one is still decoding is dropped rather than buffered.

The integration stability suite checks the policy holds. With 10 viewers, all
800 frames arrived and routing p95 was 2.0 ms. In the slow-viewer scenario,
215 of 750 frame deliveries (29%) were dropped instead of backing up the
stream. A reconnect storm passed 25 of 25 reconnects.

The cost is visual completeness: under load a viewer sees fewer, softer frames.
Full-frame JPEG also re-sends unchanged pixels every frame — dirty-rectangle
updates are the planned next step.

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
