import type { LayoutRow } from "./types";

// Pure helpers for the partner screens. They mirror the backend's rules so a
// mistake is caught while typing, but the server stays the authority: it
// re-validates everything, and these checks are only a convenience.

// ---- Money ------------------------------------------------------------------

export const MAX_PRICE_PAISE = 10_000_000; // Rs 1,00,000, same cap as the catalog service

/**
 * "450" / "450.5" / "1,200.00" -> integer paise, or null if it is not a valid
 * price. Done on the digits, never with floating point (0.1 + 0.2 style errors).
 */
export function parseRupees(input: string): number | null {
  const s = input.replace(/^\s*₹?\s*/, "").replace(/,/g, "").trim();
  const m = /^(\d{1,7})(?:\.(\d{1,2}))?$/.exec(s);
  if (!m) return null;
  const paise = Number(m[1]) * 100 + Number((m[2] ?? "").padEnd(2, "0") || 0);
  return paise > 0 && paise <= MAX_PRICE_PAISE ? paise : null;
}

// ---- Time -------------------------------------------------------------------

const IST_OFFSET_MIN = 5 * 60 + 30; // India has no DST

/**
 * A date and time typed by a partner ("2026-11-24", "18:30") are India time.
 * Returns the UTC instant as ISO 8601, or null if either part is not real
 * (so 2026-02-30 is rejected instead of silently rolling into March).
 */
export function istToIso(date: string, time: string): string | null {
  const d = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  const t = /^(\d{2}):(\d{2})$/.exec(time);
  if (!d || !t) return null;
  const [y, mo, da, h, mi] = [d[1], d[2], d[3], t[1], t[2]].map(Number);
  const probe = new Date(Date.UTC(y, mo - 1, da, h, mi));
  if (
    probe.getUTCFullYear() !== y || probe.getUTCMonth() !== mo - 1 || probe.getUTCDate() !== da ||
    probe.getUTCHours() !== h || probe.getUTCMinutes() !== mi
  ) {
    return null;
  }
  return new Date(probe.getTime() - IST_OFFSET_MIN * 60_000).toISOString();
}

// ---- Screen layout ----------------------------------------------------------

export const MAX_ROWS = 60;
export const MAX_PER_ROW = 80;
export const MAX_CAPACITY = 3000;

const ROW_LABEL = /^[A-Z]{1,2}$/;
const TIER_NAME = /^[a-z][a-z0-9_]{0,29}$/;

/** A, B, ... Z, AA, AB, ... ZZ: the labels the backend accepts, in order. */
export function rowLabelAt(index: number): string | null {
  if (index < 0 || index >= 26 + 26 * 26) return null;
  const letter = (n: number) => String.fromCharCode(65 + n);
  return index < 26 ? letter(index) : letter(Math.floor((index - 26) / 26)) + letter((index - 26) % 26);
}

function indexOfLabel(label: string): number {
  if (!ROW_LABEL.test(label)) return -1;
  const v = (c: string) => c.charCodeAt(0) - 65;
  return label.length === 1 ? v(label) : 26 + v(label[0]) * 26 + v(label[1]);
}

/** Append `count` rows after the last label in use, all with the same size and tier. */
export function addRows(rows: LayoutRow[], count: number, seats: number, tier: string): LayoutRow[] {
  const last = rows.reduce((m, r) => Math.max(m, indexOfLabel(r.row)), -1);
  const next = [...rows];
  for (let i = 1; i <= count; i++) {
    const label = rowLabelAt(last + i);
    if (!label) break; // out of labels: validateLayout reports the real problem
    next.push({ row: label, seats, tier });
  }
  return next;
}

export function layoutCapacity(rows: readonly LayoutRow[]): number {
  return rows.reduce((n, r) => n + (Number.isFinite(r.seats) ? r.seats : 0), 0);
}

/** Distinct tiers in first-use order: the price inputs a show needs. */
export function layoutTiers(rows: readonly LayoutRow[]): string[] {
  return [...new Set(rows.map((r) => r.tier))];
}

/** First problem with the layout in words, or null if the server would accept it. */
export function validateLayout(rows: readonly LayoutRow[]): string | null {
  if (rows.length === 0) return "Add at least one row.";
  if (rows.length > MAX_ROWS) return `A screen can have at most ${MAX_ROWS} rows.`;
  const seen = new Set<string>();
  for (const r of rows) {
    if (!ROW_LABEL.test(r.row)) return `Row "${r.row}": use one or two capital letters.`;
    if (seen.has(r.row)) return `Row ${r.row} appears twice.`;
    seen.add(r.row);
    if (!Number.isInteger(r.seats) || r.seats < 1 || r.seats > MAX_PER_ROW) {
      return `Row ${r.row}: seats must be a whole number from 1 to ${MAX_PER_ROW}.`;
    }
    if (!TIER_NAME.test(r.tier)) return `Row ${r.row}: tier must be lowercase letters, digits or _ (like "gold" or "prime").`;
  }
  const cap = layoutCapacity(rows);
  if (cap > MAX_CAPACITY) return `That is ${cap} seats; the limit is ${MAX_CAPACITY}.`;
  return null;
}

// ---- Show form --------------------------------------------------------------

export const FORMATS = ["standard", "2d", "3d", "imax", "4dx"] as const;

export interface ShowForm {
  date: string;
  time: string;
  language: string;
  format: string;
  prices: Record<string, string>; // tier -> what was typed
}

/** Either the request body, or a map of field -> message for inline errors. */
export function buildShowRequest(
  screenId: string,
  form: ShowForm,
  tiers: readonly string[],
  nowMs: number,
): { ok: true; body: { screen_id: string; starts_at: string; language: string; format: string; prices: Record<string, number> } } | { ok: false; errors: Record<string, string> } {
  const errors: Record<string, string> = {};
  const startsAt = istToIso(form.date, form.time);
  if (!startsAt) errors.when = "Pick a valid date and time.";
  else if (Date.parse(startsAt) <= nowMs) errors.when = "The show must start in the future.";
  if (!form.language.trim()) errors.language = "Language is required.";
  const prices: Record<string, number> = {};
  for (const tier of tiers) {
    const p = parseRupees(form.prices[tier] ?? "");
    if (p === null) errors[`price:${tier}`] = "Enter a price in rupees, like 350 or 349.50.";
    else prices[tier] = p;
  }
  if (Object.keys(errors).length > 0 || !startsAt) return { ok: false, errors };
  return { ok: true, body: { screen_id: screenId, starts_at: startsAt, language: form.language.trim(), format: form.format, prices } };
}

// ---- Presentation helpers -----------------------------------------------------

/** A colour per tier, by first use in the layout, so a tier looks the same everywhere. */
const TIER_DOTS = ["bg-rose-500", "bg-amber-500", "bg-sky-500", "bg-emerald-500", "bg-violet-500", "bg-fuchsia-500"] as const;
export function tierDot(tiers: readonly string[], tier: string): string {
  const i = tiers.indexOf(tier);
  return TIER_DOTS[(i < 0 ? 0 : i) % TIER_DOTS.length];
}

export interface Preset {
  id: string;
  label: string;
  hint: string;
  rows: LayoutRow[];
}

function block(from: number, count: number, seats: number, tier: string): LayoutRow[] {
  return Array.from({ length: count }, (_, i) => ({ row: rowLabelAt(from + i)!, seats, tier }));
}

/** Starting points: most screens are one of these with small edits. */
export const PRESETS: Preset[] = [
  { id: "small", label: "Small hall", hint: "8 rows x 12, one price", rows: block(0, 8, 12, "standard") },
  { id: "multiplex", label: "Multiplex screen", hint: "2 premium rows + 8 regular rows", rows: [...block(0, 2, 10, "recliner"), ...block(2, 8, 16, "prime")] },
  { id: "arena", label: "Arena / hall", hint: "3 tiers, 20 rows", rows: [...block(0, 4, 20, "vip"), ...block(4, 8, 24, "gold"), ...block(12, 8, 28, "general")] },
];

/** "gold ₹500, silver ₹250" */
export function describePrices(prices: Record<string, number>, format: (paise: number) => string): string {
  return Object.entries(prices)
    .sort((a, b) => b[1] - a[1])
    .map(([tier, p]) => `${tier} ${format(p)}`)
    .join(" · ");
}
