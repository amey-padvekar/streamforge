/**
 * Proves to both sides of a private session that nobody in between replaced their messages. See proof.rs in the agent.
 * The key travels in the link, after the "#", so the server never gets it.
 */

const KEY_BYTES = 16;

export function newKey(): string {
  return toHex(crypto.getRandomValues(new Uint8Array(KEY_BYTES)));
}

/** The key for people who may only watch. It does not reveal the one it was made from. */
export async function deriveWatchKey(key: string): Promise<string> {
  return (await sign(key, "streamforge watch")).slice(0, KEY_BYTES * 2);
}

/** Includes the offer, so the answer proves nothing for another connection. */
export function proveAnswer(key: string, offer: string, answer: string): Promise<string> {
  return sign(key, `streamforge answer\0${offer}\0${answer}`);
}

/** Tells whether the offer comes from the agent and reached us unchanged. The agent sends one proof for each key. */
export async function verifyOffer(key: string, offer: string, proofs: string[] = []): Promise<boolean> {
  return proofs.includes(await sign(key, `streamforge offer\0${offer}`));
}

async function sign(key: string, text: string): Promise<string> {
  const bytes = Uint8Array.from(key.match(/../g) ?? [], (pair) => parseInt(pair, 16));
  const hmac = await crypto.subtle.importKey("raw", bytes, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  return toHex(new Uint8Array(await crypto.subtle.sign("HMAC", hmac, new TextEncoder().encode(text))));
}

function toHex(bytes: Uint8Array): string {
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}
