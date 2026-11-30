import Link from "next/link";
import { connection } from "next/server";

import { getEventShows } from "@/lib/catalog";
import { nowMs } from "@/lib/clock";
import { formatPrice, formatShowTime } from "@/lib/format";
import { cheapest, dayLabel, groupShows, pickDay } from "@/lib/shows";
import type { ShowListItem } from "@/lib/types";

type SearchParams = Promise<Record<string, string | string[] | undefined>>;

interface Props {
  city: { id: string; name: string; slug: string };
  event: { id: string; language: string };
  searchParams: SearchParams;
}

/**
 * Showtimes for one event in one city: day tabs, then venues with their times.
 * The selected day is the ?date= URL parameter, so a day is linkable, works
 * with the back button, and needs no client-side state at all.
 */
export async function Showtimes({ city, event, searchParams }: Props) {
  const sp = await searchParams; // runtime data: this component streams in behind Suspense
  const requested = typeof sp.date === "string" ? sp.date : undefined;

  const shows = await getEventShows(event.id, city.id);
  await connection(); // "now" differs per request: never bake it into a prerender
  const now = nowMs();
  const days = groupShows(shows, now);
  const day = pickDay(days, requested);

  if (!day) {
    return <p className="text-muted-foreground">No upcoming shows in {city.name} right now.</p>;
  }

  const base = `/${city.slug}/events/${event.id}`;

  return (
    <div className="space-y-8">
      <nav aria-label="Pick a date" className="flex gap-3 overflow-x-auto py-1">
        {days.map((d) => {
          const label = dayLabel(d.key, now);
          const [date, month] = label.bottom.split(" ");
          const active = d.key === day.key;
          return (
            <Link
              key={d.key}
              href={`${base}?date=${d.key}`}
              scroll={false}
              prefetch
              aria-current={active ? "date" : undefined}
              className={`flex w-24 shrink-0 flex-col items-center rounded-3xl py-4 text-center transition duration-200 ${
                active ? "bg-rose-600 text-white shadow-lg shadow-rose-600/30" : "bg-muted hover:-translate-y-1 hover:bg-border"
              }`}
            >
              <span className="text-xs font-semibold">{label.top}</span>
              <span className="font-display text-4xl font-bold leading-tight">{date}</span>
              <span className="text-xs font-semibold">{month}</span>
            </Link>
          );
        })}
      </nav>

      <ul className="space-y-4">
        {day.venues.map((v) => (
          <li key={v.venueId} className="flex flex-col gap-5 rounded-[2rem] border border-border p-6 transition-shadow duration-300 hover:shadow-xl hover:shadow-black/5 md:flex-row md:items-center md:justify-between md:p-8">
            <div>
              <h3 className="text-2xl font-semibold">{v.venueName}</h3>
              <p className="text-muted-foreground">from {formatPrice(cheapest(v.shows))}</p>
            </div>
            <ul className="flex flex-wrap gap-3">
              {v.shows.map((s) => (
                <li key={s.id}>
                  <ShowChip show={s} citySlug={city.slug} eventLanguage={event.language} />
                </li>
              ))}
            </ul>
          </li>
        ))}
      </ul>
    </div>
  );
}

function ShowChip({ show, citySlug, eventLanguage }: { show: ShowListItem; citySlug: string; eventLanguage: string }) {
  const extra = [show.format !== "standard" ? show.format.toUpperCase() : null, show.language !== eventLanguage ? show.language : null]
    .filter(Boolean)
    .join(" · ");
  return (
    <Link
      href={`/${citySlug}/shows/${show.id}`}
      title={`${show.screen_name}, from ${formatPrice(show.min_price_paise)}`}
      className="block min-w-36 rounded-2xl border-2 border-foreground px-6 py-3 text-center transition duration-200 hover:-translate-y-1 hover:border-rose-600 hover:bg-rose-600 hover:text-white hover:shadow-lg hover:shadow-rose-600/30"
    >
      <span className="font-display text-xl font-bold">{formatShowTime(show.starts_at)}</span>
      {extra && <span className="block text-[11px] font-semibold uppercase tracking-wide">{extra}</span>}
    </Link>
  );
}
