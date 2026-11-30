"use client";

import { useState } from "react";

import { Modal, btn } from "@/components/partner/ui";
import type { PublicImage } from "@/lib/types";

/** Thumbnails that open large. Only the picture being looked at is downloaded in full. */
export function Gallery({ title, photos }: { title: string; photos: PublicImage[] }) {
  const [open, setOpen] = useState<number | null>(null);
  const step = (by: number) => setOpen((i) => (i === null ? i : (i + by + photos.length) % photos.length));

  return (
    <>
      <ul className="grid grid-cols-2 gap-3 md:grid-cols-4 md:gap-5">
        {photos.map((p, i) => (
          <li key={p.id}>
            <button type="button" onClick={() => setOpen(i)} aria-label={`Open photo ${i + 1} of ${photos.length}`} className="block w-full overflow-hidden rounded-3xl bg-muted">
              {/* eslint-disable-next-line @next/next/no-img-element -- already resized, served by storage */}
              <img src={p.thumb_url} alt="" loading="lazy" className="aspect-square w-full object-cover transition duration-500 hover:scale-105" />
            </button>
          </li>
        ))}
      </ul>
      <Modal open={open !== null} onClose={() => setOpen(null)} title={open === null ? "Photo" : `Photo ${open + 1} of ${photos.length}`} wide>
        {open !== null && (
          <div className="space-y-4" onKeyDown={(e) => (e.key === "ArrowRight" ? step(1) : e.key === "ArrowLeft" ? step(-1) : undefined)}>
            {/* eslint-disable-next-line @next/next/no-img-element -- already resized, served by storage */}
            <img src={photos[open].url} alt={`${title}, photo ${open + 1}`} className="max-h-[65vh] w-full rounded-2xl object-contain" />
            {photos.length > 1 && (
              <div className="flex justify-between">
                <button type="button" className={btn.secondary} onClick={() => step(-1)}>
                  ← Previous
                </button>
                <button type="button" className={btn.secondary} onClick={() => step(1)}>
                  Next →
                </button>
              </div>
            )}
          </div>
        )}
      </Modal>
    </>
  );
}
