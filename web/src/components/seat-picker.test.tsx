// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SeatPicker } from "./seat-picker";
import { setAccessToken } from "@/lib/api";
import type { LayoutRow, Seat, ShowPrice } from "@/lib/types";

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  auth: { status: "authenticated" as "authenticated" | "anonymous" | "loading" },
}));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: mocks.push }),
  usePathname: () => "/mumbai/shows/s1",
}));
vi.mock("@/components/auth-provider", () => ({ useAuth: () => mocks.auth }));

const layout: LayoutRow[] = [
  { row: "A", seats: 2, tier: "recliner" },
  { row: "B", seats: 12, tier: "prime" },
];
const prices: ShowPrice[] = [
  { show_id: "s1", tier: "recliner", price_paise: 90000 },
  { show_id: "s1", tier: "prime", price_paise: 45000 },
];

function seatsFor(overrides: Record<string, Seat["status"]> = {}): Seat[] {
  const out: Seat[] = [];
  for (const r of layout) {
    for (let i = 1; i <= r.seats; i++) {
      const label = `${r.row}${i}`;
      out.push({
        id: "id-" + label,
        label,
        tier: r.tier,
        price_paise: r.tier === "recliner" ? 90000 : 45000,
        status: overrides[label] ?? "available",
      });
    }
  }
  return out;
}

type Reply = { status: number; body?: unknown };
const ok = (overrides: Record<string, Seat["status"]> = {}): Reply => ({ status: 200, body: { seats: seatsFor(overrides) } });
const fail = (status: number, code: string): Reply => ({ status, body: { error: { code, message: code } } });
const NETWORK_DOWN: Reply = { status: -1 };

interface Call {
  url: string;
  init: RequestInit;
}

/**
 * A fake booking backend. Seat reads and order creation are separate queues;
 * each fetch consumes the next reply, the last one repeats.
 */
function backend(opts: { seats?: Reply[]; orders?: Reply[]; refresh?: Reply }) {
  const calls: Call[] = [];
  const seatQ = [...(opts.seats ?? [ok()])];
  const orderQ = [...(opts.orders ?? [])];
  const next = (q: Reply[]) => (q.length > 1 ? q.shift()! : q[0]);

  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    calls.push({ url, init });
    let r: Reply;
    if (url.endsWith("/seats")) r = next(seatQ);
    else if (url === "/api/booking/orders") r = next(orderQ);
    else if (url === "/api/auth/refresh") r = opts.refresh ?? fail(401, "invalid_refresh");
    else throw new Error("unexpected fetch " + url);
    if (r.status === -1) throw new TypeError("network down");
    return new Response(JSON.stringify(r.body ?? {}), { status: r.status, headers: { "Content-Type": "application/json" } });
  });
  return {
    calls,
    orderCalls: () => calls.filter((c) => c.url === "/api/booking/orders"),
    seatCalls: () => calls.filter((c) => c.url.endsWith("/seats")),
  };
}

const orderBody = { id: "o1", show_id: "s1", status: "pending", total_paise: 90000, expires_at: "2030-01-01T00:00:00Z", seat_ids: ["id-A1"] };
const header = (c: Call, name: string) => (c.init.headers as Record<string, string>)[name];

async function mount() {
  render(<SeatPicker showId="s1" layout={layout} prices={prices} />);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
}

const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const seat = (label: string) => screen.getByRole("button", { name: new RegExp(`^Seat ${label},`) });
const cta = () => screen.getByRole("button", { name: /hold|sign in|choose seats|holding/i });

beforeEach(() => {
  vi.useFakeTimers();
  sessionStorage.clear();
  mocks.push.mockClear();
  mocks.auth.status = "authenticated";
  setAccessToken("tok");
  Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("seat map", () => {
  it("renders every seat from the layout with its live status", async () => {
    backend({ seats: [ok({ A2: "booked", B3: "held" })] });
    await mount();
    expect(screen.getAllByRole("button", { name: /^Seat / })).toHaveLength(14);
    expect(seat("A1")).toBeEnabled();
    expect(seat("A2")).toHaveAttribute("aria-disabled", "true");
    expect(seat("B3")).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByText(/12 of 14 seats available/)).toBeInTheDocument();
  });

  it("selecting seats lists them and totals the price in rupees", async () => {
    backend({});
    await mount();
    fireEvent.click(seat("A1")); // 900
    fireEvent.click(seat("B1")); // 450
    fireEvent.click(seat("B2")); // 450
    expect(screen.getByTestId("total").textContent).toBe("₹1,800");
    expect(seat("A1")).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(seat("B1")); // deselect
    expect(screen.getByTestId("total").textContent).toBe("₹1,350");
  });

  it("stops at ten seats and says why, but still lets you deselect", async () => {
    backend({});
    await mount();
    for (let i = 1; i <= 10; i++) fireEvent.click(seat(`B${i}`));
    fireEvent.click(seat("B11"));
    expect(screen.getByText(/up to 10 seats at a time/)).toBeInTheDocument();
    expect(seat("B11")).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(seat("B1"));
    fireEvent.click(seat("B11"));
    expect(seat("B11")).toHaveAttribute("aria-pressed", "true");
  });

  it("when someone else takes a selected seat, it is removed and the user is told", async () => {
    backend({ seats: [ok(), ok({ B1: "held" })] });
    await mount();
    fireEvent.click(seat("B1"));
    fireEvent.click(seat("B2"));
    expect(screen.getByTestId("total").textContent).toBe("₹900");

    await advance(5000);
    expect(screen.getByText(/B1 was just taken by someone else/)).toBeInTheDocument();
    expect(seat("B1")).toHaveAttribute("aria-disabled", "true");
    expect(seat("B2")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("total").textContent).toBe("₹450");
  });

  it("a missing show shows a clear message and stops polling", async () => {
    const b = backend({ seats: [fail(404, "show_not_found")] });
    await mount();
    expect(screen.getByText(/no longer available/)).toBeInTheDocument();
    const calls = b.seatCalls().length;
    await advance(60_000);
    expect(b.seatCalls().length).toBe(calls);
  });

  it("while booking is still setting the show up (503), it retries with backoff and then shows seats", async () => {
    const b = backend({ seats: [fail(503, "catalog_unavailable"), ok()] });
    await mount();
    expect(screen.getByText(/setting up this show/i)).toBeInTheDocument();
    expect(b.seatCalls()).toHaveLength(1);
    await advance(5000); // base 5s x 2^1 = 10s: not yet
    expect(b.seatCalls()).toHaveLength(1);
    await advance(5000);
    expect(b.seatCalls()).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: /^Seat / })).toHaveLength(14);
  });

  it("keeps the last known seats when a refresh fails, and warns", async () => {
    backend({ seats: [ok(), fail(500, "internal")] });
    await mount();
    await advance(5000);
    expect(screen.getAllByRole("button", { name: /^Seat / })).toHaveLength(14);
    expect(screen.getByText(/may be out of date/i)).toBeInTheDocument();
  });

  it("does not poll while the tab is hidden, and refreshes at once when it returns", async () => {
    const b = backend({});
    await mount();
    expect(b.seatCalls()).toHaveLength(1);

    Object.defineProperty(document, "visibilityState", { value: "hidden", configurable: true });
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    await advance(60_000);
    expect(b.seatCalls()).toHaveLength(1);

    Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    await advance(0);
    expect(b.seatCalls()).toHaveLength(2);
  });

  it("never has two availability requests in flight at once", async () => {
    let inFlight = 0;
    let maxSeen = 0;
    vi.stubGlobal("fetch", async () => {
      inFlight++;
      maxSeen = Math.max(maxSeen, inFlight);
      await new Promise((r) => setTimeout(r, 12_000)); // slower than the 5s refresh interval
      inFlight--;
      return new Response(JSON.stringify({ seats: seatsFor() }), { status: 200 });
    });
    render(<SeatPicker showId="s1" layout={layout} prices={prices} />);
    await advance(1000);
    for (let i = 0; i < 3; i++) {
      act(() => void document.dispatchEvent(new Event("visibilitychange")));
      await advance(500);
    }
    await advance(60_000);
    expect(maxSeen).toBe(1);
  });
});

describe("keyboard navigation", () => {
  const key = (el: HTMLElement, k: string) => fireEvent.keyDown(el, { key: k });

  it("the whole grid is a single tab stop (roving tabindex)", async () => {
    backend({ seats: [ok()] });
    await mount();
    const stops = screen.getAllByRole("button", { name: /^Seat / }).filter((b) => b.tabIndex === 0);
    expect(stops).toHaveLength(1);
    expect(stops[0]).toBe(seat("A1"));
  });

  it("arrow keys move focus, clamp to the shorter row, Home/End jump, and the tab stop follows", async () => {
    backend({ seats: [ok()] });
    await mount();
    const b7 = seat("B7");
    act(() => b7.focus());
    key(b7, "ArrowUp"); // A has only 2 seats: column 7 clamps to A2
    expect(document.activeElement).toBe(seat("A2"));
    key(seat("A2"), "ArrowRight"); // edge: stays
    expect(document.activeElement).toBe(seat("A2"));
    key(seat("A2"), "ArrowDown");
    expect(document.activeElement).toBe(seat("B2"));
    key(seat("B2"), "End");
    expect(document.activeElement).toBe(seat("B12"));
    key(seat("B12"), "Home");
    expect(document.activeElement).toBe(seat("B1"));
    expect(seat("B1").tabIndex).toBe(0);
    expect(seat("A1").tabIndex).toBe(-1);
  });

  it("unavailable seats can be focused (and are announced) but cannot be selected", async () => {
    backend({ seats: [ok({ A2: "booked" })] });
    await mount();
    key(seat("A1"), "ArrowRight");
    expect(document.activeElement).toBe(seat("A2"));
    fireEvent.click(seat("A2"));
    expect(seat("A2")).toHaveAttribute("aria-pressed", "false");
  });

  it("arrow keys are captured (no page scroll); other keys are left alone", async () => {
    backend({ seats: [ok()] });
    await mount();
    const e = new KeyboardEvent("keydown", { key: "a", bubbles: true, cancelable: true });
    seat("A1").dispatchEvent(e);
    expect(e.defaultPrevented).toBe(false);
    const arrow = new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true });
    seat("A1").dispatchEvent(arrow);
    expect(arrow.defaultPrevented).toBe(true); // arrows must not scroll the page
  });
});

describe("holding seats", () => {
  it("labels the button with the count and total, and is disabled with nothing selected", async () => {
    backend({});
    await mount();
    expect(cta()).toBeDisabled();
    fireEvent.click(seat("A1"));
    fireEvent.click(seat("B1"));
    expect(cta()).toHaveTextContent("Hold 2 seats · ₹1,350");
  });

  it("sends the show, the seat IDS (not labels) and an Idempotency-Key, then opens the order", async () => {
    const b = backend({ orders: [{ status: 201, body: orderBody }] });
    await mount();
    fireEvent.click(seat("A1"));
    await act(async () => void fireEvent.click(cta()));
    await advance(0);

    const [call] = b.orderCalls();
    expect(JSON.parse(call.init.body as string)).toEqual({ show_id: "s1", seat_ids: ["id-A1"] });
    expect(header(call, "Idempotency-Key")).toBeTruthy();
    expect(header(call, "Authorization")).toBe("Bearer tok");
    expect(mocks.push).toHaveBeenCalledWith("/orders/o1");
    expect(sessionStorage.getItem("eventx:selection:s1")).toBeNull(); // consumed
  });

  it("a double click makes ONE request (the button locks while holding)", async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    const b = backend({ orders: [{ status: 201, body: orderBody }] });
    const inner = globalThis.fetch;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      if (url === "/api/booking/orders") await gate;
      return inner(url, init);
    });
    await mount();
    fireEvent.click(seat("A1"));
    fireEvent.click(cta());
    fireEvent.click(cta());
    fireEvent.click(cta());
    expect(cta()).toBeDisabled();
    expect(cta()).toHaveTextContent(/holding/i);
    await act(async () => release());
    await advance(0);
    expect(b.orderCalls()).toHaveLength(1);
  });

  it("after a network failure the retry carries the SAME key, so it cannot hold twice", async () => {
    const b = backend({ orders: [NETWORK_DOWN, { status: 201, body: orderBody }] });
    await mount();
    fireEvent.click(seat("A1"));
    await act(async () => void fireEvent.click(cta()));
    await advance(0);
    expect(screen.getByText(/safe: you will not hold the seats twice/i)).toBeInTheDocument();
    expect(mocks.push).not.toHaveBeenCalled();

    await act(async () => void fireEvent.click(cta()));
    await advance(0);
    const [first, second] = b.orderCalls();
    expect(header(second, "Idempotency-Key")).toBe(header(first, "Idempotency-Key"));
    expect(mocks.push).toHaveBeenCalledWith("/orders/o1");
  });

  it("409: says so, re-reads availability, and the lost seat leaves the selection", async () => {
    const b = backend({ seats: [ok(), ok({ A1: "held" })], orders: [fail(409, "seats_unavailable")] });
    await mount();
    fireEvent.click(seat("A1"));
    fireEvent.click(seat("B1"));
    await act(async () => void fireEvent.click(cta()));
    await advance(0);

    expect(screen.getAllByText(/just taken by someone else/).length).toBeGreaterThan(0);
    expect(b.seatCalls().length).toBeGreaterThanOrEqual(2); // refreshed immediately, not after 5s
    expect(seat("A1")).toHaveAttribute("aria-disabled", "true");
    expect(seat("B1")).toHaveAttribute("aria-pressed", "true"); // the still-free seat stays chosen
    expect(mocks.push).not.toHaveBeenCalled();
  });

  it("a definite refusal drops the key, so the next attempt is a fresh intent", async () => {
    const b = backend({ orders: [fail(409, "seats_unavailable"), { status: 201, body: orderBody }] });
    await mount();
    fireEvent.click(seat("B1"));
    await act(async () => void fireEvent.click(cta()));
    await advance(0);
    await act(async () => void fireEvent.click(cta()));
    await advance(0);
    const [first, second] = b.orderCalls();
    expect(header(second, "Idempotency-Key")).not.toBe(header(first, "Idempotency-Key"));
  });

  it("signed out: the button says so and sends the visitor to sign in, remembering their seats", async () => {
    mocks.auth.status = "anonymous";
    const b = backend({});
    await mount();
    fireEvent.click(seat("B1"));
    fireEvent.click(seat("B2"));
    expect(cta()).toHaveTextContent("Sign in to continue");
    fireEvent.click(cta());

    expect(mocks.push).toHaveBeenCalledWith("/login?next=%2Fmumbai%2Fshows%2Fs1");
    expect(JSON.parse(sessionStorage.getItem("eventx:selection:s1")!)).toEqual(["B1", "B2"]);
    expect(b.orderCalls()).toHaveLength(0); // nothing was held
  });

  it("coming back from sign-in, the remembered seats are selected again", async () => {
    sessionStorage.setItem("eventx:selection:s1", JSON.stringify(["B1", "B2"]));
    backend({});
    await mount();
    expect(seat("B1")).toHaveAttribute("aria-pressed", "true");
    expect(seat("B2")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("total").textContent).toBe("₹900");
  });

  it("restored seats that were taken in the meantime are dropped, with an explanation", async () => {
    sessionStorage.setItem("eventx:selection:s1", JSON.stringify(["B1", "B2"]));
    backend({ seats: [ok({ B1: "booked" })] });
    await mount();
    expect(seat("B1")).toHaveAttribute("aria-pressed", "false");
    expect(seat("B2")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText(/B1 was just taken/)).toBeInTheDocument();
  });

  it("if the session has expired (401 even after a refresh), it goes to sign in instead of failing", async () => {
    backend({ orders: [fail(401, "unauthorized")], refresh: fail(401, "invalid_refresh") });
    await mount();
    fireEvent.click(seat("B1"));
    await act(async () => void fireEvent.click(cta()));
    await advance(0);
    expect(mocks.push).toHaveBeenCalledWith("/login?next=%2Fmumbai%2Fshows%2Fs1");
  });

  it("waits for the account check before treating the visitor as signed out", async () => {
    mocks.auth.status = "loading";
    backend({});
    await mount();
    fireEvent.click(seat("B1"));
    expect(cta()).toBeDisabled();
  });
});
