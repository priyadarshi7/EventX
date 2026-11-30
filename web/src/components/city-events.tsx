import Link from "next/link";
import { notFound } from "next/navigation";

import { CategoryTabs } from "@/components/category-tabs";
import { CityMarquee } from "@/components/city-marquee";
import { MoodCarousel } from "@/components/mood-carousel";
import { RememberCity } from "@/components/remember-city";
import { SectionTitle } from "@/components/section-title";
import { ShowCards } from "@/components/show-cards";
import { getCities, getCityEvents } from "@/lib/catalog";
import { cityPhoto } from "@/lib/imagery";
import { getNowShowing, nextShow } from "@/lib/now-showing";
import { findCityBySlug, isCategory, slugify } from "@/lib/slug";

/** "What is on in <city>", optionally narrowed to one category. */
export async function CityEvents({ citySlug, category }: { citySlug: string; category?: string }) {
  if (category && !isCategory(category)) notFound();

  const city = findCityBySlug(await getCities(), citySlug);
  if (!city) notFound();

  const [events, { cities }] = await Promise.all([getCityEvents(city.id, category), getNowShowing()]);
  const slug = slugify(city.name);
  const cards = await Promise.all(
    events.map(async (event) => ({ event, citySlug: slug, cityName: city.name, next: await nextShow(event.id, city.id) })),
  );
  const elsewhere = cities.filter((c) => c.city.id !== city.id).sort((a, b) => Number(b.count > 0) - Number(a.count > 0));

  return (
    <div className="space-y-14">
      <RememberCity slug={slug} name={city.name} />

      {/* The city's landmark, edge to edge, with its name across the foot. */}
      <header className="relative left-1/2 -mt-8 w-screen -translate-x-1/2 overflow-hidden bg-zinc-900 text-white">
        {/* eslint-disable-next-line @next/next/no-img-element */}
        <img src={cityPhoto(slug)} alt="" fetchPriority="high" className="animate-drift absolute inset-0 size-full object-cover" />
        <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black/85 via-black/35 to-black/10" />
        <div className="relative mx-auto flex min-h-[clamp(21rem,58svh,36rem)] max-w-6xl flex-col justify-end gap-3 px-5 pb-10">
          <p className="text-lg font-medium text-white/85">What&apos;s on in</p>
          <h1 className="animate-blur-in text-[clamp(3.25rem,11vw,9rem)] font-bold leading-[0.9]">{city.name}</h1>
          <div className="flex flex-wrap items-center gap-4 pt-2">
            <p className="rounded-full bg-white/15 px-4 py-2 text-sm font-semibold backdrop-blur">{events.length} on sale</p>
            <Link href="/#cities" className="rounded-full bg-white px-5 py-2 text-sm font-bold text-zinc-950 transition hover:-translate-y-0.5">
              Change city
            </Link>
          </div>
        </div>
      </header>

      {/* Stays under the header while the list scrolls past. */}
      <div className="sticky top-[4.5rem] z-30 -mt-14 bg-background/90 pt-3 backdrop-blur-md">
        <CategoryTabs base={`/${slug}`} active={category} />
      </div>

      {cards.length === 0 ? (
        <div className="space-y-4">
          <p className="max-w-2xl text-[clamp(1.75rem,3.5vw,2.75rem)] font-semibold leading-tight">Nothing scheduled here yet. Try another category or city.</p>
          <MoodCarousel citySlug={slug} skip={category} />
        </div>
      ) : (
        <ShowCards cards={cards} />
      )}

      {elsewhere.length > 0 && (
        <section aria-labelledby="elsewhere" className="space-y-8 pt-14">
          <SectionTitle id="elsewhere">Or head somewhere else</SectionTitle>
          <CityMarquee cities={elsewhere} />
        </section>
      )}
    </div>
  );
}
