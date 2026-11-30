"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { PASS_HEADER, needsAdmission } from "./admission";
import { ApiError, request } from "./api";
import { nextDelayMs } from "./seatmap";
import type { Seat } from "./types";

export const REFRESH_MS = 5000;

/**
 * Anyone may look at a seat map, unless the show is behind the waiting room: then booking wants a
 * login and an admission pass. Both are sent when we have them. Booking provisions the show on
 * first view.
 */
export async function fetchSeats(showId: string, signal?: AbortSignal, pass?: string | null): Promise<Seat[]> {
  const body = await request<{ seats: Seat[] }>(`/api/booking/shows/${encodeURIComponent(showId)}/seats`, {
    headers: pass ? { [PASS_HEADER]: pass } : undefined,
    signal,
  });
  return body.seats;
}

export interface SeatsState {
  seats: Seat[] | null; // null until the first successful load
  error: ApiError | null; // the latest failure; cleared by the next success
}

export interface UseSeats extends SeatsState {
  /** Read availability again NOW (e.g. after a 409). If a read is already running, another follows it. */
  refresh: () => void;
}

/**
 * Seat availability for a show, refreshed in the background.
 *
 *  - one request at a time (the next is scheduled only after the last finished);
 *  - paused while the tab is hidden, refreshed immediately when it comes back;
 *  - exponential backoff after failures, so a struggling backend is not hammered;
 *  - a missing show stops the loop (it will not appear by retrying);
 *  - a refusal for want of a turn clears the map and waits for refresh(): asking again would only
 *    add to the load the queue exists to remove;
 *  - the previous seats are kept on any other error, so a blip does not blank the map.
 *
 * onSeats runs after every successful load, from the async callback (not from an
 * effect body), which is where the picker reconciles the user's selection.
 */
export function useSeats(
  showId: string,
  onSeats?: (seats: Seat[]) => void,
  passFor?: () => string | null, // read at each request: a pass arrives, and expires, while we run
  intervalMs = REFRESH_MS,
): UseSeats {
  const [state, setState] = useState<SeatsState>({ seats: null, error: null });

  const tickRef = useRef<(() => void) | null>(null);
  const callback = useRef(onSeats);
  const pass = useRef(passFor);
  useEffect(() => {
    callback.current = onSeats;
    pass.current = passFor;
  });

  useEffect(() => {
    const ctrl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let failures = 0;
    let inFlight = false;
    let again = false; // a refresh was requested while a read was running
    let stopped = false;
    let waiting = false; // refused for want of a turn

    const schedule = () => {
      clearTimeout(timer);
      if (stopped || waiting || document.visibilityState === "hidden") return; // resumed on return, or by refresh()
      timer = setTimeout(tick, nextDelayMs(failures, intervalMs));
    };

    async function tick() {
      if (stopped) return;
      if (inFlight) {
        again = true; // the running read may predate what the caller just learned
        return;
      }
      inFlight = true;
      waiting = false;
      try {
        const seats = await fetchSeats(showId, ctrl.signal, pass.current?.());
        failures = 0;
        setState({ seats, error: null });
        callback.current?.(seats);
      } catch (e) {
        if (ctrl.signal.aborted) return;
        failures++;
        const err = e instanceof ApiError ? e : new ApiError(0, "unknown", "Could not load seats.");
        waiting = needsAdmission(err);
        const keep = !waiting;
        setState((prev) => ({ seats: keep ? prev.seats : null, error: err }));
        if (err.code === "show_not_found") stopped = true; // retrying cannot create the show
      } finally {
        inFlight = false;
      }
      if (again && !stopped) {
        again = false;
        void tick();
        return;
      }
      schedule();
    }

    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        if (waiting) return;
        clearTimeout(timer);
        void tick(); // came back to the tab: refresh now, do not wait out the timer
      } else {
        clearTimeout(timer);
      }
    };
    document.addEventListener("visibilitychange", onVisibility);
    tickRef.current = () => void tick();
    void tick();

    return () => {
      stopped = true;
      ctrl.abort();
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [showId, intervalMs]);

  const refresh = useCallback(() => tickRef.current?.(), []);
  return { ...state, refresh };
}
