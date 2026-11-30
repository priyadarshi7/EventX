// Talking to the waiting room, and deciding when to ask again.

import { request } from "./api";
import { skewFromDateHeader } from "./countdown";
import type { QueuePlace } from "./types";

export interface QueueAnswer {
  place: QueuePlace;
  skewMs: number; // server clock minus ours, for the countdowns
}

/** `join` takes a place (safe to repeat); otherwise this only asks where we stand. */
export async function askQueue(eventId: string, join: boolean, signal?: AbortSignal): Promise<QueueAnswer> {
  let skewMs = 0;
  const place = await request<QueuePlace>(`/api/queue/queues/${encodeURIComponent(eventId)}/${join ? "join" : "me"}`, {
    method: join ? "POST" : "GET",
    signal,
    onResponse: (res) => {
      skewMs = skewFromDateHeader(res.headers.get("Date"), Date.now());
    },
  });
  return { place, skewMs };
}

const MIN_DELAY_MS = 1000;
/** Well inside the two minutes after which the queue treats a silent buyer as gone. */
export const MAX_DELAY_MS = 40_000;

/**
 * Milliseconds until the next question. The server says how long; we add a random bit so that
 * thousands of pages told "3 seconds" at the same moment do not all return at the same moment.
 * `random` is a number in [0, 1).
 */
export function pollDelayMs(pollAfterSeconds: number | undefined, random: number): number {
  const base = Math.max(MIN_DELAY_MS, (pollAfterSeconds ?? 5) * 1000);
  return Math.min(MAX_DELAY_MS, Math.round(base * (1 + random * 0.2) + random * 1000));
}

/** "less than a minute", "about 12 minutes", "about 1 hr 5 min". */
export function describeWait(seconds: number): string {
  if (seconds < 60) return "less than a minute";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `about ${minutes} ${minutes === 1 ? "minute" : "minutes"}`;
  const rest = minutes % 60;
  return `about ${Math.floor(minutes / 60)} hr${rest ? ` ${rest} min` : ""}`;
}
