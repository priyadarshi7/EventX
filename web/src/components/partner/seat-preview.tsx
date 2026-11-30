import { layoutTiers, tierDot } from "@/lib/partner";
import type { LayoutRow } from "@/lib/types";

/**
 * A scaled-down picture of a screen: one strip of dots per row, coloured by price
 * tier. A partner sees the hall they are building instead of reading a table.
 */
export function SeatPreview({ layout, compact = false }: { layout: readonly LayoutRow[]; compact?: boolean }) {
  const tiers = layoutTiers(layout);
  const widest = Math.max(1, ...layout.map((r) => (Number.isFinite(r.seats) ? r.seats : 0)));
  return (
    <figure className="space-y-2" aria-label="Seat layout preview">
      <div className="overflow-x-auto rounded-xl bg-muted px-3 pt-3 pb-2">
        <div className="mx-auto space-y-[3px]" style={{ maxWidth: compact ? 220 : 420 }}>
          {layout.map((r, i) => (
            <div key={`${r.row}-${i}`} className="flex items-center justify-center gap-[2px]" style={{ width: "100%" }}>
              {Array.from({ length: Number.isFinite(r.seats) ? Math.max(0, Math.min(r.seats, 200)) : 0 }, (_, s) => (
                <span
                  key={s}
                  className={`aspect-square rounded-[2px] ${tierDot(tiers, r.tier)}`}
                  style={{ width: `calc((100% - ${widest - 1}*2px) / ${widest})` }}
                />
              ))}
            </div>
          ))}
        </div>
        <div className="mx-auto mt-3 h-1 w-2/3 rounded-full bg-zinc-300" />
        <p className="mt-1 text-center text-[10px] text-muted-foreground">Screen</p>
      </div>
      {tiers.length > 0 && (
        <figcaption className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
          {tiers.map((t) => (
            <span key={t} className="flex items-center gap-1.5">
              <span className={`inline-block size-2.5 rounded-sm ${tierDot(tiers, t)}`} />
              {t} · {layout.filter((r) => r.tier === t).reduce((n, r) => n + (Number.isFinite(r.seats) ? r.seats : 0), 0)}
            </span>
          ))}
        </figcaption>
      )}
    </figure>
  );
}
