import type { Metadata } from "next";

import { AdminApplications } from "@/components/admin-applications";

export const metadata: Metadata = { title: "Partner applications", robots: { index: false, follow: false } };

export default function AdminApplicationsPage() {
  return <AdminApplications />;
}
