"use client";

import Link from "next/link";
import { useSyncExternalStore } from "react";

import { AccountMenu, type MenuLink } from "@/components/account-menu";
import { useAuth } from "@/components/auth-provider";
import { Logo } from "@/components/logo";
import { getLastCity, subscribeLastCity } from "@/lib/last-city";
import type { Role } from "@/lib/types";

const link = "shrink-0 whitespace-nowrap text-muted-foreground transition-colors hover:text-foreground";

/** `search` is a slot: it is gathered on the server and handed to this client component. */
export function Header({ search }: { search?: React.ReactNode }) {
  const { status, user, logout } = useAuth();
  // Third argument: what the server renders (no localStorage there), so hydration matches.
  const lastCity = useSyncExternalStore(subscribeLastCity, getLastCity, () => null);

  return (
    <header className="sticky top-0 z-40 border-b border-border bg-background/90 backdrop-blur-md">
      <div className="mx-auto flex h-[4.5rem] max-w-6xl items-center gap-4 px-5">
        <Link href="/" aria-label="eventX" className="shrink-0 text-[26px] leading-none">
          <Logo />
        </Link>
        {lastCity && (
          <Link href={`/${lastCity.slug}`} className="hidden shrink-0 border-l border-border pl-4 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground sm:block">
            {lastCity.name}
          </Link>
        )}

        <div className="ml-auto flex shrink-0 items-center">{search}</div>

        <nav aria-label="Account" className="flex shrink-0 items-center gap-5 text-sm font-medium">
          {status === "loading" && <span className="h-5 w-10 animate-pulse rounded bg-muted lg:w-24" aria-label="Loading account" />}

          {status === "anonymous" && (
            <>
              <Link href="/login" className={link}>
                Sign in
              </Link>
              <Link href="/register" className="shrink-0 whitespace-nowrap rounded-full bg-foreground px-4 py-2.5 text-background transition-opacity hover:opacity-85">
                Sign up
              </Link>
            </>
          )}

          {/* A signed-in account has several places to go: a row on a wide screen, a menu otherwise. */}
          {status === "authenticated" && user && (
            <>
              <div className="hidden items-center gap-5 lg:flex">
                {accountLinks(user.role).map((l) => (
                  <Link key={l.href} href={l.href} className={link}>
                    {l.label}
                  </Link>
                ))}
                <Link href="/account" className="max-w-40 truncate rounded-full bg-muted px-3.5 py-2 transition-colors hover:bg-border">
                  {user.name}
                </Link>
                <button onClick={logout} className={link}>
                  Sign out
                </button>
              </div>
              <AccountMenu
                name={user.name}
                links={[...accountLinks(user.role), { href: "/account", label: "Your account" }, ...(lastCity ? [{ href: `/${lastCity.slug}`, label: `What's on in ${lastCity.name}` }] : [])]}
                onSignOut={logout}
              />
            </>
          )}
        </nav>
      </div>
    </header>
  );
}

/** Where a signed-in person can go, by role. */
function accountLinks(role: Role): MenuLink[] {
  return [
    { href: "/orders", label: "My bookings" },
    ...(role === "user" ? [{ href: "/partner/apply", label: "List your venue or event" }] : []),
    ...(role === "partner" || role === "admin" ? [{ href: "/partner", label: "Partner" }] : []),
    ...(role === "admin" ? [{ href: "/admin/applications", label: "Applications" }] : []),
  ];
}
