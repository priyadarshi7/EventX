import { Suspense } from "react";

import { AdminShell } from "@/components/admin/admin-ui";

// usePathname reads the URL at request time, so the shell sits inside Suspense.
export default function AdminLayout({ children }: { children: React.ReactNode }) {
  return (
    <Suspense fallback={<p className="py-24 text-center text-lg text-muted-foreground">Loading…</p>}>
      <AdminShell>{children}</AdminShell>
    </Suspense>
  );
}
