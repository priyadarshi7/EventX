// The seats a visitor has picked, remembered per show for the tab's lifetime.
// It survives the trip to /login and back, and an accidental reload.
// It is only a convenience: whatever comes back is re-checked against live
// availability before it is shown as selected.

import { MAX_SEATS } from "./seatmap";
import { readItem, removeItem, writeItem } from "./storage";

const key = (showId: string) => `eventx:selection:${showId}`;
const LABEL = /^[A-Z]{1,2}\d{1,3}$/;

export function saveSelection(showId: string, labels: readonly string[]): void {
  if (labels.length === 0) removeItem(key(showId));
  else writeItem(key(showId), JSON.stringify(labels));
}

export function loadSelection(showId: string): string[] {
  const raw = readItem(key(showId));
  if (!raw) return [];
  try {
    const v: unknown = JSON.parse(raw);
    if (!Array.isArray(v)) return [];
    const labels = v.filter((x): x is string => typeof x === "string" && LABEL.test(x));
    return [...new Set(labels)].slice(0, MAX_SEATS); // storage is user-editable: trust nothing
  } catch {
    return [];
  }
}

export function clearSelection(showId: string): void {
  removeItem(key(showId));
}
