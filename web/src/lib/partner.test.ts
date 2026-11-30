import { describe, expect, it } from "vitest";

import { addRows, buildShowRequest, istToIso, layoutCapacity, layoutTiers, parseRupees, rowLabelAt, validateLayout } from "./partner";

describe("parseRupees", () => {
  it.each([
    ["450", 45000],
    ["450.5", 45050],
    ["450.50", 45050],
    ["0.05", 5],
    ["1,200", 120000],
    ["₹ 99", 9900],
    ["100000", 10_000_000],
  ])("%s -> %d paise", (input, paise) => expect(parseRupees(input)).toBe(paise));

  it.each(["", "0", "0.00", "-5", "abc", "1.234", "1e3", "100000.01", "12345678", "1.", ".5", "1 2"])("rejects %j", (input) =>
    expect(parseRupees(input)).toBeNull(),
  );

  it("never goes through floating point (19.99 stays exactly 1999)", () => {
    expect(parseRupees("19.99")).toBe(1999);
    expect(parseRupees("0.29")).toBe(29);
  });
});

describe("istToIso", () => {
  it("treats the typed time as India time", () => {
    expect(istToIso("2026-11-24", "18:30")).toBe("2026-11-24T13:00:00.000Z");
  });
  it("crosses midnight correctly", () => {
    expect(istToIso("2026-11-25", "02:00")).toBe("2026-11-24T20:30:00.000Z");
  });
  it.each([
    ["2026-02-30", "10:00"],
    ["2026-13-01", "10:00"],
    ["2026-11-24", "24:00"],
    ["2026-11-24", "10:60"],
    ["24-11-2026", "10:00"],
    ["2026-11-24", "10"],
    ["", ""],
  ])("rejects %s %s", (d, t) => expect(istToIso(d, t)).toBeNull());
});

describe("row labels", () => {
  it("runs A..Z then AA..", () => {
    expect(rowLabelAt(0)).toBe("A");
    expect(rowLabelAt(25)).toBe("Z");
    expect(rowLabelAt(26)).toBe("AA");
    expect(rowLabelAt(27)).toBe("AB");
    expect(rowLabelAt(26 + 26 * 26 - 1)).toBe("ZZ");
    expect(rowLabelAt(26 + 26 * 26)).toBeNull();
    expect(rowLabelAt(-1)).toBeNull();
  });

  it("addRows continues after the last label in use", () => {
    const base = [{ row: "A", seats: 10, tier: "gold" }];
    const next = addRows(base, 3, 12, "prime");
    expect(next.map((r) => r.row)).toEqual(["A", "B", "C", "D"]);
    expect(next[3]).toEqual({ row: "D", seats: 12, tier: "prime" });
    expect(base).toHaveLength(1); // input not mutated
  });

  it("addRows skips past a label chosen by hand", () => {
    expect(addRows([{ row: "C", seats: 5, tier: "t" }], 1, 5, "t").map((r) => r.row)).toEqual(["C", "D"]);
  });

  it("addRows rolls from Z to AA", () => {
    expect(addRows([{ row: "Z", seats: 5, tier: "t" }], 2, 5, "t").map((r) => r.row)).toEqual(["Z", "AA", "AB"]);
  });
});

describe("validateLayout", () => {
  const ok = [
    { row: "A", seats: 10, tier: "gold" },
    { row: "B", seats: 12, tier: "silver" },
  ];
  it("accepts a good layout", () => expect(validateLayout(ok)).toBeNull());
  it("computes capacity and tiers", () => {
    expect(layoutCapacity(ok)).toBe(22);
    expect(layoutTiers([...ok, { row: "C", seats: 1, tier: "gold" }])).toEqual(["gold", "silver"]);
  });
  it.each([
    ["empty", [], /at least one row/i],
    ["lowercase row", [{ row: "a", seats: 5, tier: "t" }], /capital letters/],
    ["three-letter row", [{ row: "AAA", seats: 5, tier: "t" }], /capital letters/],
    ["duplicate row", [{ row: "A", seats: 5, tier: "t" }, { row: "A", seats: 5, tier: "t" }], /twice/],
    ["zero seats", [{ row: "A", seats: 0, tier: "t" }], /from 1 to 80/],
    ["too many seats in a row", [{ row: "A", seats: 81, tier: "t" }], /from 1 to 80/],
    ["fractional seats", [{ row: "A", seats: 2.5, tier: "t" }], /whole number/],
    ["NaN seats", [{ row: "A", seats: NaN, tier: "t" }], /whole number/],
    ["capitalised tier", [{ row: "A", seats: 5, tier: "Gold" }], /tier must be/],
    ["empty tier", [{ row: "A", seats: 5, tier: "" }], /tier must be/],
  ])("rejects %s", (_n, rows, msg) => expect(validateLayout(rows)).toMatch(msg));

  it("rejects more than 3000 seats", () => {
    const rows = Array.from({ length: 40 }, (_, i) => ({ row: rowLabelAt(i)!, seats: 80, tier: "t" }));
    expect(validateLayout(rows)).toMatch(/3000/);
  });
  it("rejects more than 60 rows", () => {
    const rows = Array.from({ length: 61 }, (_, i) => ({ row: rowLabelAt(i)!, seats: 1, tier: "t" }));
    expect(validateLayout(rows)).toMatch(/at most 60 rows/);
  });
});

describe("buildShowRequest", () => {
  const NOW = Date.parse("2026-11-23T00:00:00Z");
  const form = { date: "2026-11-24", time: "18:30", language: " Hindi ", format: "2d", prices: { gold: "500", silver: "249.50" } };

  it("builds the exact request the API wants, in paise and UTC", () => {
    const r = buildShowRequest("sc1", form, ["gold", "silver"], NOW);
    expect(r).toEqual({
      ok: true,
      body: { screen_id: "sc1", starts_at: "2026-11-24T13:00:00.000Z", language: "Hindi", format: "2d", prices: { gold: 50000, silver: 24950 } },
    });
  });

  it("reports every bad field at once, keyed for inline display", () => {
    const r = buildShowRequest("sc1", { ...form, date: "", language: " ", prices: { gold: "x", silver: "" } }, ["gold", "silver"], NOW);
    expect(r.ok).toBe(false);
    if (!r.ok) expect(Object.keys(r.errors).sort()).toEqual(["language", "price:gold", "price:silver", "when"]);
  });

  it("refuses a start time in the past", () => {
    const r = buildShowRequest("sc1", { ...form, date: "2026-11-22" }, ["gold", "silver"], NOW);
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.when).toMatch(/future/);
  });

  it("a tier left unpriced blocks the request (the server demands every tier)", () => {
    const r = buildShowRequest("sc1", { ...form, prices: { gold: "500" } }, ["gold", "silver"], NOW);
    expect(r.ok).toBe(false);
  });
});
