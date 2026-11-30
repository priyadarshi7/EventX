import { Suspense } from "react";

import { CityEvents } from "@/components/city-events";
import { EventGridSkeleton } from "@/components/skeletons";

type Params = Promise<{ city: string }>;

// The page itself never awaits params: that keeps it part of the static shell.
// Only the child that needs the city waits, behind the skeleton.
export default function CityPage({ params }: { params: Params }) {
  return (
    <Suspense fallback={<EventGridSkeleton />}>
      <Content params={params} />
    </Suspense>
  );
}

async function Content({ params }: { params: Params }) {
  const { city } = await params;
  return <CityEvents citySlug={city} />;
}
