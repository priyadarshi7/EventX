"use client";

import { useCallback, useState } from "react";

import { EmptyState, ErrorNote, PageHeader, RequestChip, Skeleton, btn, input, tabClass, tabList } from "@/components/partner/ui";
import { ApiError } from "@/lib/api";
import { formatPrice, formatShowDate, formatShowTime } from "@/lib/format";
import { friendlyError } from "@/lib/messages";
import { describePrices } from "@/lib/partner";
import { cancelRequest, decideRequest, listRequests, type Box } from "@/lib/partner-api";
import type { HostingRequest } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

const COPY: Record<Box, { tab: string; empty: [string, string] }> = {
  incoming: { tab: "Received", empty: ["Nothing to review", "When an organiser asks to host an event at one of your venues, it appears here for your decision."] },
  outgoing: { tab: "Sent", empty: ["No requests sent", "Open one of your events and choose Find a venue to ask a venue to host it."] },
};

export function Requests() {
  const [box, setBox] = useState<Box>("incoming");
  const fetcher = useCallback((signal: AbortSignal) => listRequests(box, undefined, signal), [box]);
  const { data, error, reload } = useLoad(fetcher);

  // Awaiting a reply first: that is the work to do; the rest is history.
  const rows = data && [...data].sort((a, b) => Number(b.status === "pending") - Number(a.status === "pending"));

  return (
    <div>
      <PageHeader title="Requests" subtitle="Organisers ask venues to host their events. Venue owners reply." />
      <div role="tablist" aria-label="Request direction" className={tabList}>
        {(["incoming", "outgoing"] as const).map((b) => (
          <button
            key={b}
            role="tab"
            aria-selected={box === b}
            onClick={() => setBox(b)}
            className={tabClass(box === b)}
          >
            {COPY[b].tab}
          </button>
        ))}
      </div>

      <ErrorNote>{error}</ErrorNote>
      {!rows && !error && <Skeleton />}
      {rows && rows.length === 0 && <EmptyState title={COPY[box].empty[0]} body={COPY[box].empty[1]} />}
      <ul className="space-y-3">
        {rows?.map((r) => (
          <RequestCard key={r.id} r={r} box={box} onChanged={reload} />
        ))}
      </ul>
    </div>
  );
}

function RequestCard({ r, box, onChanged }: { r: HostingRequest; box: Box; onChanged: () => void }) {
  const [declining, setDeclining] = useState(false);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState<"approve" | "decline" | "cancel" | null>(null);
  const [error, setError] = useState<string | null>(null);

  async function run(kind: "approve" | "decline" | "cancel") {
    if (busy) return;
    setBusy(kind);
    setError(null);
    try {
      if (kind === "cancel") await cancelRequest(r.id);
      else await decideRequest(r.id, kind === "approve", note);
      onChanged();
    } catch (e) {
      if (e instanceof ApiError && e.code === "screen_busy") setError("That screen already has a show at that time, so this cannot be approved. Decline it or free the slot first.");
      else if (e instanceof ApiError && (e.code === "already_decided" || e.code === "not_found")) {
        setError("This request has already changed. Refreshing.");
        onChanged();
      } else if (e instanceof ApiError && e.code === "start_passed") setError("The requested start time has passed. Decline it.");
      else setError(friendlyError(e));
    } finally {
      setBusy(null);
    }
  }

  return (
    <li className="space-y-3 rounded-2xl border border-border p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-display truncate text-lg font-bold">{r.event_title}</p>
          <p className="text-sm text-muted-foreground capitalize">{r.event_category}</p>
        </div>
        <RequestChip status={r.status} />
      </div>
      <dl className="grid grid-cols-[5rem_1fr] gap-y-1 text-sm">
        <dt className="text-muted-foreground">Where</dt>
        <dd>
          {r.venue_name} · {r.screen_name}
        </dd>
        <dt className="text-muted-foreground">When</dt>
        <dd>
          {formatShowDate(r.starts_at)}, {formatShowTime(r.starts_at)} · {r.language} · {r.format.toUpperCase()}
        </dd>
        <dt className="text-muted-foreground">Prices</dt>
        <dd>{describePrices(r.prices, formatPrice)}</dd>
      </dl>
      {r.decision_note && <p className="text-sm text-muted-foreground">Reply: {r.decision_note}</p>}
      <ErrorNote>{error}</ErrorNote>

      {r.status === "pending" && box === "incoming" && (
        <div className="space-y-2">
          {declining && (
            <div>
              <label htmlFor={`note-${r.id}`} className="block text-xs text-muted-foreground">
                Reason (optional, the organiser sees it)
              </label>
              <input id={`note-${r.id}`} className={input} value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} />
            </div>
          )}
          <div className="flex gap-2">
            {!declining && (
              <button type="button" className={btn.primary} disabled={busy !== null} onClick={() => run("approve")}>
                {busy === "approve" ? "Approving…" : "Approve and put on sale"}
              </button>
            )}
            {declining ? (
              <>
                <button type="button" className={btn.danger} disabled={busy !== null} onClick={() => run("decline")}>
                  {busy === "decline" ? "Declining…" : "Confirm decline"}
                </button>
                <button type="button" className={btn.ghost} onClick={() => setDeclining(false)}>
                  Back
                </button>
              </>
            ) : (
              <button type="button" className={btn.secondary} disabled={busy !== null} onClick={() => setDeclining(true)}>
                Decline
              </button>
            )}
          </div>
        </div>
      )}
      {r.status === "pending" && box === "outgoing" && (
        <button type="button" className={btn.ghost} disabled={busy !== null} onClick={() => run("cancel")}>
          {busy === "cancel" ? "Withdrawing…" : "Withdraw request"}
        </button>
      )}
    </li>
  );
}
