import type { ShowListItem } from "./types";

// Showtimes are grouped the way people shop for them: pick a DAY, then see each
// VENUE with its times. All day boundaries are India time (UTC+5:30, no DST),
// whatever timezone the server or the visitor is in.

const IST_OFFSET_MS = (5 * 60 + 30) * 60 * 1000;
const MAX_DAYS = 7;

export interface VenueGroup {
  venueId: string;
  venueName: string;
  shows: ShowListItem[]; // earliest first
}

export interface Day {
  key: string; // "2026-11-24", the IST calendar date
  venues: VenueGroup[];
}

/** The IST calendar date of an instant: "2026-11-24T23:00:00Z" -> "2026-11-25". */
export function istDateKey(ms: number): string {
  return new Date(ms + IST_OFFSET_MS).toISOString().slice(0, 10);
}

/**
 * Upcoming shows grouped by IST day, then by venue. Shows that already started
 * are dropped here as well: the cached list can lag behind the clock by a minute.
 * At most MAX_DAYS days are returned.
 */
export function groupShows(shows: ShowListItem[], nowMs: number): Day[] {
  const upcoming = shows.filter((s) => Date.parse(s.starts_at) > nowMs);
  upcoming.sort((a, b) => Date.parse(a.starts_at) - Date.parse(b.starts_at) || a.id.localeCompare(b.id));

  const days = new Map<string, Map<string, VenueGroup>>();
  for (const s of upcoming) {
    const key = istDateKey(Date.parse(s.starts_at));
    let venues = days.get(key);
    if (!venues) {
      if (days.size >= MAX_DAYS) continue; // sorted, so everything after is later still
      venues = new Map();
      days.set(key, venues);
    }
    let group = venues.get(s.venue_id);
    if (!group) {
      group = { venueId: s.venue_id, venueName: s.venue_name, shows: [] };
      venues.set(s.venue_id, group);
    }
    group.shows.push(s);
  }

  return [...days.entries()].map(([key, venues]) => ({
    key,
    venues: [...venues.values()].sort((a, b) => a.venueName.localeCompare(b.venueName)),
  }));
}

const DATE_PARAM = /^\d{4}-\d{2}-\d{2}$/;

/**
 * Which day to show. The URL is user input: anything that is not one of the
 * days that actually have shows falls back to the first day, never an error.
 */
export function pickDay(days: Day[], requested: string | undefined): Day | undefined {
  if (requested && DATE_PARAM.test(requested)) {
    const hit = days.find((d) => d.key === requested);
    if (hit) return hit;
  }
  return days[0];
}

/** "Today", "Tomorrow", otherwise "Thu 26 Nov", always in IST. */
export function dayLabel(key: string, nowMs: number): { top: string; bottom: string } {
  const todayKey = istDateKey(nowMs);
  const tomorrowKey = istDateKey(nowMs + 24 * 60 * 60 * 1000);
  const noon = new Date(`${key}T12:00:00+05:30`);
  const fmt = (o: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat("en-IN", { timeZone: "Asia/Kolkata", ...o }).format(noon);
  const top = key === todayKey ? "Today" : key === tomorrowKey ? "Tomorrow" : fmt({ weekday: "short" });
  return { top, bottom: fmt({ day: "numeric", month: "short" }) };
}

/** The cheapest ticket across a venue's shows, for "from ₹X". */
export function cheapest(shows: ShowListItem[]): number {
  return Math.min(...shows.map((s) => s.min_price_paise));
}
