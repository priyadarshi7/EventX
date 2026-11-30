import { ApiError, request } from "./api";

export type PaymentStatus = "created" | "paid" | "confirmed" | "failed" | "refund_pending" | "refunded";

/** What the payment service tells the browser. Note what is NOT here: no secrets, nothing that moves money. */
export interface Payment {
  id: string;
  order_id: string;
  status: PaymentStatus;
  amount_paise: number;
  currency: string;
  provider: "razorpay" | "mock";
  provider_order_id: string;
  key_id: string; // the gateway's PUBLIC key id, needed by checkout
  failure_reason?: string;
}

/** The end of the road for a payment: nothing more will change without a new attempt. */
export function isSettled(s: PaymentStatus): boolean {
  return s === "confirmed" || s === "refunded" || s === "failed";
}

export const createPayment = (orderId: string) => request<Payment>("/api/payment/payments", { method: "POST", body: { order_id: orderId } });

export const getPayment = (id: string, signal?: AbortSignal) => request<Payment>(`/api/payment/payments/${encodeURIComponent(id)}`, { signal });

export const verifyPayment = (id: string, providerPaymentId: string, signature: string) =>
  request<Payment>(`/api/payment/payments/${encodeURIComponent(id)}/verify`, {
    method: "POST",
    body: { provider_payment_id: providerPaymentId, signature },
  });

/** Development only: stands in for the customer finishing checkout. */
export const mockPay = (id: string, outcome: "success" | "fail") =>
  request<Payment>(`/api/payment/payments/${encodeURIComponent(id)}/mock-pay`, { method: "POST", body: { outcome } });

/** Why paying could not start, in words for the customer. */
export function startErrorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "hold_expired") return "Your hold has expired, so the seats were released. Please choose seats again.";
    if (e.code === "already_paid") return "This booking is already paid.";
    if (e.code === "gateway_unavailable") return "The payment provider is not responding. Nothing was charged. Please try again.";
    if (e.status === 404) return "We could not find that booking.";
    if (e.status >= 500 || e.status === 0) return "We could not start the payment. Nothing was charged. Please try again.";
    return e.message;
  }
  return "Something went wrong. Nothing was charged.";
}

// ---- Razorpay Checkout --------------------------------------------------------

export interface RazorpaySuccess {
  razorpay_payment_id: string;
  razorpay_order_id: string;
  razorpay_signature: string;
}

interface RazorpayOptions {
  key: string;
  order_id: string;
  amount: number;
  currency: string;
  name: string;
  handler: (r: RazorpaySuccess) => void;
  modal?: { ondismiss?: () => void };
}
export type RazorpayCtor = new (o: RazorpayOptions) => { open(): void; on(ev: string, cb: (r: unknown) => void): void };

declare global {
  interface Window {
    Razorpay?: RazorpayCtor;
  }
}

let scriptPromise: Promise<RazorpayCtor> | null = null;

/** Load Razorpay's checkout script on demand (never on pages that do not take payments). */
export function loadRazorpay(): Promise<RazorpayCtor> {
  if (typeof window === "undefined") return Promise.reject(new Error("browser only"));
  if (window.Razorpay) return Promise.resolve(window.Razorpay);
  scriptPromise ??= new Promise<RazorpayCtor>((resolve, reject) => {
    const s = document.createElement("script");
    s.src = "https://checkout.razorpay.com/v1/checkout.js";
    s.async = true;
    s.onload = () => (window.Razorpay ? resolve(window.Razorpay) : reject(new Error("checkout did not load")));
    s.onerror = () => {
      scriptPromise = null; // allow a retry
      reject(new Error("checkout did not load"));
    };
    document.head.appendChild(s);
  });
  return scriptPromise;
}
