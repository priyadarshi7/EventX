"use client";

import { useCallback, useState } from "react";

import { EmptyState, ErrorNote, PageHeader, ReviewChip, Skeleton, btn, input, tabClass, tabList } from "@/components/partner/ui";
import { ApiError } from "@/lib/api";
import { friendlyError } from "@/lib/messages";
import { listImageReviews, reviewImage } from "@/lib/partner-api";
import type { ReviewImage, ReviewStatus } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

const TABS: ReviewStatus[] = ["pending", "approved", "rejected"];

/** New pictures on events that are already live. (Pictures of a new event are approved with it.) */
export function PictureReviews() {
  const [tab, setTab] = useState<ReviewStatus>("pending");
  const fetcher = useCallback((signal: AbortSignal) => listImageReviews(tab, signal), [tab]);
  const { data, error, reload } = useLoad(fetcher);

  return (
    <div>
      <PageHeader title="Picture reviews" subtitle="Pictures added to events that are already on the site. Nobody sees them until you approve." />
      <div role="tablist" aria-label="Status" className={tabList}>
        {TABS.map((t) => (
          <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)} className={tabClass(tab === t)}>
            {t}
          </button>
        ))}
      </div>
      <ErrorNote>{error}</ErrorNote>
      {!data && !error && <Skeleton rows={2} />}
      {data && data.length === 0 && <EmptyState title={tab === "pending" ? "Nothing waiting" : `Nothing ${tab}`} body={tab === "pending" ? "New pictures appear here." : "Decided pictures appear here."} />}
      <ul className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        {data?.map((item) => (
          <Card key={item.id} item={item} onDone={reload} />
        ))}
      </ul>
    </div>
  );
}

function Card({ item, onDone }: { item: ReviewImage; onDone: () => void }) {
  const [rejecting, setRejecting] = useState(false);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function decide(approve: boolean) {
    if (busy) return;
    if (!approve && !note.trim()) return setError("Say why, so the partner knows what to fix.");
    setBusy(true);
    setError(null);
    try {
      await reviewImage(item.id, approve, note);
      onDone();
    } catch (e) {
      if (e instanceof ApiError && e.code === "not_pending") {
        setError("Someone else already decided this. Refreshing.");
        onDone();
      } else setError(friendlyError(e));
      setBusy(false);
    }
  }

  return (
    <li className="space-y-3 rounded-2xl border border-border p-4">
      <a href={item.url ?? undefined} target="_blank" rel="noopener noreferrer" className="block overflow-hidden rounded-xl bg-muted" title="Open full size">
        {/* eslint-disable-next-line @next/next/no-img-element -- already resized, served by storage */}
        <img src={item.thumb_url ?? ""} alt={`${item.kind} for ${item.event_title}`} className="aspect-[4/3] w-full object-contain" />
      </a>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-display truncate font-bold">{item.event_title}</p>
          <p className="text-sm capitalize text-muted-foreground">
            {item.kind} · {item.width} × {item.height}
          </p>
        </div>
        <ReviewChip status={item.review} />
      </div>
      {item.review_note && <p className="text-sm text-muted-foreground">Note: {item.review_note}</p>}
      <ErrorNote>{error}</ErrorNote>
      {item.review === "pending" && (
        <div className="space-y-2">
          {rejecting && (
            <div>
              <label htmlFor={`why-${item.id}`} className="block text-xs text-muted-foreground">
                Reason (the partner sees this)
              </label>
              <input id={`why-${item.id}`} className={input} value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} />
            </div>
          )}
          <div className="flex gap-2">
            {rejecting ? (
              <>
                <button type="button" className={btn.danger} disabled={busy} onClick={() => decide(false)}>
                  Confirm rejection
                </button>
                <button type="button" className={btn.ghost} onClick={() => setRejecting(false)}>
                  Back
                </button>
              </>
            ) : (
              <>
                <button type="button" className={btn.primary} disabled={busy} onClick={() => decide(true)}>
                  Approve
                </button>
                <button type="button" className={btn.secondary} disabled={busy} onClick={() => setRejecting(true)}>
                  Reject
                </button>
              </>
            )}
          </div>
        </div>
      )}
    </li>
  );
}
