"use client";

import Link from "next/link";
import { useCallback } from "react";

import { useAuth } from "@/components/auth-provider";
import { Card, ErrorNote, PageHeader, Skeleton, btn, list } from "@/components/partner/ui";
import { formatShowDate, formatShowTime } from "@/lib/format";
import { listMyEvents, listMyVenues, listRequests, listScreens, listVenueShows } from "@/lib/partner-api";
import type { VenueShow } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

const MAX_VENUES = 10; // the overview is a summary; the Venues page is the full list

export function Overview() {
  const { user } = useAuth();
  const fetcher = useCallback(async (signal: AbortSignal) => {
    const [venues, events, waiting] = await Promise.all([listMyVenues(signal), listMyEvents(signal), listRequests("incoming", "pending", signal)]);
    const perVenue = await Promise.all(
      venues.slice(0, MAX_VENUES).map(async (v) => ({ screens: await listScreens(v.id, signal), shows: await listVenueShows(v.id, signal) })),
    );
    const upcoming: VenueShow[] = perVenue.flatMap((p) => p.shows).filter((s) => Date.parse(s.starts_at) > Date.now()).sort((a, b) => a.starts_at.localeCompare(b.starts_at));
    return { venues, events, waiting: waiting.length, screens: perVenue.reduce((n, p) => n + p.screens.length, 0), upcoming };
  }, []);
  const { data, error } = useLoad(fetcher);

  const steps = data && [
    { done: data.venues.length > 0, title: "Add your venue", body: "Tell us where you host: name, city and address.", href: "/partner/venues", cta: "Add a venue" },
    { done: data.screens > 0, title: "Build a screen", body: "Lay out rows and seats and set price tiers.", href: data.venues[0] ? `/partner/venues/${data.venues[0].id}` : "/partner/venues", cta: "Build a screen" },
    { done: data.upcoming.length > 0, title: "Schedule a show", body: "Pick a movie, a time and prices. It goes on sale at once.", href: data.venues[0] ? `/partner/venues/${data.venues[0].id}` : "/partner/venues", cta: "Schedule a show" },
  ];
  const onboarding = steps && steps.some((s) => !s.done) && data.events.length === 0;

  return (
    <div className="space-y-8">
      <PageHeader title={`Welcome${user ? `, ${user.name.split(" ")[0]}` : ""}`} subtitle="Everything you list on eventX, in one place." />
      <ErrorNote>{error}</ErrorNote>
      {!data && !error && <Skeleton />}

      {data && (
        <>
          <dl className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <Stat label="Venues" value={data.venues.length} href="/partner/venues" />
            <Stat label="Upcoming shows" value={data.upcoming.length} href={data.venues[0] ? `/partner/venues/${data.venues[0].id}` : "/partner/venues"} />
            <Stat label="Your events" value={data.events.length} href="/partner/events" />
            <Stat label="Requests waiting" value={data.waiting} href="/partner/requests" highlight={data.waiting > 0} />
          </dl>

          {(data.venues.some((v) => v.status === "pending") || data.events.some((e) => e.status === "pending")) && (
            <p role="status" className="rounded-2xl bg-amber-50 px-4 py-3 text-sm">
              Some of your venues or events are waiting for our team to review them. They go public as soon as they are approved.
            </p>
          )}

          {onboarding && steps && (
            <section aria-label="Get started" className="space-y-3">
              <h2 className="text-2xl font-bold">Get started</h2>
              <ol className="grid grid-cols-1 gap-3 md:grid-cols-3">
                {steps.map((s, i) => (
                  <li key={s.title}>
                    <Card className={s.done ? "opacity-60" : ""}>
                      <p className="flex items-center gap-2 text-sm font-bold">
                        <span className={`grid size-6 place-items-center rounded-full text-xs ${s.done ? "bg-emerald-600 text-white" : "bg-foreground text-background"}`}>{s.done ? "✓" : i + 1}</span>
                        {s.title}
                      </p>
                      <p className="mt-2 text-sm text-muted-foreground">{s.body}</p>
                      {!s.done && (
                        <Link href={s.href} className={`${btn.secondary} mt-3`}>
                          {s.cta}
                        </Link>
                      )}
                    </Card>
                  </li>
                ))}
              </ol>
              <p className="text-sm text-muted-foreground">
                Organising your own concert or show instead? Create it under <Link href="/partner/events" className="font-semibold underline underline-offset-4 hover:text-rose-600">Events</Link>, then ask a venue to host it.
              </p>
            </section>
          )}

          <section aria-label="Next shows" className="space-y-3">
            <h2 className="text-2xl font-bold">Coming up</h2>
            {data.upcoming.length === 0 ? (
              <p className="text-sm text-muted-foreground">No upcoming shows yet.</p>
            ) : (
              <ul className={list}>
                {data.upcoming.slice(0, 6).map((s) => (
                  <li key={s.id} className="flex items-center justify-between gap-3 px-4 py-3 text-sm">
                    <div className="min-w-0">
                      <p className="truncate font-bold">{s.event_title}</p>
                      <p className="text-muted-foreground">{s.screen_name}</p>
                    </div>
                    <p className="shrink-0 text-right text-muted-foreground">
                      {formatShowDate(s.starts_at)}
                      <br />
                      {formatShowTime(s.starts_at)}
                    </p>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </>
      )}
    </div>
  );
}

function Stat({ label, value, href, highlight = false }: { label: string; value: number; href: string; highlight?: boolean }) {
  return (
    <Link href={href} className={`rounded-2xl p-5 transition hover:-translate-y-0.5 hover:shadow-lg hover:shadow-black/10 ${highlight ? "bg-rose-600 text-white" : "bg-muted"}`}>
      <dd className="font-display text-4xl font-bold tabular-nums md:text-5xl">{value}</dd>
      <dt className={`text-sm font-semibold ${highlight ? "text-white" : "text-muted-foreground"}`}>{label}</dt>
    </Link>
  );
}
