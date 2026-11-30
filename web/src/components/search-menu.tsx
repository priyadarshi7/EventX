import { SearchDialog, type SearchEntry } from "@/components/search-dialog";
import { getNowShowing } from "@/lib/now-showing";
import { categoryLabel, slugify } from "@/lib/slug";

/** Gathers what can be searched on the server, from the same cached reads the pages use. */
export async function SearchMenu() {
  // The header is on every page: a catalog outage must not take those pages down with it.
  const data = await getNowShowing().catch(() => null);
  if (!data) return null;

  const events: SearchEntry[] = data.listings.map(({ event, citySlug }) => ({
    id: event.id,
    label: event.title,
    description: `${categoryLabel(event.category) ?? event.category} · ${event.language}`,
    href: `/${citySlug}/events/${event.id}`,
  }));
  const cities: SearchEntry[] = data.cities.map(({ city, count }) => ({
    id: city.id,
    label: city.name,
    description: count === 0 ? "Nothing on sale yet" : `${count} on sale`,
    href: `/${slugify(city.name)}`,
  }));

  return <SearchDialog events={events} cities={cities} />;
}
