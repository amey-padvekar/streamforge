// Stands in for the desktop app on a customer's computer. Running it SHARES THIS SCREEN until you press Ctrl+C.
// Usage: node customer.mjs [--allow-control] [name] [problem]
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";

const HELPCO_URL = process.env.HELPCO_URL ?? "http://localhost:3000";
const AGENT = process.env.AGENT_PATH ?? fileURLToPath(new URL("../../agent-rs/target/release/streamforge-agent", import.meta.url));

const args = process.argv.slice(2);
const allowControl = args.includes("--allow-control");
const [name = "Priya Nair", problem = "My printer is not in the list"] = args.filter((arg) => arg !== "--allow-control");

const response = await fetch(`${HELPCO_URL}/help`, { method: "POST", body: JSON.stringify({ name, problem }) });
const session = await response.json();
if (!response.ok) {
  console.error(session.error);
  process.exit(1);
}

console.log(`Sharing this screen with HelpCo${allowControl ? ", which can also control it" : ""}. Press Ctrl+C to stop.`);
const agent = spawn(AGENT, {
  stdio: "inherit",
  env: {
    ...process.env,
    SERVER_URL: session.serverUrl,
    SESSION_ID: session.sessionId,
    AGENT_TOKEN: session.agentToken,
    ALLOW_INPUT: String(allowControl),
  },
});
agent.on("error", (error) => {
  console.error(`Cannot start the agent: ${error.message}. Build it with: cargo build --release --manifest-path agent-rs/Cargo.toml`);
  process.exit(1);
});
agent.on("exit", (code) => process.exit(code ?? 0));
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => agent.kill(signal));
