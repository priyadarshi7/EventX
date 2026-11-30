import type { Metadata } from "next";

import { EventReviews } from "@/components/admin/reviews";

export const metadata: Metadata = { title: "Event reviews", robots: { index: false, follow: false } };

export default function Page() {
  return <EventReviews />;
}
