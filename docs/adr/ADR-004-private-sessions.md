# ADR-004: Private sessions connect directly and verify each other

**Status:** accepted. Adds to ADR-003, which still describes group sessions.

**Context:** in a group session the server decrypts and forwards the video, so whoever runs it could watch. For one-to-one support that is a cost, a delay and a privacy problem.

**Decision:** a session can be created as private. The agent then makes one WebRTC connection to each viewer. Video goes over it, and a data channel carries input and the display list. The server only passes on offers and answers, and refuses anything else from the agent.

The server could still put itself between the two sides by replacing those messages. To prevent that, the share page creates a 128-bit key that the server never receives. It is in the link after the `#` and in the agent's `SESSION_KEY`. Each side sends an HMAC-SHA256 of its offer or answer with that key, over every byte. Those texts contain the certificate fingerprints that WebRTC checks, so a changed or invented message ends the attempt. An answer's proof also covers the offer, so it cannot be used again.

People who may only watch get a second key, derived from the first. The agent takes a viewer's permission from the key it used, not from what the server says.

**What this protects against:** a server, or anyone who controls it, that reads or changes what it passes on.

**What it does not protect against:**

- The server also delivers the share page and the viewer page. A dishonest server could deliver a page that reveals the key. Sites that host the SDK themselves avoid this.
- The server still sees who connects, when, and from which addresses. The two sides see each other's addresses.
- A watch-only viewer working together with the server could pretend to be the agent towards other watch-only viewers.
- Anyone who gets the link.

**Consequences:** each viewer costs the sharing computer another upload, so the limit is 4. A private session never falls back to the group path; when no connection is possible it ends and says so.

With `TURN_PORT` the server also runs STUN and a TURN relay. WebRTC uses the relay only when nothing direct works. It carries packets that are encrypted between the two sides, so the protection above stays the same. Each introduction gets its own random password, which ends when the viewer leaves. Packets only move in memory between the two sides of one introduction, so the relay cannot be used to reach the server's network or anyone else, and no extra ports have to be open. Networks that only allow TLS on port 443 stay blocked.

Both sides stay connected to the server, and a lost server connection restarts the direct one.
