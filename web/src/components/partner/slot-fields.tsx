"use client";

import { FieldRow, input } from "@/components/partner/ui";
import { FORMATS, tierDot, type ShowForm } from "@/lib/partner";

/**
 * The "when, in what language, at what price" part of both scheduling a show and
 * asking a venue to host one. The caller owns the state and the error map; keys
 * match buildShowRequest ("when", "language", "price:<tier>").
 */
export function SlotFields({
  idPrefix,
  value,
  onChange,
  tiers,
  errors,
}: {
  idPrefix: string;
  value: ShowForm;
  onChange: (v: ShowForm) => void;
  tiers: readonly string[];
  errors: Record<string, string>;
}) {
  const id = (s: string) => `${idPrefix}_${s}`;
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-3">
        <FieldRow label="Date" htmlFor={id("date")}>
          <input id={id("date")} type="date" className={input} value={value.date} onChange={(e) => onChange({ ...value, date: e.target.value })} />
        </FieldRow>
        <FieldRow label="Start time" hint="(India time)" htmlFor={id("time")}>
          <input id={id("time")} type="time" className={input} value={value.time} onChange={(e) => onChange({ ...value, time: e.target.value })} />
        </FieldRow>
      </div>
      {errors.when && (
        <p role="alert" className="-mt-2 text-sm text-rose-700">
          {errors.when}
        </p>
      )}

      <div className="grid grid-cols-2 gap-3">
        <FieldRow label="Language" htmlFor={id("language")} error={errors.language}>
          <input id={id("language")} className={input} value={value.language} maxLength={50} onChange={(e) => onChange({ ...value, language: e.target.value })} />
        </FieldRow>
        <FieldRow label="Format" htmlFor={id("format")}>
          <select id={id("format")} className={input} value={value.format} onChange={(e) => onChange({ ...value, format: e.target.value })}>
            {FORMATS.map((f) => (
              <option key={f} value={f}>
                {f.toUpperCase()}
              </option>
            ))}
          </select>
        </FieldRow>
      </div>

      {tiers.length > 0 && (
        <fieldset className="space-y-2">
          <legend className="text-sm font-bold">Ticket price per seat (₹)</legend>
          {tiers.map((t) => (
            <div key={t} className="grid grid-cols-[9rem_1fr] items-start gap-3">
              <label htmlFor={id(`price_${t}`)} className="flex items-center gap-2 pt-2 text-sm capitalize">
                <span className={`inline-block size-3 rounded-sm ${tierDot(tiers, t)}`} />
                {t}
              </label>
              <div>
                <input
                  id={id(`price_${t}`)}
                  inputMode="decimal"
                  className={input}
                  value={value.prices[t] ?? ""}
                  placeholder="e.g. 350"
                  aria-invalid={Boolean(errors[`price:${t}`])}
                  onChange={(e) => onChange({ ...value, prices: { ...value.prices, [t]: e.target.value } })}
                />
                {errors[`price:${t}`] && <p className="mt-1 text-sm text-rose-700">{errors[`price:${t}`]}</p>}
              </div>
            </div>
          ))}
        </fieldset>
      )}
    </div>
  );
}

export const emptyShowForm: ShowForm = { date: "", time: "", language: "", format: "standard", prices: {} };
