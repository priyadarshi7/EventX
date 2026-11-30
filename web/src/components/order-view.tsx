"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useMemo, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { TiltCard } from "@/components/aceternity/tilt-card";
import { PayPanel } from "@/components/pay-panel";
import { OrderSkeleton } from "@/components/skeletons";
import { Ticket } from "@/components/ticket";
import { ApiError, request } from "@/lib/api";
import { artFor } from "@/lib/art";
import { effectiveStatus, formatCountdown, remainingMs } from "@/lib/countdown";
import { formatPrice, formatShowDate, formatShowTime } from "@/lib/format";
import { friendlyError } from "@/lib/messages";
import { loginUrl } from "@/lib/nav";
import { cancelOrder, fetchOrder } from "@/lib/orders";
import { slugify } from "@/lib/slug";
import type { City, EventSummary, Order, ShowDetail } from "@/lib/types";
import { useNow } from "@/lib/use-now";

const PRIMARY =
  "inline-flex items-center justify-center rounded-full bg-rose-600 px-8 py-4 font-bold text-white shadow-lg shadow-rose-600/30 transition hover:-translate-y-0.5 hover:bg-rose-700";
const SECONDARY = "rounded-full border border-border-strong bg-background px-8 py-4 font-bold transition hover:border-foreground disabled:opacity-50";
const QUIET = "block w-full text-center text-sm font-semibold text-muted-foreground underline underline-offset-4 transition-colors hover:text-rose-600 disabled:opacity-50";

interface Extras {
  show: ShowDetail;
  eventTitle: string;
  image: string;
  citySlug: string | null;
}

type Load = { kind: "loading" } | { kind: "ready"; order: Order; skewMs: number } | { kind: "error"; message: string };

/** Read an order into a load state. A missing order and someone else's look identical on purpose. */
async function readOrder(orderId: string, signal?: AbortSignal): Promise<Load> {
  try {
    const { order, skewMs } = await fetchOrder(orderId, signal);
    return { kind: "ready", order, skewMs };
  } catch (e) {
    const message = e instanceof ApiError && e.status === 404 ? "We could not find that booking." : friendlyError(e);
    return { kind: "error", message };
  }
}

export function OrderView({ orderId }: { orderId: string }) {
  const { status: authStatus } = useAuth();
  const router = useRouter();
  const [load, setLoad] = useState<Load>({ kind: "loading" });
  const [extras, setExtras] = useState<Extras | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false); // "are you sure?" panel for a PAID booking
  const [refunding, setRefunding] = useState(false); // this page cancelled a paid booking: a refund is on its way

  // Signed out (or session lost): sign in, then come straight back here.
  useEffect(() => {
    if (authStatus === "anonymous") router.replace(loginUrl(`/orders/${orderId}`));
  }, [authStatus, orderId, router]);

  // Load the order once signed in; abort if the user leaves meanwhile.
  useEffect(() => {
    if (authStatus !== "authenticated") return;
    const ctrl = new AbortController();
    void readOrder(orderId, ctrl.signal).then((r) => {
      if (!ctrl.signal.aborted) setLoad(r);
    });
    return () => ctrl.abort();
  }, [authStatus, orderId]);

  // Once we know the order, add the human details. All of this is public data,
  // and none of it is needed to show the countdown, so a failure here is not fatal.
  const showId = load.kind === "ready" ? load.order.show_id : null;
  useEffect(() => {
    if (!showId) return;
    const ctrl = new AbortController();
    (async () => {
      try {
        const opts = { auth: false, signal: ctrl.signal } as const;
        const [show, cities] = await Promise.all([
          request<ShowDetail>(`/api/catalog/shows/${showId}`, opts),
          request<{ items: City[] }>("/api/catalog/cities", opts),
        ]);
        const event = await request<EventSummary>(`/api/catalog/events/${show.event_id}`, opts).catch(() => null);
        const city = cities.items.find((c) => c.id === show.city_id);
        setExtras({
          show,
          eventTitle: event?.title ?? "Your booking",
          image: artFor(event ?? { id: show.event_id, category: "other", poster_url: null }),
          citySlug: city ? slugify(city.name) : null,
        });
      } catch {
        /* the page still works without the extras */
      }
    })();
    return () => ctrl.abort();
  }, [showId]);

  const order = load.kind === "ready" ? load.order : null;
  const live = order?.status === "pending";
  const now = useNow(1000, live);

  const remaining = order ? remainingMs(order.expires_at, now + (load.kind === "ready" ? load.skewMs : 0)) : 0;
  const status = order ? effectiveStatus(order.status, remaining) : null;

  // The order names its own seats: the show's map may be closed to us (a queued sale).
  const seatLabels = useMemo(() => {
    if (!order) return [];
    const labels = order.seat_labels ?? order.seat_ids.map(() => "…");
    return [...labels].sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  }, [order]);

  // After a payment settles the order's status has changed on the server: read it again.
  async function refreshOrder() {
    setLoad(await readOrder(orderId));
  }

  async function onCancel() {
    if (!order || busy) return;
    const wasPaid = order.status === "confirmed";
    setBusy(true);
    setMessage(null);
    try {
      await cancelOrder(order.id);
      setConfirming(false);
      setRefunding(wasPaid);
      setLoad((cur) => (cur.kind === "ready" ? { ...cur, order: { ...cur.order, status: "cancelled" } } : cur));
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        setConfirming(false);
        setMessage(
          e.code === "too_late_to_cancel"
            ? "This booking can no longer be cancelled because the show starts soon."
            : "This booking can no longer be cancelled.",
        );
        setLoad(await readOrder(orderId)); // learn what really happened
      } else {
        setMessage(friendlyError(e));
      }
    } finally {
      setBusy(false);
    }
  }

  if (authStatus === "loading" || (authStatus === "authenticated" && load.kind === "loading")) return <OrderSkeleton />;
  if (authStatus === "anonymous") return <p className="py-24 text-center text-lg text-muted-foreground">Taking you to sign in…</p>;
  if (load.kind === "error") {
    return (
      <div className="mx-auto max-w-xl space-y-6 py-24 text-center">
        <p role="alert" className="font-display text-4xl font-bold leading-tight">
          {load.message}
        </p>
        <Link href="/" className={PRIMARY}>
          Back to home
        </Link>
      </div>
    );
  }
  if (!order || !status) return null;

  const backToShow = extras?.citySlug ? `/${extras.citySlug}/shows/${order.show_id}` : null;
  const confirmed = status === "confirmed";
  const held = status === "pending";

  const ticket = (
    <Ticket
      title={extras?.eventTitle ?? "Your booking"}
      show={
        extras && {
          image: extras.image,
          date: formatShowDate(extras.show.starts_at),
          time: formatShowTime(extras.show.starts_at),
          where: `${extras.show.venue_name} · ${extras.show.screen_name}`,
          language: extras.show.format !== "standard" ? `${extras.show.language} · ${extras.show.format.toUpperCase()}` : extras.show.language,
        }
      }
      seats={seatLabels.join(", ")}
      total={formatPrice(order.total_paise)}
      bookingId={order.id}
      state={status === "pending" ? "held" : status}
    />
  );

  const alert = message && (
    <p role="alert" className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900">
      {message}
    </p>
  );

  return (
    <div className="relative left-1/2 -mt-8 w-screen -translate-x-1/2">
      {/* The event's picture colours the top of the page, as on its own page; a lost booking turns grey.
          Picture and fade share one clipped box, so the blur cannot show past the end of the fade. */}
      <div aria-hidden="true" className="absolute inset-x-0 top-0 h-[44rem] overflow-hidden">
        {extras && (
          // eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx
          <img
            src={extras.image}
            alt=""
            referrerPolicy="no-referrer"
            className={`absolute inset-0 size-full scale-125 object-cover blur-3xl ${held || confirmed ? "opacity-55 brightness-150 saturate-200" : "opacity-25 grayscale"}`}
          />
        )}
        <span className="absolute inset-0 bg-gradient-to-b from-background/40 via-background/70 to-background" />
      </div>

      {confirmed ? (
        <div className="relative mx-auto flex max-w-6xl flex-col items-center gap-10 px-5 pb-8 pt-12 text-center md:pt-16">
          <header className="space-y-7">
            <p className="inline-flex items-center gap-2 rounded-full border border-border bg-background/80 py-1.5 pl-1.5 pr-4 text-sm font-bold backdrop-blur">
              <span aria-hidden="true" className="animate-seat-pop flex size-6 items-center justify-center rounded-full bg-rose-600 text-white">
                <svg viewBox="0 0 24 24" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="3.5" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M5 13l4 4L19 7" />
                </svg>
              </span>
              Booking confirmed
            </p>
            <h1 className="animate-blur-in text-[clamp(3.5rem,12vw,9rem)] font-bold leading-[0.9]">You&apos;re going.</h1>
            <p className="text-xl">Enjoy the show!</p>
          </header>

          {/* The ticket drops into place, then a band of light runs across it once. */}
          <div className="animate-ticket-in w-full max-w-md">
            <TiltCard className="rounded-[2rem]">
              {ticket}
              <span aria-hidden="true" className="pointer-events-none absolute inset-0 overflow-hidden rounded-[2rem]">
                <span className="animate-sheen absolute inset-y-0 -left-1/2 w-1/3 -skew-x-12 bg-gradient-to-r from-transparent via-white/60 to-transparent" />
              </span>
            </TiltCard>
          </div>

          <div className="w-full max-w-md space-y-5">
            {alert}
            <Link href="/orders" className={`${PRIMARY} w-full`}>
              View my bookings
            </Link>
            {confirming ? (
              <div role="group" aria-labelledby="cancel-title" className="space-y-4 rounded-[2rem] border border-rose-200 bg-rose-50 p-6 text-left">
                <p id="cancel-title" className="font-display text-2xl font-bold">
                  Cancel this booking?
                </p>
                <p className="text-muted-foreground">
                  Your seats go back on sale and {formatPrice(order.total_paise)} is refunded to your original payment method. Refunds usually take 5 to 7
                  working days to show up. This cannot be undone.
                </p>
                <div className="grid gap-2 sm:grid-cols-2">
                  <button type="button" onClick={onCancel} disabled={busy} className={`${PRIMARY} !px-4 disabled:opacity-50`}>
                    {busy ? "Cancelling…" : "Yes, cancel booking"}
                  </button>
                  <button type="button" autoFocus onClick={() => setConfirming(false)} disabled={busy} className={`${SECONDARY} !px-4`}>
                    Keep booking
                  </button>
                </div>
              </div>
            ) : (
              <button type="button" onClick={() => setConfirming(true)} className={QUIET}>
                Cancel booking
              </button>
            )}
          </div>
        </div>
      ) : (
        <div className="relative mx-auto grid max-w-6xl items-start gap-12 px-5 pb-8 pt-10 md:pt-16 lg:grid-cols-[1fr_26rem] lg:gap-20">
          <div className="min-w-0 space-y-8">
            {held ? <Held remaining={remaining} /> : <Lost status={status} refundPaise={refunding ? order.total_paise : null} />}
            {alert}
            {held ? (
              <div className="max-w-md space-y-4">
                <PayPanel order={order} expired={remaining <= 0} onOrderChanged={refreshOrder} />
                <button type="button" onClick={onCancel} disabled={busy} className={QUIET}>
                  {busy ? "Cancelling…" : "Release these seats"}
                </button>
              </div>
            ) : (
              backToShow && (
                <Link href={backToShow} className={PRIMARY}>
                  Choose seats again
                </Link>
              )
            )}
          </div>
          <div className="mx-auto w-full max-w-md">{ticket}</div>
        </div>
      )}
    </div>
  );
}

function Held({ remaining }: { remaining: number }) {
  const urgent = remaining < 60_000;
  return (
    <div className="space-y-4">
      <h1 className="animate-blur-in text-[clamp(2.5rem,6vw,4.5rem)] font-bold leading-[0.95]">Your seats are held</h1>
      <p
        role="timer"
        aria-label="Time left to complete your booking"
        className={`font-display text-[clamp(6rem,19vw,13rem)] font-bold leading-[0.85] tabular-nums transition-colors ${urgent ? "text-rose-600" : ""}`}
      >
        {formatCountdown(remaining)}
      </p>
      <p className="text-xl">{urgent ? "Less than a minute. " : ""}After this the seats go back on sale.</p>
    </div>
  );
}

/** A hold that ran out, or a booking that was cancelled. */
function Lost({ status, refundPaise }: { status: Order["status"]; refundPaise: number | null }) {
  const cancelled = status === "cancelled";
  const detail = !cancelled
    ? "The seats were released so others can book them."
    : refundPaise !== null
      ? `Your seats were released and ${formatPrice(refundPaise)} is being refunded to your original payment method. It usually shows up in 5 to 7 working days.`
      : "Your seats were released.";
  return (
    <div className="space-y-5">
      <h1 className="animate-blur-in text-[clamp(3rem,8vw,6.5rem)] font-bold leading-[0.92]">{cancelled ? "Booking cancelled" : "Your hold has expired"}</h1>
      <p className="max-w-lg text-xl leading-relaxed">{detail}</p>
    </div>
  );
}
