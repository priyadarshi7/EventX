import type { InputHTMLAttributes } from "react";

/** The look shared by every field on customer-facing forms. */
export const fieldStyle =
  "w-full rounded-2xl border border-transparent bg-muted px-4 text-base outline-none transition hover:border-border-strong focus:border-foreground focus:bg-background focus:ring-4 focus:ring-rose-600/15";

export function Field({ label, id, ...props }: { label: string; id: string } & InputHTMLAttributes<HTMLInputElement>) {
  return (
    <div className="space-y-2">
      <label htmlFor={id} className="block text-sm font-bold">
        {label}
      </label>
      <input
        id={id}
        name={id}
        className={`${fieldStyle} h-14`}
        {...props}
      />
    </div>
  );
}

export function FormError({ message }: { message: string | null }) {
  if (!message) return null;
  return (
    <p role="alert" className="animate-blur-in rounded-2xl bg-rose-50 px-4 py-3 text-sm font-medium text-rose-900">
      {message}
    </p>
  );
}

export function SubmitButton({ pending, children }: { pending: boolean; children: React.ReactNode }) {
  return (
    <button
      type="submit"
      disabled={pending}
      className="group/cta relative w-full overflow-hidden rounded-full bg-rose-600 px-6 py-4 font-bold text-white transition enabled:shadow-lg enabled:shadow-rose-600/35 enabled:hover:-translate-y-0.5 enabled:hover:bg-rose-700 disabled:opacity-60"
    >
      {/* A band of light crosses the button on hover. */}
      <span aria-hidden="true" className="pointer-events-none absolute inset-y-0 -left-1/3 w-1/3 -skew-x-12 bg-white/30 opacity-0 transition-all duration-700 group-enabled/cta:group-hover/cta:left-full group-enabled/cta:group-hover/cta:opacity-100" />
      <span className="relative">{pending ? "Please wait…" : children}</span>
    </button>
  );
}
