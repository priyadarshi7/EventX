import type { Metadata } from "next";
import { Suspense } from "react";

import { EventDetail } from "@/components/event-detail";
import { EventDetailSkeleton } from "@/components/skeletons";
import { getEvent } from "@/lib/catalog";

type Params = Promise<{ city: string; id: string }>;

export async function generateMetadata({ params }: { params: Params }): Promise<Metadata> {
  const { id } = await params;
  const event = /^[0-9a-f-]{36}$/i.test(id) ? await getEvent(id) : null;
  return event
    ? { title: event.title, description: event.description ?? `Book tickets for ${event.title}` }
    : { title: "Event not found" };
}

type SearchParams = Promise<Record<string, string | string[] | undefined>>;

export default function EventPage({ params, searchParams }: { params: Params; searchParams: SearchParams }) {
  return (
    <Suspense fallback={<EventDetailSkeleton />}>
      <Content params={params} searchParams={searchParams} />
    </Suspense>
  );
}

async function Content({ params, searchParams }: { params: Params; searchParams: SearchParams }) {
  const { city, id } = await params;
  // searchParams is passed down as a promise and awaited only by <Showtimes>.
  return <EventDetail citySlug={city} eventId={id} searchParams={searchParams} />;
}
