// The admission pass the waiting room hands out, kept for the tab's lifetime.
//
// It is stored (not only held in memory) so that a reload keeps a buyer's turn even if the queue
// is unreachable at that moment: booking checks the pass itself. A stored pass is little use to a
// thief, because booking also demands the same account's login.
//
// An expired record is kept on purpose: it tells us this buyer HAS had a turn, so the waiting
// page asks before sending them to the back of the queue.

import { readItem, removeItem, writeItem } from "./storage";

export interface StoredPass {
  userId: string; // whose turn it was
  pass: string;
  until: number; // ms, on the SERVER's clock
  skewMs: number; // server clock minus this device's
  maxTickets: number;
}

const key = (eventId: string) => `eventx:pass:${eventId}`;

export function savePass(eventId: string, p: StoredPass): void {
  writeItem(key(eventId), JSON.stringify(p));
}

/** The last pass this tab received for the event, expired or not. With userId, only theirs. */
export function readPass(eventId: string, userId?: string): StoredPass | null {
  const raw = readItem(key(eventId));
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as Partial<StoredPass> | null;
    if (typeof v?.userId !== "string" || typeof v.pass !== "string" || typeof v.until !== "number") return null;
    if (typeof v.skewMs !== "number" || typeof v.maxTickets !== "number") return null;
    if (userId !== undefined && v.userId !== userId) return null;
    return { userId: v.userId, pass: v.pass, until: v.until, skewMs: v.skewMs, maxTickets: v.maxTickets };
  } catch {
    return null; // storage is user-editable
  }
}

export const passIsLive = (p: StoredPass, deviceNowMs: number): boolean => p.until > deviceNowMs + p.skewMs;

/** The stored pass if it has not run out: what to send to booking. */
export function livePass(eventId: string, deviceNowMs: number): StoredPass | null {
  const p = readPass(eventId);
  return p && passIsLive(p, deviceNowMs) ? p : null;
}

export function forgetPass(eventId: string): void {
  removeItem(key(eventId));
}
