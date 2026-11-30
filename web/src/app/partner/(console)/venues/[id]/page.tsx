import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { Suspense } from "react";

import { VenuePage } from "@/components/partner/venue-page";

export const metadata: Metadata = { title: "Manage venue", robots: { index: false, follow: false } };

type Params = Promise<{ id: string }>;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export default function Page({ params }: { params: Params }) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
      <Content params={params} />
    </Suspense>
  );
}

async function Content({ params }: { params: Params }) {
  const { id } = await params;
  if (!UUID.test(id)) notFound();
  return <VenuePage venueId={id} />;
}
