"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { request } from "@/lib/api";
import { friendlyError } from "@/lib/messages";
import type { Role } from "@/lib/types";

const ROLE: Record<Role, string> = { user: "Member", partner: "Partner", admin: "Admin" };

interface Me {
  id: string;
  role: string;
  expires_at: string;
}

export default function AccountPage() {
  const { status, user, logout } = useAuth();
  const router = useRouter();
  const [me, setMe] = useState<Me | null>(null);
  const [error, setError] = useState<string | null>(null);

  // Guard: signed-out visitors go to the login page. (This is convenience, not
  // security: the backend checks the token on every request regardless.)
  useEffect(() => {
    if (status === "anonymous") router.replace("/login");
  }, [status, router]);

  // An authenticated call through the proxy: proves the token, the proxy and
  // the silent refresh all work together.
  useEffect(() => {
    if (status !== "authenticated") return;
    request<Me>("/api/auth/me")
      .then(setMe)
      .catch((e) => setError(friendlyError(e)));
  }, [status]);

  if (status !== "authenticated" || !user) return <p className="py-24 text-center text-lg text-muted-foreground">Loading…</p>;

  const places = [
    { href: "/orders", title: "My bookings", body: "Your tickets, past and coming up.", image: "/art/concert-crowd.jpg" },
    user.role === "user"
      ? { href: "/partner/apply", title: "List your venue or event", body: "Apply to sell tickets on eventX.", image: "/art/theatre.jpg" }
      : { href: "/partner", title: "Partner console", body: "Your venues, events and shows.", image: "/art/theatre.jpg" },
    ...(user.role === "admin" ? [{ href: "/admin/applications", title: "Admin", body: "Applications and reviews.", image: "/art/conference.jpg" }] : []),
  ];

  return (
    <div className="space-y-12 pb-8 pt-4 md:space-y-16">
      <header className="flex flex-wrap items-end justify-between gap-6">
        <div className="min-w-0 space-y-4">
          <p className="text-lg font-semibold text-muted-foreground">Your account</p>
          <h1 className="animate-blur-in break-words text-[clamp(3rem,9vw,7rem)] font-bold leading-[0.92]">Hi, {user.name.split(" ")[0]}.</h1>
          <dl className="flex flex-wrap gap-2 text-sm font-semibold">
            {[
              ["Name", user.name],
              ["Email", user.email],
              ["Role", ROLE[user.role]],
            ].map(([label, value]) => (
              <div key={label} className="flex min-w-0 gap-2 rounded-full bg-muted px-4 py-2">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="break-all">{value}</dd>
              </div>
            ))}
          </dl>
        </div>
        <button type="button" onClick={logout} className="rounded-full border border-border-strong px-8 py-4 font-bold transition hover:border-foreground">
          Sign out
        </button>
      </header>

      <ul className={`grid gap-5 ${places.length > 2 ? "md:grid-cols-3" : "md:grid-cols-2"}`}>
        {places.map((p) => (
          <li key={p.href}>
            <Link href={p.href} className="group relative flex min-h-80 flex-col justify-end overflow-hidden rounded-[2rem] bg-zinc-900 p-7 text-white">
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img src={p.image} alt="" className="absolute inset-0 size-full object-cover transition duration-700 group-hover:scale-110" />
              <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black/90 via-black/40 to-transparent" />
              <span className="font-display relative text-3xl font-bold leading-tight">{p.title}</span>
              <span className="relative text-white/80">{p.body}</span>
            </Link>
          </li>
        ))}
      </ul>

      {/* A developer's check that the token, the proxy and the silent refresh work. Not shown in production. */}
      {process.env.NODE_ENV !== "production" && (
        <details className="rounded-2xl border border-border p-4 text-sm">
          <summary className="cursor-pointer font-semibold">Session check (development only): GET /auth/me</summary>
          <div className="pt-3">
            {error && <p className="text-rose-600">{error}</p>}
            {me ? <pre className="overflow-x-auto text-xs">{JSON.stringify(me, null, 2)}</pre> : !error && <p>Checking…</p>}
          </div>
        </details>
      )}
    </div>
  );
}
