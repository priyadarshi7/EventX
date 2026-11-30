"use client";

import Link from "next/link";
import { useCallback, useState } from "react";

import { request } from "@/lib/api";
import { formatPrice, formatShowDate, formatShowTime, showDay } from "@/lib/format";
import { friendlyError } from "@/lib/messages";
import { showInfo } from "@/lib/show-info";
import type { OrderSummary } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

interface Page {
  items: OrderSummary[];
  next_cursor?: string;
}

const PAGE = 20;

export function MyBookings() {
  const first = useCallback((signal: AbortSignal) => request<Page>(`/api/booking/orders?limit=${PAGE}`, { signal }), []);
  const { data, error } = useLoad(first);

  const [extra, setExtra] = useState<{ items: OrderSummary[]; next: string | null } | null>(null);
  const [moreError, setMoreError] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);

  const items = data ? [...data.items, ...(extra?.items ?? [])] : [];
  const next = extra ? extra.next : (data?.next_cursor ?? null);

  async function loadMore() {
    if (!next || loadingMore) return;
    setLoadingMore(true);
    setMoreError(null);
    try {
      const p = await request<Page>(`/api/booking/orders?limit=${PAGE}&cursor=${encodeURIComponent(next)}`);
      setExtra((cur) => ({ items: [...(cur?.items ?? []), ...p.items], next: p.next_cursor ?? null }));
    } catch (e) {
      setMoreError(friendlyError(e));
    } finally {
      setLoadingMore(false);
    }
  }

  return (
    <div className="space-y-10 pb-8 pt-4 md:space-y-14">
      <h1 className="animate-blur-in text-[clamp(3rem,9vw,7rem)] font-bold leading-[0.92]">My bookings</h1>

      {error && (
        <p role="alert" className="rounded-2xl bg-rose-50 px-4 py-3 font-medium text-rose-900">
          {error}
        </p>
      )}
      {!data && !error && (
        <div className="space-y-5" aria-busy="true">
          <p className="sr-only">Loading your bookings…</p>
          {[0, 1].map((i) => (
            <div key={i} className="h-52 animate-pulse rounded-[2rem] bg-muted" />
          ))}
        </div>
      )}
      {data && items.length === 0 && (
        <div className="relative overflow-hidden rounded-[2rem] bg-zinc-900 text-white">
          {/* eslint-disable-next-line @next/next/no-img-element */}
          <img src="/art/concert-crowd.jpg" alt="" className="animate-drift absolute inset-0 size-full object-cover" />
          <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black/90 via-black/45 to-black/10" />
          <div className="relative flex min-h-[26rem] flex-col items-start justify-end gap-6 p-8 md:p-12">
            <p className="font-display max-w-xl text-[clamp(2.25rem,5vw,3.75rem)] font-bold leading-[0.98]">You have no bookings yet.</p>
            <Link href="/" className="rounded-full bg-white px-8 py-4 font-bold text-zinc-950 transition hover:-translate-y-0.5">
              Find something to watch
            </Link>
          </div>
        </div>
      )}

      {items.length > 0 && (
        <ul className="space-y-5">
          {items.map((o) => (
            <BookingRow key={o.id} order={o} />
          ))}
        </ul>
      )}

      {moreError && (
        <p role="alert" className="rounded-2xl bg-rose-50 px-4 py-3 font-medium text-rose-900">
          {moreError}
        </p>
      )}
      {next && (
        <button
          type="button"
          onClick={loadMore}
          disabled={loadingMore}
          className="mx-auto block rounded-full border border-border-strong px-8 py-4 font-bold transition hover:border-foreground disabled:opacity-60"
        >
          {loadingMore ? "Loading…" : "Show older bookings"}
        </button>
      )}
    </div>
  );
}

const BADGE: Record<OrderSummary["status"], string> = {
  pending: "bg-amber-100 text-amber-900",
  confirmed: "bg-rose-600 text-white",
  cancelled: "bg-muted text-muted-foreground",
  expired: "bg-muted text-muted-foreground",
};
const LABEL: Record<OrderSummary["status"], string> = { pending: "Seats held", confirmed: "Confirmed", cancelled: "Cancelled", expired: "Expired" };

/** One booking as a wide ticket: the event's picture and date, then the details. */
function BookingRow({ order }: { order: OrderSummary }) {
  // Title and showtime come from the catalog; the row is useful (and linked) even if that fails.
  const fetcher = useCallback(() => showInfo(order.show_id), [order.show_id]);
  const { data: info, error } = useLoad(fetcher);
  const over = order.status === "cancelled" || order.status === "expired";
  const date = info && showDay(info.show.starts_at);

  return (
    <li className="animate-blur-in">
      <Link
        href={`/orders/${order.id}`}
        className="group grid overflow-hidden rounded-[2rem] border border-border bg-background transition duration-300 hover:-translate-y-1 hover:shadow-2xl hover:shadow-black/10 sm:grid-cols-[16rem_1fr_auto]"
      >
        <div className="relative aspect-[16/9] overflow-hidden bg-muted sm:aspect-auto sm:min-h-52">
          {info && (
            // eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx
            <img
              src={info.image}
              alt=""
              referrerPolicy="no-referrer"
              loading="lazy"
              className={`absolute inset-0 size-full object-cover transition duration-700 group-hover:scale-110 ${over ? "opacity-70 grayscale" : ""}`}
            />
          )}
          {date && (
            <p className="absolute left-4 top-4 rounded-2xl bg-white px-4 py-2 text-center leading-none text-zinc-950 shadow-lg">
              <span className="font-display block text-3xl font-bold">{date.day}</span>
              <span className="text-xs font-bold">{date.month}</span>
            </p>
          )}
        </div>

        <div className="min-w-0 space-y-3 p-6 md:p-8">
          <span className={`inline-block rounded-full px-3 py-1 text-xs font-bold ${BADGE[order.status]}`}>{LABEL[order.status]}</span>
          <p className={`font-display text-2xl font-bold leading-tight md:text-4xl ${over ? "text-muted-foreground" : ""}`}>
            {info?.title ?? (error ? "Show details unavailable" : "…")}
          </p>
          {info && (
            <p className="text-muted-foreground">
              {info.show.venue_name} · {info.show.screen_name} · {formatShowDate(info.show.starts_at)}, {formatShowTime(info.show.starts_at)}
            </p>
          )}
          <p className="font-semibold">
            {order.seat_count} {order.seat_count === 1 ? "seat" : "seats"} · {formatPrice(order.total_paise)}
          </p>
        </div>

        <span aria-hidden="true" className="mr-8 hidden size-14 items-center justify-center self-center rounded-full bg-muted text-2xl transition group-hover:bg-rose-600 group-hover:text-white sm:flex">
          →
        </span>
      </Link>
    </li>
  );
}
