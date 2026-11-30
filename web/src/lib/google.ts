// Signing in with Google. The browser leaves the app: our auth service sends it to Google, Google
// sends it back to auth, and auth sets the session cookie and lands it on /auth/callback. No token
// ever appears in an address.

import { safeNext } from "./nav";

export const GOOGLE_LOGIN_PATH = "/api/auth/google/login";

const NEXT_KEY = "eventx:google-next";

/** Where to return to, kept in this tab while the browser is away at Google. */
export function rememberNext(next: string): void {
  try {
    sessionStorage.setItem(NEXT_KEY, next);
  } catch {
    // Storage blocked: they will land on the home page instead.
  }
}

export function rememberedNext(): string {
  try {
    return safeNext(sessionStorage.getItem(NEXT_KEY)); // checked again: storage is not trusted
  } catch {
    return "/";
  }
}

// The reasons auth gives in /login?error=. Text from the address is never shown.
const REASONS: Record<string, string> = {
  denied: "Google sign-in was cancelled.",
  invalid_state: "That Google sign-in expired or was started in another browser. Please try again.",
  google_failed: "Google could not confirm the sign-in. Please try again.",
  unverified_email: "Google has not verified that email address, so it cannot be used here.",
  account_exists: "That email already has an account with a password. Sign in with your password below.",
  internal: "We could not sign you in with Google. Please try again shortly.",
};

export function googleError(code: string | null): string | null {
  if (!code) return null;
  return Object.hasOwn(REASONS, code) ? REASONS[code] : REASONS.internal;
}
