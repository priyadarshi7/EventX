// What the admin screen asks of the waiting room, and what its answers mean.

import { ApiError, request } from "./api";
import { friendlyError } from "./messages";
import { istToIso } from "./partner";

export type SaleState =
  | "scheduled" // the waiting room has not opened
  | "lobby" // buyers are gathering
  | "selling"
  | "unguarded" // a queue booking does not enforce
  | "stranded" // booking is closed and there is no queue
  | "unknown"; // booking is closed and the queue cannot be read

export interface QueueRow {
  event_id: string;
  state: SaleState;
  sale_starts_at?: string;
  closes_at: string;
  admit_per_minute?: number;
  window_seconds?: number;
  max_tickets: number;
  waiting: number;
  admitted: number;
}

export interface QueueList {
  items: QueueRow[];
  unreachable: ("queue" | "booking")[]; // which half of the picture is missing
}

export interface QueueSettings {
  sale_starts_at: string;
  admit_per_minute: number;
  window_seconds: number;
  max_tickets: number;
}

const base = "/api/queue/admin/queues";

export const listQueues = (signal?: AbortSignal) => request<QueueList>(base, { signal });
export const saveQueue = (eventId: string, body: QueueSettings) =>
  request<QueueSettings>(`${base}/${encodeURIComponent(eventId)}`, { method: "PUT", body });
export const removeQueue = (eventId: string) => request<void>(`${base}/${encodeURIComponent(eventId)}`, { method: "DELETE" });

/**
 * Switching a queue writes to two services, so a failure leaves a definite half-done state.
 * Say which, not just "something went wrong".
 */
export function queueError(e: unknown, doing: "save" | "remove"): string {
  if (e instanceof ApiError) {
    if (e.code === "booking_unavailable") {
      return doing === "save" ? "Booking could not be reached, so nothing changed. Try again." : "Booking could not be reached, so the queue is still on. Try again.";
    }
    if (e.code === "queue_unavailable") {
      return doing === "save"
        ? "Booking is now closed for this event, but the queue could not be saved. Try again, or switch the queue off to reopen sales."
        : "Sales are open again, but the old queue could not be removed. Try again later.";
    }
    if (e.code === "upstream_unavailable" || e.code === "upstream_timeout") return "The waiting room service did not answer. Is it running?";
  }
  return friendlyError(e);
}

export interface QueueForm {
  date: string; // India time, as typed
  time: string;
  perMinute: string;
  minutes: string;
  tickets: string;
}

export type FormErrors = Partial<Record<"when" | "perMinute" | "minutes" | "tickets", string>>;

const whole = (text: string, low: number, high: number): number | null => {
  const n = Number(text);
  return /^\d+$/.test(text.trim()) && n >= low && n <= high ? n : null;
};

/**
 * Check the form. `startedAt` is the sale time of a queue that is already selling: it cannot be
 * moved, so the typed date is ignored. The server checks everything again.
 */
export function buildSettings(form: QueueForm, nowMs: number, startedAt?: string): { ok: true; body: QueueSettings } | { ok: false; errors: FormErrors } {
  const errors: FormErrors = {};
  const sale = startedAt ?? istToIso(form.date, form.time);
  if (!sale) errors.when = "Pick a valid date and time.";
  else if (!startedAt && Date.parse(sale) <= nowMs) errors.when = "The sale must start in the future.";
  const perMinute = whole(form.perMinute, 1, 60_000);
  if (perMinute === null) errors.perMinute = "A whole number from 1 to 60000.";
  const minutes = whole(form.minutes, 1, 30);
  if (minutes === null) errors.minutes = "A whole number from 1 to 30.";
  const tickets = whole(form.tickets, 1, 10);
  if (tickets === null) errors.tickets = "A whole number from 1 to 10.";
  if (Object.keys(errors).length > 0 || !sale || perMinute === null || minutes === null || tickets === null) return { ok: false, errors };
  return { ok: true, body: { sale_starts_at: sale, admit_per_minute: perMinute, window_seconds: minutes * 60, max_tickets: tickets } };
}

/** The date and time fields for an instant, in India time. */
export function istFields(iso: string): { date: string; time: string } {
  const shifted = new Date(Date.parse(iso) + (5 * 60 + 30) * 60_000).toISOString();
  return { date: shifted.slice(0, 10), time: shifted.slice(11, 16) };
}
