"use client";

import { useCallback, useEffect, useState } from "react";

import { friendlyError } from "./messages";

interface State<T> {
  source: unknown; // the fetcher this result belongs to
  data: T | null;
  error: string | null;
}

/**
 * Load something when a component appears, and again when `fetcher` changes or
 * `reload()` is called. `fetcher` must be stable (wrap it in useCallback).
 *
 * Results are tagged with the fetcher that produced them, so after the fetcher
 * changes (say, another tab) the old rows are never shown under the new label:
 * `data` is null until the new answer arrives. A reload keeps the old data on
 * screen while it refreshes. Stale answers from a superseded request are dropped.
 */
export function useLoad<T>(fetcher: (signal: AbortSignal) => Promise<T>) {
  const [state, setState] = useState<State<T>>({ source: null, data: null, error: null });
  const [tick, setTick] = useState(0);

  useEffect(() => {
    const ctrl = new AbortController();
    fetcher(ctrl.signal).then(
      (data) => {
        if (!ctrl.signal.aborted) setState({ source: fetcher, data, error: null });
      },
      (e) => {
        if (!ctrl.signal.aborted) setState((s) => ({ source: fetcher, data: s.source === fetcher ? s.data : null, error: friendlyError(e) }));
      },
    );
    return () => ctrl.abort();
  }, [fetcher, tick]);

  const reload = useCallback(() => setTick((t) => t + 1), []);
  const current = state.source === fetcher;
  return { data: current ? state.data : null, error: current ? state.error : null, reload };
}
