// HelpCo's backend. It alone holds the StreamForge API key.
// shortcut: staff do not sign in, so it listens on this computer only. Add a login before exposing it.
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";

const STREAMFORGE_URL = process.env.STREAMFORGE_URL ?? "http://localhost:8080";
const API_KEY = process.env.STREAMFORGE_API_KEY ?? "";
const PORT = Number(process.env.PORT ?? 3000);

const FILES = {
  "/": ["index.html", "text/html; charset=utf-8"],
  // With a bundler, install @streamforge/viewer instead of serving this file.
  "/viewer.js": ["../../web/viewer/dist/sdk/viewer.js", "text/javascript"],
};

let requests = []; // shortcut: kept in memory, use a database in a real product.

async function askForHelp(req) {
  let body = "";
  for await (const chunk of req) {
    body += chunk;
    if (body.length > 10_000) return [413, { error: "Request is too long" }];
  }
  let name, problem;
  try {
    ({ name, problem } = JSON.parse(body));
  } catch {
    // Reported below.
  }
  if (typeof name !== "string" || typeof problem !== "string") return [400, { error: "Send JSON with name and problem" }];

  const response = await fetch(`${STREAMFORGE_URL}/api/sessions`, {
    method: "POST",
    headers: API_KEY ? { Authorization: `Bearer ${API_KEY}` } : {},
  });
  if (!response.ok) throw new Error(`StreamForge answered ${response.status}: ${await response.text()}`);
  const { sessionId, agentToken, controlToken, expiresAt } = await response.json();

  // Staff get the control token. Give viewerToken instead to staff who may only watch.
  requests.push({ name, problem, sessionId, token: controlToken, expiresAt });
  // The customer's app gets the agent token and nothing else.
  return [201, { serverUrl: STREAMFORGE_URL, sessionId, agentToken }];
}

createServer(async (req, res) => {
  const json = (status, value) => res.writeHead(status, { "Content-Type": "application/json", "Cache-Control": "no-store" }).end(JSON.stringify(value));
  try {
    const route = `${req.method} ${req.url}`;
    if (route === "POST /help") return json(...(await askForHelp(req)));
    if (route === "GET /requests") {
      requests = requests.filter((r) => Date.parse(r.expiresAt) > Date.now());
      return json(200, { serverUrl: STREAMFORGE_URL, requests });
    }
    const file = req.method === "GET" && FILES[req.url];
    if (!file) return json(404, { error: "Not found" });
    const content = await readFile(new URL(file[0], import.meta.url));
    res.writeHead(200, { "Content-Type": file[1] }).end(content);
  } catch (error) {
    console.error(error);
    json(502, { error: "Something failed. The HelpCo server log has the details." });
  }
}).listen(PORT, "127.0.0.1", () => console.log(`HelpCo staff page: http://localhost:${PORT}`));
