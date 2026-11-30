// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { PictureReviews } from "./admin/pictures";
import { EventReviews } from "./admin/reviews";
import { Pictures } from "./partner/pictures";
import { setAccessToken } from "@/lib/api";
import { fitWithin, prepare } from "@/lib/images";

type Reply = { status: number; body?: unknown };
type Handler = (init: RequestInit) => Reply;
const ok = (body: unknown): Reply => ({ status: 200, body });
const err = (status: number, code: string, message = code): Reply => ({ status, body: { error: { code, message } } });

/** Fake backend and storage keyed by "METHOD url". Unlisted calls fail the test loudly. */
function backend(routes: Record<string, Handler | Reply>) {
  const calls: { key: string; init: RequestInit }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const key = `${init.method ?? "GET"} ${url}`;
    calls.push({ key, init });
    const h = routes[key];
    if (!h) throw new Error("unexpected fetch " + key);
    const r = typeof h === "function" ? h(init) : h;
    return new Response(r.status === 204 ? null : JSON.stringify(r.body ?? {}), { status: r.status, headers: { "Content-Type": "application/json" } });
  });
  return calls;
}

// jsdom cannot decode or draw pictures, so the browser's part is faked: a picture of a given size.
const drawn: { width: number; height: number }[] = [];
function pictureOfSize(width: number, height: number) {
  vi.stubGlobal("createImageBitmap", async () => ({ width, height, close() {} }));
}
beforeEach(() => {
  setAccessToken("tok");
  drawn.length = 0;
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation((() => ({ fillRect() {}, drawImage() {} })) as never);
  vi.spyOn(HTMLCanvasElement.prototype, "toBlob").mockImplementation(function (this: HTMLCanvasElement, done, type) {
    drawn.push({ width: this.width, height: this.height });
    done(new Blob(["jpeg"], { type: type ?? "" }));
  });
  pictureOfSize(3000, 4000);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const photo = (name = "me.png", type = "image/png") => new File(["raw"], name, { type });
const image = (over: object = {}) => ({
  id: "i1", event_id: "e1", kind: "poster", state: "ready", review: "pending", review_note: null,
  url: "https://cdn.example/i1.jpg", thumb_url: "https://cdn.example/i1_thumb.jpg", width: 1200, height: 1600, ...over,
});
const reservation = {
  image: image({ state: "uploading", url: null, thumb_url: null }),
  uploads: {
    full: { url: "https://up.example/full?sig=1", headers: { "Content-Type": "image/jpeg" } },
    thumb: { url: "https://up.example/thumb?sig=2", headers: { "Content-Type": "image/jpeg" } },
  },
};
const choose = (label: RegExp, file: File) => fireEvent.change(screen.getByLabelText(label, { selector: "input" }), { target: { files: [file] } });

describe("preparing a picture in the browser", () => {
  it("shrinks to the longest side and never enlarges", () => {
    expect(fitWithin(3000, 4000, 1600)).toEqual({ width: 1200, height: 1600 });
    expect(fitWithin(500, 600, 1600)).toEqual({ width: 500, height: 600 });
    expect(fitWithin(4000, 1, 480)).toEqual({ width: 480, height: 1 });
  });

  it("makes a JPEG and a thumbnail", async () => {
    const { full, thumb } = await prepare(photo(), "poster");
    expect(full.type).toBe("image/jpeg");
    expect(thumb.type).toBe("image/jpeg");
    expect(drawn).toEqual([{ width: 1200, height: 1600 }, { width: 360, height: 480 }]);
  });

  it("refuses other file types, unreadable files and pictures that are too small", async () => {
    await expect(prepare(photo("a.gif", "image/gif"), "poster")).rejects.toThrow(/JPEG, PNG or WebP/);
    pictureOfSize(300, 300);
    await expect(prepare(photo(), "poster")).rejects.toThrow(/at least 400 × 500/);
    vi.stubGlobal("createImageBitmap", async () => Promise.reject(new Error("bad")));
    await expect(prepare(photo(), "poster")).rejects.toThrow(/could not be read/);
  });
});

describe("a partner adding pictures", () => {
  const list = "GET /api/catalog/events/e1/images/mine";

  it("uploads straight to storage, then asks catalog to check it", async () => {
    let items: unknown[] = [];
    const calls = backend({
      [list]: () => ok({ items }),
      "POST /api/catalog/events/e1/images": { status: 201, body: reservation },
      "PUT https://up.example/full?sig=1": { status: 200 },
      "PUT https://up.example/thumb?sig=2": { status: 200 },
      "POST /api/catalog/events/e1/images/i1/complete": () => {
        items = [image()];
        return ok(image());
      },
    });
    render(<Pictures eventId="e1" />);
    await screen.findByRole("heading", { name: /Poster/ });
    choose(/add poster/i, photo());

    expect(await screen.findByText("In review")).toBeInTheDocument();
    expect(screen.getByAltText("Poster picture")).toHaveAttribute("src", "https://cdn.example/i1_thumb.jpg");
    const put = calls.find((c) => c.key === "PUT https://up.example/full?sig=1")!;
    expect(put.init.headers).toEqual({ "Content-Type": "image/jpeg" }); // never our login token
    const keys = calls.map((c) => c.key).filter((k) => !k.startsWith("GET"));
    expect(keys[0]).toBe("POST /api/catalog/events/e1/images");
    expect(keys.at(-1)).toBe("POST /api/catalog/events/e1/images/i1/complete");
  });

  it("a failed transfer gives the place back and says so", async () => {
    const calls = backend({
      [list]: ok({ items: [] }),
      "POST /api/catalog/events/e1/images": { status: 201, body: reservation },
      "PUT https://up.example/full?sig=1": { status: 403 },
      "PUT https://up.example/thumb?sig=2": { status: 200 },
      "DELETE /api/catalog/events/e1/images/i1": { status: 204 },
    });
    render(<Pictures eventId="e1" />);
    await screen.findByRole("heading", { name: /Poster/ });
    choose(/add poster/i, photo("stage.png"));

    expect(await screen.findByRole("alert")).toHaveTextContent(/stage\.png: The picture could not be sent to storage/);
    expect(calls.some((c) => c.key === "DELETE /api/catalog/events/e1/images/i1")).toBe(true);
    expect(calls.some((c) => c.key.endsWith("/complete"))).toBe(false);
  });

  it("a bad file never reaches the server", async () => {
    const calls = backend({ [list]: ok({ items: [] }) });
    render(<Pictures eventId="e1" />);
    await screen.findByRole("heading", { name: /Poster/ });
    choose(/add poster/i, photo("a.gif", "image/gif"));
    expect(await screen.findByRole("alert")).toHaveTextContent(/JPEG, PNG or WebP/);
    expect(calls.every((c) => c.key.startsWith("GET"))).toBe(true);
  });

  it("explains an unconfigured server", async () => {
    backend({ [list]: ok({ items: [] }), "POST /api/catalog/events/e1/images": err(503, "uploads_not_configured") });
    render(<Pictures eventId="e1" />);
    await screen.findByRole("heading", { name: /Poster/ });
    choose(/add poster/i, photo());
    expect(await screen.findByRole("alert")).toHaveTextContent(/not set up on this server/);
  });

  it("deleting asks first", async () => {
    let items = [image({ review: "rejected", review_note: "too dark" })];
    const calls = backend({
      [list]: () => ok({ items }),
      "DELETE /api/catalog/events/e1/images/i1": () => {
        items = [];
        return { status: 204 };
      },
    });
    render(<Pictures eventId="e1" />);
    expect(await screen.findByText("Reason: too dark")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect(calls.some((c) => c.key.startsWith("DELETE"))).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Confirm delete" }));
    await waitFor(() => expect(screen.queryByAltText("Poster picture")).not.toBeInTheDocument());
  });
});

describe("an admin reviewing pictures", () => {
  it("approving a new event approves exactly the pictures shown with it", async () => {
    const event = { id: "e1", title: "Sunburn Arena Tour", category: "concert", language: "English", duration_minutes: 180, description: null, poster_url: null, organiser_id: "p1", status: "pending", review_note: null };
    const calls = backend({
      "GET /api/auth/admin/partners": ok({ items: [] }),
      "GET /api/catalog/admin/reviews/events?status=pending": ok({ items: [event] }),
      "GET /api/catalog/events/e1/images/mine": ok({
        items: [image(), image({ id: "i2", kind: "gallery" }), image({ id: "i3", state: "uploading", thumb_url: null }), image({ id: "i4", review: "rejected" })],
      }),
      "POST /api/catalog/admin/reviews/events/e1": ok({ ...event, status: "approved" }),
    });
    render(<EventReviews />);
    expect(await screen.findByText(/2 pictures, published when you approve/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(calls.some((c) => c.key.startsWith("POST"))).toBe(true));
    expect(JSON.parse(calls.find((c) => c.key.startsWith("POST"))!.init.body as string)).toEqual({ approve: true, note: null, image_ids: ["i1", "i2"] });
  });

  it("the picture queue: rejecting needs a reason, then clears the card", async () => {
    let items = [{ ...image(), event_title: "Sunburn Arena Tour" }];
    const calls = backend({
      "GET /api/catalog/admin/reviews/images?status=pending": () => ok({ items }),
      "POST /api/catalog/admin/reviews/images/i1": () => {
        items = [];
        return ok(image({ review: "rejected" }));
      },
    });
    render(<PictureReviews />);
    fireEvent.click(await screen.findByRole("button", { name: "Reject" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm rejection" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/say why/i);
    expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false);
    fireEvent.change(screen.getByLabelText(/reason/i), { target: { value: "blurry" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm rejection" }));
    expect(await screen.findByText("Nothing waiting")).toBeInTheDocument();
  });
});
