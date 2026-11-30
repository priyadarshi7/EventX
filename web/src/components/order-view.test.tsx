// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OrderView } from "./order-view";
import { setAccessToken } from "@/lib/api";

const mocks = vi.hoisted(() => ({
  replace: vi.fn(),
  auth: { status: "authenticated" as "authenticated" | "anonymous" | "loading" },
}));
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: mocks.replace, push: vi.fn() }) }));
vi.mock("@/components/auth-provider", () => ({ useAuth: () => mocks.auth }));

const NOW = Date.parse("2026-11-24T10:00:00Z");

const showDetail = {
  id: "s1", event_id: "e1", screen_id: "sc1", starts_at: "2026-11-24T14:30:00Z", ends_at: "2026-11-24T16:30:00Z",
  language: "Hindi", format: "2d", screen_name: "Audi 1", venue_id: "v1", venue_name: "PVR Phoenix", city_id: "c1",
  prices: [], layout: [],
};
const seats = ["A1", "A2", "B10", "B2"].map((label) => ({ id: "id-" + label, label, price_paise: 45000, status: "held" }));

interface Opts {
  order?: Partial<{ status: string; expires_at: string; total_paise: number }> | "missing";
  serverDate?: string; // value of the Date header on the order response
  cancel?: { status: number; code?: string };
}

function backend(opts: Opts = {}) {
  const calls: string[] = [];
  const order = { id: "o1", show_id: "s1", status: "pending", total_paise: 180000, expires_at: "2026-11-24T10:10:00Z", seat_ids: seats.map((s) => s.id), seat_labels: seats.map((s) => s.label), ...(opts.order === "missing" ? {} : opts.order) };
  const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
    new Response(status === 204 ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });

  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    calls.push(`${init.method ?? "GET"} ${url}`);
    if (url === "/api/booking/orders/o1" && (init.method ?? "GET") === "GET") {
      if (opts.order === "missing") return json(404, { error: { code: "not_found", message: "order not found" } });
      return json(200, order, { Date: new Date(opts.serverDate ? Date.parse(opts.serverDate) : Date.now()).toUTCString() });
    }
    if (url === "/api/booking/orders/o1/cancel") {
      const c = opts.cancel ?? { status: 204 };
      return c.status === 204 ? json(204, null) : json(c.status, { error: { code: c.code ?? "x", message: c.code ?? "x" } });
    }
    if (url === "/api/catalog/shows/s1") return json(200, showDetail);
    if (url === "/api/booking/shows/s1/seats") return json(403, { error: { code: "admission_required", message: "x" } });
    if (url === "/api/catalog/cities") return json(200, { items: [{ id: "c1", name: "Mumbai", state: "MH" }] });
    if (url === "/api/catalog/events/e1") return json(200, { id: "e1", title: "Midnight in Mumbai" });
    if (url === "/api/auth/refresh") return json(401, { error: { code: "invalid_refresh", message: "x" } });
    throw new Error("unexpected fetch " + url);
  });
  return calls;
}

async function mount() {
  render(<OrderView orderId="o1" />);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
}
const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

beforeEach(() => {
  vi.useFakeTimers({ now: NOW, toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
  mocks.replace.mockClear();
  mocks.auth.status = "authenticated";
  setAccessToken("tok");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("OrderView", () => {
  it("shows the held seats with sorted labels, the total, and the venue details", async () => {
    const calls = backend();
    await mount();
    expect(screen.getByText("Midnight in Mumbai")).toBeInTheDocument();
    expect(screen.getByText(/PVR Phoenix · Audi 1/)).toBeInTheDocument();
    expect(screen.getByTestId("seats").textContent).toBe("A1, A2, B2, B10"); // natural order, not B10 before B2
    expect(screen.getByTestId("total").textContent).toBe("₹1,800");
    expect(calls.filter((c) => c.endsWith("/seats"))).toHaveLength(0);
  });

  it("counts down every second from the server's deadline", async () => {
    backend();
    await mount();
    expect(screen.getByRole("timer")).toHaveTextContent("10:00");
    await advance(1000);
    expect(screen.getByRole("timer")).toHaveTextContent("09:59");
    await advance(60_000);
    expect(screen.getByRole("timer")).toHaveTextContent("08:59");
  });

  it("uses the SERVER's clock: a device that is 5 minutes slow still shows the true time left", async () => {
    // The device says 10:00:00, the server says 10:05:00. The hold ends at 10:10:00 server time.
    backend({ serverDate: "2026-11-24T10:05:00Z" });
    await mount();
    expect(screen.getByRole("timer").textContent).toMatch(/^0[45]:\d\d$/); // about 5 minutes, not 10
  });

  it("flips to expired the moment time runs out, even though the server has not swept it yet", async () => {
    backend({ order: { expires_at: "2026-11-24T10:00:03Z" } });
    await mount();
    expect(screen.getByRole("timer")).toBeInTheDocument();
    await advance(4000);
    expect(screen.queryByRole("timer")).not.toBeInTheDocument();
    expect(screen.getByText("Your hold has expired")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /release/i })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /choose seats again/i })).toHaveAttribute("href", "/mumbai/shows/s1");
  });

  it("releasing the seats calls cancel and shows the cancelled state", async () => {
    const calls = backend();
    await mount();
    await act(async () => void fireEvent.click(screen.getByRole("button", { name: /release these seats/i })));
    await advance(0);
    expect(calls).toContain("POST /api/booking/orders/o1/cancel");
    expect(screen.getByText("Booking cancelled")).toBeInTheDocument();
    expect(screen.queryByRole("timer")).not.toBeInTheDocument();
  });

  it("if cancel is refused (409) it explains and re-reads the real state", async () => {
    const calls = backend({ cancel: { status: 409, code: "not_cancellable" } });
    await mount();
    await act(async () => void fireEvent.click(screen.getByRole("button", { name: /release these seats/i })));
    await advance(0);
    expect(screen.getByText(/can no longer be cancelled/)).toBeInTheDocument();
    expect(calls.filter((c) => c === "GET /api/booking/orders/o1")).toHaveLength(2); // initial + re-read
  });

  it("an order that is already cancelled or expired on the server shows that, with no timer", async () => {
    backend({ order: { status: "expired" } });
    await mount();
    expect(screen.getByText("Your hold has expired")).toBeInTheDocument();
    expect(screen.queryByRole("timer")).not.toBeInTheDocument();
  });

  it("offers payment for a live hold, and not once the hold has run out", async () => {
    backend({ order: { expires_at: "2026-11-24T10:00:03Z" } });
    await mount();
    expect(screen.getByRole("button", { name: /^pay ₹1,800/i })).toBeEnabled();
    await advance(4000);
    expect(screen.queryByRole("button", { name: /^pay/i })).not.toBeInTheDocument();
  });

  it("a confirmed booking shows the confirmation, no payment button, and a way to My bookings", async () => {
    backend({ order: { status: "confirmed" } });
    await mount();
    expect(screen.getByText("Booking confirmed")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^pay/i })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /view my bookings/i })).toHaveAttribute("href", "/orders");
  });

  describe("cancelling a PAID booking (L34)", () => {
    async function openPanel() {
      await mount();
      await act(async () => void fireEvent.click(screen.getByRole("button", { name: /^cancel booking$/i })));
    }

    it("asks first, says how much comes back, and does nothing until confirmed", async () => {
      const calls = backend({ order: { status: "confirmed" } });
      await openPanel();
      expect(screen.getByText("Cancel this booking?")).toBeInTheDocument();
      expect(screen.getByText(/₹1,800 is refunded/)).toBeInTheDocument();
      expect(calls).not.toContain("POST /api/booking/orders/o1/cancel");
      await act(async () => void fireEvent.click(screen.getByRole("button", { name: /keep booking/i })));
      expect(screen.queryByText("Cancel this booking?")).not.toBeInTheDocument();
      expect(calls).not.toContain("POST /api/booking/orders/o1/cancel");
    });

    it("confirming cancels and promises the refund", async () => {
      const calls = backend({ order: { status: "confirmed" } });
      await openPanel();
      await act(async () => void fireEvent.click(screen.getByRole("button", { name: /yes, cancel booking/i })));
      await advance(0);
      expect(calls).toContain("POST /api/booking/orders/o1/cancel");
      expect(screen.getByText("Booking cancelled")).toBeInTheDocument();
      expect(screen.getByText(/₹1,800 is being refunded/)).toBeInTheDocument();
    });

    it("too close to the show: explains why and leaves the booking as it is", async () => {
      const calls = backend({ order: { status: "confirmed" }, cancel: { status: 409, code: "too_late_to_cancel" } });
      await openPanel();
      await act(async () => void fireEvent.click(screen.getByRole("button", { name: /yes, cancel booking/i })));
      await advance(0);
      expect(screen.getByText(/because the show starts soon/)).toBeInTheDocument();
      expect(screen.queryByText(/being refunded/)).not.toBeInTheDocument();
      expect(calls.filter((c) => c === "GET /api/booking/orders/o1")).toHaveLength(2); // re-read the real state
    });

    it("releasing an unpaid hold promises no refund", async () => {
      backend();
      await mount();
      await act(async () => void fireEvent.click(screen.getByRole("button", { name: /release these seats/i })));
      await advance(0);
      expect(screen.getByText("Booking cancelled")).toBeInTheDocument();
      expect(screen.queryByText(/refunded/)).not.toBeInTheDocument();
    });
  });

  it("a missing or foreign order reads as 'not found' (the two are indistinguishable by design)", async () => {
    backend({ order: "missing" });
    await mount();
    expect(screen.getByRole("alert")).toHaveTextContent(/could not find that booking/i);
  });

  it("signed out: sends the visitor to sign in and back to this booking, without calling the API", async () => {
    mocks.auth.status = "anonymous";
    const calls = backend();
    await mount();
    expect(mocks.replace).toHaveBeenCalledWith("/login?next=%2Forders%2Fo1");
    expect(calls).toHaveLength(0);
  });

  it("while the account check is running it neither redirects nor fetches", async () => {
    mocks.auth.status = "loading";
    const calls = backend();
    await mount();
    expect(mocks.replace).not.toHaveBeenCalled();
    expect(calls).toHaveLength(0);
  });
});
