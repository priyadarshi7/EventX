import type { Metadata } from "next";

import { Requests } from "@/components/partner/requests";

export const metadata: Metadata = { title: "Requests", robots: { index: false, follow: false } };

export default function RequestsPage() {
  return <Requests />;
}
