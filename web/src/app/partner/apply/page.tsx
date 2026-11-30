import type { Metadata } from "next";

import { PartnerApply } from "@/components/partner-apply";
import { RequireRole } from "@/components/require-role";

export const metadata: Metadata = { title: "Become a partner", robots: { index: false, follow: false } };

export default function ApplyPage() {
  // Every signed-in role may open it: partners and admins get a "you are all set" panel.
  return (
    <RequireRole roles={["user", "partner", "admin"]} returnTo="/partner/apply">
      <PartnerApply />
    </RequireRole>
  );
}
