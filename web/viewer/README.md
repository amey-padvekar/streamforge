# streamforge-viewer

Shows a screen shared with StreamForge inside your own web page. No dependencies.

[examples/helpco](https://github.com/amey-padvekar/streamforge/tree/master/examples/helpco) is a complete product built on it: a backend, a customer app and a staff page.

## Install

The package is not on npm yet. Build a file that any project can install:

```bash
cd web/viewer && npm install && npm pack
# in your project:
npm install /path/to/streamforge-viewer-0.1.0.tgz
```

Without a bundler, serve `dist/sdk/viewer.js` from your site and import that.

## Integrate

**1. Your backend creates a session.** Keep the API key there; never send it to a browser or an app.

```js
const response = await fetch("https://stream.example.com/api/sessions", {
  method: "POST",
  headers: { Authorization: `Bearer ${process.env.STREAMFORGE_API_KEY}` },
});
const { sessionId, agentToken, viewerToken, controlToken, expiresAt } = await response.json();
```

| Token | Give it to | Allows |
| --- | --- | --- |
| `agentToken` | the app on the computer being shared | sharing the screen |
| `viewerToken` | people who watch | watching |
| `controlToken` | people who help | watching, mouse and keyboard |

Tokens let people join until `expiresAt`, 30 minutes after creation. They cannot be revoked earlier yet.

**2. Your desktop app starts the agent** with `SERVER_URL`, `SESSION_ID` and `AGENT_TOKEN` in its environment. Add `ALLOW_INPUT=true` only if the person agreed to be controlled: without it the agent ignores mouse and keyboard input, whatever the token permits.

**3. Your page shows the screen:**

```js
import { Viewer } from "streamforge-viewer";

const viewer = new Viewer({
  serverUrl: "https://stream.example.com",
  sessionId,
  token, // viewerToken or controlToken
  canvas: document.querySelector("canvas"),
  onStatusChange: (status, reason) => console.log(status, reason),
});
viewer.connect();
```

Size the canvas with CSS and give it `object-fit: contain`, so that the picture keeps its shape and clicks land where they should.

**End the session** from your backend when the work is done. This disconnects everyone, cancels the tokens and makes the agent exit:

```js
await fetch(`https://stream.example.com/api/sessions/${sessionId}`, {
  method: "DELETE",
  headers: { Authorization: `Bearer ${process.env.STREAMFORGE_API_KEY}` },
});
```

Viewers then get the status `ended` with the reason `session_not_found`.

## Private sessions

In a private session the two computers connect directly, and the StreamForge server cannot see the screen. Use it for one or two viewers. The agent must be the macOS one, and your page must use HTTPS. [ADR-004](https://github.com/amey-padvekar/streamforge/blob/master/docs/adr/ADR-004-private-sessions.md) explains what it does and does not protect against.

1. Create the session with the body `{"private": true}`.
2. Create a key, and do not send it to the StreamForge server:

   ```js
   import { deriveWatchKey, newKey } from "streamforge-viewer";
   const key = newKey();
   const watchKey = await deriveWatchKey(key);
   ```

   Both also work in Node 20 or later, if your backend creates the key.
3. Start the agent with `SESSION_KEY` set to `key`.
4. Pass `key` to `Viewer` together with `controlToken`, or `watchKey` together with `viewerToken`.

Two computers on different networks need the server's `TURN_PORT` setting. When their networks block a direct connection, the server passes the encrypted packets on, and still cannot see the screen. If that port is blocked too, the viewer ends with `no_direct_connection`.

## API

| Method | Does |
| --- | --- |
| `connect()` | Connects, and reconnects by itself after a lost connection. |
| `disconnect()` | Stops. Call it when your page removes the canvas. |
| `setControl(active)` | Starts or stops sending mouse and keyboard input. Esc also stops it. |
| `selectDisplay(id)` | Shows another display. Needs a control token. |
| `getStats()` | Picture size, frames per second, dropped frames and latency, or `null` before the first picture. |

| Callback | Receives |
| --- | --- |
| `onStatusChange(status, reason?)` | `connecting`, `waiting` (nobody shares yet), `live`, `reconnecting` or `ended`. After `ended`, `reason` is `token_expired`, `auth_rejected`, `session_not_found`, or in private sessions `verification_failed`, `no_direct_connection` or `insecure_page`. It is missing if you called `disconnect()`. |
| `onControlChange({ allowed, active })` | Whether the token permits control, and whether input is being sent. |
| `onDisplaysChange(displays)` | The displays to choose from. Empty when no screen is shared. |

If your site sends a Content-Security-Policy, add the StreamForge server to `connect-src`, with both `https://` and `wss://`.

## License

[Apache 2.0](LICENSE)
