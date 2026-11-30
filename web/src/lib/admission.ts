// What booking says and expects around the waiting room.

import type { ApiError } from "./api";

/** Must match libs/admission in the backend. */
export const PASS_HEADER = "X-Admission-Pass";

/**
 * Was a seat map refused because the show has a queue? An open show's map is public, so a 401
 * from it means the same thing: this show is queued and we are not signed in.
 */
export function needsAdmission(e: ApiError): boolean {
  return e.status === 401 || (e.status === 403 && e.code === "admission_required");
}
