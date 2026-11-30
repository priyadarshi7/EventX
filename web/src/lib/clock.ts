/**
 * The current time, behind a function so that time is an explicit input.
 * Server Components that depend on "now" (which shows are still upcoming) call
 * this once per request; logic that needs time takes it as a parameter, which
 * is what keeps it testable (see shows.test.ts).
 */
export function nowMs(): number {
  return Date.now();
}
