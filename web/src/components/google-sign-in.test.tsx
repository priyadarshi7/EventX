// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { StrictMode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { GoogleButton } from "./google-button";
import { GoogleReturn } from "./google-return";
import { googleError, rememberedNext } from "@/lib/google";

const replace = vi.fn();
const auth = { status: "loading" };
vi.mock("next/navigation", () => ({ useRouter: () => router }));
vi.mock("@/components/auth-provider", () => ({ useAuth: () => auth }));
const router = { replace };

beforeEach(() => {
  sessionStorage.clear();
  replace.mockClear();
  auth.status = "loading";
});
afterEach(cleanup);

const press = () => {
  const link = screen.getByRole("link", { name: "Continue with Google" });
  link.addEventListener("click", (e) => e.preventDefault()); // jsdom cannot leave the page
  fireEvent.click(link);
  return link;
};

describe("GoogleButton", () => {
  it("leaves through our own server and remembers where to return", () => {
    render(<GoogleButton next="/mumbai/shows/abc" />);
    expect(press().getAttribute("href")).toBe("/api/auth/google/login");
    expect(rememberedNext()).toBe("/mumbai/shows/abc");
  });
});

describe("rememberedNext", () => {
  it.each(["https://evil.example", "//evil.example", "javascript:alert(1)"])("never returns %s, whatever storage says", (bad) => {
    sessionStorage.setItem("eventx:google-next", bad);
    expect(rememberedNext()).toBe("/");
  });
});

describe("GoogleReturn", () => {
  const mount = () => render(<StrictMode><GoogleReturn /></StrictMode>);

  it("waits while the session is being picked up", () => {
    mount();
    expect(screen.getByRole("status").textContent).toContain("Signing you in");
    expect(replace).not.toHaveBeenCalled();
  });

  it("returns to the remembered page once signed in, even when effects run twice", () => {
    sessionStorage.setItem("eventx:google-next", "/orders");
    auth.status = "authenticated";
    mount();
    expect(replace).toHaveBeenCalled();
    expect(replace.mock.calls.every(([to]) => to === "/orders")).toBe(true);
  });

  it("goes home when nothing was remembered", () => {
    auth.status = "authenticated";
    mount();
    expect(replace).toHaveBeenLastCalledWith("/");
  });

  it("says so when no session arrived, and does not redirect", () => {
    auth.status = "anonymous";
    mount();
    expect(screen.getByRole("heading").textContent).toBe("Sign-in did not finish");
    expect(screen.getByRole("link", { name: "Back to sign in" }).getAttribute("href")).toBe("/login");
    expect(replace).not.toHaveBeenCalled();
  });
});

describe("googleError", () => {
  it("explains the reasons auth sends", () => {
    expect(googleError("account_exists")).toContain("Sign in with your password");
    expect(googleError("denied")).toBe("Google sign-in was cancelled.");
    expect(googleError(null)).toBeNull();
  });

  it.each(["<b>You have won</b>", "toString", "__proto__"])("never repeats or trips over %s", (odd) => {
    expect(googleError(odd)).toBe("We could not sign you in with Google. Please try again shortly.");
  });
});
