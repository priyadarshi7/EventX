"use client";

import { useCallback, useEffect, useState } from "react";

import { EmptyState, ErrorNote, FieldRow, Modal, PageHeader, Skeleton, SuccessNote, btn, input, list } from "@/components/partner/ui";
import { nowMs } from "@/lib/clock";
import { formatShowDate, formatShowTime } from "@/lib/format";
import { listAllEvents } from "@/lib/partner-api";
import { buildSettings, istFields, listQueues, queueError, removeQueue, saveQueue, type FormErrors, type QueueForm, type QueueRow, type SaleState } from "@/lib/queue-admin";
import type { EventSummary } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

export const REFRESH_MS = 5000;
const LOBBY_MS = 60 * 60_000; // the waiting room opens an hour before the sale

const CHIPS: Record<SaleState, [string, string]> = {
  scheduled: ["Scheduled", "bg-muted text-foreground"],
  lobby: ["Waiting room open", "bg-amber-100 text-amber-900"],
  selling: ["Selling", "bg-emerald-100 text-emerald-900"],
  unguarded: ["Not enforced", "bg-rose-600 text-white"],
  stranded: ["Sales stuck", "bg-rose-600 text-white"],
  unknown: ["Closed", "bg-rose-100 text-rose-900"],
};

const when = (iso: string) => `${formatShowDate(iso)}, ${formatShowTime(iso)}`;

function describe(q: QueueRow): string {
  const sale = q.sale_starts_at;
  switch (q.state) {
    case "scheduled":
      return sale ? `Waiting room opens ${when(new Date(Date.parse(sale) - LOBBY_MS).toISOString())} · sale ${when(sale)}` : "";
    case "lobby":
      return sale ? `Sale starts ${when(sale)}` : "";
    case "selling":
      return sale ? `Selling since ${when(sale)}` : "";
    case "unguarded":
      return "Booking is not enforcing this queue: anyone can buy. Save the settings again.";
    case "stranded":
      return "Booking is closed for this event and its queue is gone: nobody can buy. Reopen sales, or set the queue up again.";
    case "unknown":
      return "Booking is closed for this event, and the queue cannot be read.";
  }
}

export function Queues() {
  const queues = useLoad(useCallback((s: AbortSignal) => listQueues(s), []));
  const events = useLoad(useCallback((s: AbortSignal) => listAllEvents(s), []));
  const [editing, setEditing] = useState<QueueRow | "new" | null>(null);
  const [removing, setRemoving] = useState<QueueRow | null>(null);
  const [done, setDone] = useState<string | null>(null);

  // The counts move during a sale: look again while the page is in view.
  const { reload } = queues;
  useEffect(() => {
    const t = setInterval(() => {
      if (document.visibilityState !== "hidden") reload();
    }, REFRESH_MS);
    return () => clearInterval(t);
  }, [reload]);

  const titles = new Map(events.data?.map((e) => [e.id, e.title]));
  const title = (id: string) => titles.get(id) ?? `Event ${id.slice(0, 8)}`;
  const rows = queues.data?.items;
  const missing = queues.data?.unreachable ?? [];

  function finished(message: string) {
    setDone(message);
    setEditing(null);
    setRemoving(null);
    reload();
  }

  return (
    <div>
      <PageHeader
        title="Sale queues"
        subtitle="Put a high-demand event behind a waiting room. A queue covers every show of the event."
        actions={
          <button type="button" className={btn.primary} onClick={() => setEditing("new")}>
            New queue
          </button>
        }
      />
      <div className="space-y-4">
        {done && <SuccessNote>{done}</SuccessNote>}
        <ErrorNote>{queues.error}</ErrorNote>
        {missing.includes("queue") && <ErrorNote>The queues cannot be read right now. Events that booking keeps closed are still listed, and you can reopen them.</ErrorNote>}
        {missing.includes("booking") && <ErrorNote>Booking cannot be reached, so we cannot check that these queues are enforced.</ErrorNote>}
        {!rows && !queues.error && <Skeleton />}
        {rows && rows.length === 0 && missing.length === 0 && <EmptyState title="No queues" body="Every event is sold directly. Add a queue before a sale that will be crowded." />}
        {rows && rows.length > 0 && (
          <ul className={list}>
            {rows.map((q) => {
              const [chip, style] = CHIPS[q.state];
              const broken = q.state === "unguarded" || q.state === "stranded" || q.state === "unknown";
              return (
                <li key={q.event_id} aria-label={title(q.event_id)} className="space-y-4 px-4 py-4">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0">
                      <p className="flex flex-wrap items-center gap-2">
                        <span className="font-display text-xl font-bold">{title(q.event_id)}</span>
                        <span className={`rounded-full px-2.5 py-1 text-xs font-bold ${style}`}>{chip}</span>
                      </p>
                      <p className={`mt-1 text-sm ${broken ? "font-medium text-rose-700" : "text-muted-foreground"}`}>{describe(q)}</p>
                    </div>
                    <div className="flex gap-2">
                      {q.state !== "unknown" && (
                        <button type="button" className={btn.secondary} onClick={() => setEditing(q)}>
                          {q.state === "stranded" ? "Set up again" : "Change"}
                        </button>
                      )}
                      <button type="button" className={btn.danger} onClick={() => setRemoving(q)}>
                        {q.state === "stranded" || q.state === "unknown" ? "Reopen sales" : "Switch off"}
                      </button>
                    </div>
                  </div>
                  {q.state !== "stranded" && q.state !== "unknown" && (
                    <dl className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                      <Figure label="Waiting" value={q.waiting.toLocaleString("en-IN")} />
                      <Figure label="Choosing now" value={q.admitted.toLocaleString("en-IN")} />
                      <Figure label="Let in per minute" value={(q.admit_per_minute ?? 0).toLocaleString("en-IN")} />
                      <Figure label="Turn · tickets" value={`${Math.round((q.window_seconds ?? 0) / 60)} min · ${q.max_tickets}`} />
                    </dl>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </div>

      <Modal open={editing !== null} onClose={() => setEditing(null)} title={editing === "new" ? "New queue" : "Queue settings"}>
        {editing !== null && (
          <SettingsForm
            row={editing === "new" ? null : editing}
            choices={(events.data ?? []).filter((e) => !rows?.some((q) => q.event_id === e.id))}
            title={title}
            onSaved={(id) => finished(`The queue for ${title(id)} is saved.`)}
            onCancel={() => setEditing(null)}
          />
        )}
      </Modal>

      <Modal open={removing !== null} onClose={() => setRemoving(null)} title="Open sales to everyone?">
        {removing && <RemoveForm row={removing} name={title(removing.event_id)} onDone={() => finished(`Sales of ${title(removing.event_id)} are open to everyone.`)} onCancel={() => setRemoving(null)} />}
      </Modal>
    </div>
  );
}

function Figure({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-2xl bg-muted/70 px-3.5 py-2.5">
      <dt className="text-xs font-semibold text-muted-foreground">{label}</dt>
      <dd className="font-display text-2xl font-bold tabular-nums">{value}</dd>
    </div>
  );
}

function SettingsForm({
  row,
  choices,
  title,
  onSaved,
  onCancel,
}: {
  row: QueueRow | null;
  choices: EventSummary[];
  title: (id: string) => string;
  onSaved: (eventId: string) => void;
  onCancel: () => void;
}) {
  const startedAt = row && row.state === "selling" ? row.sale_starts_at : undefined;
  const [eventId, setEventId] = useState(row?.event_id ?? "");
  const [form, setForm] = useState<QueueForm>(() => ({
    ...(row?.sale_starts_at ? istFields(row.sale_starts_at) : { date: "", time: "" }),
    perMinute: String(row?.admit_per_minute ?? 60),
    minutes: String(row?.window_seconds ? Math.round(row.window_seconds / 60) : 4),
    tickets: String(row?.max_tickets ?? 4),
  }));
  const [errors, setErrors] = useState<FormErrors & { event?: string }>({});
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const set = (key: keyof QueueForm) => (e: React.ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [key]: e.target.value }));

  const atOnce = Number(form.perMinute) * Number(form.minutes);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    const built = buildSettings(form, nowMs(), startedAt);
    const found = { ...(built.ok ? {} : built.errors), ...(eventId ? {} : { event: "Choose an event." }) };
    setErrors(found);
    if (!built.ok || !eventId) return;
    setBusy(true);
    setFailure(null);
    try {
      await saveQueue(eventId, built.body);
      onSaved(eventId);
    } catch (err) {
      setFailure(queueError(err, "save"));
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit} noValidate className="space-y-4">
      <ErrorNote>{failure}</ErrorNote>
      {row ? (
        <p className="font-bold">{title(row.event_id)}</p>
      ) : (
        <FieldRow label="Event" htmlFor="q-event" error={errors.event}>
          <select id="q-event" className={input} value={eventId} onChange={(e) => setEventId(e.target.value)}>
            <option value="">Choose an event…</option>
            {choices.map((c) => (
              <option key={c.id} value={c.id}>
                {c.title}
              </option>
            ))}
          </select>
        </FieldRow>
      )}

      {startedAt ? (
        <p className="text-sm text-muted-foreground">The sale started {when(startedAt)}. Its start time can no longer change.</p>
      ) : (
        <div className="grid grid-cols-2 gap-3">
          <FieldRow label="Sale date" htmlFor="q-date" error={errors.when}>
            <input id="q-date" type="date" className={input} value={form.date} onChange={set("date")} />
          </FieldRow>
          <FieldRow label="Sale time" htmlFor="q-time" hint="(India)">
            <input id="q-time" type="time" className={input} value={form.time} onChange={set("time")} />
          </FieldRow>
        </div>
      )}

      <div className="grid grid-cols-3 gap-3">
        <FieldRow label="Per minute" htmlFor="q-rate" error={errors.perMinute}>
          <input id="q-rate" inputMode="numeric" className={input} value={form.perMinute} onChange={set("perMinute")} />
        </FieldRow>
        <FieldRow label="Minutes each" htmlFor="q-minutes" error={errors.minutes}>
          <input id="q-minutes" inputMode="numeric" className={input} value={form.minutes} onChange={set("minutes")} />
        </FieldRow>
        <FieldRow label="Tickets" htmlFor="q-tickets" error={errors.tickets}>
          <input id="q-tickets" inputMode="numeric" className={input} value={form.tickets} onChange={set("tickets")} />
        </FieldRow>
      </div>
      {atOnce > 0 && <p className="text-sm text-muted-foreground">Up to about {atOnce.toLocaleString("en-IN")} buyers choosing seats at the same time.</p>}

      {!startedAt && (
        <p className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900">
          As soon as you save, nobody can see seats for this event without a turn, so <strong>nobody can book it until the sale starts</strong>.
        </p>
      )}
      <div className="flex gap-2">
        <button type="submit" className={btn.primary} disabled={busy}>
          {busy ? "Saving…" : row ? "Save changes" : "Switch queue on"}
        </button>
        <button type="button" className={btn.secondary} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function RemoveForm({ row, name, onDone, onCancel }: { row: QueueRow; name: string; onDone: () => void; onCancel: () => void }) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);

  async function confirm() {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      await removeQueue(row.event_id);
      onDone();
    } catch (e) {
      setFailure(queueError(e, "remove"));
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      <ErrorNote>{failure}</ErrorNote>
      <p className="text-sm text-muted-foreground">
        Anyone will be able to book <strong>{name}</strong> at once.
        {row.waiting > 0 && ` ${row.waiting.toLocaleString("en-IN")} waiting ${row.waiting === 1 ? "buyer loses their place" : "buyers lose their places"}.`}
      </p>
      <div className="flex gap-2">
        <button type="button" className={btn.danger} disabled={busy} onClick={confirm}>
          {busy ? "Opening…" : "Yes, open sales"}
        </button>
        <button type="button" className={btn.secondary} onClick={onCancel}>
          Keep the queue
        </button>
      </div>
    </div>
  );
}
