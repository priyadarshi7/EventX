"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { useCallback, useEffect, useRef } from "react";

import { RequireRole } from "@/components/require-role";
import { listEventReviews, listImageReviews, listVenueReviews } from "@/lib/partner-api";
import { useLoad } from "@/lib/use-load";

const NAV = [
  { href: "/admin/applications", label: "Partner applications" },
  { href: "/admin/venues", label: "Venue reviews", key: "venues" },
  { href: "/admin/events", label: "Event reviews", key: "events" },
  { href: "/admin/pictures", label: "Picture reviews", key: "pictures" },
  { href: "/admin/partners", label: "Partners" },
  { href: "/admin/queues", label: "Sale queues" },
] as const;

/** Admin-only frame: the ops team's queues in one place. */
export function AdminShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname() || "/admin/applications";
  return (
    <RequireRole roles={["admin"]} returnTo={pathname}>
      <div className="grid grid-cols-[minmax(0,1fr)] gap-8 pb-8 pt-2 md:grid-cols-[13rem_minmax(0,1fr)] md:gap-12">
        <Nav pathname={pathname} />
        <div className="min-w-0">{children}</div>
      </div>
    </RequireRole>
  );
}

function Nav({ pathname }: { pathname: string }) {
  // The number of things waiting is the whole point of an ops queue, so show it.
  const venues = useLoad(useCallback((s: AbortSignal) => listVenueReviews("pending", s), []));
  const events = useLoad(useCallback((s: AbortSignal) => listEventReviews("pending", s), []));
  const pictures = useLoad(useCallback((s: AbortSignal) => listImageReviews("pending", s), []));
  const counts: Record<string, number> = { venues: venues.data?.length ?? 0, events: events.data?.length ?? 0, pictures: pictures.data?.length ?? 0 };

  // On a phone the tabs are one scrolling line: bring the current one into view.
  const row = useRef<HTMLElement>(null);
  useEffect(() => {
    const nav = row.current;
    const current = nav?.querySelector<HTMLElement>('[aria-current="page"]');
    if (nav && current) nav.scrollLeft = current.offsetLeft - nav.offsetLeft - (nav.clientWidth - current.offsetWidth) / 2;
  }, [pathname]);

  return (
    <nav ref={row} aria-label="Admin" className="flex gap-1.5 overflow-x-auto md:sticky md:top-24 md:h-fit md:flex-col md:overflow-visible">
      <p className="font-display hidden px-4 pb-3 text-lg font-bold md:block">eventX team</p>
      {NAV.map((n) => {
        const active = pathname === n.href;
        const waiting = "key" in n ? counts[n.key] : 0;
        return (
          <Link
            key={n.href}
            href={n.href}
            aria-current={active ? "page" : undefined}
            className={`flex shrink-0 items-center justify-between gap-2 whitespace-nowrap rounded-full px-4 py-2.5 text-sm font-bold transition ${active ? "bg-foreground text-background" : "text-muted-foreground hover:bg-muted hover:text-foreground"}`}
          >
            {n.label}
            {waiting > 0 && (
              <span aria-label={`${waiting} waiting`} className="rounded-full bg-rose-600 px-1.5 text-xs font-semibold text-white">
                {waiting}
              </span>
            )}
          </Link>
        );
      })}
    </nav>
  );
}
