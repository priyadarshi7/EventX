// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { EventReviews, VenueReviews } from "./admin/reviews";
import { Partners } from "./admin/partners";
import { setAccessToken } from "@/lib/api";

type Reply = { status: number; body?: unknown };
type Handler = (body: unknown) => Reply;
const ok = (body: unknown): Reply => ({ status: 200, body });
const err = (status: number, code: string): Reply => ({ status, body: { error: { code, message: code } } });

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

const partnerRow = { id: "p1", email: "pia@x.in", name: "Pia Rao", org_name: "Pia Cinemas", kind: "theatre", created_at: "2026-11-01T10:00:00Z" };
const venue = (over: object = {}) => ({ id: "v1", name: "PVR Phoenix", address: "Lower Parel", city_id: "c1", city_name: "Mumbai", partner_id: "p1", status: "pending", review_note: null, ...over });
const event = (over: object = {}) => ({
  id: "e1", title: "Sunburn Arena Tour", category: "concert", language: "English", duration_minutes: 180, description: "Three nights of music",
  poster_url: null, organiser_id: "p1", status: "pending", review_note: null, ...over,
});

beforeEach(() => setAccessToken("tok"));
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("venue review queue", () => {
  it("shows who submitted it, and approving sends the decision and clears the card", async () => {
    let pending = [venue()];
    const calls = backend({
      "GET /api/auth/admin/partners": ok({ items: [partnerRow] }),
      "GET /api/catalog/admin/reviews/venues?status=pending": () => ok({ items: pending }),
      "POST /api/catalog/admin/reviews/venues/v1": () => {
        pending = [];
        return ok(venue({ status: "approved" }));
      },
    });
    render(<VenueReviews />);
    expect(await screen.findByText("PVR Phoenix")).toBeInTheDocument();
    expect(await screen.findByText(/Submitted by Pia Rao · Pia Cinemas \(pia@x.in\)/)).toBeInTheDocument();
    expect(screen.getByText(/Mumbai · Lower Parel/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText("Nothing waiting")).toBeInTheDocument();
    expect(calls.find((c) => c.key.startsWith("POST"))!.body).toEqual({ approve: true, note: null });
  });

  it("rejecting needs a reason and does not call the server without one", async () => {
    const calls = backend({
      "GET /api/auth/admin/partners": ok({ items: [partnerRow] }),
      "GET /api/catalog/admin/reviews/venues?status=pending": ok({ items: [venue()] }),
      "POST /api/catalog/admin/reviews/venues/v1": ok(venue({ status: "rejected" })),
    });
    render(<VenueReviews />);
    fireEvent.click(await screen.findByRole("button", { name: "Reject" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm rejection" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/say why/i);
    expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false);
    fireEvent.change(screen.getByLabelText(/reason/i), { target: { value: "Address could not be verified" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm rejection" }));
    await waitFor(() => expect(calls.some((c) => c.key.startsWith("POST"))).toBe(true));
    expect(calls.find((c) => c.key.startsWith("POST"))!.body).toEqual({ approve: false, note: "Address could not be verified" });
  });

  it("someone else decided first (409): says so and reloads", async () => {
    let first = true;
    const calls = backend({
      "GET /api/auth/admin/partners": ok({ items: [] }),
      "GET /api/catalog/admin/reviews/venues?status=pending": () => {
        const items = first ? [venue()] : [];
        first = false;
        return ok({ items });
      },
      "POST /api/catalog/admin/reviews/venues/v1": err(409, "not_pending"),
    });
    render(<VenueReviews />);
    fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
    await waitFor(() => expect(calls.filter((c) => c.key.startsWith("GET /api/catalog")).length).toBe(2));
    expect(await screen.findByText("Nothing waiting")).toBeInTheDocument();
  });

  it("an item with no owner account reads as the eventX team's own", async () => {
    backend({
      "GET /api/auth/admin/partners": ok({ items: [] }),
      "GET /api/catalog/admin/reviews/venues?status=pending": ok({ items: [venue({ partner_id: null })] }),
    });
    render(<VenueReviews />);
    expect(await screen.findByText(/Submitted by eventX team/)).toBeInTheDocument();
  });

  it("switching tabs never shows one tab's items under another", async () => {
    let release: (v: Reply) => void = () => {};
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.endsWith("/partners")) return Response.json({ items: [] });
      if (url.endsWith("status=pending")) return Response.json({ items: [venue()] });
      return new Promise<Response>((r) => (release = (v) => r(Response.json(v.body))));
    });
    render(<VenueReviews />);
    expect(await screen.findByText("PVR Phoenix")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "approved" }));
    expect(screen.queryByText("PVR Phoenix")).not.toBeInTheDocument();
    release(ok({ items: [] }));
    expect(await screen.findByText("Nothing approved")).toBeInTheDocument();
  });
});

describe("event review queue", () => {
  it("shows the listing as the public would see it and approves", async () => {
    const calls = backend({
      "GET /api/auth/admin/partners": ok({ items: [partnerRow] }),
      "GET /api/catalog/admin/reviews/events?status=pending": ok({ items: [event()] }),
      "GET /api/catalog/events/e1/images/mine": ok({ items: [] }),
      "POST /api/catalog/admin/reviews/events/e1": ok(event({ status: "approved" })),
    });
    render(<EventReviews />);
    expect(await screen.findByText("Sunburn Arena Tour")).toBeInTheDocument();
    expect(screen.getByText("Three nights of music")).toBeInTheDocument();
    expect(screen.getByText(/Concerts · English · 3h/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: "Approve" })).toBeEnabled()); // its pictures have loaded
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(calls.some((c) => c.key === "POST /api/catalog/admin/reviews/events/e1")).toBe(true));
  });
});

describe("partners", () => {
  it("suspending asks for confirmation first, then calls revoke and says what happens next", async () => {
    let list = [partnerRow];
    const calls = backend({
      "GET /api/auth/admin/partners": () => ok({ items: list }),
      "POST /api/auth/admin/partners/p1/revoke": () => {
        list = [];
        return { status: 204 };
      },
    });
    render(<Partners />);
    fireEvent.click(await screen.findByRole("button", { name: "Suspend" }));
    const dlg = screen.getByRole("dialog", { name: "Suspend this partner?" });
    expect(within(dlg).getByText(/signed out of every device/)).toBeInTheDocument();
    expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false); // nothing yet
    fireEvent.click(within(dlg).getByRole("button", { name: "Suspend partner" }));
    expect(await screen.findByRole("status")).toHaveTextContent(/no longer a partner.*15 minutes/);
    expect(await screen.findByText("No partners yet")).toBeInTheDocument();
  });

  it("cancelling the dialog changes nothing", async () => {
    const calls = backend({ "GET /api/auth/admin/partners": ok({ items: [partnerRow] }) });
    render(<Partners />);
    fireEvent.click(await screen.findByRole("button", { name: "Suspend" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false);
  });
});
