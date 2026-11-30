import type { Metadata } from "next";

import { GoogleReturn } from "@/components/google-return";

export const metadata: Metadata = { title: "Signing you in" };

/** Where auth lands the browser after Google, with the session cookie already set. */
export default function GoogleCallbackPage() {
  return <GoogleReturn />;
}
