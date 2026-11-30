// Brand photography for the front page: CC0 / public-domain photos in public/ (see
// public/art/CREDITS.md). These are scenery, not pictures of any listed event.

const wall = (name: string) => `/wall/${name}.jpg`;
const art = (name: string) => `/art/${name}.jpg`;

/** The moving wall in the hero. Four columns, so neighbours in this list sit under each other. */
export const HERO_WALL: string[] = [
  art("concert"), wall("ballet"), wall("cricket"), art("comedy"), wall("fireworks"), art("movie"),
  wall("neon-gate"), art("concert-crowd"), wall("orchestra"), wall("wheel"), art("theatre"), wall("tango"),
  wall("choir"), art("movie-night"), wall("floodlit"), wall("troupe"), art("concert-stage"), wall("projector"),
  wall("band"), art("other"), wall("popcorn"), wall("neon-sign"), art("sports"), wall("fireworks-river"),
];

/** One mood per category: what the big cards say and show. */
export const MOODS = [
  { category: "concert", title: "Hear it live", image: art("concert") },
  { category: "movie", title: "Big screen nights", image: wall("popcorn") },
  { category: "comedy", title: "Laugh out loud", image: art("comedy") },
  { category: "sports", title: "Be in the stands", image: wall("cricket") },
  { category: "theatre", title: "Curtain up", image: wall("tango") },
  { category: "conference", title: "Meet the makers", image: art("conference") },
  { category: "other", title: "Something else", image: wall("fireworks") },
] as const;

const CITY_PHOTOS = new Set(["bengaluru", "chennai", "delhi-ncr", "hyderabad", "kolkata", "mumbai", "pune"]);

/** A city's landmark, or a general night scene for a city added later. */
export function cityPhoto(slug: string): string {
  return CITY_PHOTOS.has(slug) ? `/cities/${slug}.jpg` : art("movie-night");
}
