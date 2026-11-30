"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect } from "react";

import { useAuth } from "@/components/auth-provider";
import { loginUrl } from "@/lib/nav";
import type { Role } from "@/lib/types";

/**
 * Gate a screen by role. This is a courtesy to the visitor (a clear page
 * instead of a wall of failing requests); the real check is the backend's,
 * which rejects every call from a token without the role.
 *
 * The role comes from the access token, so it can be stale: someone approved a
 * minute ago still holds a "user" token until the next refresh. The 403 page
 * says so instead of leaving them guessing.
 */
export function RequireRole({ roles, returnTo, children }: { roles: readonly Role[]; returnTo: string; children: React.ReactNode }) {
  const { status, user } = useAuth();
  const router = useRouter();

  useEffect(() => {
    if (status === "anonymous") router.replace(loginUrl(returnTo));
  }, [status, returnTo, router]);

  if (status === "loading") return <p className="py-24 text-center text-lg text-muted-foreground">Loading…</p>;
  if (status === "anonymous" || !user) return <p className="py-24 text-center text-lg text-muted-foreground">Taking you to sign in…</p>;

  if (!roles.includes(user.role)) {
    return (
      <div role="alert" className="mx-auto max-w-2xl space-y-6 py-20 text-center">
        <h1 className="text-[clamp(2.25rem,5vw,3.75rem)] font-bold leading-tight">You do not have access to this page</h1>
        <p className="text-lg text-muted-foreground">
          {roles.includes("partner")
            ? "This area is for approved theatre and event partners."
            : "This area is for the eventX team."}
        </p>
        {user.role === "user" && roles.includes("partner") && (
          <Link href="/partner/apply" className="inline-block rounded-full bg-rose-600 px-8 py-4 font-bold text-white transition hover:-translate-y-0.5 hover:bg-rose-700">
            Become a partner
          </Link>
        )}
        <p>
          <Link href="/" className="font-semibold underline underline-offset-4 hover:text-rose-600">
            Back to home
          </Link>
        </p>
      </div>
    );
  }
  return <>{children}</>;
}
