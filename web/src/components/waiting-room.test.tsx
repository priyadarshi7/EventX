// @vitest-environment jsdom
// The seat picker in front of a queued show: a fake booking and waiting room behind fetch.
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SeatPicker } from "./seat-picker";
import { setAccessToken } from "@/lib/api";
import { readPass, savePass } from "@/lib/pass";
import { MAX_DELAY_MS, describeWait, pollDelayMs } from "@/lib/queue";
import type { QueuePlace, Seat } from "@/lib/types";

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  auth: { status: "authenticated" as "authenticated" | "anonymous" | "loading", user: { id: "me" } as { id: string } | null },
}));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: mocks.push }),
  usePathname: () => "/mumbai/shows/s1",
}));
vi.mock("@/components/auth-provider", () => ({ useAuth: () => mocks.auth }));

const NOW = Date.parse("2026-12-01T06:00:00Z");
const iso = (secondsFromNow: number) => new Date(Date.now() + secondsFromNow * 1000).toISOString();

const seats: Seat[] = Array.from({ length: 6 }, (_, i) => ({ id: `id-A${i + 1}`, label: `A${i + 1}`, tier: "prime", price_paise: 45000, status: "available" }));

interface World {
  gated: boolean;
  /** The pass booking accepts right now; anything else is refused. */
  accepts: string | null;
  /** What the waiting room answers: a place, or an HTTP failure. */
  place: () => QueuePlace | number;
  order?: { status: number; code: string };
}

function backend(start: Partial<World> = {}) {
  const world: World = { gated: true, accepts: "PASS-1", place: () => ({ state: "queued", position: 42, approx_wait_seconds: 300, poll_after_seconds: 5 }), ...start };
  const calls: { line: string; pass?: string; auth?: string }[] = [];
  const json = (status: number, body: unknown) =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", Date: new Date(Date.now()).toUTCString() } });

  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const headers = (init.headers ?? {}) as Record<string, string>;
    calls.push({ line: `${init.method ?? "GET"} ${url}`, pass: headers["X-Admission-Pass"], auth: headers["Authorization"] });
    if (url === "/api/booking/shows/s1/seats") {
      if (!world.gated) return json(200, { seats });
      if (!headers["Authorization"]) return json(401, { error: { code: "unauthorized", message: "x" } });
      if (headers["X-Admission-Pass"] !== world.accepts) return json(403, { error: { code: "admission_required", message: "x" }, event_id: "e1" });
      return json(200, { seats });
    }
    if (url.startsWith("/api/queue/queues/e1/")) {
      const p = world.place();
      return typeof p === "number" ? json(p, { error: { code: "queue_unavailable", message: "x" } }) : json(200, p);
    }
    if (url === "/api/booking/orders") return json(world.order?.status ?? 500, { error: { code: world.order?.code ?? "x", message: "x" } });
    if (url === "/api/auth/refresh") return json(401, { error: { code: "invalid_refresh", message: "x" } });
    throw new Error("unexpected fetch " + url);
  });
  const lines = (part: string) => calls.filter((c) => c.line.includes(part));
  return { world, calls, joins: () => lines("/join"), asks: () => lines("/queues/"), seatReads: () => lines("/seats") };
}

const admitted = (pass: string, seconds = 240, maxTickets = 4): QueuePlace => ({ state: "admitted", pass, admitted_until: iso(seconds), max_tickets: maxTickets });
const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

async function mount() {
  render(<SeatPicker showId="s1" eventId="e1" layout={[{ row: "A", seats: 6, tier: "prime" }]} prices={[]} />);
  await advance(0);
}
const seat = (label: string) => screen.getByRole("button", { name: new RegExp(`^Seat ${label},`) });
const heading = () => screen.getAllByRole("heading").map((h) => h.textContent);

let visibility = "visible";

beforeEach(() => {
  vi.useFakeTimers({ now: NOW, toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
  vi.spyOn(Math, "random").mockReturnValue(0);
  sessionStorage.clear();
  mocks.push.mockClear();
  mocks.auth.status = "authenticated";
  mocks.auth.user = { id: "me" };
  setAccessToken("tok");
  visibility = "visible";
  Object.defineProperty(document, "visibilityState", { get: () => visibility, configurable: true });
  document.title = "Choose your seats";
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("a queued show", () => {
  it("asks a visitor to sign in, and does not touch the queue", async () => {
    mocks.auth.status = "anonymous";
    mocks.auth.user = null;
    setAccessToken(null);
    const b = backend();
    await mount();
    fireEvent.click(screen.getByRole("button", { name: "Sign in to join" }));
    expect(mocks.push).toHaveBeenCalledWith("/login?next=%2Fmumbai%2Fshows%2Fs1");
    expect(b.asks()).toHaveLength(0);
  });

  it("joins a newcomer by itself and shows their place", async () => {
    let joined = false;
    const b = backend();
    b.world.place = () => {
      const last = b.asks().at(-1)!.line;
      joined ||= last.endsWith("/join");
      return joined ? { state: "queued", position: 1204, approx_wait_seconds: 720, poll_after_seconds: 30 } : { state: "none", poll_after_seconds: 30 };
    };
    await mount();
    await advance(10);
    expect(b.asks().map((c) => c.line)).toEqual(["GET /api/queue/queues/e1/me", "POST /api/queue/queues/e1/join"]);
    expect(screen.getByText("1,204")).toBeInTheDocument();
    expect(screen.getByText("about 12 minutes")).toBeInTheDocument();
    expect(document.title).toBe("#1,204 in line · eventX");
  });

  it("stops asking booking while the buyer waits", async () => {
    const b = backend();
    await mount();
    const before = b.seatReads().length;
    await advance(120_000);
    expect(b.seatReads()).toHaveLength(before);
    expect(b.asks().length).toBeGreaterThan(10);
  });

  it("asks as often as the server says", async () => {
    const b = backend();
    await mount();
    expect(b.asks()).toHaveLength(1);
    await advance(4_900);
    expect(b.asks()).toHaveLength(1);
    await advance(200);
    expect(b.asks()).toHaveLength(2);
  });

  it("keeps asking while the tab is hidden, so the place is not lost, and asks at once on return", async () => {
    const b = backend();
    await mount();
    visibility = "hidden";
    document.dispatchEvent(new Event("visibilitychange"));
    await advance(60_000);
    expect(b.asks().length).toBeGreaterThanOrEqual(10);
    const n = b.asks().length;
    visibility = "visible";
    document.dispatchEvent(new Event("visibilitychange"));
    await advance(0);
    expect(b.asks()).toHaveLength(n + 1);
  });

  it("opens the seats with the pass when the turn comes, and caps the choice", async () => {
    let turn = false;
    const b = backend();
    b.world.place = () => (turn ? admitted("PASS-1", 240, 2) : { state: "queued", position: 1, approx_wait_seconds: 5, poll_after_seconds: 2 });
    await mount();
    turn = true;
    await advance(2_100);

    expect(b.seatReads().at(-1)).toMatchObject({ pass: "PASS-1", auth: "Bearer tok" });
    expect(screen.getByRole("timer", { name: "Time left to choose seats" })).toHaveTextContent(/0[34]:\d\d/);
    fireEvent.click(seat("A1"));
    fireEvent.click(seat("A2"));
    fireEvent.click(seat("A3"));
    expect(seat("A3")).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByRole("status")).toHaveTextContent("up to 2 seats in this sale");
    expect(document.title).toBe("Choose your seats");

    const asked = b.asks().length;
    await advance(30_000);
    expect(b.asks()).toHaveLength(asked); // the waiting room is gone once we are in
  });

  it("uses a stored pass after a reload, without needing the queue", async () => {
    savePass("e1", { userId: "me", pass: "PASS-1", until: NOW + 100_000, skewMs: 0, maxTickets: 4 });
    const b = backend({ place: () => 503 });
    await mount();
    expect(seat("A1")).toBeInTheDocument();
    expect(b.asks()).toHaveLength(0);
  });

  it("sends the buyer back to the queue when the turn runs out, and lets THEM choose to rejoin", async () => {
    savePass("e1", { userId: "me", pass: "PASS-1", until: NOW + 3_000, skewMs: 0, maxTickets: 4 });
    const b = backend({ place: () => ({ state: "none", poll_after_seconds: 30 }) });
    await mount();
    expect(seat("A1")).toBeInTheDocument();
    await advance(5_000);

    expect(heading()).toContain("Your turn has ended");
    expect(b.joins()).toHaveLength(0);
    b.world.place = () => ({ state: "queued", position: 900, approx_wait_seconds: 60, poll_after_seconds: 6 });
    fireEvent.click(screen.getByRole("button", { name: "Join the queue again" }));
    await advance(0);
    expect(b.joins()).toHaveLength(1);
    expect(screen.getByText("900")).toBeInTheDocument();
    expect(readPass("e1")).toBeNull();
  });

  it("does not silently rejoin someone who was dropped while waiting", async () => {
    let gone = false;
    const b = backend();
    b.world.place = () => (gone ? { state: "none", poll_after_seconds: 30 } : { state: "queued", position: 3, poll_after_seconds: 2 });
    await mount();
    gone = true;
    await advance(2_100);
    expect(heading()).toContain("You lost your place");
    expect(b.joins()).toHaveLength(0);
  });

  it("another account's old turn does not count for this one", async () => {
    savePass("e1", { userId: "someone-else", pass: "OLD", until: NOW - 1000, skewMs: 0, maxTickets: 4 });
    const b = backend({ place: () => ({ state: "none", poll_after_seconds: 30 }) });
    await mount();
    await advance(10);
    expect(b.joins().length).toBeGreaterThan(0);
  });

  it("keeps the last place on screen through a queue outage, backing off", async () => {
    let down = false;
    const b = backend();
    b.world.place = () => (down ? 503 : { state: "queued", position: 17, approx_wait_seconds: 40, poll_after_seconds: 2 });
    await mount();
    down = true;
    await advance(60_000);
    expect(screen.getByText("17")).toBeInTheDocument();
    expect(document.body).toHaveTextContent("Your place is kept");
    const failed = b.asks().length - 1;
    expect(failed).toBeGreaterThanOrEqual(4);
    expect(failed).toBeLessThanOrEqual(6); // 2, 4, 8, 16, 30 seconds apart, not every 2
    down = false;
    await advance(MAX_DELAY_MS);
    expect(document.body).not.toHaveTextContent("Your place is kept");
  });

  it("does not hammer anything if booking refuses a fresh pass", async () => {
    const b = backend({ accepts: "something else", place: () => admitted("PASS-1") });
    await mount();
    await advance(60_000);
    expect(b.asks().length).toBeLessThanOrEqual(7);
    expect(b.seatReads().length).toBeLessThanOrEqual(8);
    expect(heading()).toContain("It's your turn");
  });

  it("opens the seats when the queue is switched off", async () => {
    const b = backend({ place: () => ({ state: "queued", position: 5, poll_after_seconds: 2 }) });
    await mount();
    b.world.gated = false;
    b.world.place = () => ({ state: "no_queue" });
    await advance(2_100);
    expect(seat("A1")).toBeInTheDocument();
  });

  it("explains the ticket limit when booking refuses a hold", async () => {
    savePass("e1", { userId: "me", pass: "PASS-1", until: NOW + 100_000, skewMs: 0, maxTickets: 4 });
    const b = backend({ order: { status: 409, code: "ticket_limit_reached" } });
    await mount();
    fireEvent.click(seat("A1"));
    fireEvent.click(screen.getByRole("button", { name: /^Hold 1 seat/ }));
    await advance(0);
    expect(b.calls.find((c) => c.line === "POST /api/booking/orders")?.pass).toBe("PASS-1");
    expect(screen.getByRole("status")).toHaveTextContent("allows 4 tickets per account");
  });

  it("returns to the queue when a hold is refused for want of a turn", async () => {
    savePass("e1", { userId: "me", pass: "PASS-1", until: NOW + 100_000, skewMs: 0, maxTickets: 4 });
    const b = backend({ order: { status: 403, code: "admission_required" } });
    await mount();
    fireEvent.click(seat("A1"));
    b.world.accepts = "PASS-2";
    fireEvent.click(screen.getByRole("button", { name: /^Hold 1 seat/ }));
    await advance(0);
    expect(screen.getByText("42")).toBeInTheDocument();
  });
});

describe("when to ask again", () => {
  it("follows the server and adds a random bit", () => {
    expect(pollDelayMs(10, 0)).toBe(10_000);
    expect(pollDelayMs(10, 0.5)).toBe(11_500);
    expect(pollDelayMs(undefined, 0)).toBe(5_000);
    expect(pollDelayMs(0, 0)).toBe(1_000);
  });
  it("never waits so long that the queue gives up on us", () => {
    expect(pollDelayMs(3600, 0.999)).toBe(MAX_DELAY_MS);
    expect(MAX_DELAY_MS).toBeLessThan(60_000); // the queue drops a buyer after 120 s of silence
  });
  it("describes a wait in words", () => {
    expect([describeWait(10), describeWait(60), describeWait(725), describeWait(3600), describeWait(3900)]).toEqual([
      "less than a minute",
      "about 1 minute",
      "about 12 minutes",
      "about 1 hr",
      "about 1 hr 5 min",
    ]);
  });
});
