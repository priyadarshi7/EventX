// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { POST } from "@/app/hooks/catalog-changed/route";

const revalidateTag = vi.hoisted(() => vi.fn());
vi.mock("next/cache", () => ({ revalidateTag }));

const ID = "3f2b8a10-1c2d-4e5f-8a9b-0c1d2e3f4a5b";
const SECRET = "a-secret-of-enough-length";

const call = (body: string, authorization?: string) =>
  POST(new Request("http://site/hooks/catalog-changed", { method: "POST", body, headers: authorization ? { Authorization: authorization } : {} }));

describe("the refresh hook", () => {
  beforeEach(() => {
    revalidateTag.mockClear();
    vi.stubEnv("WEB_REFRESH_SECRET", SECRET);
  });
  afterEach(() => vi.unstubAllEnvs());

  it("drops the saved answers about the event and the listings", async () => {
    const res = await call(JSON.stringify({ event_id: ID }), `Bearer ${SECRET}`);
    expect(res.status).toBe(200);
    expect(revalidateTag.mock.calls).toEqual([
      [`event:${ID}`, { expire: 0 }],
      ["listings", { expire: 0 }],
    ]);
  });

  it.each([
    ["no secret", undefined],
    ["a wrong secret", "Bearer nope"],
    ["the secret without Bearer", SECRET],
    ["the development secret on a real site", "Bearer dev-web-refresh-secret"],
  ])("refuses %s", async (_name, authorization) => {
    expect((await call(JSON.stringify({ event_id: ID }), authorization)).status).toBe(401);
    expect(revalidateTag).not.toHaveBeenCalled();
  });

  it("is off when no secret is set outside development", async () => {
    vi.stubEnv("WEB_REFRESH_SECRET", "");
    vi.stubEnv("NODE_ENV", "production");
    expect((await call(JSON.stringify({ event_id: ID }), "Bearer ")).status).toBe(503);
    expect(revalidateTag).not.toHaveBeenCalled();
  });

  it.each(["", "not json", "null", "{}", `{"event_id":5}`, `{"event_id":"../../x"}`, `{"event_id":"${ID}x"}`])(
    "refuses the body %j",
    async (body) => {
      expect((await call(body, `Bearer ${SECRET}`)).status).toBe(400);
      expect(revalidateTag).not.toHaveBeenCalled();
    },
  );
});
