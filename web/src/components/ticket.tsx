/** Where and when, as far as the catalog could tell us. */
export interface TicketShow {
  image: string;
  date: string;
  time: string;
  where: string;
  language: string;
}

export type TicketState = "held" | "confirmed" | "cancelled" | "expired";

const STAMP: Record<TicketState, { label: string; style: string }> = {
  held: { label: "Not paid yet", style: "bg-white text-zinc-950" },
  confirmed: { label: "Confirmed", style: "bg-rose-600 text-white" },
  cancelled: { label: "Cancelled", style: "bg-white/20 text-white backdrop-blur" },
  expired: { label: "Released", style: "bg-white/20 text-white backdrop-blur" },
};

/**
 * The booking as an object you own: the event's picture, then the facts you need at the door.
 * A booking that fell through keeps its ticket, drained of colour.
 */
export function Ticket({
  title,
  show,
  seats,
  total,
  bookingId,
  state,
}: {
  title: string;
  show: TicketShow | null; // null while the catalog is still answering
  seats: string;
  total: string;
  bookingId: string;
  state: TicketState;
}) {
  const void_ = state === "cancelled" || state === "expired";

  return (
    <article aria-label="Your ticket" className="overflow-clip rounded-[2rem] border border-border bg-background text-left shadow-2xl shadow-black/15">
      <div className="relative aspect-[16/10] bg-zinc-900 text-white">
        {show && (
          // eslint-disable-next-line @next/next/no-img-element -- partner-supplied hosts: see components/poster.tsx
          <img
            src={show.image}
            alt=""
            referrerPolicy="no-referrer"
            className={`absolute inset-0 size-full object-cover transition duration-700 ${void_ ? "opacity-60 grayscale" : ""}`}
          />
        )}
        <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black/90 via-black/30 to-black/10" />
        <p className={`absolute left-5 top-5 rounded-full px-4 py-1.5 text-xs font-bold shadow-lg ${STAMP[state].style}`}>{STAMP[state].label}</p>
        <h2 className="absolute inset-x-0 bottom-0 p-6 text-3xl font-bold leading-[1.02] md:text-4xl">{title}</h2>
      </div>

      <div className="space-y-6 p-6">
        {show && (
          <dl className="grid grid-cols-2 gap-x-4 gap-y-4">
            <Fact label="Date" value={show.date} />
            <Fact label="Time" value={show.time} />
            <Fact label="Venue" value={show.where} wide />
            <Fact label="Language" value={show.language} wide />
          </dl>
        )}

        <dl>
          <dt className="text-sm text-muted-foreground">Seats</dt>
          <dd data-testid="seats" className={`font-display text-4xl font-bold leading-tight ${void_ ? "text-muted-foreground line-through" : ""}`}>
            {seats}
          </dd>
        </dl>

        <dl className="space-y-3 border-t border-dashed border-border-strong pt-5">
          <div className="flex items-baseline justify-between gap-4">
            <dt className="text-muted-foreground">Total</dt>
            <dd data-testid="total" className="font-display text-2xl font-bold">
              {total}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-muted-foreground">Booking ID</dt>
            <dd className="break-all font-mono text-xs">{bookingId}</dd>
          </div>
        </dl>
      </div>
    </article>
  );
}

function Fact({ label, value, wide }: { label: string; value: string; wide?: boolean }) {
  return (
    <div className={wide ? "col-span-2" : undefined}>
      <dt className="text-sm text-muted-foreground">{label}</dt>
      <dd className="text-lg font-semibold leading-snug">{value}</dd>
    </div>
  );
}
