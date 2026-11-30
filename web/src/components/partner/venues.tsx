"use client";

import Link from "next/link";
import { useCallback, useState } from "react";

import { EmptyState, ErrorNote, FieldRow, Modal, PageHeader, ReviewChip, Skeleton, btn, input, tile } from "@/components/partner/ui";
import { ApiError } from "@/lib/api";
import { friendlyError } from "@/lib/messages";
import { createVenue, listCities, listMyVenues } from "@/lib/partner-api";
import { useLoad } from "@/lib/use-load";

function venueError(e: unknown): string {
  if (e instanceof ApiError && e.code === "venue_exists") return "You already have a venue with that name in this city.";
  if (e instanceof ApiError && e.code === "unknown_city") return "Pick a city from the list.";
  return friendlyError(e);
}

export function Venues() {
  const fetcher = useCallback(async (signal: AbortSignal) => {
    const [venues, cities] = await Promise.all([listMyVenues(signal), listCities(signal)]);
    return { venues, cities };
  }, []);
  const { data, error, reload } = useLoad(fetcher);
  const [adding, setAdding] = useState(false);

  const cityName = (id: string) => data?.cities.find((c) => c.id === id)?.name ?? "";

  return (
    <div>
      <PageHeader
        title="Venues"
        subtitle="Theatres and halls you run. Open one to build screens and schedule shows."
        actions={
          <button type="button" className={btn.primary} onClick={() => setAdding(true)}>
            Add venue
          </button>
        }
      />
      <ErrorNote>{error}</ErrorNote>
      {!data && !error && <Skeleton />}
      {data && data.venues.length === 0 && (
        <EmptyState
          title="No venues yet"
          body="Add the theatre or hall you run. Our team verifies it, then you can put shows on sale."
          action={
            <button type="button" className={btn.primary} onClick={() => setAdding(true)}>
              Add your first venue
            </button>
          }
        />
      )}
      <ul className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        {data?.venues.map((v) => (
          <li key={v.id}>
            <Link href={`/partner/venues/${v.id}`} className={`${tile} block h-full p-5`}>
              <div className="flex items-start justify-between gap-2">
                <p className="font-display text-lg font-bold">{v.name}</p>
                <ReviewChip status={v.status} />
              </div>
              <p className="text-sm text-muted-foreground">
                {cityName(v.city_id)} · {v.address}
              </p>
              {v.status === "rejected" && v.review_note && <p className="mt-1 text-sm text-rose-700">Reason: {v.review_note}</p>}
              <p className="mt-4 text-sm font-bold text-rose-600">Open →</p>
            </Link>
          </li>
        ))}
      </ul>

      <Modal open={adding} onClose={() => setAdding(false)} title="Add a venue">
        <VenueForm
          cities={data?.cities ?? []}
          onDone={() => {
            setAdding(false);
            reload();
          }}
        />
      </Modal>
    </div>
  );
}

function VenueForm({ cities, onDone }: { cities: { id: string; name: string }[]; onDone: () => void }) {
  const [name, setName] = useState("");
  const [cityId, setCityId] = useState("");
  const [address, setAddress] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setPending(true);
    setError(null);
    try {
      await createVenue({ name: name.trim(), city_id: cityId, address: address.trim() });
      onDone();
    } catch (err) {
      setError(venueError(err));
      setPending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <ErrorNote>{error}</ErrorNote>
      <FieldRow label="Venue name" htmlFor="venue_name">
        <input id="venue_name" className={input} value={name} onChange={(e) => setName(e.target.value)} required maxLength={255} placeholder="PVR Phoenix" />
      </FieldRow>
      <FieldRow label="City" htmlFor="venue_city">
        <select id="venue_city" className={input} value={cityId} onChange={(e) => setCityId(e.target.value)} required>
          <option value="">Choose a city</option>
          {cities.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </FieldRow>
      <FieldRow label="Address" htmlFor="venue_address">
        <input id="venue_address" className={input} value={address} onChange={(e) => setAddress(e.target.value)} required maxLength={500} />
      </FieldRow>
      <button type="submit" disabled={pending} className={`${btn.primary} w-full`}>
        {pending ? "Adding…" : "Add venue"}
      </button>
    </form>
  );
}
