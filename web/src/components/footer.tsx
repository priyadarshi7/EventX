import Link from "next/link";

const link = "text-muted-foreground transition-colors hover:text-foreground";

export function Footer() {
  return (
    <footer className="mt-28 overflow-hidden border-t border-border">
      <div className="mx-auto flex max-w-6xl flex-wrap items-center justify-between gap-6 px-5 pt-10">
        <p className="font-display text-2xl font-semibold">Find your seat.</p>
        <nav aria-label="Footer" className="flex flex-wrap gap-x-8 gap-y-3 text-sm font-medium">
          <Link href="/" className={link}>
            Home
          </Link>
          <Link href="/orders" className={link}>
            My bookings
          </Link>
          <Link href="/partner/apply" className={link}>
            List your venue or event
          </Link>
        </nav>
      </div>
      {/* The name, as wide as the screen. */}
      <p aria-hidden="true" className="font-display select-none whitespace-nowrap pb-[2vw] pt-6 text-center text-[23vw] font-bold leading-[0.85]">
        event<span className="text-brand">X</span>
      </p>
    </footer>
  );
}
