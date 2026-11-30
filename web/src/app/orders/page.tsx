import type { Metadata } from "next";

import { MyBookings } from "@/components/my-bookings";
import { RequireRole } from "@/components/require-role";

export const metadata: Metadata = { title: "My bookings", robots: { index: false, follow: false } };

export default function OrdersPage() {
  return (
    <RequireRole roles={["user", "partner", "admin"]} returnTo="/orders">
      <MyBookings />
    </RequireRole>
  );
}
