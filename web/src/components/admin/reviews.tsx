"use client";

import { useCallback, useState } from "react";

import { EmptyState, ErrorNote, PageHeader, ReviewChip, Skeleton, btn, input, tabClass, tabList } from "@/components/partner/ui";
import { ApiError } from "@/lib/api";
import { formatDuration } from "@/lib/format";
import { listMyImages } from "@/lib/images";
import { friendlyError } from "@/lib/messages";
import { listEventReviews, listPartners, listVenueReviews, reviewEvent, reviewVenue } from "@/lib/partner-api";
import { categoryLabel } from "@/lib/slug";
import type { OwnEvent, PartnerRow, ReviewStatus, ReviewVenue } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

const TABS: ReviewStatus[] = ["pending", "approved", "rejected"];

type Kind = "venues" | "events";

/** Who submitted it: the partner list gives a name and organisation for an account id. */
function useSubmitters() {
  const f = useCallback((s: AbortSignal) => listPartners(s), []);
  const { data } = useLoad(f);
  return (id: string | null): string => {
    if (!id) return "eventX team";
    const p = data?.find((x: PartnerRow) => x.id === id);
    return p ? `${p.name}${p.org_name ? ` · ${p.org_name}` : ""} (${p.email})` : `account ${id.slice(0, 8)}`;
  };
}

export function VenueReviews() {
  return <Queue kind="venues" title="Venue reviews" subtitle="Verify a venue is real and belongs to the partner before it can sell tickets." />;
}
export function EventReviews() {
  return <Queue kind="events" title="Event reviews" subtitle="Check a live event's listing before it is shown to customers." />;
}

function Queue({ kind, title, subtitle }: { kind: Kind; title: string; subtitle: string }) {
  const [tab, setTab] = useState<ReviewStatus>("pending");
  const fetcher = useCallback(
    (signal: AbortSignal): Promise<(ReviewVenue | OwnEvent)[]> => (kind === "venues" ? listVenueReviews(tab, signal) : listEventReviews(tab, signal)),
    [kind, tab],
  );
  const { data, error, reload } = useLoad(fetcher);
  const who = useSubmitters();

  return (
    <div>
      <PageHeader title={title} subtitle={subtitle} />
      <div role="tablist" aria-label="Status" className={tabList}>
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
      {!data && !error && <Skeleton rows={2} />}
      {data && data.length === 0 && <EmptyState title={tab === "pending" ? "Nothing waiting" : `Nothing ${tab}`} body={tab === "pending" ? "New submissions appear here." : "Decided items appear here."} />}
      <ul className="space-y-3">
        {data?.map((item) => (
          <ReviewCard key={item.id} kind={kind} item={item} who={who} onDone={reload} />
        ))}
      </ul>
    </div>
  );
}

function isVenue(item: ReviewVenue | OwnEvent): item is ReviewVenue {
  return "address" in item;
}

function ReviewCard({ kind, item, who, onDone }: { kind: Kind; item: ReviewVenue | OwnEvent; who: (id: string | null) => string; onDone: () => void }) {
  const [rejecting, setRejecting] = useState(false);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState<"approve" | "reject" | null>(null);
  const [error, setError] = useState<string | null>(null);

  // An event waiting for review is decided together with the pictures it arrived with.
  const wantsPictures = kind === "events" && item.status === "pending";
  const picturesOf = useCallback((s: AbortSignal) => (wantsPictures ? listMyImages(item.id, s) : Promise.resolve([])), [wantsPictures, item.id]);
  const pictures = useLoad(picturesOf);
  const shown = (pictures.data ?? []).filter((p) => p.state === "ready" && p.review === "pending");
  // Approving before they have appeared would approve a listing nobody looked at.
  const loadingPictures = wantsPictures && !pictures.data && !pictures.error;

  async function decide(approve: boolean) {
    if (busy) return;
    if (!approve && !note.trim()) return setError("Say why, so the partner knows what to fix.");
    setBusy(approve ? "approve" : "reject");
    setError(null);
    try {
      if (kind === "venues") await reviewVenue(item.id, approve, note);
      else await reviewEvent(item.id, approve, note, shown.map((p) => p.id));
      onDone();
    } catch (e) {
      if (e instanceof ApiError && e.code === "not_pending") {
        setError("Someone else already decided this. Refreshing.");
        onDone();
      } else setError(friendlyError(e));
      setBusy(null);
    }
  }

  const owner = isVenue(item) ? item.partner_id : item.organiser_id;
  return (
    <li className="space-y-3 rounded-2xl border border-border p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-display text-lg font-bold">{isVenue(item) ? item.name : item.title}</p>
          <p className="text-sm text-muted-foreground">
            {isVenue(item) ? `${item.city_name} · ${item.address}` : `${categoryLabel(item.category) ?? item.category} · ${item.language} · ${formatDuration(item.duration_minutes)}`}
          </p>
        </div>
        <ReviewChip status={item.status} />
      </div>
      <p className="text-sm text-muted-foreground">Submitted by {who(owner)}</p>
      {!isVenue(item) && item.description && <p className="text-sm whitespace-pre-wrap">{item.description}</p>}
      {!isVenue(item) && item.poster_url && (
        // eslint-disable-next-line @next/next/no-img-element
        <img src={item.poster_url} alt="Submitted poster" className="h-32 rounded-xl object-cover" />
      )}
      {pictures.error && <p className="text-sm text-rose-700">The pictures could not be loaded: {pictures.error} They will wait under Picture reviews.</p>}
      {shown.length > 0 && (
        <div className="space-y-2">
          <p className="text-sm font-bold">
            {shown.length} {shown.length === 1 ? "picture" : "pictures"}, published when you approve this event
          </p>
          <ul className="flex flex-wrap gap-2">
            {shown.map((p) => (
              <li key={p.id}>
                <a href={p.url ?? undefined} target="_blank" rel="noopener noreferrer" title="Open full size" className="block">
                  {/* eslint-disable-next-line @next/next/no-img-element -- already resized, served by storage */}
                  <img src={p.thumb_url ?? ""} alt={`Submitted ${p.kind}`} className="h-32 rounded-xl object-cover" />
                </a>
                <p className="mt-1 text-center text-xs capitalize text-muted-foreground">{p.kind}</p>
              </li>
            ))}
          </ul>
        </div>
      )}
      {item.review_note && <p className="text-sm text-muted-foreground">Note: {item.review_note}</p>}
      <ErrorNote>{error}</ErrorNote>

      {item.status === "pending" && (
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
            {!rejecting && (
              <button type="button" className={btn.primary} disabled={busy !== null || loadingPictures} onClick={() => decide(true)}>
                {busy === "approve" ? "Approving…" : "Approve"}
              </button>
            )}
            {rejecting ? (
              <>
                <button type="button" className={btn.danger} disabled={busy !== null} onClick={() => decide(false)}>
                  {busy === "reject" ? "Rejecting…" : "Confirm rejection"}
                </button>
                <button type="button" className={btn.ghost} onClick={() => setRejecting(false)}>
                  Back
                </button>
              </>
            ) : (
              <button type="button" className={btn.secondary} disabled={busy !== null} onClick={() => setRejecting(true)}>
                Reject
              </button>
            )}
          </div>
        </div>
      )}
    </li>
  );
}
