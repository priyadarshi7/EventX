import type { Metadata } from "next";

import { Partners } from "@/components/admin/partners";

export const metadata: Metadata = { title: "Partners", robots: { index: false, follow: false } };

export default function Page() {
  return <Partners />;
}
