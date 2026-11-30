import type { Metadata } from "next";

import { Overview } from "@/components/partner/overview";

export const metadata: Metadata = { title: "Partner console", robots: { index: false, follow: false } };

export default function PartnerPage() {
  return <Overview />;
}
