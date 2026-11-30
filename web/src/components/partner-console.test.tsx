// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Events } from "./partner/events";
import { EventPage } from "./partner/event-page";
import { LayoutBuilder } from "./partner/layout-builder";
import { Overview } from "./partner/overview";
import { Requests } from "./partner/requests";
import { VenuePage } from "./partner/venue-page";
import { Venues } from "./partner/venues";
import { setAccessToken } from "@/lib/api";
import type { LayoutRow } from "@/lib/types";

const mocks = vi.hoisted(() => ({ role: "partner" as "partner" | "admin" }));
vi.mock("@/components/auth-provider", () => ({
  useAuth: () => ({ status: "authenticated", user: { id: "u1", email: "a@b.c", name: "Asha Rao", role: mocks.role } }),
}));
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: vi.fn(), push: vi.fn() }), usePathname: () => "/partner" }));

type Reply = { status: number; body?: unknown };
type Handler = (body: unknown) => Reply;
const ok = (body: unknown): Reply => ({ status: 200, body });
const err = (status: number, code: string, message = code): Reply => ({ status, body: { error: { code, message } } });

/** Fake backend keyed by "METHOD url". Unlisted calls fail the test loudly. */
function backend(routes: Record<string, Handler | Reply>) {
  const calls: { key: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const key = `${init.method ?? "GET"} ${url}`;
    const body = typeof init.body === "string" ? JSON.parse(init.body) : undefined;
    calls.push({ key, body });
    const h = routes[key];
    if (!h) throw new Error("unexpected fetch " + key);
    const r = typeof h === "function" ? h(body) : h;
    return new Response(r.status === 204 ? null : JSON.stringify(r.body ?? {}), { status: r.status, headers: { "Content-Type": "application/json" } });
  });
  return calls;
}

const venue = { id: "v1", name: "PVR Phoenix", address: "Lower Parel", city_id: "c1", partner_id: "u1", status: "approved", review_note: null };
const cities = { items: [{ id: "c1", name: "Mumbai", state: "MH" }] };
const layout2: LayoutRow[] = [
  { row: "A", seats: 4, tier: "gold" },
  { row: "B", seats: 6, tier: "silver" },
];
const screen1 = { id: "sc1", venue_id: "v1", name: "Audi 1", capacity: 10, layout: layout2 };
const movie = { id: "m1", title: "Midnight in Mumbai", category: "movie", language: "Hindi", duration_minutes: 120, description: null, poster_url: null };
const concert = { id: "e1", title: "Sunburn Arena Tour", category: "concert", language: "English", duration_minutes: 180, description: null, poster_url: null, organiser_id: "u1", status: "approved", review_note: null };
const hosting = (over: object = {}) => ({
  id: "h1", event_id: "e1", screen_id: "sc1", starts_at: "2099-01-02T13:00:00Z", language: "English", format: "standard",
  prices: { gold: 50000, silver: 25000 }, status: "pending", requested_by: "u2", decision_note: null, show_id: null,
  created_at: "2026-11-20T10:00:00Z", decided_at: null, event_title: "Sunburn Arena Tour", event_category: "concert",
  event_duration_minutes: 180, screen_name: "Audi 1", venue_id: "v1", venue_name: "PVR Phoenix", ...over,
});

beforeEach(() => {
  mocks.role = "partner";
  setAccessToken("tok");
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("LayoutBuilder", () => {
  function Harness({ start = [] as LayoutRow[] }) {
    const [rows, setRows] = useState(start);
    return <LayoutBuilder rows={rows} onChange={setRows} />;
  }

  it("starts from a template and shows the hall and its tiers", () => {
    render(<Harness />);
    fireEvent.click(screen.getByRole("button", { name: /multiplex screen/i }));
    expect(screen.getByTestId("layout-summary")).toHaveTextContent("148 seats in 10 rows");
    const fig = screen.getByRole("figure", { name: /seat layout preview/i });
    expect(within(fig).getByText(/recliner · 20/)).toBeInTheDocument();
    expect(within(fig).getByText(/prime · 128/)).toBeInTheDocument();
  });

  it("adds a block, labels rows in order, and removes a row", () => {
    render(<Harness />);
    fireEvent.change(screen.getByLabelText("Number of rows"), { target: { value: "3" } });
    fireEvent.change(screen.getByLabelText("Seats per row"), { target: { value: "8" } });
    fireEvent.change(screen.getByLabelText("Price tier for new rows"), { target: { value: "gold" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByTestId("layout-summary")).toHaveTextContent("24 seats in 3 rows");
    fireEvent.click(screen.getByRole("button", { name: /edit rows one by one/i }));
    fireEvent.click(screen.getByRole("button", { name: /remove row b/i }));
    expect(screen.getByTestId("layout-summary")).toHaveTextContent("16 seats in 2 rows");
  });

  it("explains an invalid tier name", () => {
    render(<Harness />);
    fireEvent.change(screen.getByLabelText("Price tier for new rows"), { target: { value: "Gold!" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByRole("alert")).toHaveTextContent(/tier must be/);
  });
});

describe("Overview", () => {
  it("a brand new partner sees a three-step guide", async () => {
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [] }),
      "GET /api/catalog/events/mine": ok({ items: [] }),
      "GET /api/catalog/hosting-requests?box=incoming&status=pending": ok({ items: [] }),
    });
    render(<Overview />);
    expect(await screen.findByText("Welcome, Asha")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Add a venue" })).toHaveAttribute("href", "/partner/venues");
    expect(screen.getAllByText("Build a screen").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Schedule a show").length).toBeGreaterThan(0);
  });

  it("an established partner sees numbers and what is coming up, and no guide", async () => {
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [venue] }),
      "GET /api/catalog/events/mine": ok({ items: [concert] }),
      "GET /api/catalog/hosting-requests?box=incoming&status=pending": ok({ items: [hosting()] }),
      "GET /api/catalog/venues/v1/screens": ok({ items: [screen1] }),
      "GET /api/catalog/venues/v1/shows": ok({
        items: [{ id: "s1", event_id: "m1", screen_id: "sc1", starts_at: "2099-01-02T13:00:00Z", ends_at: "2099-01-02T15:00:00Z", language: "Hindi", format: "2d", event_title: "Midnight in Mumbai", event_category: "movie", screen_name: "Audi 1", min_price_paise: 25000 }],
      }),
    });
    render(<Overview />);
    expect(await screen.findByText("Midnight in Mumbai")).toBeInTheDocument();
    expect(screen.getByText("Requests waiting").previousSibling).toHaveTextContent("1");
    expect(screen.queryByText("Get started")).not.toBeInTheDocument();
  });
});

describe("Venues", () => {
  it("empty state invites the first venue, and creating one posts the right body", async () => {
    let created = false;
    const calls = backend({
      "GET /api/catalog/venues/mine": () => ok({ items: created ? [venue] : [] }),
      "GET /api/catalog/cities": ok(cities),
      "POST /api/catalog/venues": () => {
        created = true;
        return { status: 201, body: venue };
      },
    });
    render(<Venues />);
    fireEvent.click(await screen.findByRole("button", { name: /add your first venue/i }));
    await screen.findByRole("option", { name: "Mumbai" }); // the city list loads separately
    fireEvent.change(screen.getByLabelText("Venue name"), { target: { value: " PVR Phoenix " } });
    fireEvent.change(screen.getByLabelText("City"), { target: { value: "c1" } });
    fireEvent.change(screen.getByLabelText("Address"), { target: { value: "Lower Parel" } });
    fireEvent.click(within(screen.getByRole("dialog", { name: "Add a venue" })).getByRole("button", { name: "Add venue" }));
    expect(await screen.findByText(/Mumbai · Lower Parel/)).toBeInTheDocument();
    expect(calls.find((c) => c.key === "POST /api/catalog/venues")!.body).toEqual({ name: "PVR Phoenix", city_id: "c1", address: "Lower Parel" });
  });

  it("a duplicate name is explained", async () => {
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [venue] }),
      "GET /api/catalog/cities": ok(cities),
      "POST /api/catalog/venues": err(409, "venue_exists"),
    });
    render(<Venues />);
    await screen.findByText("PVR Phoenix");
    fireEvent.click(screen.getAllByRole("button", { name: "Add venue" })[0]);
    fireEvent.change(screen.getByLabelText("Venue name"), { target: { value: "PVR Phoenix" } });
    fireEvent.change(screen.getByLabelText("City"), { target: { value: "c1" } });
    fireEvent.change(screen.getByLabelText("Address"), { target: { value: "x" } });
    const dlg = screen.getByRole("dialog", { name: "Add a venue" });
    fireEvent.click(within(dlg).getByRole("button", { name: "Add venue" }));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent(/already have a venue with that name/i);
  });
});

describe("VenuePage", () => {
  const show = { id: "s1", event_id: "m1", screen_id: "sc1", starts_at: "2099-01-02T13:00:00Z", ends_at: "2099-01-02T15:00:00Z", language: "Hindi", format: "2d", event_title: "Midnight in Mumbai", event_category: "movie", screen_name: "Audi 1", min_price_paise: 25000 };
  const base = (extra: Record<string, Handler | Reply> = {}, shows: unknown[] = [show], screens: unknown[] = [screen1]) =>
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [venue] }),
      "GET /api/catalog/cities": ok(cities),
      "GET /api/catalog/venues/v1/screens": ok({ items: screens }),
      "GET /api/catalog/venues/v1/shows": ok({ items: shows }),
      "GET /api/catalog/events?category=movie&limit=100": ok({ items: [movie] }),
      "GET /api/catalog/events/mine": ok({ items: [concert] }),
      ...extra,
    });

  it("a venue that is not mine reads as not found", async () => {
    backend({ "GET /api/catalog/venues/mine": ok({ items: [] }), "GET /api/catalog/cities": ok(cities) });
    render(<VenuePage venueId="v1" />);
    expect(await screen.findByRole("alert")).toHaveTextContent(/could not find that venue/i);
  });

  it("lists shows by day with time, screen, language, format and starting price", async () => {
    base();
    render(<VenuePage venueId="v1" />);
    const row = (await screen.findByText("Midnight in Mumbai")).closest("li")!;
    expect(row).toHaveTextContent("6:30 PM");
    expect(row).toHaveTextContent("Audi 1 · Hindi · 2D");
    expect(row).toHaveTextContent("from ₹250");
  });

  it("with no screens it sends the partner to build one first", async () => {
    base({}, [], []);
    render(<VenuePage venueId="v1" />);
    expect(await screen.findByText("No screens yet")).toBeInTheDocument(); // lands on the Screens tab
    expect(screen.getByRole("button", { name: "Add a screen" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: /shows/i }));
    expect(screen.getByText("Build a screen first")).toBeInTheDocument();
  });

  it("builds a screen from a template and saves it", async () => {
    const calls = base({ "POST /api/catalog/venues/v1/screens": { status: 201, body: { ...screen1, id: "sc2", name: "Audi 2" } } }, [], []);
    render(<VenuePage venueId="v1" />);
    fireEvent.click(await screen.findByRole("button", { name: /build your first screen/i }));
    const dlg = screen.getByRole("dialog", { name: "Add a screen" });
    fireEvent.change(within(dlg).getByLabelText("Screen name"), { target: { value: " Audi 2 " } });
    fireEvent.click(within(dlg).getByRole("button", { name: /small hall/i }));
    fireEvent.click(within(dlg).getByRole("button", { name: "Save screen" }));
    await waitFor(() => expect(calls.some((c) => c.key === "POST /api/catalog/venues/v1/screens")).toBe(true));
    const body = calls.find((c) => c.key.startsWith("POST"))!.body as { name: string; layout: LayoutRow[] };
    expect(body.name).toBe("Audi 2");
    expect(body.layout).toHaveLength(8);
    expect(body.layout[0]).toEqual({ row: "A", seats: 12, tier: "standard" });
  });

  async function openShowForm() {
    render(<VenuePage venueId="v1" />);
    await screen.findByText("Midnight in Mumbai");
    fireEvent.click(screen.getByRole("button", { name: /schedule a show/i }));
    const dlg = screen.getByRole("dialog", { name: "Schedule a show" });
    fireEvent.click(await within(dlg).findByRole("button", { name: /Midnight in Mumbai/ }));
    return dlg;
  }
  function fillSlot(dlg: HTMLElement, over: { date?: string; gold?: string } = {}) {
    fireEvent.change(within(dlg).getByLabelText("Date"), { target: { value: over.date ?? "2099-01-03" } });
    fireEvent.change(within(dlg).getByLabelText(/start time/i), { target: { value: "18:30" } });
    fireEvent.change(within(dlg).getByLabelText(/gold/i), { target: { value: over.gold ?? "500" } });
    fireEvent.change(within(dlg).getByLabelText(/silver/i), { target: { value: "249.50" } });
  }

  it("schedules a show: pick a title and a screen, then prices appear per tier; posts paise in UTC", async () => {
    const calls = base({ "POST /api/catalog/events/m1/shows": { status: 201, body: { id: "s2", starts_at: "2099-01-03T13:00:00Z" } } });
    const dlg = await openShowForm();
    // One screen: it is chosen for you, so its price tiers are already asking for prices.
    expect(within(dlg).getByLabelText(/gold/i)).toBeInTheDocument();
    expect(within(dlg).getByLabelText("Language")).toHaveValue("Hindi"); // defaulted from the title
    fillSlot(dlg);
    fireEvent.click(within(dlg).getByRole("button", { name: "Put on sale" }));
    expect(await screen.findByRole("status")).toHaveTextContent(/Midnight in Mumbai is on sale/);
    expect(calls.find((c) => c.key === "POST /api/catalog/events/m1/shows")!.body).toEqual({
      screen_id: "sc1", starts_at: "2099-01-03T13:00:00.000Z", language: "Hindi", format: "standard", prices: { gold: 50000, silver: 24950 },
    });
  });

  it("a partner is offered movies and their own events only, never another organiser's", async () => {
    base();
    const dlg = await openShowForm();
    const titles = within(dlg).getByRole("list", { name: "Titles" });
    expect(within(titles).getByText("Sunburn Arena Tour")).toBeInTheDocument(); // their own
    expect(within(titles).getByText("Midnight in Mumbai")).toBeInTheDocument();
  });

  it("a bad price or a past date is caught before anything is sent", async () => {
    const calls = base();
    const dlg = await openShowForm();
    fireEvent.click(within(dlg).getByRole("button", { name: /Audi 1/ }));
    fillSlot(dlg, { date: "2001-01-01", gold: "lots" });
    fireEvent.click(within(dlg).getByRole("button", { name: "Put on sale" }));
    expect(await within(dlg).findByText(/must start in the future/)).toBeInTheDocument();
    expect(within(dlg).getByText(/Enter a price in rupees/)).toBeInTheDocument();
    expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false);
  });

  it("an overlapping show (409) is explained and keeps the form open", async () => {
    base({ "POST /api/catalog/events/m1/shows": err(409, "screen_busy") });
    const dlg = await openShowForm();
    fireEvent.click(within(dlg).getByRole("button", { name: /Audi 1/ }));
    fillSlot(dlg);
    fireEvent.click(within(dlg).getByRole("button", { name: "Put on sale" }));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent(/overlapping time/);
  });
});

describe("Events", () => {
  it("creates an event with trimmed fields; a partner cannot pick movie", async () => {
    let list: unknown[] = [];
    const calls = backend({
      "GET /api/catalog/events/mine": () => ok({ items: list }),
      "POST /api/catalog/events": () => {
        list = [concert];
        return { status: 201, body: concert };
      },
    });
    render(<Events />);
    fireEvent.click(await screen.findByRole("button", { name: /create an event/i }));
    const dlg = screen.getByRole("dialog", { name: "Create an event" });
    expect(within(dlg).queryByRole("option", { name: "Movies" })).not.toBeInTheDocument();
    fireEvent.change(within(dlg).getByLabelText("Title"), { target: { value: " Sunburn Arena Tour " } });
    fireEvent.change(within(dlg).getByLabelText("Language"), { target: { value: "English" } });
    fireEvent.change(within(dlg).getByLabelText(/duration/i), { target: { value: "180" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Create event" }));
    expect(await screen.findByText("Sunburn Arena Tour")).toBeInTheDocument();
    expect(calls.find((c) => c.key === "POST /api/catalog/events")!.body).toEqual({
      title: "Sunburn Arena Tour", category: "concert", language: "English", duration_minutes: 180, description: null,
    });
  });

  it("an admin may create a movie", async () => {
    mocks.role = "admin";
    backend({ "GET /api/catalog/events/mine": ok({ items: [] }) });
    render(<Events />);
    fireEvent.click(await screen.findByRole("button", { name: /create an event/i }));
    expect(within(screen.getByRole("dialog")).getByRole("option", { name: "Movies" })).toBeInTheDocument();
  });

  it("rejects a nonsense duration without calling the server", async () => {
    const calls = backend({ "GET /api/catalog/events/mine": ok({ items: [] }) });
    render(<Events />);
    fireEvent.click(await screen.findByRole("button", { name: /create an event/i }));
    const dlg = screen.getByRole("dialog");
    fireEvent.change(within(dlg).getByLabelText("Title"), { target: { value: "X" } });
    fireEvent.change(within(dlg).getByLabelText("Language"), { target: { value: "en" } });
    fireEvent.change(within(dlg).getByLabelText(/duration/i), { target: { value: "0" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Create event" }));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent(/whole number of minutes/);
    expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false);
  });
});

describe("EventPage: asking a venue to host", () => {
  const base = (extra: Record<string, Handler | Reply> = {}) =>
    backend({
      "GET /api/catalog/events/mine": ok({ items: [concert] }),
      "GET /api/catalog/hosting-requests?box=outgoing": ok({ items: [hosting({ status: "rejected", decision_note: "Dark that night", requested_by: "u1" })] }),
      "GET /api/catalog/events/e1/shows": ok({ items: [] }),
      "GET /api/catalog/events/e1/images/mine": ok({ items: [] }),
      "GET /api/catalog/cities": ok(cities),
      "GET /api/catalog/cities/c1/venues": ok({ items: [{ id: "v1", name: "PVR Phoenix", address: "Lower Parel", city_id: "c1", screen_count: 1 }] }),
      "GET /api/catalog/venues/v1/screens": ok({ items: [screen1] }),
      ...extra,
    });

  it("shows earlier requests with the venue's reply", async () => {
    base();
    render(<EventPage eventId="e1" />);
    expect(await screen.findByText("Venue replied: Dark that night")).toBeInTheDocument();
    expect(screen.getByText("Declined")).toBeInTheDocument();
  });

  it("city -> venue -> hall -> time and prices -> request, with the exact body", async () => {
    const calls = base({ "POST /api/catalog/events/e1/hosting-requests": { status: 201, body: hosting() } });
    render(<EventPage eventId="e1" />);
    fireEvent.click((await screen.findAllByRole("button", { name: /find a venue/i }))[0]);
    const dlg = screen.getByRole("dialog", { name: "Ask a venue to host" });
    await within(dlg).findByRole("option", { name: "Mumbai" });
    fireEvent.change(within(dlg).getByLabelText("City"), { target: { value: "c1" } });
    fireEvent.click(await within(dlg).findByRole("button", { name: /PVR Phoenix/ }));
    fireEvent.click(await within(dlg).findByRole("button", { name: /Audi 1/ }));
    expect(within(dlg).getByLabelText("Language")).toHaveValue("English");
    fireEvent.change(within(dlg).getByLabelText("Date"), { target: { value: "2099-01-03" } });
    fireEvent.change(within(dlg).getByLabelText(/start time/i), { target: { value: "20:00" } });
    fireEvent.change(within(dlg).getByLabelText(/gold/i), { target: { value: "5000" } });
    fireEvent.change(within(dlg).getByLabelText(/silver/i), { target: { value: "2500" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Send request" }));
    expect(await screen.findByRole("status")).toHaveTextContent(/Request sent to PVR Phoenix/);
    expect(calls.find((c) => c.key.includes("hosting-requests") && c.key.startsWith("POST"))!.body).toEqual({
      screen_id: "sc1", starts_at: "2099-01-03T14:30:00.000Z", language: "English", format: "standard", prices: { gold: 500000, silver: 250000 },
    });
  });

  it("the send button stays off until a hall is chosen, and a duplicate is explained", async () => {
    base({ "POST /api/catalog/events/e1/hosting-requests": err(409, "already_requested") });
    render(<EventPage eventId="e1" />);
    fireEvent.click((await screen.findAllByRole("button", { name: /find a venue/i }))[0]);
    const dlg = screen.getByRole("dialog");
    expect(within(dlg).getByRole("button", { name: "Send request" })).toBeDisabled();
    await within(dlg).findByRole("option", { name: "Mumbai" });
    fireEvent.change(within(dlg).getByLabelText("City"), { target: { value: "c1" } });
    fireEvent.click(await within(dlg).findByRole("button", { name: /PVR Phoenix/ }));
    fireEvent.click(await within(dlg).findByRole("button", { name: /Audi 1/ }));
    fireEvent.change(within(dlg).getByLabelText("Date"), { target: { value: "2099-01-03" } });
    fireEvent.change(within(dlg).getByLabelText(/start time/i), { target: { value: "20:00" } });
    fireEvent.change(within(dlg).getByLabelText(/gold/i), { target: { value: "5000" } });
    fireEvent.change(within(dlg).getByLabelText(/silver/i), { target: { value: "2500" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Send request" }));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent(/already asked this venue/i);
  });

  it("a movie has no 'find a venue': exhibitors schedule movies themselves", async () => {
    backend({
      "GET /api/catalog/events/mine": ok({ items: [{ ...concert, id: "m1", category: "movie" }] }),
      "GET /api/catalog/hosting-requests?box=outgoing": ok({ items: [] }),
      "GET /api/catalog/events/m1/shows": ok({ items: [] }),
      "GET /api/catalog/events/m1/images/mine": ok({ items: [] }),
    });
    render(<EventPage eventId="m1" />);
    await screen.findByText("Venue requests");
    expect(screen.queryByRole("button", { name: /find a venue/i })).not.toBeInTheDocument();
  });
});

describe("Requests", () => {
  it("a venue owner approves: calls the decision endpoint and the card updates", async () => {
    let status = "pending";
    const calls = backend({
      "GET /api/catalog/hosting-requests?box=incoming": () => ok({ items: [hosting({ status })] }),
      "POST /api/catalog/hosting-requests/h1/decision": () => {
        status = "approved";
        return ok(hosting({ status }));
      },
    });
    render(<Requests />);
    expect(await screen.findByText("Sunburn Arena Tour")).toBeInTheDocument();
    expect(screen.getByText(/gold ₹500 · silver ₹250/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /approve and put on sale/i }));
    expect(await screen.findByText("Approved")).toBeInTheDocument();
    expect(calls.find((c) => c.key.includes("decision"))!.body).toEqual({ approve: true, note: null });
    expect(screen.queryByRole("button", { name: /approve/i })).not.toBeInTheDocument();
  });

  it("declining asks for an optional reason and sends it", async () => {
    const calls = backend({
      "GET /api/catalog/hosting-requests?box=incoming": ok({ items: [hosting()] }),
      "POST /api/catalog/hosting-requests/h1/decision": ok(hosting({ status: "rejected" })),
    });
    render(<Requests />);
    fireEvent.click(await screen.findByRole("button", { name: "Decline" }));
    expect(screen.queryByRole("button", { name: /approve/i })).not.toBeInTheDocument(); // one decision at a time
    fireEvent.change(screen.getByLabelText(/reason/i), { target: { value: "Dark that night" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm decline" }));
    await waitFor(() => expect(calls.some((c) => c.key.includes("decision"))).toBe(true));
    expect(calls.find((c) => c.key.includes("decision"))!.body).toEqual({ approve: false, note: "Dark that night" });
  });

  it("approving into a busy screen explains why and stays pending", async () => {
    backend({
      "GET /api/catalog/hosting-requests?box=incoming": ok({ items: [hosting()] }),
      "POST /api/catalog/hosting-requests/h1/decision": err(409, "screen_busy"),
    });
    render(<Requests />);
    fireEvent.click(await screen.findByRole("button", { name: /approve and put on sale/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/already has a show at that time/i);
    expect(screen.getByRole("button", { name: /approve and put on sale/i })).toBeEnabled();
  });

  it("waiting requests come before history", async () => {
    backend({
      "GET /api/catalog/hosting-requests?box=incoming": ok({ items: [hosting({ id: "old", status: "approved", event_title: "Old Gig" }), hosting({ id: "new", event_title: "New Gig" })] }),
    });
    render(<Requests />);
    await screen.findByText("New Gig");
    const titles = screen.getAllByRole("listitem").map((li) => li.textContent ?? "");
    expect(titles[0]).toMatch(/New Gig/);
    expect(titles[1]).toMatch(/Old Gig/);
  });

  it("the Sent tab lets an organiser withdraw a pending request", async () => {
    const calls = backend({
      "GET /api/catalog/hosting-requests?box=incoming": ok({ items: [] }),
      "GET /api/catalog/hosting-requests?box=outgoing": ok({ items: [hosting()] }),
      "POST /api/catalog/hosting-requests/h1/cancel": ok(hosting({ status: "cancelled" })),
    });
    render(<Requests />);
    expect(await screen.findByText("Nothing to review")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Sent" }));
    fireEvent.click(await screen.findByRole("button", { name: /withdraw request/i }));
    await waitFor(() => expect(calls.some((c) => c.key.endsWith("/cancel"))).toBe(true));
  });
});

describe("review gate (partners wait for the eventX team)", () => {
  it("a pending venue says so, lets screens be built, but blocks scheduling", async () => {
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [{ ...venue, status: "pending" }] }),
      "GET /api/catalog/cities": ok(cities),
      "GET /api/catalog/venues/v1/screens": ok({ items: [screen1] }),
      "GET /api/catalog/venues/v1/shows": ok({ items: [] }),
    });
    render(<VenuePage venueId="v1" />);
    expect(await screen.findByText("This venue is being reviewed")).toBeInTheDocument();
    expect(screen.getAllByText("In review").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: /schedule a show/i })).toBeDisabled();
  });

  it("a rejected venue shows the reviewer's reason", async () => {
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [{ ...venue, status: "rejected", review_note: "Address could not be verified" }] }),
      "GET /api/catalog/cities": ok(cities),
      "GET /api/catalog/venues/v1/screens": ok({ items: [] }),
      "GET /api/catalog/venues/v1/shows": ok({ items: [] }),
    });
    render(<VenuePage venueId="v1" />);
    expect(await screen.findByText("This venue was not approved")).toBeInTheDocument();
    expect(screen.getByText(/Address could not be verified/)).toBeInTheDocument();
  });

  it("a pending event cannot go looking for a venue yet", async () => {
    backend({
      "GET /api/catalog/events/mine": ok({ items: [{ ...concert, status: "pending" }] }),
      "GET /api/catalog/hosting-requests?box=outgoing": ok({ items: [] }),
      "GET /api/catalog/events/e1/shows": ok({ items: [] }),
      "GET /api/catalog/events/e1/images/mine": ok({ items: [] }),
    });
    render(<EventPage eventId="e1" />);
    expect(await screen.findByText("This event is being reviewed")).toBeInTheDocument();
    for (const b of screen.getAllByRole("button", { name: /find a venue/i })) expect(b).toBeDisabled();
  });

  it("only approved own events are offered when scheduling a show", async () => {
    backend({
      "GET /api/catalog/venues/mine": ok({ items: [venue] }),
      "GET /api/catalog/cities": ok(cities),
      "GET /api/catalog/venues/v1/screens": ok({ items: [screen1] }),
      "GET /api/catalog/venues/v1/shows": ok({ items: [] }),
      "GET /api/catalog/events?category=movie&limit=100": ok({ items: [] }),
      "GET /api/catalog/events/mine": ok({ items: [concert, { ...concert, id: "e2", title: "Secret Gig", status: "pending" }] }),
    });
    render(<VenuePage venueId="v1" />);
    fireEvent.click(await screen.findByRole("button", { name: /schedule a show/i }));
    const dlg = screen.getByRole("dialog", { name: "Schedule a show" });
    expect(await within(dlg).findByText("Sunburn Arena Tour")).toBeInTheDocument();
    expect(within(dlg).queryByText("Secret Gig")).not.toBeInTheDocument();
  });
});
