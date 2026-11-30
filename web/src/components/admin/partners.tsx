"use client";

import { useCallback, useState } from "react";

import { EmptyState, ErrorNote, Modal, PageHeader, Skeleton, SuccessNote, btn, list } from "@/components/partner/ui";
import { friendlyError } from "@/lib/messages";
import { listPartners, revokePartner } from "@/lib/partner-api";
import type { PartnerRow } from "@/lib/types";
import { useLoad } from "@/lib/use-load";

export function Partners() {
  const fetcher = useCallback((s: AbortSignal) => listPartners(s), []);
  const { data, error, reload } = useLoad(fetcher);
  const [target, setTarget] = useState<PartnerRow | null>(null);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [done, setDone] = useState<string | null>(null);

  async function confirm() {
    if (!target || busy) return;
    setBusy(true);
    setActionError(null);
    try {
      await revokePartner(target.id);
      setDone(`${target.name} is no longer a partner. Their current session can stay valid for up to 15 minutes.`);
      setTarget(null);
      reload();
    } catch (e) {
      setActionError(friendlyError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div>
      <PageHeader title="Partners" subtitle="Everyone who can list venues and events. Suspending takes the role away and ends their sessions." />
      {done && (
        <div className="mb-4">
          <SuccessNote>{done}</SuccessNote>
        </div>
      )}
      <ErrorNote>{error}</ErrorNote>
      {!data && !error && <Skeleton />}
      {data && data.length === 0 && <EmptyState title="No partners yet" body="Approved applicants appear here." />}
      <ul className={list}>
        {data?.map((p) => (
          <li key={p.id} className="flex items-center justify-between gap-3 px-4 py-3 text-sm">
            <div className="min-w-0">
              <p className="truncate font-bold">
                {p.name} {p.org_name && <span className="font-normal text-muted-foreground">· {p.org_name}</span>}
              </p>
              <p className="truncate text-muted-foreground">
                {p.email}
                {p.kind && ` · ${p.kind === "theatre" ? "theatre / venue owner" : "event organiser"}`}
              </p>
            </div>
            <button type="button" className={btn.danger} onClick={() => setTarget(p)}>
              Suspend
            </button>
          </li>
        ))}
      </ul>

      <Modal open={target !== null} onClose={() => setTarget(null)} title="Suspend this partner?">
        <div className="space-y-4">
          <ErrorNote>{actionError}</ErrorNote>
          <p className="text-sm text-muted-foreground">
            <strong>{target?.name}</strong> will lose partner access and be signed out of every device. Their venues, events and shows stay as they are, so review those separately. They can apply again.
          </p>
          <div className="flex gap-2">
            <button type="button" className={btn.danger} disabled={busy} onClick={confirm}>
              {busy ? "Suspending…" : "Suspend partner"}
            </button>
            <button type="button" className={btn.secondary} onClick={() => setTarget(null)}>
              Cancel
            </button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
