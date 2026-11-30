"use client";

import Link from "next/link";
import { useCallback, useMemo, useState } from "react";

import { PosterThumb } from "@/components/partner/events";
import { Pictures } from "@/components/partner/pictures";
import { SeatPreview } from "@/components/partner/seat-preview";
import { SlotFields, emptyShowForm } from "@/components/partner/slot-fields";
import { EmptyState, ErrorNote, Modal, PageHeader, RequestChip, ReviewChip, ReviewNotice, Skeleton, SuccessNote, btn, input, choiceClass, list } from "@/components/partner/ui";
import { ApiError, request } from "@/lib/api";
import { nowMs } from "@/lib/clock";
import { formatDuration, formatPrice, formatShowDate, formatShowTime } from "@/lib/format";
import { friendlyError } from "@/lib/messages";
import { buildShowRequest, describePrices, layoutTiers, type ShowForm } from "@/lib/partner";
import { cancelRequest, listCities, listCityVenues, listMyEvents, listRequests, listScreens, requestHosting } from "@/lib/partner-api";
import { categoryLabel } from "@/lib/slug";
import type { ShowListItem } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

export function EventPage({ eventId }: { eventId: string }) {
  const fetcher = useCallback(
    async (signal: AbortSignal) => {
      const [mine, requests] = await Promise.all([listMyEvents(signal), listRequests("outgoing", undefined, signal)]);
      const event = mine.find((e) => e.id === eventId);
      if (!event) return "missing" as const;
      const shows = await request<{ items: ShowListItem[] }>(`/api/catalog/events/${eventId}/shows`, { auth: false, signal }).then((r) => r.items);
      return { event, shows, requests: requests.filter((r) => r.event_id === eventId) };
    },
    [eventId],
  );
  const { data, error, reload } = useLoad(fetcher);
  const [hosting, setHosting] = useState(false);
  const [flash, setFlash] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  if (error) return <ErrorNote>{error}</ErrorNote>;
  if (!data) return <Skeleton />;
  if (data === "missing") {
    return (
      <div className="space-y-3">
        <ErrorNote>We could not find that event.</ErrorNote>
        <Link href="/partner/events" className="text-sm font-semibold underline-offset-4 hover:font-semibold underline underline-offset-4 hover:text-rose-600">
          Back to events
        </Link>
      </div>
    );
  }
  const { event, shows, requests } = data;
  const isMovie = event.category === "movie";

  async function onCancel(id: string) {
    setBusyId(id);
    setActionError(null);
    try {
      await cancelRequest(id);
      reload();
    } catch (e) {
      setActionError(friendlyError(e));
    } finally {
      setBusyId(null);
    }
  }

  return (
    <div className="space-y-8">
      <div>
        <Link href="/partner/events" className="text-sm font-semibold underline-offset-4 hover:font-semibold underline underline-offset-4 hover:text-rose-600">
          ← Events
        </Link>
        <div className="mt-3 flex gap-4">
          <PosterThumb title={event.title} url={event.poster_url} />
          <div className="min-w-0 flex-1">
            <PageHeader
              title={event.title}
              subtitle={
                <span className="flex flex-wrap items-center gap-2">
                  {categoryLabel(event.category) ?? event.category} · {event.language} · {formatDuration(event.duration_minutes)} <ReviewChip status={event.status} />
                </span>
              }
              actions={
                !isMovie && (
                  <button type="button" className={btn.primary} disabled={event.status !== "approved"} onClick={() => setHosting(true)}>
                    Find a venue
                  </button>
                )
              }
            />
          </div>
        </div>
      </div>

      <ReviewNotice status={event.status} note={event.review_note} what="event" />
      {flash && <SuccessNote>{flash}</SuccessNote>}
      <ErrorNote>{actionError}</ErrorNote>

      <Pictures eventId={eventId} />

      <section aria-label="Requests" className="space-y-3">
        <h2 className="text-2xl font-bold">Venue requests</h2>
        {requests.length === 0 ? (
          <EmptyState
            title="No requests yet"
            body={isMovie ? "Movies need no request: theatres schedule them directly." : "Pick a venue and a time. The venue owner replies, and an approved request goes on sale automatically."}
            action={
              isMovie ? undefined : (
                <button type="button" className={btn.secondary} disabled={event.status !== "approved"} onClick={() => setHosting(true)}>
                  Find a venue
                </button>
              )
            }
          />
        ) : (
          <ul className={list}>
            {requests.map((r) => (
              <li key={r.id} className="space-y-1 px-4 py-3 text-sm">
                <div className="flex items-center justify-between gap-3">
                  <p className="font-bold">
                    {r.venue_name} · {r.screen_name}
                  </p>
                  <RequestChip status={r.status} />
                </div>
                <p className="text-muted-foreground">
                  {formatShowDate(r.starts_at)}, {formatShowTime(r.starts_at)} · {describePrices(r.prices, formatPrice)}
                </p>
                {r.decision_note && <p className="text-muted-foreground">Venue replied: {r.decision_note}</p>}
                {r.status === "pending" && (
                  <button type="button" className={`${btn.ghost} -ml-3`} disabled={busyId === r.id} onClick={() => onCancel(r.id)}>
                    {busyId === r.id ? "Withdrawing…" : "Withdraw request"}
                  </button>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-label="On sale" className="space-y-3">
        <h2 className="text-2xl font-bold">On sale</h2>
        {shows.length === 0 ? (
          <p className="text-sm text-muted-foreground">No shows are on sale yet.</p>
        ) : (
          <ul className={list}>
            {shows.map((s) => (
              <li key={s.id} className="flex items-center justify-between gap-3 px-4 py-3 text-sm">
                <div>
                  <p className="font-bold">{s.venue_name}</p>
                  <p className="text-muted-foreground">{s.screen_name}</p>
                </div>
                <p className="text-right text-muted-foreground">
                  {formatShowDate(s.starts_at)}, {formatShowTime(s.starts_at)}
                  <br />
                  from {formatPrice(s.min_price_paise)}
                </p>
              </li>
            ))}
          </ul>
        )}
      </section>

      <Modal open={hosting} onClose={() => setHosting(false)} title="Ask a venue to host" wide>
        <HostForm
          eventId={eventId}
          defaultLanguage={event.language}
          onDone={(venue) => {
            setHosting(false);
            setFlash(`Request sent to ${venue}. You will see their reply here and under Requests.`);
            reload();
          }}
        />
      </Modal>
    </div>
  );
}

function hostError(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "already_requested") return "You already asked this venue for that screen and time.";
    if (e.code === "not_found") return "Only the organiser of a live event can ask a venue to host it.";
    if (e.code === "invalid_prices") return e.message;
  }
  return friendlyError(e);
}

function HostForm({ eventId, defaultLanguage, onDone }: { eventId: string; defaultLanguage: string; onDone: (venueName: string) => void }) {
  const [cityId, setCityId] = useState("");
  const [venueId, setVenueId] = useState("");
  const [screenId, setScreenId] = useState("");
  const [form, setForm] = useState<ShowForm>({ ...emptyShowForm, language: defaultLanguage });
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [serverError, setServerError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  const citiesFetcher = useCallback((s: AbortSignal) => listCities(s), []);
  const venuesFetcher = useCallback(async (s: AbortSignal) => (cityId ? listCityVenues(cityId, s) : []), [cityId]);
  const screensFetcher = useCallback(async (s: AbortSignal) => (venueId ? listScreens(venueId, s) : []), [venueId]);
  const { data: cities } = useLoad(citiesFetcher);
  const { data: venues, error: venuesError } = useLoad(venuesFetcher);
  const { data: screens } = useLoad(screensFetcher);

  const venue = venues?.find((v) => v.id === venueId);
  const screen = screens?.find((s) => s.id === screenId);
  const tiers = useMemo(() => (screen ? layoutTiers(screen.layout) : []), [screen]);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setServerError(null);
    if (!screen || !venue) return setErrors({ screen: "Choose a venue and a screen." });
    const built = buildShowRequest(screen.id, form, tiers, nowMs());
    if (!built.ok) return setErrors(built.errors);
    setErrors({});
    setPending(true);
    try {
      await requestHosting(eventId, built.body);
      onDone(venue.name);
    } catch (err) {
      setServerError(hostError(err));
      setPending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="space-y-6">
      <ErrorNote>{serverError ?? venuesError}</ErrorNote>

      <fieldset className="space-y-2">
        <legend className="text-sm font-bold">1. Where?</legend>
        <label htmlFor="host_city" className="sr-only">
          City
        </label>
        <select
          id="host_city"
          className={input}
          value={cityId}
          onChange={(e) => {
            setCityId(e.target.value);
            setVenueId("");
            setScreenId("");
          }}
        >
          <option value="">Choose a city</option>
          {cities?.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
        {cityId && venues && venues.length === 0 && <p className="text-sm text-muted-foreground">No venues in this city yet.</p>}
        <ul className="grid grid-cols-1 gap-2 sm:grid-cols-2" aria-label="Venues">
          {venues?.map((v) => (
            <li key={v.id}>
              <button
                type="button"
                aria-pressed={venueId === v.id}
                onClick={() => {
                  setVenueId(v.id);
                  setScreenId("");
                }}
                className={`${choiceClass(venueId === v.id)}`}
              >
                <span className="block font-medium">{v.name}</span>
                <span className="block text-xs text-muted-foreground">
                  {v.address} · {v.screen_count} {v.screen_count === 1 ? "screen" : "screens"}
                </span>
              </button>
            </li>
          ))}
        </ul>
      </fieldset>

      {venue && (
        <fieldset className="space-y-2">
          <legend className="text-sm font-bold">2. Which hall at {venue.name}?</legend>
          {screens && screens.length === 0 && <p className="text-sm text-muted-foreground">This venue has not set up any screens yet.</p>}
          <ul className="grid grid-cols-1 gap-2 sm:grid-cols-2" aria-label="Screens">
            {screens?.map((s) => (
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
        </fieldset>
      )}
      {errors.screen && <p className="text-sm text-rose-700">{errors.screen}</p>}

      {screen && (
        <fieldset className="space-y-2">
          <legend className="mb-2 text-sm font-bold">3. When, and for how much?</legend>
          <SlotFields idPrefix="host" value={form} onChange={setForm} tiers={tiers} errors={errors} />
        </fieldset>
      )}

      <button type="submit" disabled={pending || !screen} className={`${btn.primary} w-full`}>
        {pending ? "Sending…" : "Send request"}
      </button>
      <p className="text-center text-xs text-muted-foreground">The venue owner decides. Tickets go on sale only after they approve.</p>
    </form>
  );
}
