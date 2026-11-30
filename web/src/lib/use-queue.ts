"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError } from "./api";
import { forgetPass, readPass, savePass } from "./pass";
import { MAX_DELAY_MS, askQueue, pollDelayMs, type QueueAnswer } from "./queue";

export interface QueueState {
  answer: QueueAnswer | null; // the last thing the queue told us; kept through errors
  error: ApiError | null; // the latest failure; cleared by the next success
  /** The buyer had a place or a turn and has none now. They choose whether to join again. */
  ended: "turn" | "place" | null;
  rejoin: () => void;
}

/**
 * A buyer's place in an event's waiting room, kept up to date.
 *
 *  - arriving joins the queue; losing a place does not, until the buyer asks (they go to the back);
 *  - one request at a time, as often as the server says, plus a random bit;
 *  - it keeps asking while the tab is HIDDEN (unlike the seat map): asking is how the queue knows
 *    the buyer is still there, and a silent buyer loses the place;
 *  - failures back off and keep the last known place on screen;
 *  - once admitted, the pass is stored and onAdmitted is told to try the seats. If booking still
 *    refuses, we stay here and try again, more slowly each time.
 */
export function useQueue(eventId: string, userId: string, onAdmitted: () => void): QueueState {
  const [state, setState] = useState<Omit<QueueState, "rejoin">>({ answer: null, error: null, ended: null });

  const admitted = useRef(onAdmitted);
  useEffect(() => {
    admitted.current = onAdmitted;
  });

  const hadPlace = useRef(false);
  const joinNext = useRef(false);
  const askNow = useRef<() => void>(() => {});

  useEffect(() => {
    const ctrl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let inFlight = false;
    let failures = 0;
    let refused = 0; // times in a row we were told to go in and are still here

    const schedule = (ms: number) => {
      clearTimeout(timer);
      timer = setTimeout(tick, ms);
    };
    const backoff = (n: number) => Math.min(1000 * 2 ** n, MAX_DELAY_MS * 0.75) + Math.random() * 1000;

    async function tick() {
      if (inFlight || ctrl.signal.aborted) return;
      clearTimeout(timer);
      inFlight = true;
      const join = joinNext.current;
      try {
        const answer = await askQueue(eventId, join, ctrl.signal);
        if (ctrl.signal.aborted) return;
        const { place } = answer;
        failures = 0;
        if (join) joinNext.current = false; // not if rejoin() was pressed while this was in flight

        if (place.state === "none") {
          // A turn this tab was given earlier counts, even across a reload.
          const turn = readPass(eventId, userId);
          if (!join && !hadPlace.current && !turn) {
            joinNext.current = true;
            schedule(0);
            return;
          }
          setState({ answer, error: null, ended: turn ? "turn" : "place" });
          schedule(pollDelayMs(place.poll_after_seconds, Math.random()));
          return;
        }

        setState({ answer, error: null, ended: null });
        if (place.state === "lobby" || place.state === "queued" || place.state === "admitted") hadPlace.current = true;

        if (place.state === "admitted" && place.pass && place.admitted_until) {
          savePass(eventId, {
            userId,
            pass: place.pass,
            until: Date.parse(place.admitted_until),
            skewMs: answer.skewMs,
            maxTickets: place.max_tickets ?? 0,
          });
        }
        // "no_queue": booking asked for a pass but there is no queue. It may just have been
        // switched off, so look at the seats again.
        if (place.state === "admitted" || place.state === "no_queue") {
          admitted.current();
          schedule(backoff(++refused));
          return;
        }
        refused = 0;
        schedule(pollDelayMs(place.poll_after_seconds, Math.random()));
      } catch (e) {
        if (ctrl.signal.aborted) return;
        const err = e instanceof ApiError ? e : new ApiError(0, "unknown", "Could not reach the queue.");
        setState((s) => ({ ...s, error: err }));
        schedule(backoff(++failures));
      } finally {
        inFlight = false;
      }
    }

    // A hidden tab's timers are slowed by the browser: ask at once on return.
    const onVisibility = () => {
      if (document.visibilityState === "visible") void tick();
    };
    document.addEventListener("visibilitychange", onVisibility);
    askNow.current = () => void tick();
    void tick();

    return () => {
      ctrl.abort();
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [eventId, userId]);

  const rejoin = useCallback(() => {
    forgetPass(eventId); // a new place: the old turn is history
    hadPlace.current = false;
    joinNext.current = true;
    askNow.current();
  }, [eventId]);

  return { ...state, rejoin };
}
