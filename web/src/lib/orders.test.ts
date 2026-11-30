// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setAccessToken } from "./api";
import { formatCountdown, remainingMs, skewFromDateHeader } from "./countdown";
import { fingerprint, forgetKey, keyFor } from "./idempotency";
import { loginUrl, safeNext } from "./nav";
import { cancelOrder, classifyHoldError, fetchOrder, holdSeats } from "./orders";
import { clearSelection, loadSelection, saveSelection } from "./selection";
import { ApiError } from "./api";

const order = { id: "o1", show_id: "s1", status: "pending", total_paise: 90000, expires_at: "2026-11-24T10:10:00Z", seat_ids: ["a", "b"] };

type Reply = { status: number; body?: unknown; headers?: Record<string, string> };
function backend(...replies: Reply[]) {
  const calls: { url: string; init: RequestInit }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    calls.push({ url, init });
    const r = replies.length > 1 ? replies.shift()! : replies[0];
    if (r.status === -1) throw new TypeError("network down");
    return new Response(r.status === 204 ? null : JSON.stringify(r.body ?? {}), { status: r.status, headers: r.headers });
  });
  return calls;
}
const err = (status: number, code: string): Reply => ({ status, body: { error: { code, message: code } } });
const keyOf = (c: { init: RequestInit }) => (c.init.headers as Record<string, string>)["Idempotency-Key"];

beforeEach(() => {
  sessionStorage.clear();
  setAccessToken("tok");
});
afterEach(() => vi.unstubAllGlobals());

describe("fingerprint & keys", () => {
  it("is the same for the same seats in any order, different otherwise", () => {
    expect(fingerprint("s1", ["b", "a"])).toBe(fingerprint("s1", ["a", "b"]));
    expect(fingerprint("s1", ["a"])).not.toBe(fingerprint("s1", ["a", "b"]));
    expect(fingerprint("s2", ["a"])).not.toBe(fingerprint("s1", ["a"]));
  });

  it("returns the same key until it is forgotten, then a new one", () => {
    const fp = fingerprint("s1", ["a"]);
    const k1 = keyFor(fp);
    expect(keyFor(fp)).toBe(k1);
    forgetKey(fp);
    expect(keyFor(fp)).not.toBe(k1);
  });

  it("survives a page reload (it lives in sessionStorage)", () => {
    const fp = fingerprint("s1", ["a"]);
    const k = keyFor(fp);
    expect(sessionStorage.getItem("eventx:idem:" + fp)).toBe(k);
  });

  it("different seat sets get different keys", () => {
    expect(keyFor(fingerprint("s1", ["a"]))).not.toBe(keyFor(fingerprint("s1", ["a", "b"])));
  });
});

describe("holdSeats", () => {
  it("sends the key, the show and the seats, and returns the order", async () => {
    const calls = backend({ status: 201, body: order });
    const r = await holdSeats("s1", ["a", "b"]);
    expect(r).toMatchObject({ ok: true, order: { id: "o1" } });
    expect(calls[0].url).toBe("/api/booking/orders");
    expect(JSON.parse(calls[0].init.body as string)).toEqual({ show_id: "s1", seat_ids: ["a", "b"] });
    expect(keyOf(calls[0])).toBeTruthy();
    expect(calls[0].init.headers).toMatchObject({ Authorization: "Bearer tok" });
  });

  it("retries after a network failure with the SAME key (so it cannot double-hold)", async () => {
    const calls = backend({ status: -1 }, { status: 201, body: order });
    const first = await holdSeats("s1", ["a", "b"]);
    expect(first).toMatchObject({ ok: false, failure: "retryable" });
    const second = await holdSeats("s1", ["b", "a"]); // same seats, different click order
    expect(second.ok).toBe(true);
    expect(keyOf(calls[1])).toBe(keyOf(calls[0]));
  });

  it("also keeps the key after a 503 or other 5xx", async () => {
    const calls = backend(err(503, "catalog_unavailable"), err(500, "internal"), { status: 201, body: order });
    await holdSeats("s1", ["a"]);
    await holdSeats("s1", ["a"]);
    await holdSeats("s1", ["a"]);
    expect(new Set(calls.map(keyOf)).size).toBe(1);
  });

  it("forgets the key once it has a definite answer, so a later attempt is a new intent", async () => {
    const calls = backend({ status: 201, body: order });
    await holdSeats("s1", ["a"]);
    await holdSeats("s1", ["a"]); // e.g. the user cancelled and picked the same seat again
    expect(keyOf(calls[1])).not.toBe(keyOf(calls[0]));
  });

  it("a 409 is definite: classified as taken, key dropped", async () => {
    const calls = backend(err(409, "seats_unavailable"), { status: 201, body: order });
    expect(await holdSeats("s1", ["a"])).toMatchObject({ ok: false, failure: "taken" });
    await holdSeats("s1", ["a"]);
    expect(keyOf(calls[1])).not.toBe(keyOf(calls[0]));
  });

  it("changing the seats uses a different key (the same key with other seats would be a 422)", async () => {
    const calls = backend({ status: -1 }, { status: 201, body: order });
    await holdSeats("s1", ["a"]);
    await holdSeats("s1", ["a", "b"]);
    expect(keyOf(calls[1])).not.toBe(keyOf(calls[0]));
  });
});

describe("classifyHoldError", () => {
  it.each([
    [new ApiError(409, "seats_unavailable", ""), "taken"],
    [new ApiError(401, "unauthorized", ""), "login"],
    [new ApiError(422, "idempotency_conflict", ""), "conflict"],
    [new ApiError(404, "show_not_found", ""), "missing"],
    [new ApiError(400, "invalid_request", ""), "invalid"],
    [new ApiError(0, "network", ""), "retryable"],
    [new ApiError(503, "catalog_unavailable", ""), "retryable"],
    [new ApiError(500, "internal", ""), "retryable"],
    [new ApiError(429, "rate_limited", ""), "retryable"],
    [new ApiError(418, "teapot", ""), "other"],
    [new Error("boom"), "other"],
  ])("%s -> %s", (e, want) => expect(classifyHoldError(e)).toBe(want));
});

describe("fetchOrder / cancelOrder", () => {
  it("reads the clock skew from the Date header", async () => {
    const serverNow = Date.now() + 5 * 60_000; // server is 5 minutes ahead
    backend({ status: 200, body: order, headers: { Date: new Date(serverNow).toUTCString() } });
    const { order: o, skewMs } = await fetchOrder("o1");
    expect(o.id).toBe("o1");
    expect(skewMs).toBeGreaterThan(5 * 60_000 - 1500);
    expect(skewMs).toBeLessThan(5 * 60_000 + 1500);
  });

  it("cancel posts to the cancel endpoint and resolves on 204", async () => {
    const calls = backend({ status: 204 });
    await expect(cancelOrder("o1")).resolves.toBeUndefined();
    expect(calls[0].url).toBe("/api/booking/orders/o1/cancel");
    expect(calls[0].init.method).toBe("POST");
  });
});

describe("countdown", () => {
  it("remainingMs never goes negative and tolerates garbage", () => {
    expect(remainingMs("2026-11-24T10:10:00Z", Date.parse("2026-11-24T10:00:00Z"))).toBe(600_000);
    expect(remainingMs("2026-11-24T10:10:00Z", Date.parse("2026-11-24T11:00:00Z"))).toBe(0);
    expect(remainingMs("nonsense", 0)).toBe(0);
  });

  it.each([
    [600_000, "10:00"],
    [582_000, "09:42"],
    [1, "00:01"], // rounds UP: never shows 00:00 while a fraction remains
    [0, "00:00"],
    [-5, "00:00"],
    [3_723_000, "1:02:03"],
  ])("formatCountdown(%i) = %s", (ms, want) => expect(formatCountdown(ms)).toBe(want));

  it("skew errs toward showing LESS time, never more", () => {
    const now = Date.parse("2026-11-24T10:00:00.400Z");
    // server is exactly in sync, but its Date header rounds down to :00
    const skew = skewFromDateHeader("Tue, 24 Nov 2026 10:00:00 GMT", now);
    expect(skew).toBeGreaterThanOrEqual(0); // the estimate is not behind real time
    expect(skewFromDateHeader(null, now)).toBe(0);
    expect(skewFromDateHeader("garbage", now)).toBe(0);
  });
});

describe("safeNext (open-redirect guard)", () => {
  it("allows plain in-site paths, with query strings", () => {
    expect(safeNext("/mumbai/shows/abc")).toBe("/mumbai/shows/abc");
    expect(safeNext("/orders/1?x=y")).toBe("/orders/1?x=y");
  });
  it.each(["https://evil.com", "//evil.com", "/\\evil.com", "javascript:alert(1)", "evil.com", "", null, undefined, "/ok\r\nSet-Cookie: x=1", "/" + "a".repeat(600)])(
    "rejects %j",
    (bad) => expect(safeNext(bad as string | null)).toBe("/"),
  );
  it("loginUrl encodes the return path", () => expect(loginUrl("/a b?c=d")).toBe("/login?next=%2Fa%20b%3Fc%3Dd"));
});

describe("selection storage", () => {
  it("round-trips per show", () => {
    saveSelection("s1", ["A1", "B2"]);
    saveSelection("s2", ["C3"]);
    expect(loadSelection("s1")).toEqual(["A1", "B2"]);
    expect(loadSelection("s2")).toEqual(["C3"]);
    clearSelection("s1");
    expect(loadSelection("s1")).toEqual([]);
  });
  it("an empty selection removes the entry", () => {
    saveSelection("s1", ["A1"]);
    saveSelection("s1", []);
    expect(sessionStorage.getItem("eventx:selection:s1")).toBeNull();
  });
  it("distrusts what it reads back", () => {
    sessionStorage.setItem("eventx:selection:s1", JSON.stringify(["A1", "A1", "<script>", 5, "B2"]));
    expect(loadSelection("s1")).toEqual(["A1", "B2"]);
    sessionStorage.setItem("eventx:selection:s1", "not json");
    expect(loadSelection("s1")).toEqual([]);
    sessionStorage.setItem("eventx:selection:s1", JSON.stringify(Array.from({ length: 40 }, (_, i) => `A${i + 1}`)));
    expect(loadSelection("s1")).toHaveLength(10);
  });
});

describe("storage fallback", () => {
  it("keeps working in memory when sessionStorage is blocked", async () => {
    const { keyFor: kf, forgetKey: fk } = await import("./idempotency");
    const real = Object.getOwnPropertyDescriptor(window, "sessionStorage")!;
    Object.defineProperty(window, "sessionStorage", {
      configurable: true,
      get() {
        throw new Error("SecurityError: storage is blocked");
      },
    });
    try {
      const fp = "blocked:a";
      const k = kf(fp);
      expect(kf(fp)).toBe(k); // stable within the page even with no storage
      fk(fp);
      expect(kf(fp)).not.toBe(k);
    } finally {
      Object.defineProperty(window, "sessionStorage", real);
    }
  });
});
