import { afterEach, describe, expect, it, vi } from "vitest";

import { formatDuration, formatPrice, formatShowDate, formatShowTime } from "./format";
import { getLastCity, parse, setLastCity } from "./last-city";
import { categoryLabel, findCityBySlug, isCategory, slugify } from "./slug";

describe("slugify", () => {
  it.each([
    ["Mumbai", "mumbai"],
    ["Delhi NCR", "delhi-ncr"],
    ["  Navi  Mumbai! ", "navi-mumbai"],
    ["São Paulo", "sao-paulo"],
    ["A/B & C", "a-b-c"],
  ])("%s -> %s", (input, want) => expect(slugify(input)).toBe(want));
});

describe("findCityBySlug", () => {
  const cities = [
    { id: "1", name: "Mumbai", state: "MH" },
    { id: "2", name: "Delhi NCR", state: "DL" },
  ];
  it("matches by derived slug", () => expect(findCityBySlug(cities, "delhi-ncr")?.id).toBe("2"));
  it("is case sensitive on the slug (URLs are lowercase)", () => expect(findCityBySlug(cities, "Mumbai")).toBeUndefined());
  it("returns undefined for unknown cities", () => expect(findCityBySlug(cities, "atlantis")).toBeUndefined());
});

describe("categories", () => {
  it("knows the catalog categories and nothing else", () => {
    expect(isCategory("movie")).toBe(true);
    expect(isCategory("concert")).toBe(true);
    expect(isCategory("events")).toBe(false); // would collide with /[city]/events/[id]
    expect(isCategory("")).toBe(false);
    expect(categoryLabel("sports")).toBe("Sports");
    expect(categoryLabel("nope")).toBeUndefined();
  });
});

describe("formatDuration", () => {
  it.each([
    [45, "45m"],
    [60, "1h"],
    [150, "2h 30m"],
    [1440, "24h"],
  ])("%i -> %s", (m, want) => expect(formatDuration(m)).toBe(want));
});

describe("formatPrice (integer paise in, display string out)", () => {
  it("shows whole rupees without decimals", () => expect(formatPrice(45000)).toBe("₹450"));
  it("shows paise when present", () => expect(formatPrice(45050)).toBe("₹450.50"));
  it("uses Indian digit grouping", () => expect(formatPrice(1234567800)).toBe("₹1,23,45,678"));
  it("handles small amounts", () => expect(formatPrice(50)).toBe("₹0.50"));
});

describe("show times are always India time", () => {
  it("formats 14:30 UTC as 8:00 PM IST", () => expect(formatShowTime("2026-11-24T14:30:00Z")).toBe("8:00 PM"));
  it("rolls the date over in IST (23:00 UTC is already the next day)", () => {
    const d = formatShowDate("2026-11-24T23:00:00Z");
    expect(d).toContain("25");
    expect(d).toContain("Nov");
  });
});

describe("last city store", () => {
  afterEach(() => vi.unstubAllGlobals());

  function stubStorage(initial: Record<string, string> = {}) {
    const data = { ...initial };
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => data[k] ?? null,
      setItem: (k: string, v: string) => void (data[k] = v),
    });
    vi.stubGlobal("window", { dispatchEvent: vi.fn() });
    return data;
  }

  it("parses only well-formed values", () => {
    expect(parse('{"slug":"mumbai","name":"Mumbai"}')).toEqual({ slug: "mumbai", name: "Mumbai" });
    expect(parse(null)).toBeNull();
    expect(parse("not json")).toBeNull();
    expect(parse('{"slug":"../evil","name":"x"}')).toBeNull(); // the slug becomes a link: keep it safe
    expect(parse('{"slug":1,"name":"x"}')).toBeNull();
  });

  it("round-trips and returns a STABLE object while nothing changed (useSyncExternalStore requires it)", () => {
    stubStorage();
    setLastCity({ slug: "pune", name: "Pune" });
    const a = getLastCity();
    const b = getLastCity();
    expect(a).toEqual({ slug: "pune", name: "Pune" });
    expect(b).toBe(a);
  });

  it("does nothing, and does not throw, when storage is blocked", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
    });
    vi.stubGlobal("window", { dispatchEvent: vi.fn() });
    expect(getLastCity()).toBeNull();
    expect(() => setLastCity({ slug: "x", name: "X" })).not.toThrow();
  });
});
