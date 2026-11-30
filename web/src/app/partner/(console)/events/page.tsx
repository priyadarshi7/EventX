import type { Metadata } from "next";

import { Events } from "@/components/partner/events";

export const metadata: Metadata = { title: "Events", robots: { index: false, follow: false } };

export default function EventsPage() {
  return <Events />;
}
