# Changed-Block Streaming Design

Date: 2026-12-22
Status: approved

## Intent

Today the agent sends the whole screen as a JPEG for every frame, even when nothing changed. This design sends only the parts of the screen that changed. The aim is to cut bandwidth on mostly still screens without giving up the rule that Streamforge drops stale work instead of queueing it.

This is the "Phase 5: dirty rectangle" work in `docs/design/streamforge-implementation-plan.md`.

## Goals

- Send only changed blocks when little changes, and no frame when nothing changes.
- Never leave a wrong patch on a viewer's screen after a dropped update.
- One slow viewer never affects other viewers.
- A new viewer gets the current picture at once, even if the screen is still.
- Keep full-frame mode available as a fallback.
- Measure bytes and CPU against full-frame mode.
- Run the agent on macOS as well as Windows.

## Non-goals

- Video codecs, scroll or motion detection, and pixel deltas inside a block.
- DXGI capture, capture on Linux, and multi-monitor capture.
- New dependencies.

## Approaches

1. **The server remembers the latest screen (picked).** It keeps the newest full frame and the newest JPEG for each changed block. A viewer that misses updates gets one catch-up with only what it missed. This needs the most server work.
2. **Request a full frame after a drop.** Less server work, but one slow viewer causes full frames for everyone.
3. **Send a full frame every few seconds.** Simplest, but wrong patches stay visible until the next one.

Option 1 fits the existing rule that a slow viewer only hurts itself.

## Design

### Blocks

The screen is a grid of 128 x 128 pixel blocks. Blocks on the right and bottom edges may be smaller. A block is identified by its top-left corner.

### Protocol

Full frames keep packet type `0x03` and its current payload. A new packet type `0x09`, FRAME_UPDATE, carries changed blocks. All numbers are big-endian.

| Field | Size |
|---|---|
| screen width, screen height | 2 bytes each |
| JPEG quality | 1 byte |
| block count | 2 bytes |
| per block: x, y, width, height | 2 bytes each |
| per block: JPEG length, then JPEG bytes | 4 bytes, then the data |

A decoder rejects an update when a count or length does not match the payload, a block has zero size, is off the grid, or crosses the screen edge.

### Agent

The encode stage compares each capture with the previous one, block by block.

- **Nothing changed:** send no frame. Existing heartbeats keep the connection alive.
- **Up to half the blocks changed:** send a FRAME_UPDATE.
- **More than half changed:** send a full frame.

It also sends a full frame:

- first, and after a screen size change;
- after a failed send, after a reconnect, and while disconnected. Only sending a frame triggers a reconnect today, so a still screen would otherwise leave the agent offline;
- once, when the screen is still, quality has recovered to its target, and some visible blocks were sent at lower quality.

If the bounded queue drops an encoded update, its blocks count as changed on the next capture. If it drops a full frame, the next frame is full.

`FRAME_MODE` selects `blocks` (default) or `full`. An unknown value logs a warning and uses `blocks`.

### macOS capture

The macOS agent captures the main display with ScreenCaptureKit through a small cgo bridge, so Mac builds need Apple's compiler and macOS 14 or later. It captures at the display's normal resolution, not the Retina pixel size, to limit data. The user must allow Screen Recording in System Settings; without it, capture returns an error that says so. Other platforms return an error.

### Server

Each session stores the latest full frame packet and the newest JPEG for each block sent after it. The server never decodes images. A new full frame clears the stored blocks. The stored screen is cleared when the agent disconnects or the session expires. An update that arrives before a full frame, or with a different screen size, is ignored and logged.

Each viewer keeps its existing queue of 32 packets. When the queue is full, the server marks where that viewer fell behind and stops queueing for it. Once the queue drains, it sends one catch-up: the full frame if that was missed, then the newest version of each missed block. Skipped packets still count as `viewer_queue_full` drops. New viewers use the same path and receive the whole stored screen.

### Viewer

While one picture is being decoded, the viewer keeps the newest waiting full frame and the newest waiting version of each block. It draws the full frame first, then the blocks. A new full frame discards older waiting blocks. If an image fails to decode, the viewer reconnects, which gets it a complete picture.

The FPS display counts drawn updates, so it will fall to 0 on a still screen.

## Compatibility

A new server and viewer work with an old agent. An old server rejects FRAME_UPDATE and closes the agent connection, so upgrade the server and viewer first, or run the agent with `FRAME_MODE=full`.

## Verification

- Automated tests cover the packet format, comparison rules, agent drops, slow viewers, late joiners, screen size changes and viewer drawing order.
- A benchmark compares bytes and CPU per frame for a still screen, typing, scrolling and full motion.
- Bandwidth has not been measured as the bottleneck yet. The benchmark must show at least 80% fewer bytes for typing. If it does not, keep `full` as the default.
- Tests use generated images. Real capture is checked on macOS, and must be checked on a Windows machine before release.

## Left to the builder

Internal helper names, log wording and test image content.
