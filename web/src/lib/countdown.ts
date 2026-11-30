/** Milliseconds left until an ISO timestamp, never negative. */
export function remainingMs(expiresAtIso: string, nowMs: number): number {
  const t = Date.parse(expiresAtIso);
  return Number.isNaN(t) ? 0 : Math.max(0, t - nowMs);
}

/** 582_000 -> "09:42"; an hour or more -> "1:02:03". */
export function formatCountdown(ms: number): string {
  const total = Math.ceil(Math.max(0, ms) / 1000);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const mm = String(m).padStart(2, "0");
  const ss = String(s).padStart(2, "0");
  return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
}

/**
 * How far the server's clock is ahead of ours (add it to Date.now()). A hold
 * deadline is the SERVER's clock; a visitor whose device is five minutes slow
 * would otherwise see a timer that lies. The Date header has one-second
 * resolution (it rounds DOWN), so we add 999 ms: if we err, we err toward
 * showing LESS time left, never more.
 */
export function skewFromDateHeader(dateHeader: string | null, clientNowMs: number): number {
  if (!dateHeader) return 0;
  const server = Date.parse(dateHeader);
  if (Number.isNaN(server)) return 0;
  return server + 999 - clientNowMs;
}

export type OrderStatus = "pending" | "confirmed" | "cancelled" | "expired";

/**
 * What to SHOW. The server only flips a hold to "expired" when its sweeper
 * next runs (every ~30 s), but the seats stop being held at expires_at, so a
 * pending order whose time is up must read as expired right away.
 */
export function effectiveStatus(status: OrderStatus, remainingMsLeft: number): OrderStatus {
  return status === "pending" && remainingMsLeft <= 0 ? "expired" : status;
}
