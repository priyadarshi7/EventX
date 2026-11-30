"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError } from "@/lib/api";
import { formatPrice } from "@/lib/format";
import { friendlyError } from "@/lib/messages";
import {
  type Payment,
  createPayment,
  getPayment,
  isSettled,
  loadRazorpay,
  mockPay,
  startErrorMessage,
  verifyPayment,
} from "@/lib/payments";
import type { Order } from "@/lib/types";

type Phase =
  | { kind: "idle" }
  | { kind: "starting" }
  | { kind: "checkout"; payment: Payment } // the customer is paying (gateway window or the dev panel)
  | { kind: "settling"; payment: Payment } // money may have moved: wait for the seats to be booked
  | { kind: "done"; payment: Payment }; // confirmed, refunded or failed

const POLL_MS = 1500;
const GIVE_UP_AFTER_MS = 60_000;

/**
 * Pay for a held order. The browser only OPENS checkout and then WAITS: whether the
 * booking is confirmed is decided on the server (gateway webhook + signature check),
 * never by this component believing its own "success" callback.
 */
export function PayPanel({ order, expired, onOrderChanged }: { order: Order; expired: boolean; onOrderChanged: () => void }) {
  const [phase, setPhase] = useState<Phase>({ kind: "idle" });
  const [message, setMessage] = useState<string | null>(null);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  const finish = useCallback(
    (p: Payment) => {
      if (!alive.current) return;
      setPhase({ kind: "done", payment: p });
      onOrderChanged(); // the order is now confirmed (or still held, if it failed): re-read it
    },
    [onOrderChanged],
  );

  // While settling, poll the payment until it reaches an end state.
  const settlingId = phase.kind === "settling" ? phase.payment.id : null;
  useEffect(() => {
    if (!settlingId) return;
    const ctrl = new AbortController();
    const started = Date.now();
    let timer: ReturnType<typeof setTimeout>;
    const tick = async () => {
      try {
        const p = await getPayment(settlingId, ctrl.signal);
        if (ctrl.signal.aborted) return;
        if (isSettled(p.status)) return finish(p);
        if (p.status === "refund_pending") return finish(p); // seats were lost; the refund is in progress
      } catch (e) {
        if (ctrl.signal.aborted) return;
        if (e instanceof ApiError && e.status === 404) return setMessage("We lost track of this payment. Check My bookings before paying again.");
      }
      if (Date.now() - started > GIVE_UP_AFTER_MS) {
        setMessage("Your payment is taking longer than usual. You will not be charged twice: check My bookings in a minute.");
        return;
      }
      timer = setTimeout(tick, POLL_MS);
    };
    void tick();
    return () => {
      ctrl.abort();
      clearTimeout(timer);
    };
  }, [settlingId, finish]);

  async function start() {
    setMessage(null);
    setPhase({ kind: "starting" });
    let p: Payment;
    try {
      p = await createPayment(order.id); // idempotent: a second click returns the same payment
    } catch (e) {
      setPhase({ kind: "idle" });
      return setMessage(startErrorMessage(e));
    }
    onOrderChanged(); // starting a payment stretched the hold on the server: pick up the new deadline
    if (isSettled(p.status)) return finish(p);
    if (p.status === "paid" || p.status === "refund_pending") return setPhase({ kind: "settling", payment: p });

    if (p.provider === "mock") return setPhase({ kind: "checkout", payment: p });

    try {
      const Razorpay = await loadRazorpay();
      const rz = new Razorpay({
        key: p.key_id,
        order_id: p.provider_order_id,
        amount: p.amount_paise,
        currency: p.currency,
        name: "eventX",
        handler: (r) => {
          // The signature proves the GATEWAY authorised it. We still wait for the server to book the seats.
          setPhase({ kind: "settling", payment: p });
          verifyPayment(p.id, r.razorpay_payment_id, r.razorpay_signature).catch(() => {
            /* the webhook is the backstop: polling continues either way */
          });
        },
        modal: { ondismiss: () => alive.current && setPhase((cur) => (cur.kind === "checkout" ? { kind: "idle" } : cur)) },
      });
      setPhase({ kind: "checkout", payment: p });
      rz.open();
    } catch {
      setPhase({ kind: "idle" });
      setMessage("The payment window could not open. Nothing was charged. Please try again.");
    }
  }

  async function simulate(outcome: "success" | "fail") {
    if (phase.kind !== "checkout") return;
    const p = phase.payment;
    setMessage(null);
    try {
      const after = await mockPay(p.id, outcome);
      if (outcome === "fail") {
        setPhase({ kind: "idle" });
        return setMessage("The payment was declined. Nothing was charged. You can try again.");
      }
      setPhase({ kind: "settling", payment: after });
    } catch (e) {
      setMessage(friendlyError(e));
    }
  }

  if (phase.kind === "done") return <Outcome payment={phase.payment} />;

  const busy = phase.kind === "starting" || phase.kind === "settling";
  return (
    <div className="space-y-3">
      {message && (
        <p role="alert" className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900">
          {message}
        </p>
      )}

      {phase.kind === "checkout" && phase.payment.provider === "mock" && (
        <div role="group" aria-label="Simulated payment" className="space-y-4 rounded-[2rem] border border-dashed border-border-strong bg-background/80 p-6 backdrop-blur">
          <p className="font-bold">Simulated payment (development only)</p>
          <p className="text-sm text-muted-foreground">No real money moves. This stands in for the card and OTP screens of the payment provider.</p>
          <div className="flex gap-2">
            <button type="button" onClick={() => simulate("success")} className="flex-1 rounded-full bg-foreground px-5 py-3 font-bold text-background transition hover:-translate-y-0.5">
              Pay {formatPrice(phase.payment.amount_paise)}
            </button>
            <button type="button" onClick={() => simulate("fail")} className="rounded-full border border-border-strong bg-background px-5 py-3 font-bold transition hover:border-rose-600 hover:text-rose-600">
              Decline
            </button>
          </div>
        </div>
      )}

      {phase.kind === "settling" ? (
        <p role="status" className="flex items-center gap-4 rounded-[2rem] border border-border bg-background/80 p-5 font-semibold backdrop-blur">
          <span aria-hidden="true" className="size-6 shrink-0 animate-spin rounded-full border-[3px] border-rose-600 border-t-transparent" />
          Confirming your payment. Please do not close this page…
        </p>
      ) : (
        phase.kind !== "checkout" && (
          <button
            type="button"
            onClick={start}
            disabled={busy || expired}
            className="group/cta relative w-full overflow-hidden rounded-full bg-rose-600 px-6 py-5 text-lg font-bold text-white transition enabled:shadow-xl enabled:shadow-rose-600/35 enabled:hover:-translate-y-0.5 enabled:hover:bg-rose-700 disabled:opacity-50"
          >
            {/* A band of light crosses the button on hover. */}
            <span aria-hidden="true" className="pointer-events-none absolute inset-y-0 -left-1/3 w-1/3 -skew-x-12 bg-white/30 opacity-0 transition-all duration-700 group-enabled/cta:group-hover/cta:left-full group-enabled/cta:group-hover/cta:opacity-100" />
            <span className="relative">{phase.kind === "starting" ? "Starting payment…" : `Pay ${formatPrice(order.total_paise)}`}</span>
          </button>
        )
      )}
    </div>
  );
}

function Outcome({ payment }: { payment: Payment }) {
  if (payment.status === "confirmed") {
    return (
      <p role="status" className="rounded-2xl bg-emerald-50 px-4 py-3 text-emerald-900">
        Payment received. Your booking is confirmed.
      </p>
    );
  }
  if (payment.status === "refunded" || payment.status === "refund_pending") {
    return (
      <p role="alert" className="rounded-2xl bg-amber-50 px-4 py-3 text-amber-900">
        Your payment went through, but the seats were no longer available, so the full amount is being refunded to your original payment method. You were not booked.
      </p>
    );
  }
  return (
    <p role="alert" className="rounded-2xl bg-rose-50 px-4 py-3 text-rose-900">
      The payment did not go through. Nothing was charged.
    </p>
  );
}
