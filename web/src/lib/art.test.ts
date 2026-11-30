import { existsSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { artFor } from "./art";
import { categories } from "./slug";

const event = (id: string, category: string, poster_url: string | null = null) => ({ id, category, poster_url });
const onDisk = (url: string) => existsSync(join(process.cwd(), "public", url));

describe("artFor", () => {
  it("prefers the partner's poster", () => {
    expect(artFor(event("a", "movie", "https://cdn.example.com/p.jpg"))).toBe("https://cdn.example.com/p.jpg");
  });

  it("gives the same event the same photo every time", () => {
    expect(artFor(event("abc", "concert"))).toBe(artFor(event("abc", "concert")));
  });

  it("has a photo on disk for every category and every variant", () => {
    for (const { value } of categories) {
      // Enough different ids to reach every variant of a category.
      for (let i = 0; i < 30; i++) expect(onDisk(artFor(event(`id-${i}`, value)))).toBe(true);
    }
  });

  it("falls back for a category it does not know", () => {
    expect(artFor(event("a", "opera"))).toBe("/art/other.jpg");
  });
});
