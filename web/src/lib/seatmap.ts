// Pure seat-map logic: no React, no network. Everything a seat picker has to
// decide (which seat is where, what may be selected, what a selection costs,
// what to do when someone else takes a seat) is here so it can be tested hard.
//
// Two services each know half the picture:
//   catalog  -> the LAYOUT (rows, how many seats, which tier)
//   booking  -> the seats' IDs, prices and live STATUS
// They meet on the seat label ("A1" = row A, seat 1).

import type { LayoutRow, Seat } from "./types";

/** Matches booking's MaxSeatsPerOrder. The server enforces it; this is the friendly early check. */
export const MAX_SEATS = 10;

export interface Cell {
  label: string;
  seat: Seat | undefined; // undefined: booking has no such seat (should not happen; rendered disabled)
}

export interface GridRow {
  row: string;
  tier: string;
  cells: Cell[];
}

export type SeatIndex = ReadonlyMap<string, Seat>;

export function indexSeats(seats: Seat[]): SeatIndex {
  return new Map(seats.map((s) => [s.label, s]));
}

/** Lay seats out as the screen layout describes: row A first, seats 1..n left to right. */
export function buildGrid(layout: LayoutRow[], index: SeatIndex): GridRow[] {
  return layout.map((r) => ({
    row: r.row,
    tier: r.tier,
    cells: Array.from({ length: r.seats }, (_, i) => {
      const label = `${r.row}${i + 1}`;
      return { label, seat: index.get(label) };
    }),
  }));
}

export const isSelectable = (seat: Seat | undefined): seat is Seat => seat?.status === "available";

export type ToggleError = "limit" | "unavailable";

/**
 * Click on a seat: select it, or deselect it if already selected. Selecting is
 * refused (selection unchanged) when the seat is not available or the limit is hit.
 * Selection keeps click order, which is the order shown in the summary.
 */
export function toggleSeat(
  selected: readonly string[],
  label: string,
  index: SeatIndex,
  max = MAX_SEATS,
): { selected: string[]; error?: ToggleError } {
  if (selected.includes(label)) return { selected: selected.filter((l) => l !== label) };
  if (!isSelectable(index.get(label))) return { selected: [...selected], error: "unavailable" };
  if (selected.length >= max) return { selected: [...selected], error: "limit" };
  return { selected: [...selected, label] };
}

/**
 * Fresh availability arrived. Drop any selected seat that is no longer
 * available (someone else took it) and report which, so the UI can say so.
 */
export function reconcile(selected: readonly string[], index: SeatIndex): { selected: string[]; lost: string[] } {
  const kept: string[] = [];
  const lost: string[] = [];
  for (const label of selected) (isSelectable(index.get(label)) ? kept : lost).push(label);
  return { selected: kept, lost };
}

/** Sum in integer paise. The server recomputes this from its own prices; ours is only a preview. */
export function totalPaise(selected: readonly string[], index: SeatIndex): number {
  let sum = 0;
  for (const label of selected) sum += index.get(label)?.price_paise ?? 0;
  return sum;
}


export interface Counts {
  available: number;
  total: number;
}

export function countAvailable(index: SeatIndex): Counts {
  let available = 0;
  for (const s of index.values()) if (s.status === "available") available++;
  return { available, total: index.size };
}

/**
 * Delay before the next availability refresh. Healthy: the base interval.
 * After failures: doubles each time up to a cap, so a struggling backend gets
 * breathing room instead of every open tab hammering it.
 */
export function nextDelayMs(failures: number, baseMs: number, capMs = 30_000): number {
  if (failures <= 0) return baseMs;
  return Math.min(baseMs * 2 ** failures, capMs);
}

/** "A1, A2 and B7" for a message. */
export function listLabels(labels: readonly string[]): string {
  if (labels.length <= 1) return labels.join("");
  return `${labels.slice(0, -1).join(", ")} and ${labels[labels.length - 1]}`;
}

// ---- Keyboard navigation ----------------------------------------------------

export interface Pos {
  r: number; // row index
  c: number; // seat index within the row
}

const rowLenOf = (grid: ReadonlyArray<{ cells: readonly unknown[] }>, r: number) => grid[r]?.cells.length ?? 0;

/**
 * Where an arrow / Home / End key moves focus in the grid, or null if it stays
 * put or the key is not navigation. Rows can differ in length, so moving up or
 * down keeps the column but clamps it to the shorter row.
 */
export function moveFocus(grid: ReadonlyArray<{ cells: readonly unknown[] }>, from: Pos, key: string): Pos | null {
  if (grid.length === 0 || rowLenOf(grid, from.r) === 0) return null;
  const lastRow = grid.length - 1;
  const rowLen = (r: number) => grid[r]?.cells.length ?? 0;
  let next: Pos;
  switch (key) {
    case "ArrowRight":
      next = { r: from.r, c: Math.min(from.c + 1, rowLen(from.r) - 1) };
      break;
    case "ArrowLeft":
      next = { r: from.r, c: Math.max(from.c - 1, 0) };
      break;
    case "ArrowDown":
      next = { r: Math.min(from.r + 1, lastRow), c: from.c };
      break;
    case "ArrowUp":
      next = { r: Math.max(from.r - 1, 0), c: from.c };
      break;
    case "Home":
      next = { r: from.r, c: 0 };
      break;
    case "End":
      next = { r: from.r, c: rowLen(from.r) - 1 };
      break;
    default:
      return null;
  }
  next.c = Math.max(0, Math.min(next.c, rowLen(next.r) - 1));
  return next.r === from.r && next.c === from.c ? null : next;
}
