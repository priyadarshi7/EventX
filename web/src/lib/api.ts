// Browser-side API client.
//
// Token handling, in one paragraph: the access token lives ONLY in this
// module's memory (never localStorage: any XSS could read that). The refresh
// token lives in an HttpOnly cookie that JavaScript cannot touch. On page load
// we call /refresh to turn the cookie into a fresh access token; when a request
// gets 401 we refresh once and retry once.

import type { ErrorBody, Session } from "./types";

export class ApiError extends Error {
  constructor(
    public readonly status: number, // 0 = the request never got a response
    public readonly code: string,
    message: string,
    public readonly eventId?: string, // set when booking says "this event has a queue"
  ) {
    super(message);
    this.name = "ApiError";
  }
}

// ---- token + session state (module scope = one per browser tab) ----

let accessToken: string | null = null;
let onSessionChange: (s: Session | null) => void = () => {};

export function setAccessToken(t: string | null) {
  accessToken = t;
}
export function getAccessToken() {
  return accessToken;
}

/** The auth provider registers here so refreshes and failures reach React state. */
export function subscribeSession(fn: (s: Session | null) => void) {
  onSessionChange = fn;
}

function applySession(s: Session | null) {
  accessToken = s?.access_token ?? null;
  onSessionChange(s);
}

// ---- refresh: single-flight within a tab, serialised across tabs ----

let refreshInFlight: Promise<Session | null> | null = null;

/**
 * Exchange the refresh cookie for a new session, or null if there is none.
 *
 * Why this is careful: refresh tokens ROTATE and reuse is treated as theft.
 * If two refreshes ran at once with the same cookie, the loser would look like
 * a stolen token and the server would log the user out everywhere. So:
 *  - within a tab, concurrent callers share ONE request (refreshInFlight);
 *  - across tabs, the Web Locks API makes tabs take turns. The second tab then
 *    sends the cookie the first tab just rotated, which is valid.
 */
export function refreshSession(): Promise<Session | null> {
  refreshInFlight ??= withTabLock(doRefresh).finally(() => {
    refreshInFlight = null;
  });
  return refreshInFlight;
}

async function withTabLock<T>(fn: () => Promise<T>): Promise<T> {
  const locks = typeof navigator !== "undefined" ? navigator.locks : undefined;
  if (!locks) return fn(); // old browsers / tests: single-tab safety only
  return locks.request("eventx-refresh", fn);
}

async function doRefresh(): Promise<Session | null> {
  let res: Response;
  try {
    res = await fetch("/api/auth/refresh", { method: "POST" });
  } catch {
    return null; // offline: keep whatever state we had; the caller decides
  }
  if (!res.ok) {
    applySession(null);
    return null;
  }
  const session = (await res.json()) as Session;
  applySession(session);
  return session;
}

// ---- requests ----

export interface RequestOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  headers?: Record<string, string>;
  /** Send the access token and retry once after a refresh on 401. Default true. */
  auth?: boolean;
  signal?: AbortSignal;
  /** Called with the final response (after any refresh-retry). Lets callers read headers such as Date. */
  onResponse?: (res: Response) => void;
}

export async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const auth = opts.auth ?? true;

  let res = await send(path, opts, auth);
  if (res.status === 401 && auth) {
    const fresh = await refreshSession();
    if (fresh) res = await send(path, opts, auth); // exactly one retry, never a loop
  }

  opts.onResponse?.(res);
  if (!res.ok) throw await toApiError(res);
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

async function send(path: string, opts: RequestOptions, auth: boolean): Promise<Response> {
  const headers: Record<string, string> = { ...opts.headers };
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  if (auth && accessToken) headers["Authorization"] = `Bearer ${accessToken}`;

  try {
    return await fetch(path, {
      method: opts.method ?? "GET",
      headers,
      body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
      signal: opts.signal,
    });
  } catch (e) {
    if (e instanceof DOMException && e.name === "AbortError") throw e;
    throw new ApiError(0, "network", "Cannot reach the server. Check your connection.");
  }
}

async function toApiError(res: Response): Promise<ApiError> {
  try {
    const body = (await res.json()) as Partial<ErrorBody> & { event_id?: string };
    if (body.error?.code) return new ApiError(res.status, body.error.code, body.error.message, body.event_id);
  } catch {
    // not JSON (a proxy error page, say): fall through to the generic message
  }
  return new ApiError(res.status, "http_" + res.status, `Request failed (${res.status})`);
}

// ---- auth calls (no token needed, no refresh-retry loop) ----

export async function login(email: string, password: string): Promise<Session> {
  const s = await request<Session>("/api/auth/login", { method: "POST", body: { email, password }, auth: false });
  applySession(s);
  return s;
}

export async function register(email: string, name: string, password: string): Promise<Session> {
  const s = await request<Session>("/api/auth/register", {
    method: "POST",
    body: { email, name, password },
    auth: false,
  });
  // The server may register the user but fail to start a session; then there is
  // no token in the reply and we log in normally.
  if (!s.access_token) return login(email, password);
  applySession(s);
  return s;
}

export async function logout(): Promise<void> {
  try {
    await request<void>("/api/auth/logout", { method: "POST", auth: false });
  } finally {
    applySession(null); // even if the call failed, this tab forgets the session
  }
}
