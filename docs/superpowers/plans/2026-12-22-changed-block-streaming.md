# Changed-Block Streaming Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Send only changed screen blocks, without dropped updates ever leaving a wrong picture.

**Architecture:** The agent compares captures on a 128-pixel grid and sends a full frame or a block update. The server stores the latest full frame plus the newest JPEG per block, and sends a catch-up to any viewer that missed packets. The viewer merges waiting blocks and draws them over the full frame.

**Tech Stack:** Go, gorilla/websocket, TypeScript, Vite, Vitest. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-22-changed-block-streaming-design.md`

## Global Constraints

- Block size is 128 pixels. Send a full frame when more than half the blocks changed.
- FRAME_UPDATE is packet type `0x09`; all numbers are big-endian. FRAME `0x03` does not change.
- `FRAME_MODE` is `blocks` (default) or `full`.
- Viewer queue size stays 32. Skipped packets count as `viewer_queue_full`.
- The server never decodes images.
- Work on branch `changed-block-streaming`.
- Every Go task ends with `go vet ./...`, `GOOS=windows go vet ./...` and `go test ./...` passing.

## Review Focus

- The agent disconnects while the screen is still: it must reconnect and send a full frame (Task 4).
- The screen goes still right after a dropped update: the missing blocks must still arrive (Tasks 3 and 4).
- A viewer joins while the screen is still: it must see the picture at once (Task 5).
- The screen size changes while a viewer is behind: no old-size blocks may be drawn (Tasks 5 and 6).
- Quality recovers while the screen is still: blurry blocks must sharpen (Task 3).

---

### Task 1: Capture the screen on macOS

`capture.Capture` exists only for Windows, so the agent does not build on macOS.

**Files:**
- Create: `internal/agent/capture/capture_darwin.go`, `capture_darwin.m`, `capture_darwin.h`, `capture_darwin_test.go`
- Create: `internal/agent/capture/capture_other.go` (every platform except Windows and macOS with cgo)
- Modify: `internal/agent/capture/doc.go`

**Interfaces:**
- Produces: `func Capture() (*image.RGBA, error)` and `func ScreenBounds() (width, height int, err error)` on every platform. Each `Capture` call returns a new image.

- [ ] **Step 1:** Run `go test ./internal/agent/scheduler`. Expected: build fails with `undefined: capture.Capture`.
- [ ] **Step 2:** Add a test that captures twice, checks the size against `ScreenBounds`, full opacity and separate buffers, and skips without Screen Recording permission.
- [ ] **Step 3:** Implement with `SCScreenshotManager`. Reuse the content filter until the display size changes or a capture fails. Never wait more than 5 seconds.
- [ ] **Step 4:** Add the stub for other platforms.
- [ ] **Step 5:** Run `go test ./...`, `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...`. Expected: pass.
- [ ] **Step 6:** Commit: `feat(agent): capture the screen on macOS`.

### Task 2: FRAME_UPDATE packet format

**Files:**
- Create: `internal/protocol/frame_update.go`, `internal/protocol/frame_update_test.go`
- Modify: `internal/protocol/types.go`, `internal/protocol/doc.go`

**Interfaces:**
- Produces:

```go
const PacketTypeFrameUpdate PacketType = 0x09
const BlockSize = 128

type Block struct {
	X, Y, Width, Height uint16
	JPEG                []byte
}
type FrameUpdate struct {
	Width, Height uint16
	Quality       uint8
	Blocks        []Block
}

// Splits into several packets if one would exceed MaxPayloadBytes.
func BuildFrameUpdatePackets(sequenceID uint32, u FrameUpdate) ([][]byte, error)
// Block.JPEG may share memory with payload.
func DecodeFrameUpdate(payload []byte) (FrameUpdate, error)
```

- [ ] **Step 1: Write failing tests**
  - `TestFrameUpdate_RoundTrip`: a 300 x 200 screen, quality 75, with blocks `(0,0,128,128)` and `(256,128,44,72)`, decodes to an equal value. The header has type `0x09` and the given sequence ID.
  - `TestFrameUpdate_RejectsInvalid`: table of truncated header, truncated JPEG, trailing bytes, zero blocks, zero width, empty JPEG, `X=5`, and a block crossing the screen edge. Each returns an error.
  - `TestFrameUpdate_SplitsLargeUpdates`: three blocks with 3 MiB of JPEG data each give two packets. Together they hold all three blocks in order, and each payload is at most `MaxPayloadBytes`.
- [ ] **Step 2:** Run `go test ./internal/protocol`. Expected: undefined names.
- [ ] **Step 3:** Implement. Add the type to `IsKnownPacketType`. Validate the remaining length before every read. The builder rejects the same invalid blocks as the decoder.
- [ ] **Step 4:** Run `go test ./internal/protocol`. Expected: pass.
- [ ] **Step 5:** Commit: `feat(protocol): add frame update packet`.

### Task 3: Find changed blocks

**Files:**
- Create: `internal/agent/diff/tracker.go`, `internal/agent/diff/tracker_test.go`

**Interfaces:**
- Consumes: `protocol.BlockSize`.
- Produces (used by one goroutine, so no locking):

```go
type Result struct {
	Full   bool
	Blocks []image.Rectangle // empty when Full, or when nothing should be sent
}

func NewTracker(targetQuality int) *Tracker
func (t *Tracker) Next(img *image.RGBA, quality int) Result
func (t *Tracker) ForceFull()
func (t *Tracker) MarkMissing(blocks []image.Rectangle)
```

- [ ] **Step 1: Write failing tests** using 512 x 512 images (16 blocks)
  - `TestTracker_FirstFrameIsFull`
  - `TestTracker_UnchangedSendsNothing`: `Full` is false and `Blocks` is empty.
  - `TestTracker_OnePixelChangesOneBlock`: changing pixel (130, 5) gives only `image.Rect(128, 0, 256, 128)`.
  - `TestTracker_HalfIsBlocksMoreThanHalfIsFull`: 8 changed blocks give 8 blocks; 9 give a full frame.
  - `TestTracker_ResizeIsFull`
  - `TestTracker_EdgeBlocksAreClipped`: on a 300 x 200 image, changing pixel (299, 199) gives `image.Rect(256, 128, 300, 200)`.
  - `TestTracker_MissingBlocksReturnOnStillScreen`: after `MarkMissing`, the same image returns those blocks once, then nothing.
  - `TestTracker_ForceFullOnStillScreen`: the same image returns full once, then nothing.
  - `TestTracker_SharpensAfterQualityRecovers`: target 75. A block sent at 45, then a still screen at 60, sends nothing. A still screen at 75 returns full once, then nothing.
- [ ] **Step 2:** Run `go test ./internal/agent/diff`. Expected: build fails.
- [ ] **Step 3:** Implement. Compare block rows with `bytes.Equal`, and stop at the first different row. Keep a reference to the previous image, because `Capture` allocates a new one each time. Track the lowest quality sent since the last full frame.
- [ ] **Step 4:** Run the tests. Expected: pass.
- [ ] **Step 5:** Commit: `feat(agent): detect changed screen blocks`.

### Task 4: Send blocks from the agent

**Files:**
- Modify: `internal/agent/scheduler/scheduler.go`, `internal/agent/transport/ws.go`, `cmd/agent/main.go`, `README_USAGE.md`
- Test: `internal/agent/scheduler/blocks_test.go`

**Interfaces:**
- Consumes: Task 2 packet builder and Task 3 tracker.
- Produces:

```go
type FrameMode string
const (
	FrameModeBlocks FrameMode = "blocks"
	FrameModeFull   FrameMode = "full"
)
func ParseFrameMode(raw string) (mode FrameMode, ok bool) // "" gives blocks, true; unknown gives blocks, false
func NewScheduler(fps int, quality int, mode FrameMode, transport *agenttransport.WSTransport) *Scheduler

func (t *WSTransport) Connected() bool
func (t *WSTransport) ReconnectCount() uint64

// Scheduler method. Returns nil, nil when there is nothing to send.
func (s *Scheduler) encodeCapture(frame *captureFrame, quality int) (*encodeFrame, error)
// Scheduler method. Restores tracker state for a dropped encoded frame.
func (s *Scheduler) recordEncodedDrop(frame *encodeFrame)
```

`encodeFrame` gains `packets [][]byte` and `blocks []image.Rectangle`. An empty `blocks` means a full frame. `packets` replaces `jpegBytes`.

- [ ] **Step 1: Write failing tests** that call `encodeCapture` directly with generated 512 x 512 images. Tests that need a live link use an `httptest` WebSocket server.
  - `TestEncodeCapture_BlocksMode`: first capture gives a `0x03` packet, the same image gives nil, and one changed pixel gives a `0x09` packet with one block whose JPEG decodes to 128 x 128.
  - `TestEncodeCapture_FullMode`: the same image twice gives two `0x03` packets.
  - `TestRecordEncodedDrop_BlocksAreResent`: after dropping a one-block update, the same image gives that block again.
  - `TestRecordEncodedDrop_FullIsResent`
  - `TestEncodeCapture_FullWhileDisconnected`: with the link down, the same image gives a full frame.
  - `TestEncodeCapture_FullAfterReconnect`: after `ReconnectCount` rises, the same image gives a full frame once.
  - `TestParseFrameMode`: empty, `blocks`, `full` and `other`.
- [ ] **Step 2:** Run `go test ./internal/agent/...`. Expected: build fails.
- [ ] **Step 3:** Implement the interfaces.
  - `encodeStage` calls `encodeCapture`, skips nil, and calls `recordEncodedDrop` where it drops the oldest queued frame.
  - `sendStage` sends each packet in order. On failure it stops, and sets an atomic flag that makes the next `encodeCapture` force a full frame.
  - Before calling the tracker, `encodeCapture` forces a full frame if that flag is set, the transport is disconnected, or `ReconnectCount` changed. Guard both transport getters with its existing mutex.
- [ ] **Step 4:** Read `FRAME_MODE` in `cmd/agent/main.go`. Warn on an unknown value and include the mode in the startup log. Document the variable and the upgrade order from the spec in `README_USAGE.md`.
- [ ] **Step 5:** Run `go test -race ./internal/agent/... ./cmd/agent` and `GOOS=windows go build -o /dev/null ./cmd/agent`. Expected: pass.
- [ ] **Step 6:** Commit: `feat(agent): send changed blocks`.

### Task 5: Remember the screen on the server

**Files:**
- Create: `internal/server/session/screen.go`, `internal/server/session/screen_test.go`
- Modify: `internal/server/session/session.go`, `internal/server/transport/agent_handler.go`, `internal/server/transport/viewer_handler.go`
- Test: `test/integration/block_updates_test.go`

**Interfaces:**
- Consumes: Task 2 decoder and builder.
- Produces:

```go
// Returns nil unless the viewer is behind and its queue is empty.
// Otherwise returns the missed packets in drawing order and marks it caught up.
func (s *Session) TakeCatchUp(viewerID string) [][]byte
```

`EnqueueFrameForViewers(frame []byte) (forwarded int, dropped int)` keeps its signature.

The stored screen gives each accepted packet an increasing number. The full frame and each block remember the number of the packet that last set them. A viewer that is behind remembers the number of its first missed packet; its catch-up is everything with that number or higher.

- [ ] **Step 1: Write failing session tests**
  - `TestScreen_SlowViewerGetsOnlyMissedBlocks`: with a queue of 1, send a full frame, then block A version 1, block A version 2 and block B. After draining the queue, the catch-up has no full frame and holds A version 2 and B.
  - `TestScreen_MissedFullFrameComesFirst`: the catch-up is the full frame, then newer blocks. Blocks older than the full frame are absent.
  - `TestScreen_NewViewerGetsWholeScreen`: a viewer added after a full frame and one update gets both.
  - `TestScreen_FastViewerUnaffectedBySlowViewer`: the fast viewer receives every original packet.
  - `TestScreen_BehindViewerCountsDrops`: each skipped packet adds one to that viewer's drop count.
  - `TestScreen_IgnoresUpdateWithoutMatchingFull`: no full frame yet, or a different screen size, gives `0, 0` and queues nothing.
  - `TestScreen_ClearedWhenAgentDetaches`: a new viewer then gets no catch-up.
  - `TestScreen_NoCatchUpWhileQueueHasPackets`: `TakeCatchUp` returns nil.
- [ ] **Step 2:** Run `go test ./internal/server/session`. Expected: fails.
- [ ] **Step 3:** Implement under the existing session mutex.
  - Copy each stored JPEG so it does not keep a whole packet in memory.
  - Packets that do not parse as a frame are forwarded as today and not stored, because existing tests may use raw bytes.
  - `AddViewer` marks the viewer behind when a screen is stored.
  - Clear the screen in `DetachAgent` and `ExpireAndClose`, and per-viewer state in `RemoveViewer`.
- [ ] **Step 4:** Accept `PacketTypeFrameUpdate` in `agent_handler.go`. Reject an undecodable one with the existing `parse_error` response and close.
- [ ] **Step 5:** In `viewer_handler.go`, move the write code into a local function. Call `TakeCatchUp` and write its packets once before the loop, and again after every queued write. The connection's `Streaming` state is set for catch-up packets too.
- [ ] **Step 6: Write integration tests** using the existing dial and handshake helpers
  - `TestBlockUpdates_LateViewerSeesStillScreen`: send a full frame and an update, then connect a viewer. It receives both with no further agent traffic.
  - `TestBlockUpdates_SlowViewerEndsCorrect`: one viewer stops reading while the agent sends large updates until the drop count rises, then a final version of each block. When it resumes, applying its packets gives the final version of every block.
  - `TestBlockUpdates_ResizeWhileBehind`: the same, with a new-size full frame while behind. No old-size block arrives after that full frame.
- [ ] **Step 7:** Run these in parallel: `go test -race ./internal/server/...` and `go test -race ./test/integration`. Expected: pass, with the existing stability tests unchanged.
- [ ] **Step 8:** Commit: `feat(server): catch viewers up from the latest screen`.

### Task 6: Draw blocks in the viewer

**Files:**
- Modify: `web/viewer/src/protocol.ts`, `web/viewer/src/renderer.ts`, `web/viewer/src/viewer.ts`
- Test: `web/viewer/src/protocol.test.ts`, `web/viewer/src/renderer.test.ts`

**Interfaces:**
- Produces:

```ts
export const PACKET_TYPE_FRAME_UPDATE = 0x09;
export interface FrameBlock { x: number; y: number; width: number; height: number; jpeg: Uint8Array }
export interface FrameUpdate { frameId: number; width: number; height: number; quality: number; blocks: FrameBlock[] }
export function parseFrameUpdate(buffer: ArrayBuffer): FrameUpdate | null;

// Renderer methods. render keeps its signature.
renderBlocks(blocks: FrameBlock[], frameWidth: number, frameHeight: number, receivedAtMs?: number): Promise<boolean>
```

Both render methods resolve to `true` when drawn and `false` when replaced by newer data. They reject on a decode failure.

- [ ] **Step 1:** Run `npm ci` in `web/viewer`, then `npm test`. Expected: existing input tests pass.
- [ ] **Step 2: Write failing tests** with `createImageBitmap` and the canvas context stubbed
  - `parses a frame update`: the same 300 x 200 example as Task 2, as literal bytes.
  - `rejects malformed updates`: truncated data, trailing bytes and a block outside the screen return `null`.
  - `draws blocks at their position`: `drawImage` receives the block's x and y, and the canvas is not resized.
  - `keeps the newest waiting block`: while one decode is pending, two versions of a block arrive; only the second is drawn afterwards.
  - `a waiting full frame replaces older blocks`: draw order is the full frame, then blocks that arrived after it.
  - `ignores blocks for another screen size`: compare with the newest waiting full frame, or the canvas if none is waiting.
  - `draws the last full frame received while busy`: it is not discarded as it is today.
  - `recovers after a decode failure`: the call rejects and a later full frame still draws.
- [ ] **Step 3:** Run `npm test`. Expected: new tests fail.
- [ ] **Step 4:** Implement one waiting full frame plus a `Map` of waiting blocks keyed by `"x,y"`, drained by a single loop. Decode a batch with `Promise.all`, draw in order, and close every bitmap. `droppedFrames` counts replaced full frames and replaced blocks.
- [ ] **Step 5:** In `viewer.ts`, route by packet type: `0x03` to `render`, `0x09` to `renderBlocks`, and ignore others with a warning. On a rejected render or an unparseable update, close the socket so the existing reconnect path fetches the whole screen.
- [ ] **Step 6:** Run `npm test` and `npm run build` in parallel. Expected: both pass.
- [ ] **Step 7:** Commit: `feat(viewer): draw changed blocks`.

### Task 7: Measure and document

**Files:**
- Create: `internal/agent/scheduler/blocks_bench_test.go`
- Modify: `README.md`, `docs/design/streamforge-design.md`

- [ ] **Step 1:** Add `BenchmarkFrameModes` with 1920 x 1080 generated images that contain text-like detail. Sub-benchmarks are `still`, `typing` (one 12 x 20 area changes per frame), `scroll` (the whole image shifts by 20 pixels) and `motion` (every block changes), each in `full` and `blocks` mode. Build images before the timer starts. Report average packet bytes with `b.ReportMetric(..., "wire-B/frame")`.
- [ ] **Step 2:** Run `go test ./internal/agent/scheduler -run '^$' -bench FrameModes -benchtime 30x`. Run nothing else at the same time, so the timings are reliable. Expected: finishes in about a minute, and `typing` sends at least 80% fewer bytes in `blocks` mode. If not, make `full` the default and report it before continuing.
- [ ] **Step 3:** Update `README.md`: the measured numbers with the machine used, the new drop rule, and the "planned next step" sentence. Keep the portfolio block's format. Mark dirty rectangles as implemented in the design doc.
- [ ] **Step 4:** Run the full Go and viewer checks in parallel.
- [ ] **Step 5:** Commit: `docs: record changed-block results`.
- [ ] **Step 6: Manual check on Windows, before release.** Run the agent, server and viewer. Check typing, window dragging, video, a resolution change, a server restart on a still screen, and a second viewer joining a still screen. Compare with `FRAME_MODE=full`. If no Windows machine is available, report this as not done.
