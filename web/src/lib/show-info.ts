import { request } from "./api";
import { artFor } from "./art";
import type { EventSummary, ShowDetail } from "./types";

export interface ShowInfo {
  show: ShowDetail;
  title: string;
  image: string;
}

// A bookings list shows many orders for few shows. Share the in-flight and
// finished lookups per show so the page makes one request per show, not per row.
// Failures are forgotten so a retry can succeed. (The real fix is to snapshot the
// title and venue on the order at booking time; noted in PROGRESS.md.)
const lookups = new Map<string, Promise<ShowInfo>>();

export function showInfo(showId: string): Promise<ShowInfo> {
  let p = lookups.get(showId);
  if (!p) {
    p = (async () => {
      const show = await request<ShowDetail>(`/api/catalog/shows/${showId}`, { auth: false });
      const event = await request<EventSummary>(`/api/catalog/events/${show.event_id}`, { auth: false }).catch(() => null);
      return { show, title: event?.title ?? "Your booking", image: artFor(event ?? { id: show.event_id, category: "other", poster_url: null }) };
    })();
    lookups.set(showId, p);
    p.catch(() => lookups.delete(showId));
  }
  return p;
}

/** For tests. */
export function clearShowInfo() {
  lookups.clear();
}
