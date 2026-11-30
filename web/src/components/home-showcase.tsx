import { CityMarquee } from "@/components/city-marquee";
import { MoodCarousel } from "@/components/mood-carousel";
import { SectionTitle } from "@/components/section-title";
import { ShowCards } from "@/components/show-cards";
import { getNowShowing, nextShow, type CityListing, type Listing } from "@/lib/now-showing";
import { slugify } from "@/lib/slug";

/** Everything on the front page that depends on the catalog. */
export async function HomeShowcase() {
  const { cities, listings } = await getNowShowing();
  // Cities with something to book come first; the order is otherwise the catalog's (by name).
  const ordered = [...cities].sort((a, b) => Number(b.count > 0) - Number(a.count > 0));
  const home = ordered[0] ? slugify(ordered[0].city.name) : null;

  return (
    <div className="space-y-28 md:space-y-40">
      {home && (
        <section aria-labelledby="moods" className="space-y-4">
          <SectionTitle id="moods">What are you in the mood for?</SectionTitle>
          <MoodCarousel citySlug={home} />
        </section>
      )}

      {listings.length > 0 && <OnSale listings={listings.slice(0, 6)} cities={cities} />}

      <section id="cities" aria-labelledby="cities-title" className="scroll-mt-28 space-y-10">
        <SectionTitle id="cities-title">Your city, tonight</SectionTitle>
        {ordered.length === 0 ? <p className="text-muted-foreground">No cities available yet.</p> : <CityMarquee cities={ordered} rows={2} />}
      </section>
    </div>
  );
}

/** What can be booked now, with the next real showtime and price of each. */
async function OnSale({ listings, cities }: { listings: Listing[]; cities: CityListing[] }) {
  const cards = await Promise.all(
    listings.map(async (listing) => {
      const city = cities.find((c) => slugify(c.city.name) === listing.citySlug)?.city;
      return { ...listing, cityName: city?.name ?? "", next: city ? await nextShow(listing.event.id, city.id) : undefined };
    }),
  );

  return (
    <section id="on-sale" aria-labelledby="on-sale-title" className="scroll-mt-28 space-y-10">
      <SectionTitle id="on-sale-title">On sale now</SectionTitle>
      <ShowCards cards={cards} />
    </section>
  );
}
