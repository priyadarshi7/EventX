const pulse = "animate-pulse rounded-2xl bg-muted";

function CardRow({ count }: { count: number }) {
  return (
    <div className="grid gap-8 md:grid-cols-2">
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className={`${pulse} aspect-[5/6]`} />
      ))}
    </div>
  );
}

export function HomeSkeleton() {
  return (
    <div className="space-y-10" aria-busy="true" aria-label="Loading what is on">
      <div className={`${pulse} h-14 w-72`} />
      <CardRow count={2} />
    </div>
  );
}

/** The city page: the photo band, then cards. */
export function EventGridSkeleton() {
  return (
    <div className="space-y-14" aria-busy="true" aria-label="Loading events">
      <div className="relative left-1/2 -mt-8 h-[clamp(21rem,58svh,36rem)] w-screen -translate-x-1/2 animate-pulse bg-muted" />
      <CardRow count={2} />
    </div>
  );
}

export function ShowtimesSkeleton() {
  return (
    <div className="space-y-5" aria-busy="true" aria-label="Loading showtimes">
      <div className="flex gap-2">
        {Array.from({ length: 5 }, (_, i) => (
          <div key={i} className={`${pulse} h-14 w-16`} />
        ))}
      </div>
      <div className={`${pulse} h-32 w-full`} />
    </div>
  );
}

export function EventDetailSkeleton() {
  return (
    <div className="grid items-center gap-10 pt-10 md:grid-cols-[minmax(0,24rem)_1fr] md:gap-16" aria-busy="true" aria-label="Loading event">
      <div className={`${pulse} aspect-[4/5]`} />
      <div className="space-y-6">
        <div className={`${pulse} h-8 w-1/2`} />
        <div className={`${pulse} h-24 w-full`} />
        <div className={`${pulse} h-14 w-44`} />
      </div>
    </div>
  );
}

export function OrderSkeleton() {
  return (
    <div className="grid gap-12 pt-8 lg:grid-cols-[1fr_26rem] lg:gap-20" aria-busy="true">
      <p className="sr-only">Loading your booking…</p>
      <div className="space-y-6">
        <div className={`${pulse} h-16 w-3/4`} />
        <div className={`${pulse} h-40 w-full`} />
        <div className={`${pulse} h-16 w-full max-w-md`} />
      </div>
      <div className={`${pulse} mx-auto h-[34rem] w-full max-w-md`} />
    </div>
  );
}

export function ShowPageSkeleton() {
  return (
    <div className="space-y-8" aria-busy="true" aria-label="Loading show">
      <div className={`${pulse} h-36 w-full`} />
      <div className="grid gap-8 lg:grid-cols-[1fr_22rem]">
        <div className={`${pulse} h-[28rem]`} />
        <div className={`${pulse} hidden h-[28rem] lg:block`} />
      </div>
    </div>
  );
}
