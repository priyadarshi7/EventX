// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { PayPanel } from "./pay-panel";
import { setAccessToken } from "@/lib/api";
import type { Order } from "@/lib/types";

const order: Order = { id: "o1", show_id: "s1", status: "pending", total_paise: 180000, expires_at: "2099-01-01T00:00:00Z", seat_ids: ["a", "b"] };

type PStatus = "created" | "paid" | "confirmed" | "failed" | "refund_pending" | "refunded";
const payment = (over: object = {}) => ({
  id: "p1", order_id: "o1", status: "created" as PStatus, amount_paise: 180000, currency: "INR", provider: "mock",
  provider_order_id: "order_mock_1", key_id: "mock_key", ...over,
});

interface Script {
  create?: { status: number; body: unknown };
  polls?: PStatus[]; // statuses returned by successive GET /payments/p1
  mockPay?: { status: number; body: unknown };
  verify?: { status: number; body: unknown };
}

function backend(s: Script) {
  const calls: { key: string; body: unknown }[] = [];
  let polled = 0;
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const method = init.method ?? "GET";
    const key = `${method} ${url}`;
    calls.push({ key, body: typeof init.body === "string" ? JSON.parse(init.body) : undefined });
    const json = (status: number, body: unknown) => Response.json(body, { status });
    if (key === "POST /api/payment/payments") return s.create ? json(s.create.status, s.create.body) : json(200, payment());
    if (key === "GET /api/payment/payments/p1") {
      const st = (s.polls ?? ["confirmed"])[Math.min(polled++, (s.polls ?? ["confirmed"]).length - 1)];
      return json(200, payment({ status: st }));
    }
    if (key === "POST /api/payment/payments/p1/mock-pay") return s.mockPay ? json(s.mockPay.status, s.mockPay.body) : json(200, payment({ status: "paid" }));
    if (key === "POST /api/payment/payments/p1/verify") return s.verify ? json(s.verify.status, s.verify.body) : json(200, payment({ status: "paid" }));
    throw new Error("unexpected fetch " + key);
  });
  return calls;
}

const err = (status: number, code: string) => ({ status, body: { error: { code, message: code } } });

function mount(onOrderChanged = vi.fn(), expired = false) {
  render(<PayPanel order={order} expired={expired} onOrderChanged={onOrderChanged} />);
  return onOrderChanged;
}
const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const click = (name: RegExp | string) => act(async () => void fireEvent.click(screen.getByRole("button", { name })));

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  setAccessToken("tok");
  delete (window as { Razorpay?: unknown }).Razorpay;
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("PayPanel (development gateway)", () => {
  it("pay -> simulated checkout -> success -> waits for the server -> confirmed, and the order is re-read", async () => {
    const calls = backend({ polls: ["paid", "confirmed"] });
    const changed = mount();
    await click(/^pay ₹1,800/i);
    expect(calls[0]).toEqual({ key: "POST /api/payment/payments", body: { order_id: "o1" } }); // only the order id: never an amount
    expect(screen.getByRole("group", { name: /simulated payment/i })).toBeInTheDocument();

    await click(/^pay ₹1,800$/i); // the dev checkout's own button
    expect(screen.getByRole("status")).toHaveTextContent(/confirming your payment/i);
    expect(screen.queryByRole("button", { name: /^pay/i })).not.toBeInTheDocument(); // no second click while settling

    // The first poll runs at once and sees "paid": the money is in but the seats are not booked yet.
    expect(screen.getByRole("status")).toHaveTextContent(/confirming/i);
    await advance(1500); // the next poll sees "confirmed"
    expect(screen.getByRole("status")).toHaveTextContent(/booking is confirmed/i);
    expect(changed).toHaveBeenCalled();
    expect(calls.filter((c) => c.key === "POST /api/payment/payments")).toHaveLength(1);
  });

  it("the browser's own success is never trusted: it keeps waiting until the server says confirmed", async () => {
    backend({ polls: ["paid", "paid", "paid"] });
    mount();
    await click(/^pay ₹1,800/i);
    await click(/^pay ₹1,800$/i);
    await advance(3000);
    expect(screen.queryByText(/booking is confirmed/i)).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(/confirming/i);
  });

  it("declining returns to the start with a clear message and nothing charged", async () => {
    backend({ mockPay: { status: 200, body: payment({ status: "failed" }) } });
    mount();
    await click(/^pay ₹1,800/i);
    await click("Decline");
    expect(screen.getByRole("alert")).toHaveTextContent(/declined.*nothing was charged/i);
    expect(screen.getByRole("button", { name: /^pay ₹1,800/i })).toBeEnabled(); // may try again
  });

  it("paid but the seats were lost: tells the customer plainly that a refund is on its way", async () => {
    backend({ polls: ["refund_pending"] });
    mount();
    await click(/^pay ₹1,800/i);
    await click(/^pay ₹1,800$/i);
    await advance(1500);
    expect(screen.getByRole("alert")).toHaveTextContent(/seats were no longer available.*refunded/i);
  });

  it("an expired hold stops the start with the right explanation", async () => {
    backend({ create: err(409, "hold_expired") });
    mount();
    await click(/^pay ₹1,800/i);
    expect(screen.getByRole("alert")).toHaveTextContent(/hold has expired/i);
  });

  it("a gateway outage says nothing was charged and lets the customer retry", async () => {
    backend({ create: err(502, "gateway_unavailable") });
    mount();
    await click(/^pay ₹1,800/i);
    expect(screen.getByRole("alert")).toHaveTextContent(/not responding.*nothing was charged/i);
    expect(screen.getByRole("button", { name: /^pay ₹1,800/i })).toBeEnabled();
  });

  it("clicking Pay again on a payment that already moved on resumes waiting instead of starting over", async () => {
    backend({ create: { status: 200, body: payment({ status: "paid" }) }, polls: ["confirmed"] });
    mount();
    await click(/^pay ₹1,800/i);
    // No second payment is created; it goes straight to waiting on the existing one, which has finished.
    expect(screen.getByRole("status")).toHaveTextContent(/booking is confirmed/i);
  });

  it("an already-settled payment reports its end state at once", async () => {
    backend({ create: { status: 200, body: payment({ status: "confirmed" }) } });
    mount();
    await click(/^pay ₹1,800/i);
    expect(screen.getByRole("status")).toHaveTextContent(/booking is confirmed/i);
  });

  it("stops waiting after a minute with honest words, and never offers a second charge", async () => {
    backend({ polls: ["paid"] });
    mount();
    await click(/^pay ₹1,800/i);
    await click(/^pay ₹1,800$/i);
    await advance(65_000);
    expect(screen.getByRole("alert")).toHaveTextContent(/longer than usual.*not be charged twice/i);
  });

  it("an expired hold disables the button", () => {
    backend({});
    mount(vi.fn(), true);
    expect(screen.getByRole("button", { name: /^pay ₹1,800/i })).toBeDisabled();
  });
});

describe("PayPanel (Razorpay)", () => {
  function fakeRazorpay() {
    const state: { opts?: Record<string, unknown>; opened: boolean } = { opened: false };
    (window as unknown as { Razorpay: unknown }).Razorpay = class {
      constructor(o: Record<string, unknown>) {
        state.opts = o;
      }
      open() {
        state.opened = true;
      }
      on() {}
    };
    return state;
  }
  const rzPayment = payment({ provider: "razorpay", provider_order_id: "order_RZ1", key_id: "rzp_test_key" });

  it("opens checkout with the server's order id and public key, and the server's amount", async () => {
    const rz = fakeRazorpay();
    backend({ create: { status: 200, body: rzPayment } });
    mount();
    await click(/^pay ₹1,800/i);
    expect(rz.opened).toBe(true);
    expect(rz.opts).toMatchObject({ key: "rzp_test_key", order_id: "order_RZ1", amount: 180000, currency: "INR" });
  });

  it("on the gateway's success it verifies the signature server-side and waits for the booking", async () => {
    const rz = fakeRazorpay();
    const calls = backend({ create: { status: 200, body: rzPayment }, polls: ["confirmed"] });
    mount();
    await click(/^pay ₹1,800/i);
    await act(async () => (rz.opts!.handler as (r: unknown) => void)({ razorpay_payment_id: "pay_1", razorpay_order_id: "order_RZ1", razorpay_signature: "sig" }));
    expect(calls.find((c) => c.key === "POST /api/payment/payments/p1/verify")!.body).toEqual({ provider_payment_id: "pay_1", signature: "sig" });
    await advance(1500);
    expect(screen.getByRole("status")).toHaveTextContent(/booking is confirmed/i);
  });

  it("closing the checkout window returns to the start", async () => {
    const rz = fakeRazorpay();
    backend({ create: { status: 200, body: rzPayment } });
    mount();
    await click(/^pay ₹1,800/i);
    await act(async () => (rz.opts!.modal as { ondismiss: () => void }).ondismiss());
    expect(screen.getByRole("button", { name: /^pay ₹1,800/i })).toBeEnabled();
  });

  it("a verify call that fails does not matter: the webhook is the backstop and polling goes on", async () => {
    const rz = fakeRazorpay();
    backend({ create: { status: 200, body: rzPayment }, verify: err(500, "internal"), polls: ["paid", "confirmed"] });
    mount();
    await click(/^pay ₹1,800/i);
    await act(async () => (rz.opts!.handler as (r: unknown) => void)({ razorpay_payment_id: "pay_1", razorpay_order_id: "order_RZ1", razorpay_signature: "sig" }));
    await advance(3000);
    expect(screen.getByRole("status")).toHaveTextContent(/booking is confirmed/i);
  });
});
