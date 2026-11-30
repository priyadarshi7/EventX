"use client";

import { useCallback, useState } from "react";

import { StatusBadge } from "@/components/partner-apply";
import { ApiError, request } from "@/lib/api";
import { friendlyError } from "@/lib/messages";
import { useLoad } from "@/lib/use-load";
import { tabClass, tabList, ErrorNote, btn, input } from "@/components/partner/ui";
import type { AdminApplication } from "@/lib/types";

type Tab = "pending" | "approved" | "rejected";
const TABS: Tab[] = ["pending", "approved", "rejected"];

export function AdminApplications() {
  const [tab, setTab] = useState<Tab>("pending");
  const fetcher = useCallback(
    (signal: AbortSignal) =>
      request<{ items: AdminApplication[] }>(`/api/auth/admin/partner-applications?status=${tab}`, { signal }).then((r) => r.items),
    [tab],
  );
  const { data: items, error, reload } = useLoad(fetcher);

  return (
    <div className="space-y-6">
      <h1 className="text-3xl font-bold md:text-4xl">Partner applications</h1>

      <div role="tablist" aria-label="Application status" className={tabList}>
        {TABS.map((t) => (
          <button
            key={t}
            role="tab"
            aria-selected={tab === t}
            onClick={() => setTab(t)}
            className={tabClass(tab === t)}
          >
            {t}
          </button>
        ))}
      </div>

      <ErrorNote>{error}</ErrorNote>
      {!items && !error && <p className="text-muted-foreground">Loading…</p>}
      {items && items.length === 0 && <p className="rounded-2xl bg-muted/60 px-6 py-12 text-center text-muted-foreground">Nothing {tab === "pending" ? "waiting for review" : tab}.</p>}

      <ul className="space-y-3">
        {items?.map((a) => (
          <ApplicationCard key={a.id} app={a} onDecided={reload} />
        ))}
      </ul>
    </div>
  );
}

function ApplicationCard({ app, onDecided }: { app: AdminApplication; onDecided: () => void }) {
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState<"approve" | "reject" | null>(null);
  const [error, setError] = useState<string | null>(null);

  async function decide(approve: boolean) {
    if (busy) return;
    setBusy(approve ? "approve" : "reject");
    setError(null);
    try {
      await request(`/api/auth/admin/partner-applications/${app.id}/decision`, {
        method: "POST",
        body: { approve, note: note.trim() || null },
      });
      onDecided(); // the row leaves this tab
    } catch (e) {
      // Someone else decided first: reload so this card shows the truth.
      if (e instanceof ApiError && e.status === 409) {
        setError("This application was already decided.");
        onDecided();
      } else {
        setError(friendlyError(e));
      }
      setBusy(null);
    }
  }

  return (
    <li className="space-y-3 rounded-2xl border border-border p-5">
      <div className="flex items-start justify-between gap-3">
        <div>
          <p className="font-display text-lg font-bold">{app.org_name}</p>
          <p className="text-sm text-muted-foreground">
            {app.kind === "theatre" ? "Theatre / venue owner" : "Event organiser"} · {app.user_name} · {app.user_email}
          </p>
        </div>
        <StatusBadge status={app.status} />
      </div>
      {app.note && <p className="text-sm whitespace-pre-wrap">{app.note}</p>}
      {app.decision_note && <p className="text-sm text-muted-foreground">Decision note: {app.decision_note}</p>}

      {app.status === "pending" && (
        <div className="space-y-2">
          {error && (
            <p role="alert" className="text-sm font-medium text-rose-700">
              {error}
            </p>
          )}
          <label className="block text-xs text-muted-foreground" htmlFor={`note-${app.id}`}>
            Note to the applicant (optional)
          </label>
          <input
            id={`note-${app.id}`}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            maxLength={500}
            className={input}
          />
          <div className="flex gap-2">
            <button
              type="button"
              disabled={busy !== null}
              onClick={() => decide(true)}
              className={btn.primary}
            >
              {busy === "approve" ? "Approving…" : "Approve"}
            </button>
            <button
              type="button"
              disabled={busy !== null}
              onClick={() => decide(false)}
              className={btn.secondary}
            >
              {busy === "reject" ? "Rejecting…" : "Reject"}
            </button>
          </div>
        </div>
      )}
    </li>
  );
}
