import Link from "next/link";

import { Marquee } from "@/components/magic/marquee";
import { cityPhoto } from "@/lib/imagery";
import type { CityListing } from "@/lib/now-showing";
import { slugify } from "@/lib/slug";

/** Cities as rows of landmarks drifting past, edge to edge. Hover to pause. */
export function CityMarquee({ cities, rows = 1 }: { cities: readonly CityListing[]; rows?: 1 | 2 }) {
  const split = rows === 2 ? Math.ceil(cities.length / 2) : cities.length;
  const strips = [cities.slice(0, split), cities.slice(split)].filter((strip) => strip.length > 0);

  return (
    <div className="relative left-1/2 w-screen -translate-x-1/2">
      {strips.map((strip, r) => {
        // A short row is repeated until one strip is wider than a screen, so the loop has no gap.
        const copies = Math.ceil(6 / strip.length);
        const filled = Array.from({ length: copies }, () => strip).flat();
        return (
          <Marquee key={r} reverse={r % 2 === 1}>
            {(isCopy) =>
              filled.map(({ city, count }, i) => {
                const repeated = i >= strip.length;
                return (
                  <Link
                    key={`${city.id}-${i}`}
                    href={`/${slugify(city.name)}`}
                    tabIndex={isCopy || repeated ? -1 : undefined}
                    aria-hidden={repeated || undefined}
                    className="group/city relative block h-52 w-72 shrink-0 overflow-hidden rounded-3xl bg-zinc-900 md:h-64 md:w-96"
                  >
                    {/* eslint-disable-next-line @next/next/no-img-element */}
                    <img src={cityPhoto(slugify(city.name))} alt="" loading="lazy" decoding="async" className="size-full object-cover transition-transform duration-700 ease-out group-hover/city:scale-110" />
                    <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black/75 via-black/10 to-transparent" />
                    <span className="absolute inset-x-0 bottom-0 flex items-end justify-between gap-3 p-6 text-white">
                      <span className="font-display text-3xl font-semibold">{city.name}</span>
                      <span className="shrink-0 pb-1 text-sm text-white/85">{count === 0 ? "Nothing yet" : `${count} on sale`}</span>
                    </span>
                  </Link>
                );
              })
            }
          </Marquee>
        );
      })}
    </div>
  );
}
