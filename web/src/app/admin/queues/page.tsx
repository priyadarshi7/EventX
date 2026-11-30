import type { Metadata } from "next";

import { Queues } from "@/components/admin/queues";

export const metadata: Metadata = { title: "Sale queues", robots: { index: false, follow: false } };

export default function Page() {
  return <Queues />;
}
