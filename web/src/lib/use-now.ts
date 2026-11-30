"use client";

import { useEffect, useState } from "react";

import { nowMs } from "./clock";

/** The current time, re-read every `intervalMs` while `enabled`. Drives countdowns. */
export function useNow(intervalMs = 1000, enabled = true): number {
  const [now, setNow] = useState(nowMs);
  useEffect(() => {
    if (!enabled) return;
    const t = setInterval(() => setNow(nowMs()), intervalMs);
    return () => clearInterval(t);
  }, [intervalMs, enabled]);
  return now;
}
