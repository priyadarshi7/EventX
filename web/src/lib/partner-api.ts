import { request } from "./api";
import type { City, CityVenue, EventImage, EventSummary, HostingRequest, LayoutRow, OwnEvent, PartnerRow, ReviewImage, ReviewStatus, ReviewVenue, Screen, Venue, VenueShow } from "./types";

// One typed function per backend call the partner console makes, so components
// read as intent ("decide this request") and the URLs live in one place.

const items = <T>(r: { items: T[] }) => r.items;

export const listCities = (signal?: AbortSignal) => request<{ items: City[] }>("/api/catalog/cities", { auth: false, signal }).then(items);
export const listMyVenues = (signal?: AbortSignal) => request<{ items: Venue[] }>("/api/catalog/venues/mine", { signal }).then(items);
export const listScreens = (venueId: string, signal?: AbortSignal) =>
  request<{ items: Screen[] }>(`/api/catalog/venues/${venueId}/screens`, { auth: false, signal }).then(items);
export const listVenueShows = (venueId: string, signal?: AbortSignal) =>
  request<{ items: VenueShow[] }>(`/api/catalog/venues/${venueId}/shows`, { signal }).then(items);
export const listMyEvents = (signal?: AbortSignal) => request<{ items: OwnEvent[] }>("/api/catalog/events/mine", { signal }).then(items);
export const listCityVenues = (cityId: string, signal?: AbortSignal) =>
  request<{ items: CityVenue[] }>(`/api/catalog/cities/${cityId}/venues`, { auth: false, signal }).then(items);
export const listMovies = (signal?: AbortSignal) =>
  request<{ items: EventSummary[] }>("/api/catalog/events?category=movie&limit=100", { auth: false, signal }).then(items);
export const listAllEvents = (signal?: AbortSignal) =>
  request<{ items: EventSummary[] }>("/api/catalog/events?limit=100", { auth: false, signal }).then(items);

export type Box = "incoming" | "outgoing";
export const listRequests = (box: Box, status?: HostingRequest["status"], signal?: AbortSignal) =>
  request<{ items: HostingRequest[] }>(`/api/catalog/hosting-requests?box=${box}${status ? `&status=${status}` : ""}`, { signal }).then(items);

export const decideRequest = (id: string, approve: boolean, note: string) =>
  request<HostingRequest>(`/api/catalog/hosting-requests/${id}/decision`, { method: "POST", body: { approve, note: note.trim() || null } });
export const cancelRequest = (id: string) => request<HostingRequest>(`/api/catalog/hosting-requests/${id}/cancel`, { method: "POST" });

export const createVenue = (body: { name: string; city_id: string; address: string }) => request<Venue>("/api/catalog/venues", { method: "POST", body });
export const createScreen = (venueId: string, body: { name: string; layout: LayoutRow[] }) =>
  request<Screen>(`/api/catalog/venues/${venueId}/screens`, { method: "POST", body });

export interface SlotBody {
  screen_id: string;
  starts_at: string;
  language: string;
  format: string;
  prices: Record<string, number>;
}
export const createShow = (eventId: string, body: SlotBody) =>
  request<{ id: string; starts_at: string }>(`/api/catalog/events/${eventId}/shows`, { method: "POST", body });
export const requestHosting = (eventId: string, body: SlotBody) =>
  request<HostingRequest>(`/api/catalog/events/${eventId}/hosting-requests`, { method: "POST", body });

export interface NewEvent {
  title: string;
  category: string;
  language: string;
  duration_minutes: number;
  description: string | null;
}
export const createEvent = (body: NewEvent) => request<OwnEvent>("/api/catalog/events", { method: "POST", body });

// ---- Admin ------------------------------------------------------------------

export const listVenueReviews = (status: ReviewStatus, signal?: AbortSignal) =>
  request<{ items: ReviewVenue[] }>(`/api/catalog/admin/reviews/venues?status=${status}`, { signal }).then(items);
export const listEventReviews = (status: ReviewStatus, signal?: AbortSignal) =>
  request<{ items: OwnEvent[] }>(`/api/catalog/admin/reviews/events?status=${status}`, { signal }).then(items);
export const reviewVenue = (id: string, approve: boolean, note: string) =>
  request<Venue>(`/api/catalog/admin/reviews/venues/${id}`, { method: "POST", body: { approve, note: note.trim() || null } });
/** imageIds: the pictures on screen when approving, which are approved along with the event. */
export const reviewEvent = (id: string, approve: boolean, note: string, imageIds: string[] = []) =>
  request<OwnEvent>(`/api/catalog/admin/reviews/events/${id}`, {
    method: "POST",
    body: { approve, note: note.trim() || null, ...(approve && imageIds.length > 0 ? { image_ids: imageIds } : {}) },
  });
export const listImageReviews = (status: ReviewStatus, signal?: AbortSignal) =>
  request<{ items: ReviewImage[] }>(`/api/catalog/admin/reviews/images?status=${status}`, { signal }).then(items);
export const reviewImage = (id: string, approve: boolean, note: string) =>
  request<EventImage>(`/api/catalog/admin/reviews/images/${id}`, { method: "POST", body: { approve, note: note.trim() || null } });
export const listPartners = (signal?: AbortSignal) => request<{ items: PartnerRow[] }>("/api/auth/admin/partners", { signal }).then(items);
export const revokePartner = (id: string) => request<void>(`/api/auth/admin/partners/${id}/revoke`, { method: "POST" });
