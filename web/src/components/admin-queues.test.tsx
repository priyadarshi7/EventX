// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Queues, REFRESH_MS } from "./admin/queues";
import { setAccessToken } from "@/lib/api";
import { buildSettings, istFields, type QueueRow } from "@/lib/queue-admin";

const NOW = Date.parse("2026-12-01T06:00:00Z"); // 11:30 in India

const events = [
  { id: "e1", title: "Sunburn Arena Tour" },
  { id: "e2", title: "Midnight in Mumbai" },
];
const row = (over: Partial<QueueRow> = {}): QueueRow => ({
  event_id: "e1", state: "selling", sale_starts_at: "2026-12-01T05:00:00Z", closes_at: "2026-12-02T05:00:00Z",
  admit_per_minute: 100, window_seconds: 240, max_tickets: 4, waiting: 1250, admitted: 380, ...over,
});

type Reply = { status: number; body?: unknown };

function backend(start: { items?: QueueRow[]; unreachable?: string[]; put?: Reply; del?: Reply } = {}) {
  const world = { items: start.items ?? [row()], unreachable: start.unreachable ?? [], put: start.put, del: start.del };
  const calls: { line: string; body?: unknown; auth?: string }[] = [];
  const json = (status: number, body: unknown) => new Response(status === 204 ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const line = `${init.method ?? "GET"} ${url}`;
    calls.push({ line, body: typeof init.body === "string" ? JSON.parse(init.body) : undefined, auth: (init.headers as Record<string, string> | undefined)?.Authorization });
    if (line === "GET /api/queue/admin/queues") return json(200, { items: world.items, unreachable: world.unreachable });
    if (line === "GET /api/catalog/events?limit=100") return json(200, { items: events });
    if (line.startsWith("PUT /api/queue/admin/queues/")) return json(world.put?.status ?? 200, world.put?.body ?? {});
    if (line.startsWith("DELETE /api/queue/admin/queues/")) {
      if (!world.del) world.items = [];
      return json(world.del?.status ?? 204, world.del?.body);
    }
    throw new Error("unexpected fetch " + line);
  });
  return { world, calls, sent: (method: string) => calls.filter((c) => c.line.startsWith(method)) };
}

const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
async function mount() {
  render(<Queues />);
  await advance(0);
}
const fail = (status: number, code: string): Reply => ({ status, body: { error: { code, message: code } } });
const item = (name: string) => within(screen.getByRole("listitem", { name }));
const press = async (name: string | RegExp) => {
  fireEvent.click(screen.getByRole("button", { name }));
  await advance(0);
};
const type = (label: RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

beforeEach(() => {
  vi.useFakeTimers({ now: NOW, toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
  setAccessToken("tok");
  Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the sale queues page", () => {
  it("shows each sale by name with its live figures, as the admin", async () => {
    const b = backend();
    await mount();
    const card = item("Sunburn Arena Tour");
    expect(card.getByText("Selling")).toBeInTheDocument();
    expect(card.getByText("1,250")).toBeInTheDocument();
    expect(card.getByText("380")).toBeInTheDocument();
    expect(card.getByText("4 min · 4")).toBeInTheDocument();
    expect(b.calls.find((c) => c.line === "GET /api/queue/admin/queues")?.auth).toBe("Bearer tok");
  });

  it("refreshes the figures while in view, and not while hidden", async () => {
    const b = backend();
    await mount();
    b.world.items = [row({ waiting: 900 })];
    await advance(REFRESH_MS);
    expect(item("Sunburn Arena Tour").getByText("900")).toBeInTheDocument();
    Object.defineProperty(document, "visibilityState", { value: "hidden", configurable: true });
    const n = b.sent("GET /api/queue").length;
    await advance(REFRESH_MS * 3);
    expect(b.sent("GET /api/queue")).toHaveLength(n);
  });

  it("creates a queue from India time, warning that sales close at once", async () => {
    const b = backend({ items: [] });
    await mount();
    expect(screen.getByText("No queues")).toBeInTheDocument();
    await press("New queue");
    expect(screen.getByText(/nobody can book it until the sale starts/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Event"), { target: { value: "e2" } });
    type(/Sale date/, "2026-12-02");
    type(/Sale time/, "12:00");
    type(/Per minute/, "200");
    expect(screen.getByText(/Up to about 800 buyers/)).toBeInTheDocument();
    await press("Switch queue on");
    expect(b.sent("PUT")[0]).toMatchObject({
      line: "PUT /api/queue/admin/queues/e2",
      body: { sale_starts_at: "2026-12-02T06:30:00.000Z", admit_per_minute: 200, window_seconds: 240, max_tickets: 4 },
    });
    expect(screen.getByRole("status")).toHaveTextContent("Midnight in Mumbai is saved");
  });

  it("does not offer an event that is already queued", async () => {
    backend();
    await mount();
    await press("New queue");
    const options = within(screen.getByLabelText("Event")).getAllByRole("option").map((o) => o.textContent);
    expect(options).toEqual(["Choose an event…", "Midnight in Mumbai"]);
  });

  it("sends nothing until the form is right", async () => {
    const b = backend({ items: [] });
    await mount();
    await press("New queue");
    type(/Sale date/, "2026-12-01");
    type(/Sale time/, "11:00"); // half an hour ago
    type(/Tickets/, "11");
    await press("Switch queue on");
    for (const text of ["Choose an event.", "The sale must start in the future.", "A whole number from 1 to 10."]) {
      expect(screen.getByText(text)).toBeInTheDocument();
    }
    expect(b.sent("PUT")).toHaveLength(0);
  });

  it("changes a running sale without moving its start", async () => {
    const b = backend();
    await mount();
    await press("Change");
    expect(screen.queryByLabelText(/Sale date/)).not.toBeInTheDocument();
    expect(screen.queryByText(/nobody can book it/)).not.toBeInTheDocument();
    type(/Per minute/, "150");
    await press("Save changes");
    expect(b.sent("PUT")[0].body).toEqual({ sale_starts_at: "2026-12-01T05:00:00Z", admit_per_minute: 150, window_seconds: 240, max_tickets: 4 });
  });

  it("says exactly what is half done when saving fails", async () => {
    const b = backend({ put: fail(503, "queue_unavailable") });
    await mount();
    await press("Change");
    await press("Save changes");
    expect(screen.getByRole("alert")).toHaveTextContent("Booking is now closed for this event, but the queue could not be saved");
    b.world.put = fail(502, "booking_unavailable");
    await press("Save changes");
    expect(screen.getByRole("alert")).toHaveTextContent("nothing changed");
  });

  it("switches a queue off only after saying who loses their place", async () => {
    const b = backend();
    await mount();
    await press("Switch off");
    expect(screen.getByText(/1,250 waiting buyers lose their places/)).toBeInTheDocument();
    expect(b.sent("DELETE")).toHaveLength(0);
    await press("Yes, open sales");
    expect(b.sent("DELETE")[0].line).toBe("DELETE /api/queue/admin/queues/e1");
    expect(screen.getByText("No queues")).toBeInTheDocument();
  });

  it("flags a sale nobody can buy, and offers to reopen it", async () => {
    const b = backend({ items: [row({ state: "stranded", sale_starts_at: undefined, waiting: 0, admitted: 0 })] });
    await mount();
    const card = item("Sunburn Arena Tour");
    expect(card.getByText(/nobody can buy/)).toBeInTheDocument();
    expect(card.queryByText("Waiting")).not.toBeInTheDocument();
    fireEvent.click(card.getByRole("button", { name: "Reopen sales" }));
    await advance(0);
    await press("Yes, open sales");
    expect(b.sent("DELETE")).toHaveLength(1);
  });

  it("flags a queue that is not enforced", async () => {
    backend({ items: [row({ state: "unguarded" })] });
    await mount();
    expect(item("Sunburn Arena Tour").getByText(/anyone can buy/)).toBeInTheDocument();
  });

  it("says which half of the picture is missing", async () => {
    backend({ items: [row({ state: "unknown", sale_starts_at: undefined })], unreachable: ["queue"] });
    await mount();
    expect(screen.getByRole("alert")).toHaveTextContent("The queues cannot be read");
    expect(screen.queryByRole("button", { name: "Change" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reopen sales" })).toBeInTheDocument();
  });

  it("does not claim there are no queues when it cannot see them", async () => {
    backend({ items: [], unreachable: ["queue"] });
    await mount();
    expect(screen.queryByText("No queues")).not.toBeInTheDocument();
  });
});

describe("queue settings", () => {
  const form = { date: "2026-12-02", time: "12:00", perMinute: "60", minutes: "4", tickets: "4" };
  it("refuses what the server would refuse", () => {
    for (const bad of [{ perMinute: "0" }, { perMinute: "1.5" }, { perMinute: "" }, { perMinute: "60001" }, { minutes: "31" }, { minutes: "0" }, { tickets: "0" }, { date: "2026-02-30" }]) {
      expect(buildSettings({ ...form, ...bad }, NOW).ok, JSON.stringify(bad)).toBe(false);
    }
    expect(buildSettings(form, NOW).ok).toBe(true);
  });
  it("round-trips India time", () => {
    expect(istFields("2026-12-01T18:45:00Z")).toEqual({ date: "2026-12-02", time: "00:15" });
  });
});
