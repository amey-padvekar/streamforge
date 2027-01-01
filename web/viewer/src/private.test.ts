import { expect, it } from "vitest";
import { deriveWatchKey, newKey, proveAnswer, verifyOffer } from "./private";

// The agent's proof.rs checks the same values.
const KEY = "000102030405060708090a0b0c0d0e0f";
const WATCH_KEY = "a9594a995c7a656a05aed5263122c5ba";
const CONTROL_OFFER = "5201a436b792a53ec83dcefbd6e686fcc7acd6a90e6c05963191c2cb2f4eb2f2";
const WATCH_OFFER = "3682822a23b50e548d75c14b6fe646f898dbe51dcf555ab564e2a2ab8fc44bec";

it("matches the agent", async () => {
  expect(await deriveWatchKey(KEY)).toBe(WATCH_KEY);
  expect(await proveAnswer(KEY, "the offer", "the answer")).toBe("73d5e976b9d4845c3b5254048efc4673c2014982f99d404ecb8bf68c777e9643");
  expect(await proveAnswer(WATCH_KEY, "the offer", "the answer")).toBe("231d40da1a4d42ba258f020d2d6970547c8c63997cfd5a8c45b072a9f1ac8bb6");
});

it("accepts an offer only from someone who knows the key", async () => {
  const proofs = [CONTROL_OFFER, WATCH_OFFER];
  expect(await verifyOffer(KEY, "the offer", proofs)).toBe(true);
  expect(await verifyOffer(WATCH_KEY, "the offer", proofs)).toBe(true);
  expect(await verifyOffer(KEY, "another offer", proofs)).toBe(false);
  expect(await verifyOffer(newKey(), "the offer", proofs)).toBe(false);
  expect(await verifyOffer(KEY, "the offer", [])).toBe(false);
  expect(await verifyOffer(KEY, "the offer", undefined)).toBe(false);
});

it("makes a different key every time", () => {
  expect(newKey()).toMatch(/^[0-9a-f]{32}$/);
  expect(newKey()).not.toBe(newKey());
});
