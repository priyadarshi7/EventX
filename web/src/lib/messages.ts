import { ApiError } from "./api";

/**
 * Turn an error into text for a person. Codes come from the backend; unknown
 * ones fall back to the server message for 4xx (it is written to be shown) and
 * to a generic line for 5xx (never leak internals).
 */
export function friendlyError(e: unknown): string {
  if (!(e instanceof ApiError)) return "Something went wrong. Please try again.";
  switch (e.code) {
    case "network":
      return "Cannot reach the server. Check your connection and try again.";
    case "invalid_credentials":
      return "Wrong email or password.";
    case "email_taken":
      return "That email is already registered. Try signing in.";
    case "uploads_not_configured":
      return "Picture uploads are not set up on this server yet.";
    case "storage_unavailable":
      return "Picture storage is not answering. Please try again shortly.";
    case "storage_limit":
      return "Your pictures have used all your storage. Delete some, then try again.";
    case "rate_limited":
      return "Too many attempts. Please wait a minute and try again.";
  }
  if (e.status === 429) return "Too many attempts. Please wait a minute and try again.";
  if (e.status >= 500) return "The server had a problem. Please try again shortly.";
  return e.message;
}
