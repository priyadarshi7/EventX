// Idempotency keys for creating orders.
//
// A key names ONE INTENT: "hold exactly these seats for this show". The server
// remembers (user, key) -> order, so:
//   * a retry with the SAME key and SAME seats returns the SAME order, never a
//     second hold (safe after a timeout, a dropped response, a double click);
//   * the same key with DIFFERENT seats is rejected (422).
// So the key must be tied to the seat set, and it must outlive a page reload
// (sessionStorage) so "I refreshed and clicked again" is still the same intent.
//
// Lifetime rule (the subtle part): keep the key only while the outcome is
// UNKNOWN (network error, timeout, 5xx). Once the server gave a definite answer
// we forget it. Otherwise: hold seats, cancel, pick the same seats again, and the
// reused key would hand back the old, cancelled order.

import { readItem, removeItem, writeItem } from "./storage";

const PREFIX = "eventx:idem:";

/** The same seats in any click order are the same intent. */
export function fingerprint(showId: string, seatIds: readonly string[]): string {
  return `${showId}:${[...seatIds].sort().join(",")}`;
}

export function randomKey(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

/** The key for this intent: the stored one if an earlier attempt is still unresolved, else a new one. */
export function keyFor(fp: string): string {
  const existing = readItem(PREFIX + fp);
  if (existing) return existing;
  const key = randomKey();
  writeItem(PREFIX + fp, key);
  return key;
}

export function forgetKey(fp: string): void {
  removeItem(PREFIX + fp);
}
