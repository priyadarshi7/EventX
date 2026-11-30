import { Suspense } from "react";

import { PartnerShell } from "@/components/partner/shell";

// usePathname reads the URL at request time, so the shell sits inside Suspense and the rest stays static.
export default function ConsoleLayout({ children }: { children: React.ReactNode }) {
  return (
    <Suspense fallback={<p className="py-24 text-center text-lg text-muted-foreground">Loading…</p>}>
      <PartnerShell>{children}</PartnerShell>
    </Suspense>
  );
}
