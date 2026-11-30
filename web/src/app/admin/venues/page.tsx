import type { Metadata } from "next";

import { VenueReviews } from "@/components/admin/reviews";

export const metadata: Metadata = { title: "Venue reviews", robots: { index: false, follow: false } };

export default function Page() {
  return <VenueReviews />;
}
