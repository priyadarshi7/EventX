import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError, getAccessToken, logout, login, refreshSession, register, request, setAccessToken, subscribeSession } from "./api";
import type { Session } from "./types";

const user = { id: "u1", email: "a@b.com", name: "Asha", role: "user" as const };
const session = (token: string): Session => ({ access_token: token, token_type: "Bearer", expires_in: 900, user });

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

type Handler = (url: string, init: RequestInit) => Response | Promise<Response>;

/** Installs a fake fetch and records every call. */
function fakeFetch(handler: Handler) {
  const calls: { url: string; init: RequestInit }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    calls.push({ url, init });
    return handler(url, init);
  });
  return calls;
}

const authHeader = (init: RequestInit) => (init.headers as Record<string, string>)?.Authorization;

beforeEach(() => {
  setAccessToken(null);
  subscribeSession(() => {});
});
afterEach(() => vi.unstubAllGlobals());

describe("request", () => {
  it("sends the bearer token and parses JSON", async () => {
    setAccessToken("tok-1");
    const calls = fakeFetch(() => json(200, { ok: true }));
    expect(await request("/api/x")).toEqual({ ok: true });
    expect(authHeader(calls[0].init)).toBe("Bearer tok-1");
  });

  it("sends no Authorization header when auth is off", async () => {
    setAccessToken("tok-1");
    const calls = fakeFetch(() => json(200, {}));
    await request("/api/x", { auth: false });
    expect(authHeader(calls[0].init)).toBeUndefined();
  });

  it("returns undefined for 204", async () => {
    fakeFetch(() => new Response(null, { status: 204 }));
    expect(await request("/api/x", { method: "POST" })).toBeUndefined();
  });

  it("maps the backend error body to ApiError", async () => {
    fakeFetch(() => json(409, { error: { code: "seats_unavailable", message: "taken" } }));
    await expect(request("/api/x")).rejects.toMatchObject({ status: 409, code: "seats_unavailable", message: "taken" });
  });

  it("survives a non-JSON error body (proxy error pages)", async () => {
    fakeFetch(() => new Response("<html>Bad gateway</html>", { status: 502 }));
    const err = await request("/api/x").catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 502, code: "http_502" });
  });

  it("turns a network failure into ApiError status 0", async () => {
    vi.stubGlobal("fetch", async () => {
      throw new TypeError("Failed to fetch");
    });
    await expect(request("/api/x")).rejects.toMatchObject({ status: 0, code: "network" });
  });
});

describe("401 handling", () => {
  it("refreshes once and retries with the new token", async () => {
    setAccessToken("old");
    const calls = fakeFetch((url, init) => {
      if (url === "/api/auth/refresh") return json(200, session("new"));
      return authHeader(init) === "Bearer new" ? json(200, { data: 1 }) : json(401, { error: { code: "unauthorized", message: "x" } });
    });
    expect(await request("/api/orders")).toEqual({ data: 1 });
    expect(calls.map((c) => c.url)).toEqual(["/api/orders", "/api/auth/refresh", "/api/orders"]);
    expect(getAccessToken()).toBe("new");
  });

  it("many parallel 401s cause exactly ONE refresh (rotation + reuse detection would log us out)", async () => {
    setAccessToken("old");
    const calls = fakeFetch(async (url, init) => {
      if (url === "/api/auth/refresh") {
        await new Promise((r) => setTimeout(r, 30));
        return json(200, session("new"));
      }
      return authHeader(init) === "Bearer new" ? json(200, { ok: 1 }) : json(401, { error: { code: "unauthorized", message: "x" } });
    });
    const results = await Promise.all(Array.from({ length: 10 }, () => request("/api/orders")));
    expect(results).toHaveLength(10);
    expect(calls.filter((c) => c.url === "/api/auth/refresh")).toHaveLength(1);
  });

  it("does not retry forever: a second 401 is surfaced", async () => {
    setAccessToken("old");
    const calls = fakeFetch((url) =>
      url === "/api/auth/refresh" ? json(200, session("new")) : json(401, { error: { code: "unauthorized", message: "no" } }),
    );
    await expect(request("/api/orders")).rejects.toMatchObject({ status: 401 });
    expect(calls.filter((c) => c.url === "/api/orders")).toHaveLength(2); // original + ONE retry
    expect(calls.filter((c) => c.url === "/api/auth/refresh")).toHaveLength(1);
  });

  it("when refresh fails the session is cleared and the 401 is surfaced", async () => {
    setAccessToken("old");
    const seen: (Session | null)[] = [];
    subscribeSession((s) => seen.push(s));
    fakeFetch((url) =>
      url === "/api/auth/refresh"
        ? json(401, { error: { code: "invalid_refresh", message: "x" } })
        : json(401, { error: { code: "unauthorized", message: "x" } }),
    );
    await expect(request("/api/orders")).rejects.toMatchObject({ status: 401 });
    expect(getAccessToken()).toBeNull();
    expect(seen).toEqual([null]);
  });

  it("never refreshes for calls that opted out of auth (login must not loop)", async () => {
    const calls = fakeFetch(() => json(401, { error: { code: "invalid_credentials", message: "bad" } }));
    await expect(request("/api/auth/login", { method: "POST", body: {}, auth: false })).rejects.toMatchObject({
      code: "invalid_credentials",
    });
    expect(calls).toHaveLength(1);
  });
});

describe("refreshSession", () => {
  it("returns null and keeps state when offline", async () => {
    setAccessToken("keep");
    vi.stubGlobal("fetch", async () => {
      throw new TypeError("offline");
    });
    expect(await refreshSession()).toBeNull();
    expect(getAccessToken()).toBe("keep");
  });

  it("allows a new refresh after the previous one finished", async () => {
    const calls = fakeFetch(() => json(200, session("t")));
    await refreshSession();
    await refreshSession();
    expect(calls).toHaveLength(2);
  });
});

describe("login / register / logout", () => {
  it("login stores the token and notifies subscribers", async () => {
    const seen: (Session | null)[] = [];
    subscribeSession((s) => seen.push(s));
    const calls = fakeFetch(() => json(200, session("t1")));
    const s = await login("a@b.com", "pw");
    expect(s.user.email).toBe("a@b.com");
    expect(getAccessToken()).toBe("t1");
    expect(seen).toHaveLength(1);
    expect(JSON.parse(calls[0].init.body as string)).toEqual({ email: "a@b.com", password: "pw" });
  });

  it("register falls back to login when the reply carries no token", async () => {
    const calls = fakeFetch((url) =>
      url === "/api/auth/register" ? json(201, { user }) : json(200, session("t2")),
    );
    await register("a@b.com", "Asha", "pw");
    expect(calls.map((c) => c.url)).toEqual(["/api/auth/register", "/api/auth/login"]);
    expect(getAccessToken()).toBe("t2");
  });

  it("logout forgets the session even if the server call fails", async () => {
    setAccessToken("t");
    fakeFetch(() => json(500, { error: { code: "internal", message: "x" } }));
    await expect(logout()).rejects.toBeInstanceOf(ApiError);
    expect(getAccessToken()).toBeNull();
  });
});
