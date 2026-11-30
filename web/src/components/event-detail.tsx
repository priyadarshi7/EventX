import Link from "next/link";
import { notFound } from "next/navigation";
import { Suspense } from "react";

import { Lift, TiltCard } from "@/components/aceternity/tilt-card";
import { EventBanner, EventGallery } from "@/components/event-pictures";
import { Poster } from "@/components/poster";
import { SectionTitle } from "@/components/section-title";
import { ShowCards } from "@/components/show-cards";
import { Showtimes } from "@/components/showtimes";
import { ShowtimesSkeleton } from "@/components/skeletons";
import { artFor } from "@/lib/art";
import { getCities, getCityEvents, getEvent } from "@/lib/catalog";
import { formatDuration } from "@/lib/format";
import { nextShow } from "@/lib/now-showing";
import { categoryLabel, findCityBySlug, slugify } from "@/lib/slug";
import type { City } from "@/lib/types";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export async function EventDetail({
  citySlug,
  eventId,
  searchParams,
}: {
  citySlug: string;
  eventId: string;
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  // Reject junk ids here, before they cost a request to the catalog service.
  if (!UUID.test(eventId)) notFound();

  const city = findCityBySlug(await getCities(), citySlug);
  if (!city) notFound();
  const event = await getEvent(eventId);
  if (!event) notFound();

  const facts = [categoryLabel(event.category) ?? event.category, event.language, formatDuration(event.duration_minutes)];

  return (
    <div className="space-y-20 md:space-y-28">
      {/* The event's own picture, blown up and blurred, colours the whole opening. */}
      <section className="relative left-1/2 -mt-8 w-screen -translate-x-1/2 overflow-hidden">
        {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
        <img src={artFor(event)} alt="" referrerPolicy="no-referrer" className="absolute inset-0 size-full scale-125 object-cover opacity-55 blur-3xl brightness-150 saturate-200" />
        <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-b from-background/45 via-background/65 to-background" />

        <div className="relative mx-auto max-w-6xl px-5 pb-8 pt-8">
          <nav aria-label="Breadcrumb" className="text-sm font-medium">
            <Link href={`/${slugify(city.name)}`} className="underline-offset-4 hover:underline">
              {city.name}
            </Link>{" "}
            / <span>{event.title}</span>
          </nav>

          <div className="grid items-center gap-10 pt-8 md:grid-cols-[minmax(0,24rem)_1fr] md:gap-16 md:pt-10">
            <div className="mx-auto w-full max-w-sm md:max-w-none">
              <TiltCard className="rounded-[2rem]">
                <Lift z={30}>
                  <Poster event={event} eager className="rounded-[2rem] shadow-2xl shadow-black/30" />
                </Lift>
              </TiltCard>
            </div>

            <div className="min-w-0 space-y-6">
              <ul className="flex flex-wrap gap-2">
                {facts.map((f) => (
                  <li key={f} className="rounded-full border border-border bg-background/70 px-4 py-1.5 text-sm font-semibold backdrop-blur">
                    {f}
                  </li>
                ))}
              </ul>
              <h1 className="animate-blur-in text-[clamp(3rem,7.5vw,6.5rem)] font-bold leading-[0.94]">{event.title}</h1>
              {event.description && <p className="max-w-xl text-xl leading-relaxed">{event.description}</p>}
              <a href="#showtimes" className="inline-flex rounded-full bg-rose-600 px-8 py-4 font-bold text-white shadow-lg shadow-rose-600/30 transition hover:-translate-y-0.5 hover:bg-rose-700">
                Get tickets
              </a>
            </div>
          </div>
        </div>
      </section>

      <Suspense fallback={null}>
        <EventBanner eventId={event.id} title={event.title} />
      </Suspense>

      <section id="showtimes" aria-labelledby="showtimes-title" className="scroll-mt-28 space-y-8">
        <SectionTitle id="showtimes-title">Showtimes in {city.name}</SectionTitle>
        {/* The event details above do not wait for the showtimes, or for ?date=. */}
        <Suspense fallback={<ShowtimesSkeleton />}>
          <Showtimes city={{ id: city.id, name: city.name, slug: slugify(city.name) }} event={{ id: event.id, language: event.language }} searchParams={searchParams} />
        </Suspense>
      </section>

      <Suspense fallback={null}>
        <EventGallery eventId={event.id} title={event.title} />
      </Suspense>

      <Suspense fallback={null}>
        <AlsoOn city={city} exceptId={event.id} />
      </Suspense>
    </div>
  );
}

/** A few other things to book in the same city. */
async function AlsoOn({ city, exceptId }: { city: City; exceptId: string }) {
  const others = (await getCityEvents(city.id)).filter((e) => e.id !== exceptId).slice(0, 3);
  if (others.length === 0) return null;
  const cards = await Promise.all(
    others.map(async (event) => ({ event, citySlug: slugify(city.name), cityName: city.name, next: await nextShow(event.id, city.id) })),
  );

  return (
    <section aria-labelledby="also-on" className="space-y-10">
      <SectionTitle id="also-on">Also on in {city.name}</SectionTitle>
      <ShowCards cards={cards} />
    </section>
  );
}
