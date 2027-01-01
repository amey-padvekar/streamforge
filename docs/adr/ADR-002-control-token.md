# ADR-002: A separate token for remote control

**Status:** accepted

**Context:** people who may watch a session must not be able to use its mouse and keyboard.

**Decision:** each session has a viewer token and a control token. Joining with the control token allows input. The server checks this for every INPUT packet, and its answer to AUTH tells the viewer what it may do. The agent also ignores mouse and keyboard input unless it was started with `ALLOW_INPUT=true`.

**Consequences:** sharing a session read-only is safe by default. Control cannot be granted to a viewer who is already connected; they must reconnect with the control token. Several viewers can hold control at the same time.

**Alternatives considered:** an owner who grants control during the session needs more protocol messages and a user interface for owners.
