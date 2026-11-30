"use client";

import { useEffect, useRef, useState } from "react";

import { formatCountdown, remainingMs } from "@/lib/countdown";
import { formatShowDate, formatShowTime } from "@/lib/format";
import type { StoredPass } from "@/lib/pass";
import { describeWait } from "@/lib/queue";
import type { QueuePlace } from "@/lib/types";
import { useNow } from "@/lib/use-now";
import { useQueue } from "@/lib/use-queue";

const BUTTON =
  "inline-flex items-center justify-center rounded-full bg-rose-600 px-8 py-4 font-bold text-white shadow-lg shadow-rose-600/30 transition hover:-translate-y-0.5 hover:bg-rose-700";
const HEADLINE = "animate-blur-in text-[clamp(2.25rem,6vw,4.5rem)] font-bold leading-[0.95]";
const HUGE = "font-display text-[clamp(5rem,18vw,12rem)] font-bold leading-[0.85] tabular-nums";

/** A queued show, seen by someone who is not signed in. */
export function QueueSignIn({ onSignIn }: { onSignIn: () => void }) {
  return (
    <Room>
      <h2 className={HEADLINE}>This sale has a queue</h2>
      <p className="mx-auto max-w-md text-xl">Sign in to join it. Your place belongs to your account.</p>
      <button type="button" onClick={onSignIn} className={BUTTON}>
        Sign in to join
      </button>
    </Room>
  );
}

/** Where the buyer waits for a turn to choose seats. */
export function WaitingRoom({ eventId, userId, onAdmitted }: { eventId: string; userId: string; onAdmitted: () => void }) {
  const { answer, error, ended, rejoin } = useQueue(eventId, userId, onAdmitted);
  const place = answer?.place;
  useTabTitle(titleFor(place, ended));

  return (
    <Room>
      {error && (
        <p role="status" className="mx-auto max-w-md rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900">
          {place ? "We cannot reach the queue just now. Your place is kept. Trying again…" : "We cannot reach the queue just now. Trying again…"}
        </p>
      )}
      {!place ? (
        !error && <p className="text-xl text-muted-foreground">Finding your place…</p>
      ) : ended ? (
        <>
          <h2 className={HEADLINE}>{ended === "turn" ? "Your turn has ended" : "You lost your place"}</h2>
          <p className="mx-auto max-w-md text-xl">
            {ended === "turn" ? "The time to choose seats ran out." : "We did not hear from this page when your turn came."} You can join again, at the back of
            the line.
          </p>
          <button type="button" onClick={rejoin} className={BUTTON}>
            Join the queue again
          </button>
        </>
      ) : (
        <Standing place={place} skewMs={answer.skewMs} />
      )}
    </Room>
  );
}

function Standing({ place, skewMs }: { place: QueuePlace; skewMs: number }) {
  switch (place.state) {
    case "not_open":
      return (
        <>
          <h2 className={HEADLINE}>The waiting room opens soon</h2>
          <Countdown to={place.opens_at} skewMs={skewMs} label="Time until the waiting room opens" />
          <p className="mx-auto max-w-md text-xl">
            {place.opens_at && `Opens ${formatShowDate(place.opens_at)} at ${formatShowTime(place.opens_at)}. `}Keep this page open and you will join by
            yourself.
          </p>
        </>
      );
    case "lobby":
      return (
        <>
          <h2 className={HEADLINE}>You&apos;re in the waiting room</h2>
          <p className="text-xl font-semibold">The sale starts in</p>
          <Countdown to={place.sale_starts_at} skewMs={skewMs} label="Time until the sale starts" />
          <p className="mx-auto max-w-md text-xl">When it starts, everyone here gets a random place in line. Arriving early does not help.</p>
          <KeepOpen />
        </>
      );
    case "queued":
      return <InLine place={place} />;
    case "admitted":
      return (
        <>
          <h2 className={HEADLINE}>It&apos;s your turn</h2>
          <p role="status" className="text-xl">
            Opening the seats…
          </p>
        </>
      );
    default: // "none" for the instant before joining; "no_queue" while booking catches up
      return (
        <p role="status" className="text-xl text-muted-foreground">
          {place.state === "no_queue" ? "Checking the sale. The seats will open as soon as they are available." : "Joining the queue…"}
        </p>
      );
  }
}

function InLine({ place }: { place: QueuePlace }) {
  const position = place.position ?? 1;
  // How far we have come since this page first saw the line.
  const [start] = useState(position);
  const done = start > 1 ? Math.max(0, Math.min(1, (start - position) / (start - 1))) : 0;
  return (
    <>
      <h2 className="text-2xl font-semibold">Your place in line</h2>
      <p role="status" className={`${HUGE} text-rose-600`}>
        <span className="sr-only">Number </span>
        {position.toLocaleString("en-IN")}
      </p>
      <p className="text-xl">
        Estimated wait: <span className="font-semibold">{describeWait(place.approx_wait_seconds ?? 0)}</span>
      </p>
      <div aria-hidden="true" className="mx-auto h-2.5 w-full max-w-md overflow-hidden rounded-full bg-border">
        <div className="h-full rounded-full bg-rose-600 transition-[width] duration-700" style={{ width: `${Math.max(4, done * 100)}%` }} />
      </div>
      <KeepOpen />
    </>
  );
}

function KeepOpen() {
  return (
    <p className="mx-auto max-w-md text-sm text-muted-foreground">
      Keep this page open. Refreshing keeps your place, but if we do not hear from it when your turn comes, the place goes to the next person.
    </p>
  );
}

function Countdown({ to, skewMs, label }: { to: string | undefined; skewMs: number; label: string }) {
  const now = useNow();
  return (
    <p role="timer" aria-label={label} className={HUGE}>
      {formatCountdown(to ? remainingMs(to, now + skewMs) : 0)}
    </p>
  );
}

function Room({ children }: { children: React.ReactNode }) {
  return (
    <section aria-label="Waiting room" className="space-y-7 rounded-[2rem] border border-border bg-muted/50 px-6 py-16 text-center md:py-24">
      {children}
    </section>
  );
}

/** Above the seats while a turn is running. Calls onOver once, when the time is up. */
export function TurnBanner({ turn, onOver }: { turn: StoredPass; onOver: () => void }) {
  const now = useNow();
  const left = Math.max(0, turn.until - (now + turn.skewMs));
  const over = useRef(onOver);
  useEffect(() => {
    over.current = onOver;
  });
  const done = left <= 0;
  useEffect(() => {
    if (done) over.current();
  }, [done]);

  return (
    <div className="flex flex-wrap items-center justify-between gap-4 rounded-[2rem] bg-rose-600 px-6 py-5 text-white shadow-lg shadow-rose-600/30">
      <div>
        <p className="font-display text-2xl font-bold">It&apos;s your turn</p>
        <p className="text-sm text-white/85">
          Hold your seats before the time runs out.{turn.maxTickets > 0 && ` Up to ${turn.maxTickets} tickets per account.`}
        </p>
      </div>
      <p role="timer" aria-label="Time left to choose seats" className="font-display text-5xl font-bold tabular-nums">
        {formatCountdown(left)}
      </p>
    </div>
  );
}

function titleFor(place: QueuePlace | undefined, ended: string | null): string | null {
  if (ended || !place) return null;
  if (place.state === "queued" && place.position) return `#${place.position.toLocaleString("en-IN")} in line`;
  if (place.state === "admitted") return "Your turn!";
  if (place.state === "lobby") return "In the waiting room";
  return null;
}

/** The tab shows progress, so a buyer looking at another tab can see their turn arrive. */
function useTabTitle(title: string | null) {
  useEffect(() => {
    if (!title) return;
    const before = document.title;
    document.title = `${title} · eventX`;
    return () => {
      document.title = before;
    };
  }, [title]);
}
