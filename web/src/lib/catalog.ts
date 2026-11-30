// Server-side catalog reads for Server Components.
//
// These talk to the catalog service DIRECTLY (not through the /api proxy: the
// proxy exists for the browser). Each function is wrapped in "use cache", so
// Next.js keeps the result and many visitors share one fetch. That cache sits
// on top of catalog's own Redis cache, so a change can take up to the sum of
// both lifetimes to appear; the numbers below are chosen with that in mind. For changes
// to events and their pictures catalog also says so at once, and the tagged answers are
// dropped (see cache-tags.ts).
import "server-only";

import { cacheLife, cacheTag } from "next/cache";

import { LISTINGS_TAG, eventTag } from "./cache-tags";
import type { City, EventSummary, PublicImage, ShowDetail, ShowListItem } from "./types";

const CATALOG_URL = process.env.CATALOG_URL ?? "http://localhost:8080";

async function get<T>(path: string): Promise<T | null> {
  const res = await fetch(CATALOG_URL + path, { signal: AbortSignal.timeout(4000) });
  if (res.status === 404) return null;
  // Anything else unexpected throws: the error boundary shows a retry page, and
  // a failed call is never stored in the cache.
  if (!res.ok) throw new Error(`catalog ${path} responded ${res.status}`);
  return (await res.json()) as T;
}

export async function getCities(): Promise<City[]> {
  "use cache";
  cacheLife({ stale: 300, revalidate: 600, expire: 3600 }); // cities almost never change
  const body = await get<{ items: City[] }>("/cities");
  return body?.items ?? [];
}

/** Titles with at least one upcoming show in the city, optionally one category. */
export async function getCityEvents(cityId: string, category?: string): Promise<EventSummary[]> {
  "use cache";
  cacheLife({ stale: 30, revalidate: 60, expire: 300 }); // new shows should appear within about a minute
  cacheTag(LISTINGS_TAG);
  const qs = category ? `?category=${encodeURIComponent(category)}` : "";
  const body = await get<{ items: EventSummary[] }>(`/cities/${cityId}/events${qs}`);
  return body?.items ?? [];
}

/**
 * Upcoming shows of one event in one city. One cache entry per (event, city):
 * the date tabs and venue grouping are done on the page from this one list, so
 * switching days costs no extra fetch. (Catalog caps the list at 500 shows.)
 */
export async function getEventShows(eventId: string, cityId: string): Promise<ShowListItem[]> {
  "use cache";
  cacheLife({ stale: 30, revalidate: 60, expire: 300 }); // matches catalog's 60s shows cache
  const body = await get<{ items: ShowListItem[] }>(`/events/${encodeURIComponent(eventId)}/shows?city=${encodeURIComponent(cityId)}`);
  return body?.items ?? [];
}

/** One show with prices and layout, or null. Shows never change once created. */
export async function getShow(id: string): Promise<ShowDetail | null> {
  "use cache";
  cacheLife({ stale: 30, revalidate: 120, expire: 600 });
  return get<ShowDetail>(`/shows/${encodeURIComponent(id)}`);
}

/** An event's approved pictures. */
export async function getEventImages(id: string): Promise<PublicImage[]> {
  "use cache";
  cacheLife({ stale: 30, revalidate: 60, expire: 300 }); // the fallback, if the refresh message is lost
  cacheTag(eventTag(id));
  const body = await get<{ items: PublicImage[] }>(`/events/${encodeURIComponent(id)}/images`);
  return body?.items ?? [];
}

/** One event, or null if it does not exist. */
export async function getEvent(id: string): Promise<EventSummary | null> {
  "use cache";
  cacheLife({ stale: 60, revalidate: 300, expire: 3600 });
  cacheTag(eventTag(id));
  return get<EventSummary>(`/events/${encodeURIComponent(id)}`);
}
