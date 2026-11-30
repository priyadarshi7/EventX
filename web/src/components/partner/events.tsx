"use client";

import Link from "next/link";
import { useCallback, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { EmptyState, ErrorNote, FieldRow, Modal, PageHeader, ReviewChip, Skeleton, btn, input, tile } from "@/components/partner/ui";
import { friendlyError } from "@/lib/messages";
import { createEvent, listMyEvents } from "@/lib/partner-api";
import { categories, categoryLabel } from "@/lib/slug";
import { formatDuration } from "@/lib/format";
import { useLoad } from "@/lib/use-load";

export function PosterThumb({ title, url }: { title: string; url: string | null }) {
  // A plain <img>: older events may hold a typed link, which Next's image optimizer would fetch server-side (SSRF).
  // eslint-disable-next-line @next/next/no-img-element
  if (url) return <img src={url} alt="" className="size-16 shrink-0 rounded-xl object-cover" />;
  return <div aria-hidden="true" className="font-display grid size-16 shrink-0 place-items-center rounded-xl bg-foreground text-2xl font-bold text-background">{title.slice(0, 1).toUpperCase()}</div>;
}

export function Events() {
  const fetcher = useCallback((signal: AbortSignal) => listMyEvents(signal), []);
  const { data, error, reload } = useLoad(fetcher);
  const [creating, setCreating] = useState(false);

  return (
    <div>
      <PageHeader
        title="Events"
        subtitle="Concerts, comedy, sports and shows you organise. Create one, then ask a venue to host it."
        actions={
          <button type="button" className={btn.primary} onClick={() => setCreating(true)}>
            Create event
          </button>
        }
      />
      <ErrorNote>{error}</ErrorNote>
      {!data && !error && <Skeleton />}
      {data && data.length === 0 && (
        <EmptyState
          title="No events yet"
          body="Create your first event. Our team reviews it, then you can ask a venue to host it. Theatres that only screen movies do not need this."
          action={
            <button type="button" className={btn.primary} onClick={() => setCreating(true)}>
              Create an event
            </button>
          }
        />
      )}
      <ul className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        {data?.map((e) => (
          <li key={e.id}>
            <Link href={`/partner/events/${e.id}`} className={`${tile} flex h-full gap-4 p-4`}>
              <PosterThumb title={e.title} url={e.poster_url} />
              <div className="min-w-0 flex-1">
                <div className="flex items-start justify-between gap-2">
                  <p className="font-display truncate text-lg font-bold">{e.title}</p>
                  <ReviewChip status={e.status} />
                </div>
                <p className="text-sm text-muted-foreground">
                  {categoryLabel(e.category) ?? e.category} · {e.language} · {formatDuration(e.duration_minutes)}
                </p>
                <p className="mt-2 text-sm font-bold text-rose-600">Manage →</p>
              </div>
            </Link>
          </li>
        ))}
      </ul>

      <Modal open={creating} onClose={() => setCreating(false)} title="Create an event">
        <EventForm
          onDone={() => {
            setCreating(false);
            reload();
          }}
        />
      </Modal>
    </div>
  );
}

function EventForm({ onDone }: { onDone: () => void }) {
  const { user } = useAuth();
  const options = categories.filter((c) => c.value !== "movie" || user?.role === "admin"); // movies are the content team's
  const [f, setF] = useState({ title: "", category: "concert", language: "", minutes: "120", description: "" });
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>) => setF((cur) => ({ ...cur, [k]: e.target.value }));

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    const minutes = Number(f.minutes);
    if (!Number.isInteger(minutes) || minutes < 1 || minutes > 1440) return setError("Duration must be a whole number of minutes (1 to 1440).");
    setPending(true);
    setError(null);
    try {
      await createEvent({
        title: f.title.trim(),
        category: f.category,
        language: f.language.trim(),
        duration_minutes: minutes,
        description: f.description.trim() || null,
      });
      onDone();
    } catch (err) {
      setError(friendlyError(err));
      setPending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <ErrorNote>{error}</ErrorNote>
      <FieldRow label="Title" htmlFor="ev_title">
        <input id="ev_title" className={input} value={f.title} onChange={set("title")} required maxLength={255} />
      </FieldRow>
      <div className="grid grid-cols-2 gap-3">
        <FieldRow label="Category" htmlFor="ev_category">
          <select id="ev_category" className={input} value={f.category} onChange={set("category")}>
            {options.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </select>
        </FieldRow>
        <FieldRow label="Language" htmlFor="ev_language">
          <input id="ev_language" className={input} value={f.language} onChange={set("language")} required maxLength={50} placeholder="English" />
        </FieldRow>
      </div>
      <FieldRow label="Duration" hint="(minutes)" htmlFor="ev_minutes">
        <input id="ev_minutes" className={input} inputMode="numeric" value={f.minutes} onChange={set("minutes")} required />
      </FieldRow>
      <FieldRow label="Description" hint="(optional)" htmlFor="ev_desc">
        <textarea id="ev_desc" className={input} rows={3} value={f.description} onChange={set("description")} maxLength={5000} />
      </FieldRow>
      <p className="text-sm text-muted-foreground">After creating it, open the event to add its poster, banner and photos.</p>
      <button type="submit" disabled={pending} className={`${btn.primary} w-full`}>
        {pending ? "Creating…" : "Create event"}
      </button>
    </form>
  );
}
