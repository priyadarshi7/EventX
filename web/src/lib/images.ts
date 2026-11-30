// Adding a picture to an event, from the browser.
//
// The file never passes through our servers. The steps:
//   1. shrink it here and re-save it as JPEG (small to send; camera data such as the
//      location is left behind);
//   2. ask catalog for a place: it answers with two short-lived upload links;
//   3. PUT the picture and its thumbnail straight to storage;
//   4. tell catalog, which reads what arrived, checks it and publishes it.

import { request } from "./api";
import type { EventImage, ImageKind } from "./types";

export interface KindRule {
  value: ImageKind;
  label: string;
  hint: string;
  max: number;
  minWidth: number;
  minHeight: number;
}

/** Mirrors the server's rules (catalog images.go), so most refusals happen before uploading. */
export const imageKinds: readonly KindRule[] = [
  { value: "poster", label: "Poster", hint: "Tall, about 4:5. Shown on cards and tickets.", max: 2, minWidth: 400, minHeight: 500 },
  { value: "banner", label: "Banner", hint: "Wide. Shown across the event page.", max: 2, minWidth: 800, minHeight: 300 },
  { value: "gallery", label: "Gallery", hint: "Photos that show what to expect.", max: 8, minWidth: 400, minHeight: 300 },
];

export const ACCEPTED_TYPES = ["image/jpeg", "image/png", "image/webp"];
const MAX_SOURCE_BYTES = 20 * 1024 * 1024;
export const FULL_SIDE = 1600;
export const THUMB_SIDE = 480;
const QUALITY = 0.85;

/** A problem with the chosen file or the transfer, worded for the person who picked it. */
export class PictureError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "PictureError";
  }
}

/** The largest size with the same shape whose longest side is at most `side`. Never enlarges. */
export function fitWithin(width: number, height: number, side: number) {
  const scale = Math.min(1, side / Math.max(width, height));
  return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) };
}

function toJpeg(source: ImageBitmap, size: { width: number; height: number }): Promise<Blob> {
  const canvas = document.createElement("canvas");
  canvas.width = size.width;
  canvas.height = size.height;
  const ctx = canvas.getContext("2d");
  if (!ctx) return Promise.reject(new PictureError("This browser cannot resize pictures."));
  ctx.fillStyle = "#ffffff"; // JPEG has no transparency: without this a see-through PNG turns black
  ctx.fillRect(0, 0, size.width, size.height);
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(source, 0, 0, size.width, size.height);
  return new Promise((resolve, reject) =>
    canvas.toBlob((blob) => (blob ? resolve(blob) : reject(new PictureError("This picture could not be converted."))), "image/jpeg", QUALITY),
  );
}

/** The two files to upload for one chosen picture. */
export async function prepare(file: File, kind: ImageKind): Promise<{ full: Blob; thumb: Blob }> {
  const rule = imageKinds.find((k) => k.value === kind)!;
  if (!ACCEPTED_TYPES.includes(file.type)) throw new PictureError("Use a JPEG, PNG or WebP picture.");
  if (file.size > MAX_SOURCE_BYTES) throw new PictureError("This file is over 20 MB. Choose a smaller one.");
  let bitmap: ImageBitmap;
  try {
    bitmap = await createImageBitmap(file, { imageOrientation: "from-image" }); // respect the camera's rotation
  } catch {
    throw new PictureError("This file could not be read as a picture.");
  }
  try {
    const size = fitWithin(bitmap.width, bitmap.height, FULL_SIDE);
    if (size.width < rule.minWidth || size.height < rule.minHeight) {
      throw new PictureError(`Wrong size for a ${rule.label.toLowerCase()}: it needs at least ${rule.minWidth} × ${rule.minHeight} pixels, and must not be extremely long or tall.`);
    }
    return { full: await toJpeg(bitmap, size), thumb: await toJpeg(bitmap, fitWithin(bitmap.width, bitmap.height, THUMB_SIDE)) };
  } finally {
    bitmap.close();
  }
}

interface UploadLink {
  url: string;
  headers: Record<string, string>;
}

async function put(link: UploadLink, body: Blob) {
  let ok = false;
  try {
    ok = (await fetch(link.url, { method: "PUT", headers: link.headers, body })).ok;
  } catch {
    // offline, or storage refused the cross-origin request
  }
  if (!ok) throw new PictureError("The picture could not be sent to storage. Please try again.");
}

const base = (eventId: string) => `/api/catalog/events/${eventId}/images`;

export const listMyImages = (eventId: string, signal?: AbortSignal) =>
  request<{ items: EventImage[] }>(`${base(eventId)}/mine`, { signal }).then((r) => r.items);

export const deleteImage = (eventId: string, imageId: string) => request<void>(`${base(eventId)}/${imageId}`, { method: "DELETE" });

export async function uploadImage(eventId: string, kind: ImageKind, file: File): Promise<EventImage> {
  const files = await prepare(file, kind); // before reserving: a bad file should not take a place
  const { image, uploads } = await request<{ image: EventImage; uploads: { full: UploadLink; thumb: UploadLink } }>(base(eventId), {
    method: "POST",
    body: { kind },
  });
  try {
    await Promise.all([put(uploads.full, files.full), put(uploads.thumb, files.thumb)]);
    return await request<EventImage>(`${base(eventId)}/${image.id}/complete`, { method: "POST" });
  } catch (e) {
    // Give the place back. If this fails too, the server frees it after an hour.
    await deleteImage(eventId, image.id).catch(() => {});
    throw e;
  }
}
