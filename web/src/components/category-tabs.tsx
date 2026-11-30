"use client";

import Link from "next/link";

import { Tabs, TabsList, TabsTrigger } from "@/components/wensity/tabs";
import { categories } from "@/lib/slug";

/** The categories of one city. Each tab is a real link, so it can be shared and opened in a new tab. */
export function CategoryTabs({ base, active }: { base: string; active?: string }) {
  const tabs = [{ value: "all", label: "All", href: base }, ...categories.map((c) => ({ value: c.value, label: c.label, href: `${base}/${c.value}` }))];

  return (
    <nav aria-label="Categories" className="-mx-5 overflow-x-auto px-5 [scrollbar-width:none]">
      <Tabs variant="underline" size="lg" value={active ?? "all"}>
        <TabsList className="min-w-max">
          {tabs.map((t) => (
            <TabsTrigger key={t.value} value={t.value} nativeButton={false} render={<Link href={t.href} scroll={false} />}>
              {t.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
    </nav>
  );
}
