# ADR-003: H.264 over WebRTC, with a Rust agent

**Status:** accepted. Replaces ADR-001 for macOS agents; the Go agent still uses JPEG.

**Context:** JPEG sends every changed area as a complete picture, so scrolling and video cost almost as much as full frames. One screenshot takes about 45 ms, which limits the Go agent to about 20 fps.

**Decision:** a new agent in Rust captures with ScreenCaptureKit, encodes with VideoToolbox and publishes one WebRTC video track. The server forwards the packets to every viewer without decoding them. WebSockets still carry sign-in, input, display lists and the WebRTC setup messages.

**Consequences:** captured pictures stay in GPU memory until they are encoded, so the agent needs little CPU. All viewers share one encoding, so the slowest connection sets the quality for everyone. Video needs UDP between the server and both sides, and there is no TURN relay. Windows needs its own capture and encoding code before the Go agent can go.

**Alternatives considered:** H.264 over the existing WebSocket is simpler, but lost packets delay everything after them and the browser gives no bandwidth estimate. Peer-to-peer WebRTC avoids the server, but the agent would upload once per viewer.
