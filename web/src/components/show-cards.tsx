import Link from "next/link";

import { Lift, TiltCard } from "@/components/aceternity/tilt-card";
import { artFor } from "@/lib/art";
import { formatPrice, formatShowDate, formatShowTime } from "@/lib/format";
import { categoryLabel } from "@/lib/slug";
import type { EventSummary, ShowListItem } from "@/lib/types";

export interface ShowCardData {
  event: EventSummary;
  citySlug: string;
  cityName: string;
  next: ShowListItem | undefined;
}

/** Events as tilting cards, in as many columns as there is room and content for. */
export function ShowCards({ cards }: { cards: readonly ShowCardData[] }) {
  const columns = cards.length < 3 ? "md:grid-cols-2" : "sm:grid-cols-2 lg:grid-cols-3";
  return (
    <ul className={`grid gap-8 ${columns}`}>
      {cards.map((card, i) => (
        <li key={card.event.id} className="animate-blur-in" style={{ animationDelay: `${Math.min(i, 8) * 80}ms` }}>
          <ShowCard {...card} />
        </li>
      ))}
    </ul>
  );
}

function ShowCard({ event, citySlug, cityName, next }: ShowCardData) {
  return (
    <TiltCard>
      <Link
        href={`/${citySlug}/events/${event.id}`}
        className="flex h-full flex-col rounded-[2rem] border border-border bg-background p-3 shadow-sm transition-shadow duration-300 [transform-style:preserve-3d] hover:shadow-2xl hover:shadow-black/15"
      >
        <Lift z={55}>
          {/* eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx */}
          <img src={artFor(event)} alt="" loading="lazy" referrerPolicy="no-referrer" className="aspect-[16/11] w-full rounded-[1.4rem] object-cover" />
        </Lift>
        <div className="flex flex-1 flex-col gap-5 p-4 pt-5 [transform-style:preserve-3d]">
          <Lift z={40}>
            <p className="text-sm font-medium text-brand">
              {categoryLabel(event.category) ?? event.category} · {event.language}
            </p>
            <h3 className="mt-1.5 text-3xl font-semibold leading-tight">{event.title}</h3>
            {next && (
              <p className="mt-2 text-muted-foreground">
                {formatShowDate(next.starts_at)}, {formatShowTime(next.starts_at)} · {next.venue_name}, {cityName}
              </p>
            )}
          </Lift>
          <Lift z={65} className="mt-auto flex items-end justify-between gap-4">
            <p className="text-muted-foreground">
              {next && (
                <>
                  from <span className="font-display text-2xl font-semibold text-foreground">{formatPrice(next.min_price_paise)}</span>
                </>
              )}
            </p>
            <span className="rounded-full bg-foreground px-6 py-3 text-sm font-bold text-background transition-colors group-hover/tilt:bg-rose-600">Get seats</span>
          </Lift>
        </div>
      </Link>
    </TiltCard>
  );
}
