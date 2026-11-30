import type { Metadata } from "next";

import { Venues } from "@/components/partner/venues";

export const metadata: Metadata = { title: "Venues", robots: { index: false, follow: false } };

export default function VenuesPage() {
  return <Venues />;
}
