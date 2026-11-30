import { Gallery } from "@/components/gallery";
import { SectionTitle } from "@/components/section-title";
import { getEventImages } from "@/lib/catalog";

// Pictures are extras: if they cannot be loaded, the page still sells tickets.
async function load(eventId: string) {
  try {
    return await getEventImages(eventId);
  } catch {
    return [];
  }
}

/** The event's wide picture, if it has one. */
export async function EventBanner({ eventId, title }: { eventId: string; title: string }) {
  const banner = (await load(eventId)).find((i) => i.kind === "banner"); // newest first
  if (!banner) return null;
  return (
    <div className="overflow-hidden rounded-[2rem] bg-muted">
      {/* eslint-disable-next-line @next/next/no-img-element -- already resized, served by storage */}
      <img src={banner.url} alt={`${title} banner`} width={banner.width} height={banner.height} className="aspect-[16/7] w-full object-cover" />
    </div>
  );
}

export async function EventGallery({ eventId, title }: { eventId: string; title: string }) {
  const photos = (await load(eventId)).filter((i) => i.kind === "gallery");
  if (photos.length === 0) return null;
  return (
    <section aria-labelledby="photos-title" className="space-y-8">
      <SectionTitle id="photos-title">Photos</SectionTitle>
      <Gallery title={title} photos={photos} />
    </section>
  );
}
