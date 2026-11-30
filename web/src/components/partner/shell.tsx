"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { useCallback } from "react";

import { RequireRole } from "@/components/require-role";
import { listRequests } from "@/lib/partner-api";
import { useLoad } from "@/lib/use-load";

const NAV = [
  { href: "/partner", label: "Overview", exact: true },
  { href: "/partner/venues", label: "Venues" },
  { href: "/partner/events", label: "Events" },
  { href: "/partner/requests", label: "Requests", badge: true },
] as const;

/** Sign-in + role gate, then the console frame: a sidebar on wide screens, tabs on phones. */
export function PartnerShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  return (
    <RequireRole roles={["partner", "admin"]} returnTo={pathname || "/partner"}>
      <div className="grid grid-cols-[minmax(0,1fr)] gap-8 pb-8 pt-2 md:grid-cols-[13rem_minmax(0,1fr)] md:gap-12">
        <Nav pathname={pathname || ""} />
        <div className="min-w-0">{children}</div>
      </div>
    </RequireRole>
  );
}

function Nav({ pathname }: { pathname: string }) {
  // How many requests wait for this partner's reply: the one number worth a badge.
  const fetcher = useCallback((signal: AbortSignal) => listRequests("incoming", "pending", signal), []);
  const { data } = useLoad(fetcher);
  const waiting = data?.length ?? 0;

  return (
    <nav aria-label="Partner console" className="flex gap-1.5 overflow-x-auto md:sticky md:top-24 md:h-fit md:flex-col md:overflow-visible">
      <p className="font-display hidden px-4 pb-3 text-lg font-bold md:block">Partner console</p>
      {NAV.map((n) => {
        const active = "exact" in n && n.exact ? pathname === n.href : pathname === n.href || pathname.startsWith(n.href + "/");
        return (
          <Link
            key={n.href}
            href={n.href}
            aria-current={active ? "page" : undefined}
            className={`flex shrink-0 items-center justify-between gap-2 whitespace-nowrap rounded-full px-4 py-2.5 text-sm font-bold transition ${active ? "bg-foreground text-background" : "text-muted-foreground hover:bg-muted hover:text-foreground"}`}
          >
            {n.label}
            {"badge" in n && n.badge && waiting > 0 && (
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
