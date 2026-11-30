// Package cached decorates the database store with cache-aside reads.
//
// Handlers keep depending on a plain store interface; they neither know nor
// care that some reads are served from Redis. Methods that are not overridden
// here pass straight through to the embedded Backend.
package cached

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/cache"
	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

// Backend is what we need from the database layer (*db.Queries satisfies it).
type Backend interface {
	CreateEvent(ctx context.Context, arg db.CreateEventParams) (db.Event, error)
	GetEvent(ctx context.Context, id uuid.UUID) (db.Event, error)
	ListEvents(ctx context.Context, arg db.ListEventsParams) ([]db.Event, error)
	DeleteEvent(ctx context.Context, arg db.DeleteEventParams) (int64, error)

	CreateCity(ctx context.Context, arg db.CreateCityParams) (db.City, error)
	ListCities(ctx context.Context) ([]db.City, error)
	ListCityEvents(ctx context.Context, arg db.ListCityEventsParams) ([]db.Event, error)
	ListEventCities(ctx context.Context, eventID uuid.UUID) ([]uuid.UUID, error)

	CreateVenue(ctx context.Context, arg db.CreateVenueParams) (db.Venue, error)
	GetVenue(ctx context.Context, id uuid.UUID) (db.Venue, error)
	CreateScreen(ctx context.Context, arg db.CreateScreenParams) (db.Screen, error)
	GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error)
	ListScreens(ctx context.Context, venueID uuid.UUID) ([]db.Screen, error)
	ListVenuesByOwner(ctx context.Context, owner *uuid.UUID) ([]db.Venue, error)

	CreateShow(ctx context.Context, arg db.CreateShowParams) (db.CreateShowRow, error)
	GetShowDetail(ctx context.Context, id uuid.UUID) (db.GetShowDetailRow, error)
	ListShowPrices(ctx context.Context, showID uuid.UUID) ([]db.ShowPrice, error)
	ListUpcomingShows(ctx context.Context, eventID uuid.UUID) ([]db.ListUpcomingShowsRow, error)

	// Uncached, per-caller reads and the consent flow (see queries/hosting.sql).
	ListVenueShows(ctx context.Context, arg db.ListVenueShowsParams) ([]db.ListVenueShowsRow, error)
	GetOwnEvent(ctx context.Context, arg db.GetOwnEventParams) (db.Event, error)
	ListVenuesForReview(ctx context.Context, status string) ([]db.ListVenuesForReviewRow, error)
	ListEventsForReview(ctx context.Context, status string) ([]db.Event, error)
	ReviewVenue(ctx context.Context, arg db.ReviewVenueParams) (db.Venue, error)
	ReviewEvent(ctx context.Context, arg db.ReviewEventParams) (db.Event, error)
	ListCityVenues(ctx context.Context, cityID uuid.UUID) ([]db.ListCityVenuesRow, error)
	ListEventsByOrganiser(ctx context.Context, owner *uuid.UUID) ([]db.Event, error)
	CreateHostingRequest(ctx context.Context, arg db.CreateHostingRequestParams) (db.HostingRequest, error)
	ListHostingRequests(ctx context.Context, arg db.ListHostingRequestsParams) ([]db.ListHostingRequestsRow, error)
	GetHostingRequest(ctx context.Context, arg db.GetHostingRequestParams) (db.HostingRequest, error)
	ApproveHostingRequest(ctx context.Context, arg db.ApproveHostingRequestParams) (db.HostingRequest, error)
	RejectHostingRequest(ctx context.Context, arg db.RejectHostingRequestParams) (db.HostingRequest, error)
	CancelHostingRequest(ctx context.Context, arg db.CancelHostingRequestParams) (db.HostingRequest, error)

	// Pictures are not cached; only the poster copied onto the event is (SyncEventPoster).
	ReserveEventImage(ctx context.Context, arg db.ReserveEventImageParams) (db.EventImage, error)
	ReserveWithinQuota(ctx context.Context, arg db.ReserveWithinQuotaParams) (db.EventImage, error)
	GetEventImage(ctx context.Context, arg db.GetEventImageParams) (db.EventImage, error)
	GetEventImageByID(ctx context.Context, id uuid.UUID) (db.EventImage, error)
	MarkEventImageReady(ctx context.Context, arg db.MarkEventImageReadyParams) (db.EventImage, error)
	DeleteEventImage(ctx context.Context, arg db.DeleteEventImageParams) (db.EventImage, error)
	DeleteStaleUploads(ctx context.Context, arg db.DeleteStaleUploadsParams) ([]string, error)
	ListEventImages(ctx context.Context, eventID uuid.UUID) ([]db.EventImage, error)
	ListPublicEventImages(ctx context.Context, eventID uuid.UUID) ([]db.EventImage, error)
	ListImagesForReview(ctx context.Context, review string) ([]db.ListImagesForReviewRow, error)
	PublishEventImage(ctx context.Context, arg db.PublishEventImageParams) (db.EventImage, error)
	RejectEventImage(ctx context.Context, arg db.RejectEventImageParams) (db.EventImage, error)
	SyncEventPoster(ctx context.Context, id uuid.UUID) error
}

// TTLs are chosen by how costly staleness is, not by how popular the key is.
const (
	eventTTL      = 5 * time.Minute  // changes rarely
	venueTTL      = 10 * time.Minute // changes rarely
	screenTTL     = 30 * time.Minute // immutable once created
	citiesTTL     = time.Hour        // a handful of rows, almost never changes
	showsTTL      = 60 * time.Second // "upcoming" depends on the clock, so keep it short
	showTTL       = 2 * time.Minute  // one show + prices: immutable, but an event delete cascades to it (not tracked per show)
	cityEventsTTL = 60 * time.Second // browse page; new shows appear within a minute (TTL only)
)

type Store struct {
	Backend
	cache *cache.Cache
}

func New(b Backend, c *cache.Cache) *Store { return &Store{Backend: b, cache: c} }

// keyVersion is part of every key. Bump it when a cached type changes shape,
// so old entries are ignored instead of decoding into half-empty structs.
const keyVersion = "catalog:v1:"

func eventKey(id uuid.UUID) string  { return keyVersion + "event:" + id.String() }
func venueKey(id uuid.UUID) string  { return keyVersion + "venue:" + id.String() }
func screenKey(id uuid.UUID) string { return keyVersion + "screen:" + id.String() }
func showKey(id uuid.UUID) string   { return keyVersion + "show:" + id.String() }
func pricesKey(id uuid.UUID) string { return keyVersion + "show:" + id.String() + ":prices" }
func showsKey(id uuid.UUID) string  { return keyVersion + "event:" + id.String() + ":shows" }
func screensKey(venue uuid.UUID) string {
	return keyVersion + "venue:" + venue.String() + ":screens"
}

const citiesKey = keyVersion + "cities"

func cityEventsKey(city uuid.UUID, category *string) string {
	c := "all"
	if category != nil {
		c = *category
	}
	return keyVersion + "city:" + city.String() + ":events:" + c
}

// load adapts a database lookup to the cache: "no rows" becomes the cacheable
// ErrNotFound, and is turned back into pgx.ErrNoRows for the caller.
func load[T any](ctx context.Context, c *cache.Cache, key string, ttl time.Duration,
	fetch func(context.Context) (T, error)) (T, error) {

	v, err := cache.GetOrLoad(ctx, c, key, ttl, func(ctx context.Context) (T, error) {
		v, err := fetch(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return v, cache.ErrNotFound
		}
		return v, err
	})
	if errors.Is(err, cache.ErrNotFound) {
		return v, pgx.ErrNoRows
	}
	return v, err
}

func (s *Store) GetEvent(ctx context.Context, id uuid.UUID) (db.Event, error) {
	return load(ctx, s.cache, eventKey(id), eventTTL, func(ctx context.Context) (db.Event, error) {
		return s.Backend.GetEvent(ctx, id)
	})
}

func (s *Store) GetVenue(ctx context.Context, id uuid.UUID) (db.Venue, error) {
	return load(ctx, s.cache, venueKey(id), venueTTL, func(ctx context.Context) (db.Venue, error) {
		return s.Backend.GetVenue(ctx, id)
	})
}

func (s *Store) GetShowDetail(ctx context.Context, id uuid.UUID) (db.GetShowDetailRow, error) {
	return load(ctx, s.cache, showKey(id), showTTL, func(ctx context.Context) (db.GetShowDetailRow, error) {
		return s.Backend.GetShowDetail(ctx, id)
	})
}

func (s *Store) ListShowPrices(ctx context.Context, showID uuid.UUID) ([]db.ShowPrice, error) {
	return load(ctx, s.cache, pricesKey(showID), showTTL, func(ctx context.Context) ([]db.ShowPrice, error) {
		return s.Backend.ListShowPrices(ctx, showID)
	})
}

func (s *Store) GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error) {
	return load(ctx, s.cache, screenKey(id), screenTTL, func(ctx context.Context) (db.Screen, error) {
		return s.Backend.GetScreen(ctx, id)
	})
}

func (s *Store) ListScreens(ctx context.Context, venueID uuid.UUID) ([]db.Screen, error) {
	return load(ctx, s.cache, screensKey(venueID), venueTTL, func(ctx context.Context) ([]db.Screen, error) {
		return s.Backend.ListScreens(ctx, venueID)
	})
}

func (s *Store) ListCities(ctx context.Context) ([]db.City, error) {
	return load(ctx, s.cache, citiesKey, citiesTTL, func(ctx context.Context) ([]db.City, error) {
		return s.Backend.ListCities(ctx)
	})
}

func (s *Store) ListCityEvents(ctx context.Context, arg db.ListCityEventsParams) ([]db.Event, error) {
	return load(ctx, s.cache, cityEventsKey(arg.CityID, arg.Category), cityEventsTTL, func(ctx context.Context) ([]db.Event, error) {
		return s.Backend.ListCityEvents(ctx, arg)
	})
}

func (s *Store) ListUpcomingShows(ctx context.Context, eventID uuid.UUID) ([]db.ListUpcomingShowsRow, error) {
	return load(ctx, s.cache, showsKey(eventID), showsTTL, func(ctx context.Context) ([]db.ListUpcomingShowsRow, error) {
		return s.Backend.ListUpcomingShows(ctx, eventID)
	})
}

// Writes: commit first, THEN invalidate (see cache.Invalidate).

func (s *Store) DeleteEvent(ctx context.Context, arg db.DeleteEventParams) (int64, error) {
	n, err := s.Backend.DeleteEvent(ctx, arg)
	if err == nil && n > 0 {
		s.cache.Invalidate(ctx, eventKey(arg.ID), showsKey(arg.ID)) // shows cascade-delete with the event
	}
	return n, err
}

func (s *Store) CreateShow(ctx context.Context, arg db.CreateShowParams) (db.CreateShowRow, error) {
	sh, err := s.Backend.CreateShow(ctx, arg)
	if err == nil {
		s.cache.Invalidate(ctx, showsKey(arg.EventID))
	}
	return sh, err
}

func (s *Store) CreateScreen(ctx context.Context, arg db.CreateScreenParams) (db.Screen, error) {
	sc, err := s.Backend.CreateScreen(ctx, arg)
	if err == nil {
		s.cache.Invalidate(ctx, screensKey(arg.VenueID))
	}
	return sc, err
}

func (s *Store) CreateCity(ctx context.Context, arg db.CreateCityParams) (db.City, error) {
	c, err := s.Backend.CreateCity(ctx, arg)
	if err == nil {
		s.cache.Invalidate(ctx, citiesKey)
	}
	return c, err
}

// ApproveHostingRequest creates a show, so the event's cached show list must drop.
func (s *Store) ApproveHostingRequest(ctx context.Context, arg db.ApproveHostingRequestParams) (db.HostingRequest, error) {
	hr, err := s.Backend.ApproveHostingRequest(ctx, arg)
	if err == nil {
		s.cache.Invalidate(ctx, showsKey(hr.EventID))
	}
	return hr, err
}

// SyncEventPoster changes the event itself, so its cached copy must go, and so must the city
// listings that show its poster. Otherwise the website, told to refresh, would read the old
// listing again and keep it.
func (s *Store) SyncEventPoster(ctx context.Context, id uuid.UUID) error {
	err := s.Backend.SyncEventPoster(ctx, id)
	if err == nil {
		s.cache.Invalidate(ctx, append(s.listingKeys(ctx, id), eventKey(id))...)
	}
	return err
}

// listingKeys are the cached city listings an event can appear in. If they cannot be found
// out, the listings simply expire by themselves.
func (s *Store) listingKeys(ctx context.Context, id uuid.UUID) []string {
	event, err := s.Backend.GetEvent(ctx, id)
	var cities []uuid.UUID
	if err == nil {
		cities, err = s.Backend.ListEventCities(ctx, id)
	}
	if err != nil {
		slog.Warn("cache: city listings left to expire", "event_id", id, "error", err)
		return nil
	}
	keys := make([]string, 0, 2*len(cities))
	for _, city := range cities {
		keys = append(keys, cityEventsKey(city, nil), cityEventsKey(city, &event.Category))
	}
	return keys
}

// A review changes what the public can see, and "not found" answers are cached, so the
// cached answer for that id must go the moment the decision lands.
func (s *Store) ReviewVenue(ctx context.Context, arg db.ReviewVenueParams) (db.Venue, error) {
	v, err := s.Backend.ReviewVenue(ctx, arg)
	if err == nil {
		s.cache.Invalidate(ctx, venueKey(arg.ID))
	}
	return v, err
}

func (s *Store) ReviewEvent(ctx context.Context, arg db.ReviewEventParams) (db.Event, error) {
	e, err := s.Backend.ReviewEvent(ctx, arg)
	if err == nil {
		s.cache.Invalidate(ctx, append(s.listingKeys(ctx, arg.ID), eventKey(arg.ID))...)
	}
	return e, err
}
