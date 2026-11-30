// Remembers the city the visitor last browsed, so the header can offer a
// one-click way back. It is a tiny external store read with
// useSyncExternalStore: React re-renders the header whenever it changes, even
// though the header (in the layout) is never remounted.
//
// localStorage may be missing or throw (private windows, blocked storage), so
// every access is guarded and the feature simply does nothing when it fails.

const KEY = "eventx:last-city";
const EVENT = "eventx:last-city-change";

export interface LastCity {
  slug: string;
  name: string;
}

let cachedRaw: string | null = null;
let cachedValue: LastCity | null = null;

/** Stable between calls while the stored text is unchanged (required by useSyncExternalStore). */
export function getLastCity(): LastCity | null {
  let raw: string | null = null;
  try {
    raw = localStorage.getItem(KEY);
  } catch {
    return null;
  }
  if (raw === cachedRaw) return cachedValue;
  cachedRaw = raw;
  cachedValue = parse(raw);
  return cachedValue;
}

export function parse(raw: string | null): LastCity | null {
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as Partial<LastCity>;
    return typeof v.slug === "string" && typeof v.name === "string" && /^[a-z0-9-]+$/.test(v.slug)
      ? { slug: v.slug, name: v.name }
      : null;
  } catch {
    return null;
  }
}

export function setLastCity(city: LastCity) {
  try {
    localStorage.setItem(KEY, JSON.stringify(city));
  } catch {
    return;
  }
  window.dispatchEvent(new Event(EVENT));
}

export function subscribeLastCity(onChange: () => void) {
  window.addEventListener(EVENT, onChange);
  window.addEventListener("storage", onChange); // another tab changed it
  return () => {
    window.removeEventListener(EVENT, onChange);
    window.removeEventListener("storage", onChange);
  };
}
