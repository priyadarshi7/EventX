"use client";

import { usePathname, useRouter } from "next/navigation";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { QueueSignIn, TurnBanner, WaitingRoom } from "@/components/waiting-room";
import { NumberTicker } from "@/components/wensity/count-up-animation";
import { needsAdmission } from "@/lib/admission";
import { nowMs } from "@/lib/clock";
import { loginUrl } from "@/lib/nav";
import { formatPrice } from "@/lib/format";
import { holdSeats, type HoldFailure } from "@/lib/orders";
import { livePass, type StoredPass } from "@/lib/pass";
import { clearSelection, loadSelection, saveSelection } from "@/lib/selection";
import {
  MAX_SEATS,
  buildGrid,
  countAvailable,
  indexSeats,
  isSelectable,
  listLabels,
  moveFocus,
  type Pos,
  reconcile,
  toggleSeat,
  totalPaise,
} from "@/lib/seatmap";
import type { LayoutRow, Seat, ShowPrice } from "@/lib/types";
import { useSeats } from "@/lib/use-seats";

/** What to tell the user for each way a hold can fail. */
const HOLD_MESSAGES: Record<Exclude<HoldFailure, "login" | "limit">, string> = {
  queue: "Your turn has ended. Checking your place in the queue.",
  taken: "Some of your seats were just taken by someone else. We refreshed the map: please choose again.",
  retryable: "We could not confirm your hold. Please try again. It is safe: you will not hold the seats twice.",
  invalid: "That selection could not be processed. Please reselect your seats.",
  conflict: "Something went wrong with that request. Please reselect your seats and try again.",
  missing: "This show is no longer available.",
  other: "Something went wrong. Please try again.",
};

/** What is being booked, for the screen and the ticket panel. Purely presentational. */
export interface ShowSummary {
  title: string;
  image: string;
  when: string;
  where: string;
  facing: "screen" | "stage";
}

interface Props {
  showId: string;
  eventId?: string; // the waiting room is per event; without it no pass can be used
  layout: LayoutRow[];
  prices: ShowPrice[];
  show?: ShowSummary;
}

export function SeatPicker({ showId, eventId, layout, prices, show }: Props) {
  const { status: authStatus, user } = useAuth();
  const router = useRouter();
  const pathname = usePathname();

  // Restored from the tab's storage: survives the trip to /login and back.
  // It is re-checked against live availability before anything is held.
  const [selected, setSelected] = useState<string[]>(() => loadSelection(showId));
  const [notice, setNotice] = useState<string | null>(null);
  const [holding, setHolding] = useState(false);
  // Roving tabindex: the whole grid is ONE tab stop; arrow keys move within it.
  const [focusAt, setFocusAt] = useState<Pos>({ r: 0, c: 0 });
  const gridRef = useRef<HTMLDivElement>(null);

  // The refresh callback needs the CURRENT selection without re-subscribing the polling loop.
  const selectedRef = useRef(selected);
  useEffect(() => {
    selectedRef.current = selected;
    saveSelection(showId, selected);
  }, [selected, showId]);

  // The buyer's turn from the waiting room, if the seats were opened with one.
  const [turn, setTurn] = useState<StoredPass | null>(null);
  const limit = turn?.maxTickets || MAX_SEATS;
  const passFor = () => (eventId ? (livePass(eventId, nowMs())?.pass ?? null) : null);

  // Fresh availability arrived: if someone else took a seat the user had picked, say so.
  const onSeats = useCallback(
    (fresh: Seat[]) => {
      const live = eventId ? livePass(eventId, nowMs()) : null;
      setTurn(live);
      const chosen = selectedRef.current;
      const r = reconcile(chosen, indexSeats(fresh));
      const allowed = r.selected.slice(0, live?.maxTickets || MAX_SEATS); // a restored choice may exceed the sale's cap
      if (allowed.length === chosen.length) return;
      setSelected(allowed);
      if (r.lost.length === 0) return;
      setNotice(`${listLabels(r.lost)} ${r.lost.length > 1 ? "were" : "was"} just taken by someone else. Please choose again.`);
    },
    [eventId],
  );

  const { seats, error, refresh } = useSeats(showId, onSeats, passFor);

  const index = useMemo(() => indexSeats(seats ?? []), [seats]);
  const grid = useMemo(() => buildGrid(layout, index), [layout, index]);
  const focus: Pos = {
    r: Math.max(0, Math.min(focusAt.r, grid.length - 1)),
    c: Math.max(0, Math.min(focusAt.c, (grid[Math.min(focusAt.r, grid.length - 1)]?.cells.length ?? 1) - 1)),
  };

  const posOf = (el: EventTarget | null): Pos | null => {
    const b = el instanceof HTMLElement ? el.closest<HTMLElement>("[data-r][data-c]") : null;
    return b ? { r: Number(b.dataset.r), c: Number(b.dataset.c) } : null;
  };
  function onGridFocus(e: React.FocusEvent) {
    const p = posOf(e.target);
    if (p) setFocusAt(p); // a click or Tab landing on a seat becomes the one tab stop
  }
  function onGridKeyDown(e: React.KeyboardEvent) {
    const from = posOf(e.target);
    if (!from || e.ctrlKey || e.metaKey || e.altKey) return;
    const to = moveFocus(grid, from, e.key);
    if (!to) return;
    e.preventDefault(); // arrows must not scroll the page
    setFocusAt(to);
    gridRef.current?.querySelector<HTMLElement>(`[data-r="${to.r}"][data-c="${to.c}"]`)?.focus();
  }
  // A map wider than the screen (a phone) starts in the middle, facing the screen.
  const scroller = useRef<HTMLDivElement>(null);
  const loaded = !!seats;
  useEffect(() => {
    const el = scroller.current;
    if (loaded && el && el.scrollWidth > el.clientWidth) el.scrollLeft = (el.scrollWidth - el.clientWidth) / 2;
  }, [loaded]);

  const priceOf = useMemo(() => new Map(prices.map((p) => [p.tier, p.price_paise])), [prices]);
  const counts = useMemo(() => countAvailable(index), [index]);
  const total = totalPaise(selected, index);

  function onSeatClick(label: string) {
    if (holding) return;
    const r = toggleSeat(selected, label, index, limit);
    setSelected(r.selected);
    if (r.error === "limit") setNotice(`You can book up to ${limit} seats ${turn ? "in this sale" : "at a time"}.`);
    else if (r.error === "unavailable") setNotice(`${label} is no longer available.`);
    else setNotice(null);
  }

  function goToLogin() {
    saveSelection(showId, selected); // so the seats are still chosen when they come back
    router.push(loginUrl(pathname));
  }

  async function onContinue() {
    if (holding || selected.length === 0) return;
    if (authStatus !== "authenticated") return goToLogin();

    const ids = selected.map((l) => index.get(l)?.id).filter((id): id is string => !!id);
    setHolding(true); // the button stays disabled: a double click cannot start a second request
    setNotice(null);

    const r = await holdSeats(showId, ids, passFor());
    if (r.ok) {
      clearSelection(showId);
      router.push(`/orders/${r.order.id}`); // `holding` stays true while we navigate away
      return;
    }
    setHolding(false);
    if (r.failure === "login") return goToLogin();
    setNotice(r.failure === "limit" ? `This sale allows ${limit} tickets per account, counting any you already have.` : HOLD_MESSAGES[r.failure]);
    // "taken": see what is really free now (reconcile drops the lost seats). "queue": find out
    // where we stand.
    if (r.failure === "taken" || r.failure === "queue") refresh();
  }

  if (error?.code === "show_not_found") {
    return <Banner tone="error">This show is no longer available.</Banner>;
  }
  if (!seats) {
    // The show is behind the waiting room and this request had no usable turn.
    if (eventId && error && needsAdmission(error)) {
      if (authStatus === "loading") return <SeatMapSkeleton />;
      if (authStatus !== "authenticated" || !user) return <QueueSignIn onSignIn={goToLogin} />;
      return <WaitingRoom eventId={eventId} userId={user.id} onAdmitted={refresh} />;
    }
    return error ? (
      <Banner tone="warn">
        {error.code === "catalog_unavailable"
          ? "We are setting up this show. Retrying automatically…"
          : "We could not load the seats. Retrying automatically…"}
      </Banner>
    ) : (
      <SeatMapSkeleton />
    );
  }

  const continueLabel = holding
    ? "Holding your seats…"
    : authStatus === "authenticated"
      ? selected.length > 0
        ? `Hold ${selected.length} ${selected.length === 1 ? "seat" : "seats"} · ${formatPrice(total)}`
        : "Choose seats"
      : "Sign in to continue";

  return (
    // On a phone the summary is a bar fixed to the bottom, so the map needs room to scroll above it.
    <div className="grid gap-8 pb-64 lg:grid-cols-[1fr_22rem] lg:pb-0">
      <div className="min-w-0 space-y-5">
        {turn && <TurnBanner turn={turn} onOver={refresh} />}
        {error && <Banner tone="warn">Availability may be out of date. Reconnecting…</Banner>}

        <div ref={scroller} className="overflow-x-auto rounded-[2rem] border border-border bg-muted/50 px-4 pb-8 pt-12 sm:px-8">
          <div className="mx-auto w-max" ref={gridRef} onKeyDown={onGridKeyDown} onFocus={onGridFocus}>
            {grid.map((row, r) => (
              <div key={row.row}>
                {/* Each price class is introduced once, above its first row. */}
                {row.tier !== grid[r - 1]?.tier && (
                  <p className={`mb-4 text-center text-sm ${r > 0 ? "mt-10" : ""}`}>
                    <span className="inline-block rounded-full border border-border bg-background px-4 py-1.5 text-muted-foreground shadow-sm">
                      <span className={`font-semibold text-foreground ${tierCase(row.tier)}`}>{row.tier}</span>
                      {priceOf.has(row.tier) && <span> · {formatPrice(priceOf.get(row.tier) ?? 0)}</span>}
                    </span>
                  </p>
                )}
                <div role="group" aria-label={`Row ${row.row}, ${row.tier}`} className="relative z-10 mt-2.5 flex items-center justify-center gap-3">
                  <span className="w-5 text-center text-xs font-semibold text-muted-foreground" aria-hidden="true">
                    {row.row}
                  </span>
                  <div className="flex gap-2 md:gap-2.5">
                    {row.cells.map((cell, i) => (
                      <SeatButton
                        key={cell.label}
                        pos={{ r, c: i }}
                        tabbable={r === focus.r && i === focus.c}
                        number={i + 1}
                        cell={cell}
                        tier={row.tier}
                        selected={selected.includes(cell.label)}
                        locked={holding}
                        onClick={onSeatClick}
                      />
                    ))}
                  </div>
                  <span className="w-5 text-center text-xs font-semibold text-muted-foreground" aria-hidden="true">
                    {row.row}
                  </span>
                </div>
              </div>
            ))}
            <Screen image={show?.image} facing={show?.facing ?? "screen"} />
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 text-sm text-muted-foreground">
          <ul className="flex flex-wrap gap-x-5 gap-y-2" aria-label="Legend">
            <li className="flex items-center gap-2">
              <span className={`${CHAIR} size-5 border-border-strong bg-background`} /> Available
            </li>
            <li className="flex items-center gap-2">
              <span className={`${CHAIR} size-5 border-rose-700 bg-rose-600`} /> Selected
            </li>
            <li className="flex items-center gap-2">
              <span className={`${CHAIR} size-5 border-zinc-300 bg-zinc-300`} /> Unavailable
            </li>
          </ul>
          <p>
            {counts.available} of {counts.total} seats available. Availability refreshes automatically.
          </p>
        </div>
      </div>

      {/* The ticket being built: a card beside the map, a bar under the thumb on a phone. */}
      <aside
        aria-label="Your selection"
        className="fixed inset-x-0 bottom-0 z-30 h-fit overflow-clip rounded-t-3xl border-t border-border bg-background shadow-[0_-12px_32px_-12px_rgba(0,0,0,0.18)] lg:sticky lg:inset-auto lg:top-24 lg:rounded-[2rem] lg:border lg:shadow-2xl lg:shadow-black/10"
      >
        {show && (
          <div className="relative hidden h-40 overflow-hidden bg-zinc-900 text-white lg:block">
            {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
            <img src={show.image} alt="" referrerPolicy="no-referrer" className="absolute inset-0 size-full object-cover" />
            <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black/90 via-black/40 to-black/10" />
            <div className="absolute inset-x-0 bottom-0 p-5">
              <p className="font-display text-2xl font-semibold leading-tight">{show.title}</p>
              <p className="text-sm text-white/85">{show.when}</p>
              <p className="text-sm text-white/70">{show.where}</p>
            </div>
          </div>
        )}

        <div className="space-y-3 px-5 pb-5 pt-4 lg:space-y-5 lg:p-6">
          <h2 className="text-lg font-semibold max-lg:sr-only">Your selection</h2>

          <p role="status" aria-live="polite" className={notice ? "rounded-xl bg-amber-50 px-3 py-2 text-sm text-amber-900" : "sr-only"}>
            {notice}
          </p>

          {/* How much of the limit is used, at a glance. */}
          <div aria-hidden="true" className="flex gap-1">
            {Array.from({ length: limit }, (_, i) => (
              <span key={i} className={`h-1.5 flex-1 rounded-full transition-colors duration-300 ${i < selected.length ? "bg-rose-600" : "bg-muted"}`} />
            ))}
          </div>

          {selected.length === 0 ? (
            <p className="text-muted-foreground">Pick up to {limit} seats.</p>
          ) : (
            <>
              {/* A list on a wide screen; a single scrolling line on a phone. */}
              <ul className="flex gap-2 overflow-x-auto text-sm lg:block lg:max-h-60 lg:space-y-2 lg:overflow-y-auto">
                {selected.map((label) => (
                  <li key={label} className="animate-blur-in flex shrink-0 items-center gap-3 rounded-2xl bg-muted p-1.5 pr-2">
                    <span className={`${CHAIR} flex size-9 items-center justify-center border-rose-700 bg-rose-600 text-xs font-bold text-white`}>{label}</span>
                    <span className={`flex-1 text-muted-foreground max-lg:hidden ${tierCase(index.get(label)?.tier)}`}>{index.get(label)?.tier}</span>
                    <span className="font-semibold max-lg:hidden">{formatPrice(index.get(label)?.price_paise ?? 0)}</span>
                    <button
                      type="button"
                      aria-label={`Remove ${label}`}
                      disabled={holding}
                      onClick={() => onSeatClick(label)}
                      className="flex size-7 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-background hover:text-foreground"
                    >
                      <svg aria-hidden="true" viewBox="0 0 24 24" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round">
                        <path d="M6 6l12 12M18 6L6 18" />
                      </svg>
                    </button>
                  </li>
                ))}
              </ul>
              <div className="flex items-center justify-between lg:border-t lg:border-dashed lg:border-border-strong lg:pt-4">
                <span className="text-muted-foreground">Total</span>
                {/* Screen readers (and tests) get the plain figure; the rolling digits are for the eyes. */}
                <span data-testid="total" className="sr-only">
                  {formatPrice(total)}
                </span>
                <span aria-hidden="true">
                  <NumberTicker
                    value={total / 100}
                    trigger="mount"
                    duration={0.45}
                    locales="en-IN"
                    format={{ style: "currency", currency: "INR", minimumFractionDigits: total % 100 === 0 ? 0 : 2, maximumFractionDigits: total % 100 === 0 ? 0 : 2 }}
                    className="font-display text-3xl font-bold lg:text-5xl"
                  />
                </span>
              </div>
            </>
          )}

          <button
            type="button"
            onClick={onContinue}
            disabled={holding || selected.length === 0 || authStatus === "loading"}
            className="group/cta relative w-full overflow-hidden rounded-full bg-rose-600 px-5 py-4 font-bold text-white transition duration-200 enabled:shadow-lg enabled:shadow-rose-600/35 enabled:hover:-translate-y-0.5 enabled:hover:bg-rose-700 disabled:bg-muted disabled:text-muted-foreground"
          >
            {/* A band of light crosses the button on hover. */}
            <span aria-hidden="true" className="pointer-events-none absolute inset-y-0 -left-1/3 w-1/3 -skew-x-12 bg-white/30 opacity-0 transition-all duration-700 group-enabled/cta:group-hover/cta:left-full group-enabled/cta:group-hover/cta:opacity-100" />
            <span className="relative">{continueLabel}</span>
          </button>
          <p className="text-center text-xs text-muted-foreground">Seats are held for you for a few minutes while you pay.</p>
        </div>
      </aside>
    </div>
  );
}

/** Short class names such as VIP are initials; the rest are words. */
function tierCase(tier: string | undefined): string {
  return tier && tier.length <= 3 ? "uppercase" : "capitalize";
}

/** A seat seen from behind: a rounded back over a firmer base. */
const CHAIR = "rounded-t-[0.7rem] rounded-b-[0.3rem] border border-b-[3px]";

/**
 * The screen (or stage) the seats face. Given the event's picture, it is drawn on a curved screen
 * whose light spills toward the rows; without one, a curved line.
 */
function Screen({ image, facing }: { image: string | undefined; facing: "screen" | "stage" }) {
  return (
    <div className="pointer-events-none relative mx-auto w-[94%] min-w-72 pt-16">
      {image ? (
        <div aria-hidden="true" className="relative">
          {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
          <img src={image} alt="" referrerPolicy="no-referrer" className="absolute -top-14 left-[8%] h-24 w-[84%] object-cover opacity-45 blur-2xl brightness-150 saturate-200" />
          {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
          <img src={image} alt="" referrerPolicy="no-referrer" className="animate-screen-on relative h-28 w-full object-cover [clip-path:url(#eventx-screen)] md:h-36" />
          <svg width="0" height="0" className="absolute">
            <clipPath id="eventx-screen" clipPathUnits="objectBoundingBox">
              <path d="M0 0 Q0.5 0.44 1 0 L1 0.56 Q0.5 1 0 0.56 Z" />
            </clipPath>
          </svg>
        </div>
      ) : (
        <svg aria-hidden="true" viewBox="0 0 400 24" preserveAspectRatio="none" className="h-5 w-full text-foreground">
          <path d="M2 3 Q200 35 398 3" fill="none" stroke="currentColor" strokeWidth="2.5" vectorEffect="non-scaling-stroke" strokeLinecap="round" />
        </svg>
      )}
      <p className="mt-3 text-center text-sm font-medium text-muted-foreground">All eyes this way: the {facing}</p>
    </div>
  );
}

function SeatButton({
  cell,
  pos,
  tabbable,
  number,
  tier,
  selected,
  locked,
  onClick,
}: {
  cell: { label: string; seat: Seat | undefined };
  pos: Pos;
  tabbable: boolean;
  number: number;
  tier: string;
  selected: boolean;
  locked: boolean;
  onClick: (label: string) => void;
}) {
  const { label, seat } = cell;
  const available = isSelectable(seat);
  const state = !seat ? "unavailable" : seat.status;
  const base = `${CHAIR} relative size-8 text-[11px] font-semibold leading-none transition duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-rose-600 md:size-9`;
  // The seat's name and price float above it under a mouse or keyboard focus.
  const tip =
    "after:pointer-events-none after:absolute after:bottom-[calc(100%+0.6rem)] after:left-1/2 after:-translate-x-1/2 after:whitespace-nowrap after:rounded-full after:bg-foreground after:px-3 after:py-1.5 after:text-xs after:font-semibold after:text-background after:opacity-0 after:shadow-lg after:transition-opacity after:content-[attr(data-tip)] hover:z-10 hover:after:opacity-100 focus-visible:z-10 focus-visible:after:opacity-100 max-md:after:hidden";

  const style = selected
    ? `${tip} animate-seat-pop border-rose-700 bg-rose-600 text-white shadow-lg shadow-rose-600/50`
    : available
      ? `${tip} border-border-strong bg-background text-muted-foreground hover:-translate-y-1 hover:border-foreground hover:text-foreground hover:shadow-md`
      : "cursor-not-allowed border-zinc-300 bg-zinc-300 text-zinc-500";

  const blocked = !available && !selected;
  const price = seat ? `, ${formatPrice(seat.price_paise)}` : "";
  return (
    <button
      type="button"
      onClick={() => !blocked && onClick(label)}
      // A selected seat can always be clicked off; an unavailable one is never selected. While a hold
      // is in flight nothing changes. Unavailable seats use aria-disabled, not disabled, so they stay
      // reachable by arrow keys and a screen reader can announce them.
      disabled={locked}
      aria-disabled={blocked || undefined}
      tabIndex={tabbable ? 0 : -1}
      data-r={pos.r}
      data-c={pos.c}
      data-tip={seat ? `${label} · ${formatPrice(seat.price_paise)}` : undefined}
      aria-pressed={selected}
      aria-label={`Seat ${label}, ${tier}${price}, ${selected ? "selected" : state}`}
      className={`${base} ${style}`}
    >
      {number}
      {/* A ring bursts outward the moment a seat becomes yours. */}
      {selected && <span aria-hidden="true" className="animate-seat-ring pointer-events-none absolute -inset-0.5 rounded-[inherit] border-2 border-rose-500" />}
    </button>
  );
}

function Banner({ tone, children }: { tone: "error" | "warn"; children: React.ReactNode }) {
  const style = tone === "error" ? "bg-rose-50 text-rose-900" : "bg-amber-50 text-amber-900";
  return (
    <p role="status" className={`rounded-2xl px-4 py-3 text-sm ${style}`}>
      {children}
    </p>
  );
}

function SeatMapSkeleton() {
  return (
    <div className="space-y-2" aria-busy="true" aria-label="Loading seats">
      {Array.from({ length: 8 }, (_, i) => (
        <div key={i} className="h-9 animate-pulse rounded-xl bg-muted" />
      ))}
    </div>
  );
}
