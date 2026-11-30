/**
 * Where to go after signing in. The ?next= value comes from the URL, so it is
 * attacker-controlled: only a plain in-site path is allowed. Anything else
 * (another site, //evil.com, a javascript: URL, backslash tricks) becomes "/".
 */
export function safeNext(next: string | null | undefined): string {
  if (!next || next.length > 500) return "/";
  if (!next.startsWith("/") || next.startsWith("//") || next.includes("\\")) return "/";
  if (/[\u0000-\u001f]/.test(next)) return "/"; // control characters, header-injection tricks
  return next;
}

export function loginUrl(returnTo: string): string {
  return `/login?next=${encodeURIComponent(returnTo)}`;
}
