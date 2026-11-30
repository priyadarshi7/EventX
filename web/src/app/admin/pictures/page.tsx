import type { Metadata } from "next";

import { PictureReviews } from "@/components/admin/pictures";

export const metadata: Metadata = { title: "Picture reviews", robots: { index: false, follow: false } };

export default function Page() {
  return <PictureReviews />;
}
