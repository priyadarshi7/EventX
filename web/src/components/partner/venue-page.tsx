"use client";

import Link from "next/link";
import { useCallback, useMemo, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { LayoutBuilder } from "@/components/partner/layout-builder";
import { SeatPreview } from "@/components/partner/seat-preview";
import { SlotFields, emptyShowForm } from "@/components/partner/slot-fields";
import { EmptyState, ErrorNote, FieldRow, Modal, PageHeader, ReviewChip, ReviewNotice, Skeleton, SuccessNote, btn, input, tabClass, tabList, choiceClass, list } from "@/components/partner/ui";
import { ApiError } from "@/lib/api";
import { nowMs } from "@/lib/clock";
import { formatPrice, formatShowDate, formatShowTime } from "@/lib/format";
import { friendlyError } from "@/lib/messages";
import { buildShowRequest, layoutTiers, validateLayout, type ShowForm } from "@/lib/partner";
import { createScreen, createShow, listAllEvents, listCities, listMovies, listMyEvents, listMyVenues, listScreens, listVenueShows } from "@/lib/partner-api";
import { istDateKey } from "@/lib/shows";
import type { EventSummary, LayoutRow, Screen, VenueShow } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

type Tab = "shows" | "screens";

export function VenuePage({ venueId }: { venueId: string }) {
  const fetcher = useCallback(
    async (signal: AbortSignal) => {
      // The venue comes from "mine", not the public GET: someone else's venue is then simply
      // absent, the same answer as one that does not exist.
      const [mine, cities] = await Promise.all([listMyVenues(signal), listCities(signal)]);
      const venue = mine.find((v) => v.id === venueId);
      if (!venue) return "missing" as const;
      const [screens, shows] = await Promise.all([listScreens(venueId, signal), listVenueShows(venueId, signal)]);
      return { venue, city: cities.find((c) => c.id === venue.city_id)?.name ?? "", screens, shows };
    },
    [venueId],
  );
  const { data, error, reload } = useLoad(fetcher);
  const [tab, setTab] = useState<Tab | null>(null);
  const [adding, setAdding] = useState<"show" | "screen" | null>(null);
  const [flash, setFlash] = useState<string | null>(null);

  if (error) return <ErrorNote>{error}</ErrorNote>;
  if (!data) return <Skeleton />;
  if (data === "missing") {
    return (
      <div className="space-y-3">
        <ErrorNote>We could not find that venue.</ErrorNote>
        <Link href="/partner/venues" className="text-sm font-semibold underline-offset-4 hover:font-semibold underline underline-offset-4 hover:text-rose-600">
          Back to venues
        </Link>
      </div>
    );
  }

  const { venue, city, screens, shows } = data;
  const active: Tab = tab ?? (screens.length === 0 ? "screens" : "shows");

  return (
    <div>
      <Link href="/partner/venues" className="text-sm font-semibold underline-offset-4 hover:font-semibold underline underline-offset-4 hover:text-rose-600">
        ← Venues
      </Link>
      <PageHeader
        title={venue.name}
        subtitle={
          <span className="flex flex-wrap items-center gap-2">
            {city} · {venue.address} <ReviewChip status={venue.status} />
          </span>
        }
        actions={
          active === "shows" ? (
            <button type="button" className={btn.primary} disabled={screens.length === 0 || venue.status !== "approved"} onClick={() => setAdding("show")}>
              Schedule a show
            </button>
          ) : (
            <button type="button" className={btn.primary} onClick={() => setAdding("screen")}>
              Add a screen
            </button>
          )
        }
      />

      <div className="mb-5">
        <ReviewNotice status={venue.status} note={venue.review_note} what="venue" />
      </div>

      <div role="tablist" aria-label="Venue sections" className={tabList}>
        {(["shows", "screens"] as const).map((t) => (
          <button
            key={t}
            role="tab"
            aria-selected={active === t}
            onClick={() => setTab(t)}
            className={tabClass(active === t)}
          >
            {t} <span className="text-muted-foreground">{t === "shows" ? shows.length : screens.length}</span>
          </button>
        ))}
      </div>

      {flash && (
        <div className="mb-4">
          <SuccessNote>{flash}</SuccessNote>
        </div>
      )}

      {active === "shows" ? <ShowsTab shows={shows} hasScreens={screens.length > 0} onAdd={() => setAdding("show")} onGoScreens={() => setTab("screens")} /> : <ScreensTab screens={screens} onAdd={() => setAdding("screen")} />}

      <Modal open={adding === "screen"} onClose={() => setAdding(null)} title="Add a screen" wide>
        <ScreenForm
          venueId={venueId}
          onDone={(name) => {
            setAdding(null);
            setFlash(`${name} is ready. You can now schedule shows on it.`);
            setTab("screens");
            reload();
          }}
        />
      </Modal>
      <Modal open={adding === "show"} onClose={() => setAdding(null)} title="Schedule a show" wide>
        <ShowForm
          screens={screens}
          onDone={(msg) => {
            setAdding(null);
            setFlash(msg);
            setTab("shows");
            reload();
          }}
        />
      </Modal>
    </div>
  );
}

// ---- Shows tab ----------------------------------------------------------------

function ShowsTab({ shows, hasScreens, onAdd, onGoScreens }: { shows: VenueShow[]; hasScreens: boolean; onAdd: () => void; onGoScreens: () => void }) {
  const days = useMemo(() => {
    const m = new Map<string, VenueShow[]>();
    for (const s of shows) {
      const k = istDateKey(Date.parse(s.starts_at));
      m.set(k, [...(m.get(k) ?? []), s]);
    }
    return [...m.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [shows]);

  if (!hasScreens) {
    return (
      <EmptyState
        title="Build a screen first"
        body="Shows are scheduled on a screen, because the screen decides the seats and the price tiers."
        action={
          <button type="button" className={btn.primary} onClick={onGoScreens}>
            Go to screens
          </button>
        }
      />
    );
  }
  if (shows.length === 0) {
    return (
      <EmptyState
        title="Nothing scheduled"
        body="Put a movie on one of your screens. Customers can book it the moment you save."
        action={
          <button type="button" className={btn.primary} onClick={onAdd}>
            Schedule your first show
          </button>
        }
      />
    );
  }
  return (
    <div className="space-y-6">
      {days.map(([key, onDay]) => (
        <section key={key} aria-label={formatShowDate(onDay[0].starts_at)}>
          <h2 className="mb-2 text-sm font-semibold text-muted-foreground">{formatShowDate(onDay[0].starts_at)}</h2>
          <ul className={list}>
            {onDay.map((s) => (
              <li key={s.id} className="grid grid-cols-[5.5rem_1fr_auto] items-center gap-3 px-4 py-3 text-sm">
                <p className="font-bold tabular-nums">{formatShowTime(s.starts_at)}</p>
                <div className="min-w-0">
                  <p className="truncate font-bold">{s.event_title}</p>
                  <p className="text-muted-foreground">
                    {s.screen_name} · {s.language} · {s.format.toUpperCase()}
                  </p>
                </div>
                <p className="text-right text-muted-foreground">from {formatPrice(s.min_price_paise)}</p>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

// ---- Screens tab --------------------------------------------------------------

function ScreensTab({ screens, onAdd }: { screens: Screen[]; onAdd: () => void }) {
  if (screens.length === 0) {
    return (
      <EmptyState
        title="No screens yet"
        body="A screen is a hall with rows of seats and price tiers. Start from a template and adjust."
        action={
          <button type="button" className={btn.primary} onClick={onAdd}>
            Build your first screen
          </button>
        }
      />
    );
  }
  return (
    <ul className="grid grid-cols-1 gap-4 sm:grid-cols-2">
      {screens.map((s) => (
        <li key={s.id} className="min-w-0 space-y-3 rounded-2xl border border-border p-5">
          <div className="flex items-baseline justify-between">
            <p className="font-medium">{s.name}</p>
            <p className="text-sm text-muted-foreground">{s.capacity} seats</p>
          </div>
          <SeatPreview layout={s.layout} compact />
        </li>
      ))}
    </ul>
  );
}

// ---- Add screen ---------------------------------------------------------------

function ScreenForm({ venueId, onDone }: { venueId: string; onDone: (name: string) => void }) {
  const [name, setName] = useState("");
  const [rows, setRows] = useState<LayoutRow[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    const problem = validateLayout(rows);
    if (problem) return setError(problem);
    setPending(true);
    setError(null);
    try {
      await createScreen(venueId, { name: name.trim(), layout: rows });
      onDone(name.trim());
    } catch (err) {
      setError(err instanceof ApiError && err.code === "screen_exists" ? "This venue already has a screen with that name." : friendlyError(err));
      setPending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="space-y-5">
      <ErrorNote>{error}</ErrorNote>
      <FieldRow label="Screen name" htmlFor="screen_name">
        <input id="screen_name" className={input} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} placeholder="Audi 1" />
      </FieldRow>
      <LayoutBuilder rows={rows} onChange={setRows} />
      <button type="submit" disabled={pending} className={`${btn.primary} w-full`}>
        {pending ? "Saving…" : "Save screen"}
      </button>
    </form>
  );
}

// ---- Schedule show ------------------------------------------------------------

function showError(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "screen_busy") return "That screen already has a show at an overlapping time. Pick another time or screen.";
    if (e.code === "not_found") return "You cannot schedule this title here. Movies are open to every theatre; a live event can only be hosted through its organiser's request.";
    if (e.code === "invalid_prices") return e.message;
  }
  return friendlyError(e);
}

function ShowForm({ screens, onDone }: { screens: Screen[]; onDone: (message: string) => void }) {
  const { user } = useAuth();
  const isAdmin = user?.role === "admin";
  const fetcher = useCallback(
    async (signal: AbortSignal): Promise<EventSummary[]> => {
      if (isAdmin) return listAllEvents(signal);
      // A venue can screen any movie, and its owner's own live events. Someone else's live event comes by request.
      const [movies, own] = await Promise.all([listMovies(signal), listMyEvents(signal)]);
      const seen = new Set(movies.map((m) => m.id));
      return [...movies, ...own.filter((e) => e.status === "approved" && !seen.has(e.id))]; // a pending event cannot be scheduled yet
    },
    [isAdmin],
  );
  const { data: events, error: loadError } = useLoad(fetcher);

  const [eventId, setEventId] = useState("");
  const [query, setQuery] = useState("");
  const [screenId, setScreenId] = useState(screens.length === 1 ? screens[0].id : "");
  const [form, setForm] = useState<ShowForm>(emptyShowForm);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [serverError, setServerError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  const screen = screens.find((s) => s.id === screenId);
  const tiers = useMemo(() => (screen ? layoutTiers(screen.layout) : []), [screen]);
  const shown = (events ?? []).filter((e) => e.title.toLowerCase().includes(query.trim().toLowerCase())).slice(0, 8);

  function pick(ev: EventSummary) {
    setEventId(ev.id);
    setForm((f) => (f.language ? f : { ...f, language: ev.language }));
  }

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setServerError(null);
    const missing: Record<string, string> = {};
    if (!eventId) missing.event = "Choose what to show.";
    if (!screen) missing.screen = "Choose a screen.";
    const built = screen ? buildShowRequest(screen.id, form, tiers, nowMs()) : null;
    const all = { ...missing, ...(built && !built.ok ? built.errors : {}) };
    setErrors(all);
    if (Object.keys(all).length > 0 || !built || !built.ok) return;
    setPending(true);
    try {
      const sh = await createShow(eventId, built.body);
      const title = events?.find((x) => x.id === eventId)?.title ?? "Show";
      onDone(`${title} is on sale for ${formatShowDate(sh.starts_at)}, ${formatShowTime(sh.starts_at)}.`);
    } catch (err) {
      setServerError(showError(err));
      setPending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="space-y-6">
      <ErrorNote>{serverError ?? loadError}</ErrorNote>

      <fieldset className="space-y-2">
        <legend className="text-sm font-bold">1. What are you showing?</legend>
        <label htmlFor="show_search" className="sr-only">
          Search titles
        </label>
        <input id="show_search" className={input} placeholder="Search movies and events" value={query} onChange={(e) => setQuery(e.target.value)} />
        <ul className="grid grid-cols-1 gap-2 sm:grid-cols-2" aria-label="Titles">
          {shown.map((ev) => (
            <li key={ev.id}>
              <button
                type="button"
                aria-pressed={eventId === ev.id}
                onClick={() => pick(ev)}
                className={`${choiceClass(eventId === ev.id)}`}
              >
                <span className="block font-medium">{ev.title}</span>
                <span className="block text-xs text-muted-foreground capitalize">
                  {ev.category} · {ev.language} · {ev.duration_minutes} min
                </span>
              </button>
            </li>
          ))}
        </ul>
        {events && shown.length === 0 && <p className="text-sm text-muted-foreground">No titles match.</p>}
        {errors.event && <p className="text-sm text-rose-700">{errors.event}</p>}
      </fieldset>

      <fieldset className="space-y-2">
        <legend className="text-sm font-bold">2. Which screen?</legend>
        <ul className="grid grid-cols-1 gap-2 sm:grid-cols-2" aria-label="Screens">
          {screens.map((s) => (
            <li key={s.id}>
              <button
                type="button"
                aria-pressed={screenId === s.id}
                onClick={() => setScreenId(s.id)}
                className={`${choiceClass(screenId === s.id)} space-y-2`}
              >
                <span className="flex justify-between">
                  <span className="font-medium">{s.name}</span>
                  <span className="text-muted-foreground">{s.capacity} seats</span>
                </span>
                <SeatPreview layout={s.layout} compact />
              </button>
            </li>
          ))}
        </ul>
        {errors.screen && <p className="text-sm text-rose-700">{errors.screen}</p>}
      </fieldset>

      <fieldset className="space-y-2">
        <legend className="mb-2 text-sm font-bold">3. When, and for how much?</legend>
        {screen ? <SlotFields idPrefix="show" value={form} onChange={setForm} tiers={tiers} errors={errors} /> : <p className="text-sm text-muted-foreground">Choose a screen to set prices for its seat tiers.</p>}
      </fieldset>

      <button type="submit" disabled={pending} className={`${btn.primary} w-full`}>
        {pending ? "Scheduling…" : "Put on sale"}
      </button>
    </form>
  );
}
