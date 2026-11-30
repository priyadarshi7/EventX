Title: Frontend I: Next.js, auth in the browser, browsing
Part: Frontend
Time: 4 hours
Summary: A same-origin proxy, tokens kept out of reach of scripts, silent refresh across tabs, and cached Server Components for the browse pages.

## Goal

A Next.js app where users register and sign in, pick a city, browse what is on, open an event page and see showtimes by day, all with correct caching and no token-handling mistakes.

## The idea

### One origin, no CORS

The browser only ever talks to the Next.js server. A `rewrite` forwards `/api/*` to the backend:

```ts
// next.config.ts
const nextConfig: NextConfig = {
  async rewrites() {
    return [{ source: "/api/:path*", destination: `${process.env.GATEWAY_URL ?? "http://localhost:8000"}/:path*` }];
  },
};
```

Because the page and the API share an origin: no CORS configuration, and the `SameSite=Strict` refresh cookie works naturally. (Set the auth service's `COOKIE_PATH=/api/auth` so the cookie is sent to the proxied path.)

!!! warning "Rewrites are read at startup"
    Change a proxy target in `.env` and nothing happens until you restart `pnpm dev`. This bit us more than once.

!!! note "Next.js version"
    This project uses a very recent Next.js with Cache Components. Read the docs bundled in `node_modules/next/dist/docs/` before coding: APIs changed. Use `pnpm ... --ignore-workspace` if a stray `pnpm-workspace.yaml` confuses `pnpm add`.

### Where the tokens live

| Token | Where | Why |
|---|---|---|
| access (15 min) | a **module variable** in `src/lib/api.ts` | not in `localStorage` (readable by any script), gone on reload by design |
| refresh | HttpOnly cookie | JavaScript cannot read it |

On page load the auth provider calls `POST /auth/refresh`; if the cookie is valid it gets an access token. Every API call attaches it. A `401` triggers **one** refresh and **one** retry, never a loop.

### The refresh race, solved on the client

Two tabs (or two parallel requests) refreshing at once look like token theft to the server (chapter 4). Solve it in two layers:

```ts
let inflight: Promise<string> | null = null;           // 1) one refresh per tab

export function refresh(): Promise<string> {
  inflight ??= navigator.locks.request("eventx-refresh", async () => {   // 2) one across tabs
    const r = await fetch("/api/auth/auth/refresh", { method: "POST", credentials: "include" });
    ...
  }).finally(() => (inflight = null));
  return inflight;
}
```

The **Web Locks API** serialises the critical section across all tabs of the same origin.

### Server Components and caching

Browse pages are Server Components that fetch the catalog **directly** (`CATALOG_URL`), cached per function:

```ts
export async function getCityEvents(cityId: string, category?: string) {
  "use cache";
  cacheLife({ stale: 30, revalidate: 60, expire: 300 });
  const res = await fetch(`${CATALOG_URL}/cities/${cityId}/events?...`);
  ...
}
```

Cache Components rule we follow: **pages are synchronous** and pass the `params` promise to a child inside `<Suspense>`. The static shell is served instantly; only the dynamic part streams.

Trade-off, stated plainly: this stacks on the catalog's Redis cache, so a newly created show can take up to ~2 minutes to appear on the browse page. Deliberate; write it in the docs.

### URLs

```
/                         pick a city
/[city]                   everything on in the city
/[city]/[category]        movie | concert | comedy | sports | theatre | ...
/[city]/events/[id]       event page + showtimes
/[city]/shows/[showId]    the seat map
/login  /register  /account  /orders  /partner  /admin
```

The city slug is derived from the name (`Delhi NCR` → `delhi-ncr`), no backend change. Static routes win over `[city]`, so never create a city called `login`.

## Build it

1. `pnpm create next-app` (TypeScript, Tailwind, App Router), then add Vitest and Testing Library.
2. `src/lib/api.ts`: the fetch wrapper (attach token, refresh once on `401`, retry once, parse the `{error:{code,message}}` envelope into a typed error).
3. An `AuthProvider` with `useAuth()`; pages for login, register, account. Support `?next=` through a `safeNext()` that accepts **only same-site paths** (open-redirect tests: `//evil.com`, `/\evil.com`, `javascript:` all rejected).
4. `src/lib/catalog.ts` (server-only) with `"use cache"` functions; city picker; category chips; event page.
5. Showtimes: group a show list by IST day and venue using **pure functions** in `src/lib/shows.ts`. The selected day is `?date=YYYY-MM-DD` in the URL, so it is shareable and the back button works, with no client state. Anything invalid falls back to the first day.
6. Time handling: `src/lib/clock.ts` exposes `nowMs()`; logic takes "now" as a parameter. That makes it testable and satisfies React's purity lint.

## Prove it

- `pnpm test`: API client (refresh once, no loop), `safeNext`, day grouping around IST midnight (a 00:30 IST show belongs to the *next* IST day), started shows dropped.
- `pnpm build` passes; the first page load for a city is fast the second time.
- Hostile `?date=` values (`'; drop`, `9999-99-99`) fall back silently.

!!! warning "Posters are plain `<img>`"
    `next/image` fetches arbitrary URLs through your server, which is an SSRF and cost risk when partners supply URLs. Use a plain `<img>` until you have an upload-and-CDN pipeline.

## Exercises

1. Use `useSyncExternalStore` to remember the last city in `localStorage`, guarding against blocked storage.
2. Show a loading skeleton that matches the final layout to avoid layout shift.
3. Write the test that proves a second tab cannot trigger a second refresh request.
