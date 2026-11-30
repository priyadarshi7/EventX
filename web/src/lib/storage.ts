// sessionStorage that never throws. It can be missing (server render) or
// blocked (private windows, strict privacy settings). ONLY then a per-tab
// in-memory map takes over, so features keep working for the life of the page
// and simply do not survive a reload.
//
// The memory map is a fallback, not a mirror: while sessionStorage works it is
// the single source of truth, so the two can never disagree.

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

const memory = new Map<string, string>();

function session(): Store | null {
  try {
    return typeof sessionStorage === "undefined" ? null : sessionStorage;
  } catch {
    return null; // merely touching the property throws when storage is blocked
  }
}

export function readItem(key: string): string | null {
  const store = session();
  if (store) {
    try {
      return store.getItem(key);
    } catch {
      /* blocked after all: use memory */
    }
  }
  return memory.get(key) ?? null;
}

export function writeItem(key: string, value: string): void {
  const store = session();
  if (store) {
    try {
      store.setItem(key, value);
      return;
    } catch {
      /* quota or blocked: use memory */
    }
  }
  memory.set(key, value);
}

export function removeItem(key: string): void {
  memory.delete(key);
  try {
    session()?.removeItem(key);
  } catch {
    /* ignore */
  }
}
