"use client";

import { useEffect } from "react";

import { setLastCity } from "@/lib/last-city";

/** Renders nothing; records the city so the header can link back to it. */
export function RememberCity({ slug, name }: { slug: string; name: string }) {
  useEffect(() => {
    setLastCity({ slug, name });
  }, [slug, name]);
  return null;
}
