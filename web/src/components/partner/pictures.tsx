"use client";

import { useCallback, useState } from "react";

import { ErrorNote, ReviewChip, Skeleton, btn } from "@/components/partner/ui";
import { ACCEPTED_TYPES, PictureError, deleteImage, imageKinds, listMyImages, uploadImage, type KindRule } from "@/lib/images";
import { friendlyError } from "@/lib/messages";
import type { EventImage } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

const explain = (e: unknown) => (e instanceof PictureError ? e.message : friendlyError(e));

/** An event's posters, banners and photos, for the person who manages it. */
export function Pictures({ eventId }: { eventId: string }) {
  const fetcher = useCallback((signal: AbortSignal) => listMyImages(eventId, signal), [eventId]);
  const { data, error, reload } = useLoad(fetcher);

  return (
    <section aria-label="Pictures" className="space-y-5">
      <div>
        <h2 className="text-2xl font-bold">Pictures</h2>
        <p className="mt-1 text-sm text-muted-foreground">Our team checks new pictures before customers see them. JPEG, PNG or WebP.</p>
      </div>
      <ErrorNote>{error}</ErrorNote>
      {!data && !error && <Skeleton rows={2} />}
      {data && imageKinds.map((rule) => <Kind key={rule.value} eventId={eventId} rule={rule} images={data.filter((i) => i.kind === rule.value)} reload={reload} />)}
    </section>
  );
}

function Kind({ eventId, rule, images, reload }: { eventId: string; rule: KindRule; images: EventImage[]; reload: () => void }) {
  const [progress, setProgress] = useState<string | null>(null);
  const [problems, setProblems] = useState<string[]>([]);
  const free = rule.max - images.length;

  async function add(files: File[]) {
    const failed: string[] = [];
    setProblems([]);
    const chosen = files.slice(0, free);
    if (files.length > free) failed.push(`Only ${free} more can be added. The others were left out.`);
    // One at a time: kinder to a slow connection, and the progress line stays truthful.
    for (const [n, file] of chosen.entries()) {
      setProgress(`Uploading ${n + 1} of ${chosen.length}…`);
      try {
        await uploadImage(eventId, rule.value, file);
      } catch (e) {
        failed.push(`${file.name}: ${explain(e)}`);
      }
      reload();
    }
    setProblems(failed);
    setProgress(null);
  }

  const inputId = `add-${rule.value}`;
  return (
    <div className="space-y-3 rounded-2xl border border-border p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="font-display text-lg font-bold">
            {rule.label} <span className="text-sm font-medium text-muted-foreground">{images.length} of {rule.max}</span>
          </h3>
          <p className="text-sm text-muted-foreground">{rule.hint}</p>
        </div>
        {/* The real file input stays in the page for keyboards and screen readers. */}
        <label htmlFor={inputId} className={`${btn.secondary} cursor-pointer focus-within:ring-4 focus-within:ring-rose-600/15 ${progress || free <= 0 ? "pointer-events-none opacity-50" : "hover:border-foreground"}`}>
          {progress ?? `Add ${rule.value === "gallery" ? "photos" : rule.label.toLowerCase()}`}
          <input
            id={inputId}
            type="file"
            className="sr-only"
            accept={ACCEPTED_TYPES.join(",")}
            multiple={rule.max - images.length > 1}
            disabled={progress !== null || free <= 0}
            onChange={(e) => {
              const files = Array.from(e.target.files ?? []);
              e.target.value = ""; // choosing the same file again must fire again
              if (files.length > 0) void add(files);
            }}
          />
        </label>
      </div>
      {problems.length > 0 && (
        <ErrorNote>
          {problems.map((p) => (
            <span key={p} className="block">
              {p}
            </span>
          ))}
        </ErrorNote>
      )}
      {images.length > 0 && (
        <ul className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
          {images.map((image) => (
            <Tile key={image.id} eventId={eventId} image={image} label={rule.label} reload={reload} />
          ))}
        </ul>
      )}
    </div>
  );
}

function Tile({ eventId, image, label, reload }: { eventId: string; image: EventImage; label: string; reload: () => void }) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function remove() {
    setBusy(true);
    setError(null);
    try {
      await deleteImage(eventId, image.id);
      reload();
    } catch (e) {
      setError(explain(e));
      setBusy(false);
    }
  }

  return (
    <li className="space-y-2">
      <div className="grid aspect-[4/3] place-items-center overflow-hidden rounded-xl bg-muted">
        {image.thumb_url ? (
          // eslint-disable-next-line @next/next/no-img-element -- already resized, served by storage
          <img src={image.thumb_url} alt={`${label} picture`} loading="lazy" className="size-full object-contain" />
        ) : (
          <p className="px-3 text-center text-xs text-muted-foreground">Upload not finished</p>
        )}
      </div>
      <div className="flex flex-wrap items-center justify-between gap-1">
        {image.state === "ready" ? <ReviewChip status={image.review} /> : <span />}
        {asking ? (
          <span className="flex gap-1">
            <button type="button" className={`${btn.ghost} text-rose-700`} disabled={busy} onClick={remove}>
              {busy ? "Deleting…" : "Confirm delete"}
            </button>
            <button type="button" className={btn.ghost} disabled={busy} onClick={() => setAsking(false)}>
              Keep
            </button>
          </span>
        ) : (
          <button type="button" className={btn.ghost} onClick={() => setAsking(true)}>
            Delete
          </button>
        )}
      </div>
      {image.review_note && image.review === "rejected" && <p className="text-xs text-muted-foreground">Reason: {image.review_note}</p>}
      {error && <p className="text-xs text-rose-700">{error}</p>}
    </li>
  );
}
