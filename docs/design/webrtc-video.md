# WebRTC video and the Rust agent

## Goal

Replace JPEG images with hardware-encoded H.264 over WebRTC, sent by a new Rust agent. macOS comes first. The Go agent and its JPEG path stay for Windows until the Rust agent supports it.

## Flow

1. The agent logs in over the existing WebSocket and sends an `rtc-offer` CONTROL message. The server answers.
2. The server forwards the agent's RTP packets to every viewer without decoding them. Each viewer gets its own connection, offered by the server over that viewer's WebSocket.
3. Input, display lists and release messages stay on the WebSocket.

SDP messages contain all ICE candidates, so there are no separate candidate messages.

## Keeping the picture current

- A viewer that loses data asks for a key frame (RTCP PLI). The server passes this to the agent as a `keyframe` message, at most twice a second for the whole session.
- Viewers report how much bandwidth they have (RTCP REMB). The server sends the lowest value to the agent as a `bitrate` message. One encoding serves everyone, so the slowest viewer sets the quality. The agent never goes below 500 kbit/s.
- macOS only delivers changed screens. The agent keeps the last one, so it can send a key frame while nothing moves.
- When an agent reconnects, every viewer gets a new offer.

## Codec

H.264 constrained baseline, because every browser decodes it. High profile would compress better but Firefox does not offer it everywhere.

Movement looks blurry at low bit rates, and macOS sends no pictures while the screen is still. The agent therefore repeats the last picture ten times within a second after each change, which lets the encoder sharpen it.

macOS reports on the screen about every 33 ms, even when nothing changed. Its capture service can restart and leave a capture silent without an error. After 5 seconds of silence the agent starts the capture again, and if the new one never reports anything, the agent replaces its own process. Run one agent per Mac: a second one can interrupt the first one's capture.

## Network

Link-local addresses are not offered. Each VPN and virtual interface has one, and trying them all delayed connections by seconds.

The server uses a random UDP port per connection. `RTC_UDP_PORT` puts everything on one port and `RTC_PUBLIC_IP` is announced instead of private addresses, which servers behind NAT and in containers need. Group sessions have no TURN support, so networks that block UDP cannot watch them. Private sessions have it, see [ADR-004](../adr/ADR-004-private-sessions.md).
