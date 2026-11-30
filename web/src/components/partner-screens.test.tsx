// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AdminApplications } from "./admin-applications";
import { PartnerApply } from "./partner-apply";
import { RequireRole } from "./require-role";
import { setAccessToken } from "@/lib/api";

const mocks = vi.hoisted(() => ({
  replace: vi.fn(),
  auth: { status: "authenticated" as string, user: { id: "u1", email: "a@b.c", name: "Asha", role: "user" } as { id: string; email: string; name: string; role: string } | null },
}));
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: mocks.replace, push: vi.fn() }) }));
vi.mock("@/components/auth-provider", () => ({ useAuth: () => mocks.auth }));

type Handler = (init: RequestInit, url: string) => { status: number; body?: unknown } | Promise<{ status: number; body?: unknown }>;

/** Route table: "METHOD /path" -> handler. Anything unlisted fails the test loudly. */
function backend(routes: Record<string, Handler>) {
  const calls: { key: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const key = `${init.method ?? "GET"} ${url}`;
    const body = typeof init.body === "string" ? JSON.parse(init.body) : undefined;
    calls.push({ key, body });
    const h = routes[key];
    if (!h) throw new Error("unexpected fetch " + key);
    const r = await h(init, url);
    return new Response(r.status === 204 ? null : JSON.stringify(r.body ?? {}), { status: r.status, headers: { "Content-Type": "application/json" } });
  });
  return calls;
}
const err = (status: number, code: string, message = code) => ({ status, body: { error: { code, message } } });

beforeEach(() => {
  mocks.replace.mockClear();
  mocks.auth.status = "authenticated";
  mocks.auth.user = { id: "u1", email: "a@b.c", name: "Asha", role: "user" };
  setAccessToken("tok");
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("RequireRole", () => {
  const ui = (roles: ("user" | "partner" | "admin")[]) => (
    <RequireRole roles={roles} returnTo="/partner">
      <p>secret</p>
    </RequireRole>
  );

  it("shows the page to an allowed role", () => {
    mocks.auth.user!.role = "partner";
    render(ui(["partner", "admin"]));
    expect(screen.getByText("secret")).toBeInTheDocument();
  });

  it("a plain user gets a 403 panel with a way to apply, and never sees the children", () => {
    render(ui(["partner", "admin"]));
    expect(screen.queryByText("secret")).not.toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(/do not have access/i);
    expect(screen.getByRole("link", { name: /become a partner/i })).toHaveAttribute("href", "/partner/apply");
  });

  it("a partner on an admin page gets the 403 panel without the apply link", () => {
    mocks.auth.user!.role = "partner";
    render(ui(["admin"]));
    expect(screen.getByRole("alert")).toHaveTextContent(/eventX team/);
    expect(screen.queryByRole("link", { name: /become a partner/i })).not.toBeInTheDocument();
  });

  it("signed out: goes to sign in and back, shows nothing secret", () => {
    mocks.auth.status = "anonymous";
    mocks.auth.user = null;
    render(ui(["partner"]));
    expect(mocks.replace).toHaveBeenCalledWith("/login?next=%2Fpartner");
    expect(screen.queryByText("secret")).not.toBeInTheDocument();
  });

  it("while the account check runs: neither redirects nor reveals", () => {
    mocks.auth.status = "loading";
    mocks.auth.user = null;
    render(ui(["partner"]));
    expect(mocks.replace).not.toHaveBeenCalled();
    expect(screen.queryByText("secret")).not.toBeInTheDocument();
  });
});

describe("PartnerApply", () => {
  const app = (over: object = {}) => ({ id: "a1", org_name: "PVR Phoenix", kind: "theatre", note: null, status: "pending", decision_note: null, decided_at: null, created_at: "2026-11-20T10:00:00Z", ...over });

  it("sends the application and then shows it as waiting", async () => {
    let list: unknown[] = [];
    const calls = backend({
      "GET /api/auth/partner-applications/mine": () => ({ status: 200, body: { items: list } }),
      "POST /api/auth/partner-applications": () => {
        list = [app()];
        return { status: 201, body: app() };
      },
    });
    render(<PartnerApply />);
    fireEvent.change(await screen.findByLabelText(/organisation or venue name/i), { target: { value: "  PVR Phoenix " } });
    fireEvent.click(screen.getByRole("button", { name: /send application/i }));
    expect(await screen.findByRole("status")).toHaveTextContent(/PVR Phoenix.*waiting for review/);
    expect(calls.find((c) => c.key.startsWith("POST"))!.body).toEqual({ org_name: "PVR Phoenix", kind: "theatre", note: null });
    expect(screen.queryByRole("button", { name: /send application/i })).not.toBeInTheDocument(); // one pending at a time
  });

  it("a duplicate pending application is explained in plain words", async () => {
    backend({
      "GET /api/auth/partner-applications/mine": () => ({ status: 200, body: { items: [] } }),
      "POST /api/auth/partner-applications": () => err(409, "already_pending"),
    });
    render(<PartnerApply />);
    fireEvent.change(await screen.findByLabelText(/organisation or venue name/i), { target: { value: "X" } });
    fireEvent.click(screen.getByRole("button", { name: /send application/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/already have an application waiting/i);
  });

  it("rejected: shows the reviewer's note and lets the user apply again", async () => {
    backend({ "GET /api/auth/partner-applications/mine": () => ({ status: 200, body: { items: [app({ status: "rejected", decision_note: "Need a licence" })] } }) });
    render(<PartnerApply />);
    expect(await screen.findByText(/Reviewer: Need a licence/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /send application/i })).toBeInTheDocument();
  });

  it("approved but the token is stale: offers a refresh, which asks the server for a new session", async () => {
    const calls = backend({
      "GET /api/auth/partner-applications/mine": () => ({ status: 200, body: { items: [app({ status: "approved" })] } }),
      "POST /api/auth/refresh": () => err(401, "invalid_refresh"),
    });
    render(<PartnerApply />);
    const btn = await screen.findByRole("button", { name: /refresh my access/i });
    await act(async () => void fireEvent.click(btn));
    await waitFor(() => expect(calls.some((c) => c.key === "POST /api/auth/refresh")).toBe(true));
  });

  it("a partner is told they are all set instead of seeing the form", () => {
    mocks.auth.user!.role = "partner";
    backend({});
    render(<PartnerApply />);
    expect(screen.getByRole("link", { name: /open partner dashboard/i })).toHaveAttribute("href", "/partner");
  });
});

describe("AdminApplications", () => {
  const row = (over: object = {}) => ({ id: "a1", user_id: "u9", user_name: "Ravi", user_email: "ravi@x.in", org_name: "Cinepolis", kind: "theatre", note: "12 screens", status: "pending", decision_note: null, decided_at: null, created_at: "2026-11-20T10:00:00Z", ...over });

  it("approves with a note, then the row leaves the pending tab", async () => {
    let pending = [row()];
    const calls = backend({
      "GET /api/auth/admin/partner-applications?status=pending": () => ({ status: 200, body: { items: pending } }),
      "POST /api/auth/admin/partner-applications/a1/decision": () => {
        pending = [];
        return { status: 200, body: row({ status: "approved" }) };
      },
    });
    render(<AdminApplications />);
    expect(await screen.findByText("Cinepolis")).toBeInTheDocument();
    expect(screen.getByText(/Ravi · ravi@x.in/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/note to the applicant/i), { target: { value: "Welcome" } });
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText(/Nothing waiting for review/)).toBeInTheDocument();
    expect(calls.find((c) => c.key.includes("decision"))!.body).toEqual({ approve: true, note: "Welcome" });
  });

  it("rejecting sends approve:false", async () => {
    const calls = backend({
      "GET /api/auth/admin/partner-applications?status=pending": () => ({ status: 200, body: { items: [row()] } }),
      "POST /api/auth/admin/partner-applications/a1/decision": () => ({ status: 200, body: row({ status: "rejected" }) }),
    });
    render(<AdminApplications />);
    fireEvent.click(await screen.findByRole("button", { name: "Reject" }));
    await waitFor(() => expect(calls.find((c) => c.key.includes("decision"))!.body).toEqual({ approve: false, note: null }));
  });

  it("someone else decided first (409): says so and reloads the real state", async () => {
    let first = true;
    const calls = backend({
      "GET /api/auth/admin/partner-applications?status=pending": () => {
        const items = first ? [row()] : [];
        first = false;
        return { status: 200, body: { items } };
      },
      "POST /api/auth/admin/partner-applications/a1/decision": () => err(409, "already_decided"),
    });
    render(<AdminApplications />);
    fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
    await waitFor(() => expect(calls.filter((c) => c.key.startsWith("GET")).length).toBe(2));
    expect(await screen.findByText(/Nothing waiting for review/)).toBeInTheDocument();
  });

  it("switching tabs never shows one tab's rows under another", async () => {
    let release: (v: { status: number; body: unknown }) => void = () => {};
    backend({
      "GET /api/auth/admin/partner-applications?status=pending": () => ({ status: 200, body: { items: [row()] } }),
      "GET /api/auth/admin/partner-applications?status=approved": () => new Promise((r) => (release = r)),
    });
    render(<AdminApplications />);
    expect(await screen.findByText("Cinepolis")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "approved" }));
    expect(screen.queryByText("Cinepolis")).not.toBeInTheDocument(); // while approved is still loading
    await act(async () => release({ status: 200, body: { items: [] } }));
    expect(await screen.findByText(/Nothing approved/)).toBeInTheDocument();
  });
});
