// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { MyBookings } from "./my-bookings";
import { setAccessToken } from "@/lib/api";
import { clearShowInfo } from "@/lib/show-info";

const show = (id: string) => ({
  id, event_id: "e-" + id, screen_id: "sc", starts_at: "2026-11-24T14:30:00Z", ends_at: "2026-11-24T16:30:00Z",
  language: "Hindi", format: "2d", screen_name: "Audi 1", venue_id: "v", venue_name: "PVR Phoenix", city_id: "c", prices: [], layout: [],
});
const order = (n: number, over: object = {}) => ({
  id: "o" + n, show_id: n % 2 ? "s1" : "s2", status: "confirmed", total_paise: 90000, expires_at: "2026-11-24T10:10:00Z",
  created_at: "2026-11-24T10:00:00Z", seat_count: 2, ...over,
});

function backend(pages: Record<string, { status: number; body: unknown }>, hits: string[] = []) {
  vi.stubGlobal("fetch", async (url: string) => {
    hits.push(url);
    const sm = /^\/api\/catalog\/shows\/(s\d)$/.exec(url);
    if (sm) return Response.json(show(sm[1]));
    const em = /^\/api\/catalog\/events\/e-(s\d)$/.exec(url);
    if (em) return Response.json({ id: "e", title: "Film " + em[1] });
    const p = pages[url];
    if (!p) throw new Error("unexpected fetch " + url);
    return Response.json(p.body, { status: p.status });
  });
  return hits;
}

beforeEach(() => {
  clearShowInfo();
  setAccessToken("tok");
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("MyBookings", () => {
  it("lists bookings with title, venue, time, seat count, total and status, each linking to its order", async () => {
    backend({ "/api/booking/orders?limit=20": { status: 200, body: { items: [order(1), order(2, { status: "pending", seat_count: 1, total_paise: 45000 })] } } });
    render(<MyBookings />);
    expect(await screen.findByText("Film s1")).toBeInTheDocument();
    expect(screen.getByText("Film s2")).toBeInTheDocument();
    expect(screen.getAllByText(/PVR Phoenix · Audi 1/)).toHaveLength(2);
    expect(screen.getByText("Confirmed")).toBeInTheDocument();
    expect(screen.getByText("Seats held")).toBeInTheDocument();
    expect(screen.getByText("1 seat · ₹450")).toBeInTheDocument();
    expect(screen.getByText("2 seats · ₹900")).toBeInTheDocument();
    expect(screen.getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual(["/orders/o1", "/orders/o2"]);
  });

  it("looks each show up once however many orders share it", async () => {
    const hits = backend({ "/api/booking/orders?limit=20": { status: 200, body: { items: [order(1), order(3), order(5)] } } });
    render(<MyBookings />);
    await screen.findAllByText("Film s1");
    expect(hits.filter((u) => u === "/api/catalog/shows/s1")).toHaveLength(1);
  });

  it("pages with the server cursor and hides the button on the last page", async () => {
    backend({
      "/api/booking/orders?limit=20": { status: 200, body: { items: [order(1)], next_cursor: "CUR1" } },
      "/api/booking/orders?limit=20&cursor=CUR1": { status: 200, body: { items: [order(2, { id: "older" })] } },
    });
    render(<MyBookings />);
    fireEvent.click(await screen.findByRole("button", { name: /older bookings/i }));
    await waitFor(() => expect(screen.getAllByRole("link")).toHaveLength(2));
    expect(screen.queryByRole("button", { name: /older bookings/i })).not.toBeInTheDocument();
  });

  it("a failed 'older' page keeps what is shown and offers a retry", async () => {
    let fail = true;
    vi.stubGlobal("fetch", async (url: string) => {
      if (url === "/api/booking/orders?limit=20") return Response.json({ items: [order(1)], next_cursor: "C" });
      if (url.startsWith("/api/catalog/shows/")) return Response.json(show("s1"));
      if (url.startsWith("/api/catalog/events/")) return Response.json({ id: "e", title: "Film s1" });
      if (fail) return Response.json({ error: { code: "internal", message: "x" } }, { status: 500 });
      return Response.json({ items: [order(2, { id: "more" })] });
    });
    render(<MyBookings />);
    fireEvent.click(await screen.findByRole("button", { name: /older bookings/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/server had a problem/i);
    expect(screen.getAllByRole("link")).toHaveLength(1);
    fail = false;
    fireEvent.click(screen.getByRole("button", { name: /older bookings/i }));
    await waitFor(() => expect(screen.getAllByRole("link")).toHaveLength(2));
  });

  it("empty state points to browsing", async () => {
    backend({ "/api/booking/orders?limit=20": { status: 200, body: { items: [] } } });
    render(<MyBookings />);
    expect(await screen.findByText(/no bookings yet/i)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /find something/i })).toHaveAttribute("href", "/");
  });

  it("if the catalog is down the booking is still listed and linked", async () => {
    vi.stubGlobal("fetch", async (url: string) => {
      if (url === "/api/booking/orders?limit=20") return Response.json({ items: [order(1)] });
      return Response.json({ error: { code: "internal", message: "x" } }, { status: 503 });
    });
    render(<MyBookings />);
    expect(await screen.findByText("Show details unavailable")).toBeInTheDocument();
    expect(screen.getByRole("link")).toHaveAttribute("href", "/orders/o1");
  });

  it("a list error is shown as an alert", async () => {
    backend({ "/api/booking/orders?limit=20": { status: 500, body: { error: { code: "internal", message: "x" } } } });
    render(<MyBookings />);
    expect(await screen.findByRole("alert")).toHaveTextContent(/server had a problem/i);
  });
});
