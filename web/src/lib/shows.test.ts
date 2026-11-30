import { describe, expect, it } from "vitest";

import { cheapest, dayLabel, groupShows, istDateKey, pickDay } from "./shows";
import type { ShowListItem } from "./types";

let n = 0;
function show(startsAtIso: string, venue = "PVR", overrides: Partial<ShowListItem> = {}): ShowListItem {
  n++;
  return {
    id: `s${String(n).padStart(3, "0")}`,
    event_id: "e1",
    screen_id: "sc1",
    starts_at: startsAtIso,
    ends_at: startsAtIso,
    language: "Hindi",
    format: "2d",
    screen_name: "Audi 1",
    venue_id: "v-" + venue,
    venue_name: venue,
    city_id: "c1",
    min_price_paise: 25000,
    ...overrides,
  };
}

const NOW = Date.parse("2026-11-24T10:00:00Z"); // 15:30 IST on 24 Nov

describe("istDateKey", () => {
  it("is the India calendar date, not the UTC one", () => {
    expect(istDateKey(Date.parse("2026-11-24T18:29:59Z"))).toBe("2026-11-24"); // 23:59:59 IST
    expect(istDateKey(Date.parse("2026-11-24T18:30:00Z"))).toBe("2026-11-25"); // midnight IST
    expect(istDateKey(Date.parse("2026-11-24T00:00:00Z"))).toBe("2026-11-24");
  });
});

describe("groupShows", () => {
  it("groups by IST day then venue, earliest first", () => {
    const days = groupShows(
      [
        show("2026-11-25T08:30:00Z", "INOX"),
        show("2026-11-24T16:30:00Z", "PVR"),
        show("2026-11-24T12:00:00Z", "PVR"),
        show("2026-11-24T12:00:00Z", "INOX"),
      ],
      NOW,
    );
    expect(days.map((d) => d.key)).toEqual(["2026-11-24", "2026-11-25"]);
    expect(days[0].venues.map((v) => v.venueName)).toEqual(["INOX", "PVR"]); // alphabetical
    expect(days[0].venues[1].shows.map((s) => s.starts_at)).toEqual(["2026-11-24T12:00:00Z", "2026-11-24T16:30:00Z"]);
  });

  it("a late-night show belongs to the IST day it is seen on", () => {
    // 22:00 UTC on the 24th is 03:30 IST on the 25th.
    const days = groupShows([show("2026-11-24T22:00:00Z")], NOW);
    expect(days[0].key).toBe("2026-11-25");
  });

  it("drops shows that already started (the cached list can lag)", () => {
    const days = groupShows([show("2026-11-24T09:59:00Z"), show("2026-11-24T10:00:00Z"), show("2026-11-24T10:01:00Z")], NOW);
    expect(days.flatMap((d) => d.venues.flatMap((v) => v.shows)).map((s) => s.starts_at)).toEqual(["2026-11-24T10:01:00Z"]);
  });

  it("keeps at most seven days", () => {
    const shows = Array.from({ length: 10 }, (_, i) => show(`2026-11-${25 + i}T08:00:00Z`));
    const days = groupShows(shows, NOW);
    expect(days).toHaveLength(7);
    expect(days[6].key).toBe("2026-12-01");
  });

  it("returns nothing for nothing", () => expect(groupShows([], NOW)).toEqual([]));

  it("does not depend on input order", () => {
    const a = show("2026-11-25T08:00:00Z", "A");
    const b = show("2026-11-25T09:00:00Z", "A");
    expect(groupShows([b, a], NOW)).toEqual(groupShows([a, b], NOW));
  });
});

describe("pickDay", () => {
  const days = groupShows([show("2026-11-24T12:00:00Z"), show("2026-11-26T12:00:00Z")], NOW);

  it("honours a valid requested day", () => expect(pickDay(days, "2026-11-26")?.key).toBe("2026-11-26"));
  it("falls back to the first day for unknown or malformed input", () => {
    for (const bad of ["2026-11-25", "tomorrow", "2026-1-1", "", "' OR 1=1 --", undefined]) {
      expect(pickDay(days, bad)?.key).toBe("2026-11-24");
    }
  });
  it("is undefined when there are no days", () => expect(pickDay([], "2026-11-24")).toBeUndefined());
});

describe("dayLabel", () => {
  it("says Today and Tomorrow, then the weekday", () => {
    expect(dayLabel("2026-11-24", NOW)).toEqual({ top: "Today", bottom: "24 Nov" });
    expect(dayLabel("2026-11-25", NOW).top).toBe("Tomorrow");
    expect(dayLabel("2026-11-27", NOW)).toEqual({ top: "Fri", bottom: "27 Nov" });
  });
  it("uses IST for 'today' even when UTC is still the previous day", () => {
    const lateUtc = Date.parse("2026-11-24T20:00:00Z"); // 01:30 IST on the 25th
    expect(dayLabel("2026-11-25", lateUtc).top).toBe("Today");
  });
});

describe("cheapest", () => {
  it("is the lowest minimum price", () => {
    expect(cheapest([show("2026-11-25T08:00:00Z", "A", { min_price_paise: 45000 }), show("2026-11-25T09:00:00Z", "A", { min_price_paise: 25000 })])).toBe(25000);
  });
});
