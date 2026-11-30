"use client";

import { useRouter } from "next/navigation";
import { useEffect, useMemo, useState } from "react";

import { CommandDialog, type CommandGroup } from "@/components/wensity/command";

export interface SearchEntry {
  id: string;
  label: string;
  description: string;
  href: string;
}

/** Search events and cities from anywhere: a button in the header, or Ctrl/Cmd K. */
export function SearchDialog({ events, cities }: { events: SearchEntry[]; cities: SearchEntry[] }) {
  const router = useRouter();
  const [open, setOpen] = useState(false);

  // Ctrl K on Windows and Linux, Cmd K on a Mac. (The dialog's own shortcut prop takes only one.)
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key.toLowerCase() !== "k" || !(e.metaKey || e.ctrlKey)) return;
      e.preventDefault();
      setOpen((o) => !o);
    }
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  const groups = useMemo<CommandGroup[]>(() => {
    const toGroup = (heading: string, entries: SearchEntry[]): CommandGroup => ({
      heading,
      items: entries.map((e) => ({ id: e.id, label: e.label, description: e.description, onSelect: () => router.push(e.href) })),
    });
    return [toGroup("Events", events), toGroup("Cities", cities)].filter((g) => g.items.length > 0);
  }, [events, cities, router]);

  return (
    <CommandDialog
      groups={groups}
      open={open}
      onOpenChange={setOpen}
      placeholder="Search events and cities"
      emptyMessage="Nothing matches that."
      trigger={<SearchButton />}
    />
  );
}

function SearchButton(props: React.ComponentPropsWithRef<"button">) {
  return (
    <button
      type="button"
      {...props}
      className="flex h-10 items-center gap-2.5 rounded-full bg-muted px-3.5 text-sm text-muted-foreground transition-colors hover:text-foreground md:w-64"
    >
      <svg aria-hidden="true" viewBox="0 0 24 24" className="size-4 shrink-0" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round">
        <circle cx="11" cy="11" r="7" />
        <path d="m20 20-3.5-3.5" />
      </svg>
      <span className="sr-only md:not-sr-only">Search events and cities</span>
    </button>
  );
}
