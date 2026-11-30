// What to show for an event. A partner's own poster always wins. Without one we show a
// photograph for its category, so a new listing still looks finished.
//
// The photos are CC0 / public domain, kept in public/art (see CREDITS.md there).

const STOCK: Record<string, readonly string[]> = {
  movie: ["movie", "movie-night"],
  concert: ["concert", "concert-stage", "concert-crowd"],
  comedy: ["comedy"],
  sports: ["sports"],
  theatre: ["theatre"],
  conference: ["conference"],
  other: ["other"],
};

/** FNV-1a: a small, stable hash, so one event keeps one photo on every visit. */
function hash(text: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < text.length; i++) {
    h ^= text.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return h >>> 0;
}

export function artFor(event: { id: string; category: string; poster_url: string | null }): string {
  if (event.poster_url) return event.poster_url;
  const choices = STOCK[event.category] ?? STOCK.other;
  return `/art/${choices[hash(event.id) % choices.length]}.jpg`;
}
