"use client";

import Link from "next/link";
import { useCallback, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { Field, FormError, SubmitButton, fieldStyle } from "@/components/form";
import { ApiError, refreshSession, request } from "@/lib/api";
import { friendlyError } from "@/lib/messages";
import type { PartnerApplication } from "@/lib/types";
import { btn, list } from "@/components/partner/ui";
import { useLoad } from "@/lib/use-load";

const KIND_LABEL = { theatre: "Theatre / venue owner", organiser: "Event organiser" } as const;

/** Server codes that deserve their own words. */
function applyError(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "already_pending") return "You already have an application waiting for review.";
    if (e.code === "not_applicable") return "Your account can already manage events or venues.";
  }
  return friendlyError(e);
}

export function PartnerApply() {
  const { user } = useAuth();
  const fetcher = useCallback(
    (signal: AbortSignal) => request<{ items: PartnerApplication[] }>("/api/auth/partner-applications/mine", { signal }).then((r) => r.items),
    [],
  );
  const { data: apps, error: loadError, reload } = useLoad(fetcher);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [refreshing, setRefreshing] = useState(false);

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setPending(true);
    setError(null);
    try {
      await request("/api/auth/partner-applications", {
        method: "POST",
        body: { org_name: String(form.get("org_name")).trim(), kind: String(form.get("kind")), note: String(form.get("note") ?? "").trim() || null },
      });
      reload();
    } catch (err) {
      setError(applyError(err));
      if (err instanceof ApiError && err.code === "already_pending") reload();
    } finally {
      setPending(false);
    }
  }

  // The role lives in the access token. After approval the token still says
  // "user" until it is refreshed; the refresh reads the new role from the database.
  async function onRefreshAccess() {
    setRefreshing(true);
    await refreshSession();
    setRefreshing(false);
  }

  if (!user) return null;
  if (user.role === "partner" || user.role === "admin") {
    return (
      <div className="mx-auto max-w-xl space-y-6 py-20 text-center">
        <h1 className="text-[clamp(2.5rem,6vw,4.5rem)] font-bold leading-[0.95]">You are all set</h1>
        <p className="text-lg text-muted-foreground">Your account can manage venues and shows.</p>
        <Link href="/partner" className={btn.primary}>
          Open partner dashboard
        </Link>
      </div>
    );
  }

  const latest = apps?.[0]; // newest first
  const hasPending = latest?.status === "pending";
  const approved = latest?.status === "approved";

  return (
    <div className="mx-auto max-w-xl space-y-8 pb-8 pt-6">
      <header className="space-y-3">
        <h1 className="text-[clamp(2.5rem,6vw,4.5rem)] font-bold leading-[0.95]">Become a partner</h1>
        <p className="text-lg text-muted-foreground">
          List your theatre or run live events on eventX. Our team reviews every application.
        </p>
      </header>

      {approved && (
        <div role="status" className="space-y-3 rounded-2xl bg-emerald-50 p-5">
          <p className="font-display text-xl font-bold">Your application was approved</p>
          <p className="text-sm">Refresh your access to start using the partner dashboard.</p>
          <button
            type="button"
            onClick={onRefreshAccess}
            disabled={refreshing}
            className={btn.primary}
          >
            {refreshing ? "Refreshing…" : "Refresh my access"}
          </button>
        </div>
      )}

      {hasPending ? (
        <p role="status" className="rounded-2xl bg-amber-50 p-5">
          <strong>{latest.org_name}</strong> is waiting for review. We will not ask you to apply again.
        </p>
      ) : (
        !approved && (
          <form onSubmit={onSubmit} className="space-y-5">
            <FormError message={error ?? loadError} />
            <Field label="Organisation or venue name" id="org_name" required maxLength={150} />
            <div className="space-y-2">
              <label htmlFor="kind" className="block text-sm font-bold">
                What do you do?
              </label>
              <select
                id="kind"
                name="kind"
                defaultValue="theatre"
                className={`${fieldStyle} h-14`}
              >
                <option value="theatre">{KIND_LABEL.theatre}</option>
                <option value="organiser">{KIND_LABEL.organiser}</option>
              </select>
            </div>
            <div className="space-y-2">
              <label htmlFor="note" className="block text-sm font-bold">
                Anything we should know? <span className="font-normal text-muted-foreground">(optional)</span>
              </label>
              <textarea
                id="note"
                name="note"
                rows={3}
                maxLength={1000}
                className={`${fieldStyle} py-3`}
              />
            </div>
            <SubmitButton pending={pending}>Send application</SubmitButton>
          </form>
        )
      )}

      {apps && apps.length > 0 && (
        <section aria-label="Your applications" className="space-y-2">
          <h2 className="text-xl font-bold">Your applications</h2>
          <ul className={list}>
            {apps.map((a) => (
              <li key={a.id} className="space-y-1 p-4 text-sm">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-bold">{a.org_name}</span>
                  <StatusBadge status={a.status} />
                </div>
                <p className="text-muted-foreground">{KIND_LABEL[a.kind]}</p>
                {a.decision_note && <p className="text-muted-foreground">Reviewer: {a.decision_note}</p>}
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

export function StatusBadge({ status }: { status: PartnerApplication["status"] }) {
  const style = {
    pending: "bg-amber-100 text-amber-900",
    approved: "bg-emerald-100 text-emerald-900",
    rejected: "bg-rose-100 text-rose-900",
  }[status];
  return <span className={`rounded-full px-2.5 py-1 text-xs font-bold capitalize ${style}`}>{status}</span>;
}
