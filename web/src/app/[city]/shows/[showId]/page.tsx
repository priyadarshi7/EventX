import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { Suspense } from "react";

import { SeatPicker } from "@/components/seat-picker";
import { ShowPageSkeleton } from "@/components/skeletons";
import { artFor } from "@/lib/art";
import { getCities, getEvent, getShow } from "@/lib/catalog";
import { formatShowDate, formatShowTime } from "@/lib/format";
import { findCityBySlug } from "@/lib/slug";

type Params = Promise<{ city: string; showId: string }>;

export const metadata: Metadata = { title: "Choose your seats" };

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export default function ShowPage({ params }: { params: Params }) {
  return (
    <Suspense fallback={<ShowPageSkeleton />}>
      <Content params={params} />
    </Suspense>
  );
}

async function Content({ params }: { params: Params }) {
  const { city: citySlug, showId } = await params;
  if (!UUID.test(showId)) notFound();
  const city = findCityBySlug(await getCities(), citySlug);
  const show = await getShow(showId);
  // A show is only reachable under the city it is held in.
  if (!city || !show || show.city_id !== city.id) notFound();
  const event = await getEvent(show.event_id);

  const title = event?.title ?? "Choose your seats";
  const image = artFor(event ?? { id: show.event_id, category: "other", poster_url: null });
  const when = `${formatShowDate(show.starts_at)}, ${formatShowTime(show.starts_at)}`;
  const where = `${show.venue_name} · ${show.screen_name}`;
  const facts = [when, where, show.language, show.format !== "standard" ? show.format.toUpperCase() : null].filter((f): f is string => !!f);

  return (
    <div className="space-y-8">
      {/* The same blurred-picture opening as the event page, kept short: the seats are the point. */}
      <header className="relative left-1/2 -mt-8 w-screen -translate-x-1/2 overflow-hidden">
        {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
        <img src={image} alt="" referrerPolicy="no-referrer" className="absolute inset-0 size-full scale-125 object-cover opacity-55 blur-3xl brightness-150 saturate-200" />
        <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-b from-background/45 via-background/65 to-background" />
        <div className="relative mx-auto flex max-w-6xl items-end gap-6 px-5 pb-4 pt-8">
          {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
          <img src={image} alt="" referrerPolicy="no-referrer" className="hidden aspect-[4/5] w-28 shrink-0 rounded-2xl object-cover shadow-xl shadow-black/25 sm:block" />
          <div className="min-w-0 space-y-3">
            <Link href={`/${citySlug}/events/${show.event_id}`} className="text-sm font-medium underline-offset-4 hover:underline">
              ← All showtimes
            </Link>
            <h1 className="animate-blur-in text-[clamp(2.25rem,6vw,4.5rem)] font-bold leading-[0.95]">{title}</h1>
            <ul className="flex flex-wrap gap-2">
              {facts.map((f) => (
                <li key={f} className="rounded-full border border-border bg-background/70 px-4 py-1.5 text-sm font-semibold backdrop-blur">
                  {f}
                </li>
              ))}
            </ul>
          </div>
        </div>
      </header>

      {/* Layout and prices come from catalog (cached on the server); live seat status is fetched
          by the browser from booking, because it changes second by second. */}
      <SeatPicker
        showId={show.id}
        eventId={show.event_id}
        layout={show.layout}
        prices={show.prices}
        show={{ title, image, when, where, facing: event?.category === "movie" ? "screen" : "stage" }}
      />
    </div>
  );
}
