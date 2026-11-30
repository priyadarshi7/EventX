import { describe, expect, it } from "vitest";

import { MAX_SEATS, buildGrid, countAvailable, indexSeats, listLabels, moveFocus, nextDelayMs, reconcile, toggleSeat, totalPaise } from "./seatmap";
import type { LayoutRow, Seat } from "./types";

const seat = (label: string, status: Seat["status"] = "available", price = 25000, tier = "prime"): Seat => ({
  id: "id-" + label,
  label,
  tier,
  price_paise: price,
  status,
});

const layout: LayoutRow[] = [
  { row: "A", seats: 3, tier: "recliner" },
  { row: "B", seats: 2, tier: "prime" },
];

describe("buildGrid", () => {
  it("follows the layout: rows in order, seats numbered from 1", () => {
    const grid = buildGrid(layout, indexSeats([seat("A1"), seat("A2"), seat("A3"), seat("B1"), seat("B2")]));
    expect(grid.map((r) => r.row)).toEqual(["A", "B"]);
    expect(grid[0].cells.map((c) => c.label)).toEqual(["A1", "A2", "A3"]);
    expect(grid[1].tier).toBe("prime");
  });

  it("a seat booking does not know about is an empty cell, not a crash", () => {
    const grid = buildGrid(layout, indexSeats([seat("A1")]));
    expect(grid[0].cells[1].seat).toBeUndefined();
  });

  it("ignores booking seats that the layout does not contain", () => {
    const grid = buildGrid(layout, indexSeats([seat("Z9")]));
    expect(grid.flatMap((r) => r.cells).every((c) => c.seat === undefined)).toBe(true);
  });
});

describe("toggleSeat", () => {
  const idx = indexSeats([seat("A1"), seat("A2"), seat("A3", "held"), seat("A4", "booked")]);

  it("selects, keeps click order, and deselects", () => {
    let sel = toggleSeat([], "A2", idx).selected;
    sel = toggleSeat(sel, "A1", idx).selected;
    expect(sel).toEqual(["A2", "A1"]);
    expect(toggleSeat(sel, "A2", idx).selected).toEqual(["A1"]);
  });

  it("refuses held, booked and unknown seats without changing the selection", () => {
    for (const label of ["A3", "A4", "Z99"]) {
      expect(toggleSeat(["A1"], label, idx)).toEqual({ selected: ["A1"], error: "unavailable" });
    }
  });

  it(`refuses an eleventh seat (limit ${MAX_SEATS}) but still lets you deselect`, () => {
    const many = Array.from({ length: 12 }, (_, i) => seat(`A${i + 1}`));
    const index = indexSeats(many);
    let sel: string[] = [];
    for (let i = 1; i <= MAX_SEATS; i++) sel = toggleSeat(sel, `A${i}`, index).selected;
    expect(sel).toHaveLength(MAX_SEATS);
    expect(toggleSeat(sel, "A11", index)).toEqual({ selected: sel, error: "limit" });
    expect(toggleSeat(sel, "A1", index).selected).toHaveLength(MAX_SEATS - 1);
  });

  it("never mutates the array it was given", () => {
    const original = ["A1"];
    toggleSeat(original, "A2", idx);
    expect(original).toEqual(["A1"]);
  });
});

describe("reconcile (someone else took a seat while you were choosing)", () => {
  it("drops seats that are no longer available and reports them", () => {
    const fresh = indexSeats([seat("A1"), seat("A2", "held"), seat("A3", "booked")]);
    expect(reconcile(["A1", "A2", "A3"], fresh)).toEqual({ selected: ["A1"], lost: ["A2", "A3"] });
  });

  it("also drops seats that vanished from the response", () => {
    expect(reconcile(["A1"], indexSeats([]))).toEqual({ selected: [], lost: ["A1"] });
  });

  it("keeps a still-available selection untouched", () => {
    expect(reconcile(["A1", "A2"], indexSeats([seat("A1"), seat("A2")]))).toEqual({ selected: ["A1", "A2"], lost: [] });
  });
});

describe("totalPaise", () => {
  it("sums integer paise across tiers, with no floating point", () => {
    const idx = indexSeats([seat("A1", "available", 90000), seat("B1", "available", 45050), seat("B2", "available", 25000)]);
    expect(totalPaise(["A1", "B1", "B2"], idx)).toBe(160050);
  });
  it("is zero for an empty selection and ignores unknown labels", () => {
    expect(totalPaise([], indexSeats([]))).toBe(0);
    expect(totalPaise(["Q1"], indexSeats([]))).toBe(0);
  });
});


describe("countAvailable", () => {
  it("counts only available seats", () => {
    expect(countAvailable(indexSeats([seat("A1"), seat("A2", "held"), seat("A3", "booked"), seat("A4")]))).toEqual({ available: 2, total: 4 });
  });
});

describe("nextDelayMs (backoff for the availability refresh)", () => {
  it("is the base interval while healthy", () => expect(nextDelayMs(0, 5000)).toBe(5000));
  it("doubles with each consecutive failure", () => {
    expect([1, 2, 3].map((f) => nextDelayMs(f, 5000))).toEqual([10_000, 20_000, 30_000]);
  });
  it("never exceeds the cap", () => expect(nextDelayMs(20, 5000)).toBe(30_000));
});

describe("listLabels", () => {
  it.each([
    [[], ""],
    [["A1"], "A1"],
    [["A1", "A2"], "A1 and A2"],
    [["A1", "A2", "B7"], "A1, A2 and B7"],
  ])("%j -> %s", (labels, want) => expect(listLabels(labels as string[])).toBe(want));
});

describe("moveFocus", () => {
  const grid = [{ cells: [1, 2] }, { cells: [1, 2, 3, 4, 5] }];
  it.each([
    [{ r: 0, c: 0 }, "ArrowRight", { r: 0, c: 1 }],
    [{ r: 0, c: 1 }, "ArrowRight", null],
    [{ r: 0, c: 0 }, "ArrowLeft", null],
    [{ r: 1, c: 4 }, "ArrowUp", { r: 0, c: 1 }],
    [{ r: 0, c: 1 }, "ArrowDown", { r: 1, c: 1 }],
    [{ r: 1, c: 2 }, "ArrowDown", null],
    [{ r: 1, c: 2 }, "Home", { r: 1, c: 0 }],
    [{ r: 1, c: 2 }, "End", { r: 1, c: 4 }],
    [{ r: 1, c: 2 }, "a", null],
    [{ r: 1, c: 2 }, "Enter", null],
  ])("%j + %s -> %j", (from, key, to) => expect(moveFocus(grid, from, key)).toEqual(to));
  it("an empty grid never moves", () => expect(moveFocus([], { r: 0, c: 0 }, "ArrowDown")).toBeNull());
});
