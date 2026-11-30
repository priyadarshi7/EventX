// Shapes of the backend JSON. Keep them next to each other so a backend change
// is a one-file frontend change. Money is ALWAYS integer paise.

export type Role = "user" | "partner" | "admin";

export interface User {
  id: string;
  email: string;
  name: string;
  role: Role;
}

/** What /login, /register and /refresh return. */
export interface Session {
  access_token: string;
  token_type: "Bearer";
  expires_in: number; // seconds
  user: User;
}

export interface City {
  id: string;
  name: string;
  state: string;
}

export interface EventSummary {
  id: string;
  title: string;
  description: string | null;
  category: string;
  language: string;
  duration_minutes: number;
  poster_url: string | null;
}

export type ImageKind = "poster" | "banner" | "gallery";

/** An approved picture, as everyone sees it. */
export interface PublicImage {
  id: string;
  kind: ImageKind;
  url: string;
  thumb_url: string;
  width: number;
  height: number;
}

/** A picture as its owner or an admin sees it: any state, with the review outcome. */
export interface EventImage {
  id: string;
  event_id: string;
  kind: ImageKind;
  state: "uploading" | "ready";
  review: ReviewStatus;
  review_note: string | null;
  url: string | null; // null until the upload is complete
  thumb_url: string | null;
  width: number | null;
  height: number | null;
}

/** A picture in the admin review queue. */
export interface ReviewImage extends EventImage {
  event_title: string;
}

export interface ShowListItem {
  id: string;
  event_id: string;
  screen_id: string;
  starts_at: string; // ISO 8601
  ends_at: string;
  language: string;
  format: string;
  screen_name: string;
  venue_id: string;
  venue_name: string;
  city_id: string;
  min_price_paise: number;
}

export interface ShowPrice {
  show_id: string;
  tier: string;
  price_paise: number;
}

export interface LayoutRow {
  row: string;
  seats: number;
  tier: string;
}

/** GET /shows/{id}: everything the seat-map page needs. */
export interface ShowDetail {
  id: string;
  event_id: string;
  screen_id: string;
  starts_at: string;
  ends_at: string;
  language: string;
  format: string;
  screen_name: string;
  venue_id: string;
  venue_name: string;
  city_id: string;
  prices: ShowPrice[];
  layout: LayoutRow[];
}

export interface Seat {
  id: string;
  label: string;
  tier?: string;
  price_paise: number;
  status: "available" | "held" | "booked";
}

export interface Order {
  id: string;
  show_id: string;
  status: "pending" | "confirmed" | "cancelled" | "expired";
  total_paise: number;
  expires_at: string;
  seat_ids: string[];
  seat_labels?: string[]; // present when one order is read
}

/** Where a buyer stands in a waiting room: GET /queues/{event}/me. */
export interface QueuePlace {
  state: "no_queue" | "not_open" | "none" | "lobby" | "queued" | "admitted";
  position?: number; // queued: 1 is next
  approx_wait_seconds?: number;
  opens_at?: string; // not_open
  sale_starts_at?: string; // lobby
  admitted_until?: string;
  pass?: string; // admitted: booking asks for it
  max_tickets?: number;
  poll_after_seconds?: number; // the server decides how often to be asked
}

/** Error body every backend service returns: {"error":{"code","message"}}. */
export interface ErrorBody {
  error: { code: string; message: string };
}

export type ReviewStatus = "pending" | "approved" | "rejected";

export interface Venue {
  id: string;
  name: string;
  address: string;
  city_id: string;
  partner_id: string | null;
  status: ReviewStatus; // pending until an admin verifies it
  review_note: string | null;
}

export interface Screen {
  id: string;
  venue_id: string;
  name: string;
  layout: LayoutRow[];
  capacity: number;
}

export interface PartnerApplication {
  id: string;
  org_name: string;
  kind: "theatre" | "organiser";
  note: string | null;
  status: "pending" | "approved" | "rejected";
  decision_note: string | null;
  decided_at: string | null;
  created_at: string;
}

/** The admin queue also says who applied. */
export interface AdminApplication extends PartnerApplication {
  user_id: string;
  user_email: string;
  user_name: string;
}

/** One row of GET /orders ("my bookings"): how many seats, not which. */
export interface OrderSummary {
  id: string;
  show_id: string;
  status: Order["status"];
  total_paise: number;
  expires_at: string;
  created_at: string;
  seat_count: number;
}

/** An event as its organiser sees it (the public shape plus who owns it). */
export interface OwnEvent extends EventSummary {
  organiser_id: string | null;
  status: ReviewStatus; // pending until an admin approves the listing
  review_note: string | null;
}

/** A venue in the admin review queue. */
export interface ReviewVenue extends Venue {
  city_name: string;
}

/** A partner as an admin sees them. */
export interface PartnerRow {
  id: string;
  email: string;
  name: string;
  org_name: string;
  kind: string;
  created_at: string;
}

/** GET /venues/{id}/shows: the owner's schedule. */
export interface VenueShow {
  id: string;
  event_id: string;
  screen_id: string;
  starts_at: string;
  ends_at: string;
  language: string;
  format: string;
  event_title: string;
  event_category: string;
  screen_name: string;
  min_price_paise: number;
}

/** GET /cities/{id}/venues */
export interface CityVenue {
  id: string;
  name: string;
  address: string;
  city_id: string;
  screen_count: number;
}

/** An organiser's ask to put an event on a venue's screen; the venue decides. */
export interface HostingRequest {
  id: string;
  event_id: string;
  screen_id: string;
  starts_at: string;
  language: string;
  format: string;
  prices: Record<string, number>;
  status: "pending" | "approved" | "rejected" | "cancelled";
  requested_by: string;
  decision_note: string | null;
  show_id: string | null;
  created_at: string;
  decided_at: string | null;
  event_title: string;
  event_category: string;
  event_duration_minutes: number;
  screen_name: string;
  venue_id: string;
  venue_name: string;
}
