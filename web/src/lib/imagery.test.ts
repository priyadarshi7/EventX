import { existsSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { HERO_WALL, MOODS, cityPhoto } from "./imagery";
import { categories } from "./slug";

const onDisk = (url: string) => existsSync(join(process.cwd(), "public", url));

describe("front page imagery", () => {
  it("has every hero photo on disk, each used once", () => {
    for (const url of HERO_WALL) expect(onDisk(url), url).toBe(true);
    expect(new Set(HERO_WALL).size).toBe(HERO_WALL.length);
  });

  it("offers one card for every category the catalog accepts", () => {
    expect([...MOODS.map((m) => m.category)].sort()).toEqual([...categories.map((c) => c.value)].sort());
    for (const m of MOODS) expect(onDisk(m.image), m.image).toBe(true);
  });

  it("shows a landmark for each seeded city and a stand-in for any other", () => {
    for (const slug of ["bengaluru", "chennai", "delhi-ncr", "hyderabad", "kolkata", "mumbai", "pune"]) {
      expect(onDisk(cityPhoto(slug)), slug).toBe(true);
    }
    expect(onDisk(cityPhoto("jaipur"))).toBe(true);
  });
});
