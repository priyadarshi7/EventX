"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect } from "react";

import { useAuth } from "@/components/auth-provider";
import { rememberedNext } from "@/lib/google";

/**
 * The app has just loaded afresh, so the auth provider is already turning the new cookie into an
 * access token. All that is left is to wait for it and go back to where the visitor was.
 */
export function GoogleReturn() {
  const { status } = useAuth();
  const router = useRouter();

  useEffect(() => {
    // replace, so "back" does not return to this page. The stored address is only read, never
    // removed: effects can run twice, and the second run must find the same answer.
    if (status === "authenticated") router.replace(rememberedNext());
  }, [status, router]);

  if (status === "anonymous") {
    return (
      <div className="mx-auto max-w-md space-y-6 py-24 text-center">
        <h1 className="text-4xl font-bold">Sign-in did not finish</h1>
        <p className="text-lg text-muted-foreground">Your browser did not keep the session. Check that cookies are allowed, then try again.</p>
        <Link href="/login" className="inline-block rounded-full bg-rose-600 px-8 py-4 font-bold text-white transition hover:bg-rose-700">
          Back to sign in
        </Link>
      </div>
    );
  }
  return (
    <p role="status" className="py-32 text-center text-lg text-muted-foreground">
      Signing you in…
    </p>
  );
}
