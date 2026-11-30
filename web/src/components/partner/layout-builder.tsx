"use client";

import { useState } from "react";

import { choiceClass } from "@/components/partner/ui";
import { SeatPreview } from "@/components/partner/seat-preview";
import { PRESETS, addRows, layoutCapacity, validateLayout } from "@/lib/partner";
import type { LayoutRow } from "@/lib/types";

const small = "w-full rounded-lg border border-transparent bg-muted px-2.5 py-2 text-sm text-foreground outline-none focus:border-foreground focus:bg-background";

/**
 * Build a screen the way people think about it: pick a starting point, add blocks
 * of rows ("5 rows of 12 in prime"), and watch the hall take shape. The row table
 * is there for fine-tuning, not as the main way in.
 */
export function LayoutBuilder({ rows, onChange }: { rows: LayoutRow[]; onChange: (rows: LayoutRow[]) => void }) {
  const [count, setCount] = useState("5");
  const [seats, setSeats] = useState("12");
  const [tier, setTier] = useState("prime");
  const [showTable, setShowTable] = useState(false);

  const problem = rows.length > 0 ? validateLayout(rows) : null;

  function onAdd() {
    const n = Number(count);
    const s = Number(seats);
    if (!Number.isInteger(n) || n < 1 || !Number.isInteger(s) || s < 1) return;
    onChange(addRows(rows, n, s, tier.trim()));
  }
  const update = (i: number, patch: Partial<LayoutRow>) => onChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));

  return (
    <div className="space-y-4">
      <div>
        <p className="mb-2 text-sm font-bold">Start from</p>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
          {PRESETS.map((p) => (
            <button
              key={p.id}
              type="button"
              onClick={() => onChange(p.rows.map((r) => ({ ...r })))}
              className={choiceClass(false)}
            >
              <span className="block font-bold">{p.label}</span>
              <span className="block text-xs text-muted-foreground">{p.hint}</span>
            </button>
          ))}
        </div>
      </div>

      <fieldset className="grid grid-cols-2 items-end gap-2 sm:grid-cols-[1fr_1fr_1.4fr_auto]">
        <legend className="mb-2 text-sm font-bold">Add a block of rows</legend>
        <label className="text-xs text-muted-foreground">
          Rows
          <input aria-label="Number of rows" className={small} inputMode="numeric" value={count} onChange={(e) => setCount(e.target.value)} />
        </label>
        <label className="text-xs text-muted-foreground">
          Seats per row
          <input aria-label="Seats per row" className={small} inputMode="numeric" value={seats} onChange={(e) => setSeats(e.target.value)} />
        </label>
        <label className="text-xs text-muted-foreground max-sm:col-span-2">
          Price tier
          <input aria-label="Price tier for new rows" className={small} value={tier} onChange={(e) => setTier(e.target.value)} placeholder="gold" />
        </label>
        <button type="button" onClick={onAdd} className="rounded-full bg-foreground px-5 py-2 text-sm font-bold text-background transition hover:opacity-85 max-sm:col-span-2">
          Add
        </button>
      </fieldset>

      {rows.length > 0 ? (
        <>
          <SeatPreview layout={rows} />
          <p className="text-sm text-muted-foreground" data-testid="layout-summary">
            {layoutCapacity(rows)} seats in {rows.length} rows
          </p>
          <button type="button" onClick={() => setShowTable((v) => !v)} aria-expanded={showTable} className="text-sm font-semibold underline-offset-4 hover:font-semibold underline underline-offset-4 hover:text-rose-600">
            {showTable ? "Hide row details" : "Edit rows one by one"}
          </button>
          {showTable && (
            <table className="w-full text-sm">
              <thead className="text-left text-xs text-muted-foreground">
                <tr>
                  <th className="w-16 font-normal">Row</th>
                  <th className="w-24 font-normal">Seats</th>
                  <th className="font-normal">Tier</th>
                  <th className="w-10" />
                </tr>
              </thead>
              <tbody>
                {rows.map((r, i) => (
                  <tr key={i}>
                    <td className="pr-2 pb-1">
                      <input aria-label={`Row ${i + 1} label`} className={small} value={r.row} onChange={(e) => update(i, { row: e.target.value.toUpperCase() })} />
                    </td>
                    <td className="pr-2 pb-1">
                      <input
                        aria-label={`Row ${r.row || i + 1} seats`}
                        className={small}
                        inputMode="numeric"
                        value={Number.isNaN(r.seats) ? "" : r.seats}
                        onChange={(e) => update(i, { seats: e.target.value === "" ? NaN : Number(e.target.value) })}
                      />
                    </td>
                    <td className="pr-2 pb-1">
                      <input aria-label={`Row ${r.row || i + 1} tier`} className={small} value={r.tier} onChange={(e) => update(i, { tier: e.target.value })} />
                    </td>
                    <td className="pb-1">
                      <button type="button" aria-label={`Remove row ${r.row || i + 1}`} onClick={() => onChange(rows.filter((_, j) => j !== i))} className="px-1 text-muted-foreground hover:text-rose-600">
                        ✕
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <button type="button" onClick={() => onChange([])} className="block text-sm text-muted-foreground hover:text-rose-600">
            Clear all rows
          </button>
        </>
      ) : (
        <p className="rounded-2xl bg-muted/60 px-4 py-6 text-center text-sm text-muted-foreground">Pick a starting point above, or add your first block of rows.</p>
      )}
      {problem && (
        <p role="alert" className="text-sm text-rose-700">
          {problem}
        </p>
      )}
    </div>
  );
}
