// Labels on saved catalog answers, so that they can be dropped when the data changes
// (see app/hooks/catalog-changed).

/** Everything saved about one event: its details and its pictures. */
export const eventTag = (id: string) => `event:${id}`;

/** The lists of events per city, whose cards show each event's poster. */
export const LISTINGS_TAG = "listings";
