// The catalog service calls this after something public about an event changed, so the saved
// answers about it are dropped now instead of when they grow old.
//
// Not for browsers: whoever knows the secret can make this site fetch everything again.

import { createHash, timingSafeEqual } from "node:crypto";

import { revalidateTag } from "next/cache";

import { LISTINGS_TAG, eventTag } from "@/lib/cache-tags";

// In development only, so that nothing has to be set up. scripts/run_service.py uses the same.
const DEVELOPMENT_SECRET = "dev-web-refresh-secret";

function secret(): string {
  return process.env.WEB_REFRESH_SECRET || (process.env.NODE_ENV === "development" ? DEVELOPMENT_SECRET : "");
}

// Compares without revealing, through the time taken, how much of a guess was right. Hashing
// first gives both sides the same length, which the comparison requires.
function same(a: string, b: string): boolean {
  const hash = (s: string) => createHash("sha256").update(s).digest();
  return timingSafeEqual(hash(a), hash(b));
}

const reply = (status: number, body: object) => Response.json(body, { status, headers: { "Cache-Control": "no-store" } });

export async function POST(request: Request) {
  const expected = secret();
  if (!expected) return reply(503, { error: "refresh_not_configured" });
  if (!same(request.headers.get("authorization") ?? "", `Bearer ${expected}`)) return reply(401, { error: "unauthorized" });

  const body: unknown = await request.json().catch(() => null);
  const id = (body as { event_id?: unknown } | null)?.event_id;
  if (typeof id !== "string" || !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(id)) {
    return reply(400, { error: "event_id_required" });
  }

  // expire 0: the next visitor waits for a fresh answer rather than being shown the old one.
  revalidateTag(eventTag(id), { expire: 0 });
  revalidateTag(LISTINGS_TAG, { expire: 0 });
  return reply(200, { refreshed: true });
}
