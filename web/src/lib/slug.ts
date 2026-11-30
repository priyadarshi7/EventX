import type { City } from "./types";

/** "Delhi NCR" -> "delhi-ncr". Cities have no slug column; it is derived. */
export function slugify(name: string): string {
  return name
    .normalize("NFKD")
    .replace(/[̀-ͯ]/g, "") // strip accents
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
}

export function findCityBySlug(cities: City[], slug: string): City | undefined {
  return cities.find((c) => slugify(c.name) === slug);
}

// Categories the catalog accepts, with how we show them.
const CATEGORIES = [
  { value: "movie", label: "Movies" },
  { value: "concert", label: "Concerts" },
  { value: "comedy", label: "Comedy" },
  { value: "sports", label: "Sports" },
  { value: "theatre", label: "Theatre" },
  { value: "conference", label: "Conferences" },
  { value: "other", label: "Other" },
] as const;

export const categories = CATEGORIES;

export function categoryLabel(value: string): string | undefined {
  return CATEGORIES.find((c) => c.value === value)?.label;
}

export function isCategory(value: string): boolean {
  return CATEGORIES.some((c) => c.value === value);
}
