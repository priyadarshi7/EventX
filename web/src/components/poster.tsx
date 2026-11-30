import { ProgressiveImageLoading } from "@/components/wensity/progressive-image-loading";
import { artFor } from "@/lib/art";
import type { EventSummary } from "@/lib/types";

/**
 * An event's picture. It holds its space and develops in once the file arrives.
 *
 * Posters are uploaded to our storage, already resized (lib/images.ts). Events made
 * before uploads existed may still hold a link to any host, so we deliberately do
 * NOT use next/image: its optimiser would fetch that host server-side (SSRF and
 * cost risk). A plain img with no referrer and lazy loading is the safe choice.
 */
export function Poster({
  event,
  ratio = 4 / 5,
  eager = false,
  className,
  imageClassName,
}: {
  event: EventSummary;
  ratio?: number;
  eager?: boolean;
  className?: string;
  imageClassName?: string;
}) {
  return (
    <ProgressiveImageLoading
      src={artFor(event)}
      // A stand-in photo says nothing about the event, so only a real poster is described.
      alt={event.poster_url ? `${event.title} poster` : ""}
      ratio={ratio}
      color="#e7e5e4"
      loading={eager ? "eager" : "lazy"}
      imageProps={{ referrerPolicy: "no-referrer" }}
      className={className}
      imageClassName={imageClassName}
    />
  );
}
