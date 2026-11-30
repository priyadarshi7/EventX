"use client";

// Shown when a Server Component throws (for example the catalog service is
// down). The message is deliberately generic: the real error is only in the
// server log, never in the page.
export default function ErrorPage({ reset }: { error: Error & { digest?: string }; reset: () => void }) {
  return (
    <div className="mx-auto max-w-2xl space-y-6 py-24 text-center">
      <h1 className="text-[clamp(3rem,8vw,6rem)] font-bold leading-[0.92]">Something went wrong</h1>
      <p className="text-xl text-muted-foreground">We could not load this page. Please try again in a moment.</p>
      <button onClick={reset} className="rounded-full bg-rose-600 px-8 py-4 font-bold text-white shadow-lg shadow-rose-600/30 transition hover:-translate-y-0.5 hover:bg-rose-700">
        Try again
      </button>
    </div>
  );
}
