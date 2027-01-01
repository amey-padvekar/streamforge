# ADR-001: JPEG over WebSocket

**Status:** accepted

**Context:** viewers must run in a browser with nothing to install, and a stale picture is worse than a rough one.

**Decision:** send JPEG images over one WebSocket per viewer. Send only changed 128-pixel blocks, and drop stale work at every stage.

**Consequences:** every browser can decode the stream and there is no codec state to repair after a drop. Scrolling or video costs as much as full frames, because JPEG does not use earlier frames.

**Alternatives considered:** WebRTC with H.264 uses less bandwidth for motion, but adds signalling, NAT traversal and encoder state.
