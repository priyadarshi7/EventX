import Link from "next/link";

export default function NotFound() {
  return (
    <div className="mx-auto max-w-2xl space-y-6 py-24 text-center">
      <h1 className="text-[clamp(3rem,8vw,6rem)] font-bold leading-[0.92]">We could not find that page</h1>
      <p className="text-xl text-muted-foreground">The city, event or page you asked for does not exist.</p>
      <Link href="/" className="inline-block rounded-full bg-rose-600 px-8 py-4 font-bold text-white shadow-lg shadow-rose-600/30 transition hover:-translate-y-0.5 hover:bg-rose-700">
        Back to all cities
      </Link>
    </div>
  );
}
