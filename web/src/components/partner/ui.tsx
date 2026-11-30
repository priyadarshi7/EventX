"use client";

import { useEffect, useRef } from "react";

// Small building blocks shared by the partner console, so every screen has the
// same look and the same states (empty, error, loading) instead of ad-hoc markup.

const pill = "inline-flex items-center justify-center gap-2 rounded-full px-5 py-2.5 text-sm font-bold transition disabled:cursor-not-allowed disabled:opacity-50";

export const btn = {
  primary: `${pill} bg-rose-600 text-white enabled:hover:-translate-y-0.5 enabled:hover:bg-rose-700 enabled:hover:shadow-lg enabled:hover:shadow-rose-600/30`,
  secondary: `${pill} border border-border-strong bg-background enabled:hover:border-foreground`,
  ghost: "inline-flex items-center gap-1 rounded-full px-3 py-1.5 text-sm font-semibold text-muted-foreground transition hover:bg-muted hover:text-foreground",
  danger: `${pill} border border-rose-200 text-rose-700 enabled:hover:border-rose-600 enabled:hover:bg-rose-50`,
} as const;

export const input =
  "w-full rounded-xl border border-transparent bg-muted px-3.5 py-2.5 text-sm outline-none transition hover:border-border-strong focus:border-foreground focus:bg-background focus:ring-4 focus:ring-rose-600/15";

/** A bordered row list. */
export const list = "divide-y divide-border overflow-hidden rounded-2xl border border-border";
/** A clickable record. */
export const tile = "rounded-2xl border border-border transition hover:-translate-y-0.5 hover:border-foreground hover:shadow-lg hover:shadow-black/5";
/** Section switches: pills, the chosen one in ink. */
export const tabList = "mb-5 flex w-fit max-w-full gap-1 overflow-x-auto rounded-full bg-muted p-1";
export const tabClass = (active: boolean) =>
  `shrink-0 rounded-full px-4 py-2 text-sm font-bold capitalize transition ${active ? "bg-foreground text-background" : "text-muted-foreground hover:text-foreground"}`;
/** A card you pick from several. */
export const choiceClass = (active: boolean) =>
  `w-full rounded-2xl border p-3.5 text-left text-sm transition ${active ? "border-rose-600 bg-rose-50 ring-1 ring-rose-600" : "border-border-strong hover:border-foreground"}`;

export function PageHeader({ title, subtitle, actions }: { title: string; subtitle?: React.ReactNode; actions?: React.ReactNode }) {
  return (
    <div className="mb-7 flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-3xl font-bold leading-tight md:text-4xl">{title}</h1>
        {subtitle && <p className="mt-2 text-muted-foreground">{subtitle}</p>}
      </div>
      {actions && <div className="flex shrink-0 gap-2">{actions}</div>}
    </div>
  );
}

export function Card({ children, className = "" }: { children: React.ReactNode; className?: string }) {
  return <div className={`rounded-2xl border border-border p-4 ${className}`}>{children}</div>;
}

export function EmptyState({ title, body, action }: { title: string; body: string; action?: React.ReactNode }) {
  return (
    <div className="rounded-2xl bg-muted/60 px-6 py-12 text-center">
      <p className="font-display text-xl font-bold">{title}</p>
      <p className="mx-auto mt-2 max-w-sm text-sm text-muted-foreground">{body}</p>
      {action && <div className="mt-4 flex justify-center">{action}</div>}
    </div>
  );
}

export function ErrorNote({ children }: { children: React.ReactNode }) {
  if (!children) return null;
  return (
    <p role="alert" className="rounded-2xl bg-rose-50 px-4 py-3 text-sm font-medium text-rose-900">
      {children}
    </p>
  );
}

export function SuccessNote({ children }: { children: React.ReactNode }) {
  return (
    <p role="status" className="rounded-2xl bg-emerald-50 px-4 py-3 text-sm font-medium text-emerald-900">
      {children}
    </p>
  );
}

const CHIP = {
  pending: "bg-amber-100 text-amber-900",
  approved: "bg-emerald-100 text-emerald-900",
  rejected: "bg-rose-100 text-rose-900",
  cancelled: "bg-muted text-muted-foreground",
} as const;
const CHIP_LABEL = { pending: "Awaiting reply", approved: "Approved", rejected: "Declined", cancelled: "Withdrawn" } as const;

export function RequestChip({ status }: { status: keyof typeof CHIP }) {
  return <span className={`shrink-0 rounded-full px-2.5 py-1 text-xs font-bold ${CHIP[status]}`}>{CHIP_LABEL[status]}</span>;
}

const REVIEW_CHIP = {
  pending: ["In review", CHIP.pending],
  approved: ["Approved", CHIP.approved],
  rejected: ["Rejected", CHIP.rejected],
} as const;

/** Where a venue or event stands with the eventX team. */
export function ReviewChip({ status }: { status: "pending" | "approved" | "rejected" }) {
  const [label, style] = REVIEW_CHIP[status];
  return <span className={`shrink-0 rounded-full px-2.5 py-1 text-xs font-bold ${style}`}>{label}</span>;
}

/** The explanation partners need when something is not live: what it means and what to do. */
export function ReviewNotice({ status, note, what }: { status: "pending" | "approved" | "rejected"; note: string | null; what: "venue" | "event" }) {
  if (status === "approved") return null;
  const pending = status === "pending";
  return (
    <div role="status" className={`rounded-2xl px-4 py-3 text-sm ${pending ? "bg-amber-50" : "bg-rose-50"}`}>
      <p className="font-bold">{pending ? `This ${what} is being reviewed` : `This ${what} was not approved`}</p>
      <p className="mt-0.5 text-muted-foreground">
        {pending
          ? what === "venue"
            ? "Our team verifies every venue before it goes public. You can build screens now; scheduling shows opens once it is approved."
            : "Our team reviews every listing before it goes public. You can ask venues to host it once it is approved."
          : note
            ? `Reason: ${note}`
            : "Please check the details and create it again."}
      </p>
    </div>
  );
}

export function Skeleton({ rows = 3 }: { rows?: number }) {
  return (
    <div className="space-y-3" aria-busy="true" aria-label="Loading">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="h-20 animate-pulse rounded-2xl bg-muted" />
      ))}
    </div>
  );
}

/**
 * A modal dialog on the native <dialog> element: the browser traps focus, closes
 * on Escape and marks the page behind it inert, which hand-rolled overlays get
 * wrong. Children render only while open, so each opening starts with a fresh form.
 */
export function Modal({ open, onClose, title, children, wide = false }: { open: boolean; onClose: () => void; title: string; children: React.ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) {
      if (typeof d.showModal === "function") d.showModal();
      else d.setAttribute("open", ""); // jsdom
    } else if (!open && d.open) {
      if (typeof d.close === "function") d.close();
      else d.removeAttribute("open");
    }
  }, [open]);

  return (
    <dialog
      ref={ref}
      onClose={onClose}
      onClick={(e) => {
        if (e.target === ref.current) onClose(); // a click on the backdrop
      }}
      aria-label={title}
      className={`m-auto max-h-[90vh] w-[calc(100%-2rem)] overflow-hidden rounded-[1.75rem] border border-border bg-background p-0 text-foreground shadow-2xl backdrop:bg-black/60 backdrop:backdrop-blur-sm ${wide ? "max-w-3xl" : "max-w-lg"}`}
    >
      {open && (
        <div className="animate-blur-in max-h-[90vh] overflow-y-auto p-6 md:p-7">
          <div className="mb-4 flex items-start justify-between gap-4">
            <h2 className="text-2xl font-bold">{title}</h2>
            <button type="button" onClick={onClose} aria-label="Close" className={btn.ghost}>
              ✕
            </button>
          </div>
          {children}
        </div>
      )}
    </dialog>
  );
}

/** Label + control + inline error, so every field reads the same. */
export function FieldRow({ label, htmlFor, hint, error, children }: { label: string; htmlFor: string; hint?: string; error?: string; children: React.ReactNode }) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={htmlFor} className="block text-sm font-bold">
        {label}
        {hint && <span className="ml-1 font-normal text-muted-foreground">{hint}</span>}
      </label>
      {children}
      {error && <p className="text-sm text-rose-700">{error}</p>}
    </div>
  );
}
