import "server-only";

import { getCities, getCityEvents, getEventShows } from "./catalog";
import { slugify } from "./slug";
import type { City, EventSummary, ShowListItem } from "./types";

export interface Listing {
  event: EventSummary;
  citySlug: string; // a city where it can be booked, so its card can link somewhere useful
}

export interface CityListing {
  city: City;
  count: number; // titles with an upcoming show there
}

/**
 * What is on sale, everywhere: for the front page. Built from the same cached per-city reads the
 * city pages use, so it costs nothing extra once they are warm, and every number shown is real.
 */
export async function getNowShowing(): Promise<{ cities: CityListing[]; listings: Listing[] }> {
  const cities = await getCities();
  const perCity = await Promise.all(cities.map(async (city) => ({ city, events: await getCityEvents(city.id) })));

  const listings = new Map<string, Listing>();
  for (const { city, events } of perCity) {
    for (const event of events) {
      if (!listings.has(event.id)) listings.set(event.id, { event, citySlug: slugify(city.name) });
    }
  }
  return {
    cities: perCity.map(({ city, events }) => ({ city, count: events.length })),
    listings: [...listings.values()],
  };
}

/** The soonest show of an event in a city, for its card. The catalog lists only upcoming ones. */
export async function nextShow(eventId: string, cityId: string): Promise<ShowListItem | undefined> {
  const shows = await getEventShows(eventId, cityId);
  return [...shows].sort((a, b) => a.starts_at.localeCompare(b.starts_at))[0];
}
