import { PASS_HEADER } from "./admission";
import { ApiError, request } from "./api";
import { skewFromDateHeader } from "./countdown";
import { fingerprint, forgetKey, keyFor } from "./idempotency";
import type { Order } from "./types";

export type HoldFailure =
  | "taken" // 409: someone got a seat first
  | "limit" // 409: this account has all the tickets the sale allows
  | "queue" // 403: a turn in the waiting room is needed, or has run out
  | "login" // 401 even after a refresh: the session is gone
  | "retryable" // outcome unknown or server trouble: safe to try again with the SAME key
  | "invalid" // 400: our request was malformed (a bug, or a tampered form)
  | "conflict" // 422: this key was used for a different request
  | "missing" // 404: the show no longer exists
  | "other";

/** What went wrong, in terms of what the UI should do next. */
export function classifyHoldError(e: unknown): HoldFailure {
  if (!(e instanceof ApiError)) return "other";
  if (e.status === 409) return e.code === "ticket_limit_reached" ? "limit" : "taken";
  if (e.status === 403 && e.code === "admission_required") return "queue";
  if (e.status === 401) return "login";
  if (e.status === 422 && e.code === "idempotency_conflict") return "conflict";
  if (e.status === 404) return "missing";
  if (e.status === 400) return "invalid";
  if (e.status === 0 || e.status === 429 || e.status >= 500) return "retryable";
  return "other";
}

export type HoldResult = { ok: true; order: Order } | { ok: false; failure: HoldFailure; error: unknown };

/**
 * Hold seats. The idempotency key is created once per intent and reused until
 * the outcome is KNOWN. So a lost response, a timeout, a 503 or a double click
 * all retry with the same key and can never produce two holds; and once we have
 * a definite answer (an order, or a clear refusal) the key is dropped so the
 * next attempt starts fresh.
 */
export async function holdSeats(showId: string, seatIds: readonly string[], pass?: string | null): Promise<HoldResult> {
  const fp = fingerprint(showId, seatIds);
  const key = keyFor(fp);
  try {
    const order = await request<Order>("/api/booking/orders", {
      method: "POST",
      body: { show_id: showId, seat_ids: seatIds },
      headers: { "Idempotency-Key": key, ...(pass ? { [PASS_HEADER]: pass } : {}) },
    });
    forgetKey(fp);
    return { ok: true, order };
  } catch (error) {
    const failure = classifyHoldError(error);
    if (failure !== "retryable") forgetKey(fp); // a definite no: next try is a new intent
    return { ok: false, failure, error };
  }
}

/** An order plus how far the server's clock is ahead of ours (for the countdown). */
export async function fetchOrder(id: string, signal?: AbortSignal): Promise<{ order: Order; skewMs: number }> {
  let skewMs = 0;
  const order = await request<Order>(`/api/booking/orders/${encodeURIComponent(id)}`, {
    signal,
    onResponse: (res) => {
      skewMs = skewFromDateHeader(res.headers.get("Date"), Date.now());
    },
  });
  return { order, skewMs };
}

export function cancelOrder(id: string): Promise<void> {
  return request<void>(`/api/booking/orders/${encodeURIComponent(id)}/cancel`, { method: "POST" });
}
