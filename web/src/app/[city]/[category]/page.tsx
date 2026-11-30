import { Suspense } from "react";

import { CityEvents } from "@/components/city-events";
import { EventGridSkeleton } from "@/components/skeletons";

type Params = Promise<{ city: string; category: string }>;

export default function CityCategoryPage({ params }: { params: Params }) {
  return (
    <Suspense fallback={<EventGridSkeleton />}>
      <Content params={params} />
    </Suspense>
  );
}

async function Content({ params }: { params: Params }) {
  const { city, category } = await params;
  return <CityEvents citySlug={city} category={category} />;
}
