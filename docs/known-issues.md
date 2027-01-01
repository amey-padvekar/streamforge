# Known Issues: Changed-Block Streaming

Found by the review of the `changed-block-streaming` branch on 2026-12-23. All seven were fixed on 2027-01-01. The review found no case where dropped updates, reconnects, screen size changes or late joins leave wrong blocks on a viewer's screen permanently.

## Important

### [x] 1. A still screen can stay blurry after a slow connection

- **What happens:** after a slow spell or a reconnect, picture quality can stay at 45 and speed at 5 fps for as long as the screen is still. The next few changes are also sent blurry and slowly.
- **Cause:** the average send time updates only when something is sent. A still screen sends nothing, so an old slow value never goes away and the agent thinks the connection is still slow.
- **Where:** `sendLatencyAvgMs` in `internal/agent/scheduler/scheduler.go`
- **Fix:** in the 5-second telemetry tick, reset the average if nothing was sent in that window, nothing is waiting, and no send is in progress.
- **Test:** start with quality 45, 5 fps and an average of 359 ms on a still screen. Quality and fps must return to their targets, and one full frame must be sent.

## Smaller

### [x] 2. Blurry areas stay blurry while something small keeps moving

- **What happens:** after quality recovers, still text stays blurry while a spinner or small video is running.
- **Cause:** the sharpening full frame is sent only when nothing at all changed.
- **Where:** `Next` in `internal/agent/diff/tracker.go`
- **Fix:** remove the "nothing changed" condition. This costs one full frame each time quality recovers.
- **Test:** send blocks at 45, then keep changing one block at 75. The first result must be a full frame, then single blocks.

### [x] 3. The viewer can freeze after a reconnect

- **What happens:** the picture freezes with status "stale" until the user reconnects by hand. This is rare: an image must take over 500 ms to decode and then fail, while the connection is also being replaced.
- **Cause:** a failure from the old connection changes the state of the new one.
- **Where:** `restartOnFailure` in `web/viewer/src/viewer.ts`
- **Fix:** ignore the failure if `socket !== this.socket`.
- **Test:** make a decode fail after a new socket opens. The new connection must still finish its handshake.

### [x] 4. One broken image makes viewers reconnect again and again

- **What happens:** if the agent sends an image that cannot be decoded and then goes still, every viewer reconnects about twice a second. Our agent should never send such an image.
- **Cause:** the server stores the broken image and sends it again. The retry delay resets each time a connection opens.
- **Where:** `reconnectAttempt` in `web/viewer/src/viewer.ts`
- **Fix:** reset the retry delay after a successful render, not when the connection opens. This slows the retries but does not remove the broken image.
- **Test:** with an image that always fails, the delay between reconnects must grow.

### [x] 5. A hostile agent can use up server memory

- **What happens:** the server can run out of memory, which affects every session. Fix this before exposing the server to people you do not trust.
- **Cause:** there is no limit on the total size of stored blocks. By calculation, a 1920 x 1080 session could hold about 1 GB.
- **Where:** `store` in `internal/server/session/screen.go`
- **Fix:** limit the total stored block size per session, for example to 64 MiB, and reject updates beyond it.
- **Test:** send 7 MiB images for 20 different blocks. The stored total must stay under the limit, and replacing a block must not count twice.

### [x] 6. A wrong-sized block image covers its neighbours

- **What happens:** if an agent sends an image larger than its block, it paints over nearby blocks until they change. This needs a faulty or hostile agent.
- **Where:** `draw` in `web/viewer/src/renderer.ts`
- **Fix:** pass the block's width and height to `drawImage`.
- **Test:** `drawImage` must receive the declared block size.

### [x] 7. The Mac agent can keep showing the old main display

- **What happens:** with two monitors of the same resolution, making the other one the main display keeps streaming the old one until the agent restarts.
- **Cause:** the stored display is refreshed only when the screen size changes or a capture fails.
- **Where:** `sfCapture` in `internal/agent/capture/capture_darwin.m`
- **Fix:** store the display ID and refresh when `CGMainDisplayID()` differs.
- **Test:** check by hand with two monitors. This one was found by reading the code and has not been reproduced.

## Not tested yet

- [ ] Issue 7 and display switching with two real monitors.
- [ ] Mouse and keyboard input on real Windows and macOS desktops. The event mapping is tested, but not the operating system calls.
- [ ] Mouse position on Windows when displays use different scaling.
- [ ] The agent on a real Windows machine. It builds, but has not been run there.
- [ ] Mac capture when the display sleeps or is unplugged.
- [ ] The viewer after the browser discards its canvas, for example after a graphics reset. A still screen may stay blank, because nothing repaints it.

## Older problem, also on `master`

- [x] `TestHandleSessionWS_DisconnectsStaleAgentAndAllowsReconnect` failed under `go test -race`. Fixed: the timeout it changes now belongs to each handler.

## Current limits

- Session tokens expire after 30 minutes. After that, input is refused and nobody can join or reconnect; a connected viewer can keep watching.
- Escape leaves control mode, so it cannot be sent to the host.
