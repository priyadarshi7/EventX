package cached_test

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/priyadarshi7/eventx/services/catalog/internal/cache"
	"github.com/priyadarshi7/eventx/services/catalog/internal/cached"
	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

var (
	once      sync.Once
	setupErr  error
	rdb       *redis.Client
	container *tcredis.RedisContainer
)

func TestMain(m *testing.M) {
	code := m.Run()
	if rdb != nil {
		_ = rdb.Close()
	}
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
	os.Exit(code)
}

func redisClient(t *testing.T) *redis.Client {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	once.Do(func() {
		ctx := context.Background()
		if container, setupErr = tcredis.Run(ctx, "redis:7-alpine"); setupErr != nil {
			return
		}
		var url string
		if url, setupErr = container.ConnectionString(ctx); setupErr != nil {
			return
		}
		var opts *redis.Options
		if opts, setupErr = redis.ParseURL(url); setupErr != nil {
			return
		}
		rdb = redis.NewClient(opts)
	})
	require.NoError(t, setupErr)
	return rdb
}

// backend is a fake database. It embeds the Backend interface (nil), so any
// method a test does not define panics, proving it was never reached. Counters
// show what was served from the cache and what reached "Postgres".
type backend struct {
	cached.Backend
	events     map[uuid.UUID]db.Event
	getEvents  atomic.Int64
	getVenues  atomic.Int64
	getScreens atomic.Int64
	listShows  atomic.Int64
	listCities atomic.Int64
	getShows   atomic.Int64
	getPrices  atomic.Int64
	cityEvents atomic.Int64
	shows      []db.ListUpcomingShowsRow
	createShow func(db.CreateShowParams) error
	// eventCities is where the event under test has shows.
	eventCities []uuid.UUID
}

func (b *backend) GetEvent(_ context.Context, id uuid.UUID) (db.Event, error) {
	b.getEvents.Add(1)
	ev, ok := b.events[id]
	if !ok {
		return db.Event{}, pgx.ErrNoRows
	}
	return ev, nil
}
func (b *backend) DeleteEvent(_ context.Context, arg db.DeleteEventParams) (int64, error) {
	if _, ok := b.events[arg.ID]; !ok {
		return 0, nil
	}
	delete(b.events, arg.ID)
	return 1, nil
}
func (b *backend) GetVenue(_ context.Context, id uuid.UUID) (db.Venue, error) {
	b.getVenues.Add(1)
	return db.Venue{ID: id, Name: "V"}, nil
}
func (b *backend) GetScreen(_ context.Context, id uuid.UUID) (db.Screen, error) {
	b.getScreens.Add(1)
	return db.Screen{ID: id, Name: "Audi 1", Layout: []byte(`[{"row":"A","seats":5,"tier":"prime"}]`)}, nil
}
func (b *backend) GetShowDetail(_ context.Context, id uuid.UUID) (db.GetShowDetailRow, error) {
	b.getShows.Add(1)
	return db.GetShowDetailRow{ID: id, VenueName: "PVR"}, nil
}
func (b *backend) ListShowPrices(_ context.Context, id uuid.UUID) ([]db.ShowPrice, error) {
	b.getPrices.Add(1)
	return []db.ShowPrice{{ShowID: id, Tier: "prime", PricePaise: 45000}}, nil
}
func (b *backend) ListCities(context.Context) ([]db.City, error) {
	b.listCities.Add(1)
	return []db.City{{Name: "Mumbai"}}, nil
}
func (b *backend) CreateCity(_ context.Context, p db.CreateCityParams) (db.City, error) {
	return db.City{Name: p.Name}, nil
}
func (b *backend) ListCityEvents(context.Context, db.ListCityEventsParams) ([]db.Event, error) {
	b.cityEvents.Add(1)
	return []db.Event{{Title: "Gig"}}, nil
}
func (b *backend) CreateShow(_ context.Context, p db.CreateShowParams) (db.CreateShowRow, error) {
	if b.createShow != nil {
		if err := b.createShow(p); err != nil {
			return db.CreateShowRow{}, err
		}
	}
	b.shows = append(b.shows, db.ListUpcomingShowsRow{ID: uuid.New(), EventID: p.EventID, ScreenID: p.ScreenID})
	return db.CreateShowRow{EventID: p.EventID}, nil
}
func (b *backend) ListUpcomingShows(context.Context, uuid.UUID) ([]db.ListUpcomingShowsRow, error) {
	b.listShows.Add(1)
	return append([]db.ListUpcomingShowsRow(nil), b.shows...), nil
}

func setup(t *testing.T) (*cached.Store, *backend, uuid.UUID) {
	id := uuid.New()
	b := &backend{events: map[uuid.UUID]db.Event{id: {ID: id, Title: "Gig"}}}
	return cached.New(b, cache.New(redisClient(t))), b, id
}

func TestGetEvent_IsCached(t *testing.T) {
	s, b, id := setup(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		ev, err := s.GetEvent(ctx, id)
		require.NoError(t, err)
		require.Equal(t, "Gig", ev.Title)
	}
	require.EqualValues(t, 1, b.getEvents.Load())
}

func TestGetEvent_MissingIsNegativelyCachedAsNoRows(t *testing.T) {
	s, b, _ := setup(t)
	missing := uuid.New()

	for i := 0; i < 3; i++ {
		_, err := s.GetEvent(context.Background(), missing)
		require.ErrorIs(t, err, pgx.ErrNoRows, "handlers still see pgx.ErrNoRows")
	}
	require.EqualValues(t, 1, b.getEvents.Load(), "a scanner cannot hammer the database")
}

func TestDeleteEvent_InvalidatesEventAndShows(t *testing.T) {
	s, b, id := setup(t)
	ctx := context.Background()

	_, _ = s.GetEvent(ctx, id)
	_, _ = s.ListUpcomingShows(ctx, id)

	n, err := s.DeleteEvent(ctx, db.DeleteEventParams{ID: id})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	_, err = s.GetEvent(ctx, id)
	require.ErrorIs(t, err, pgx.ErrNoRows, "stale cached event must be gone")
	_, _ = s.ListUpcomingShows(ctx, id)
	require.EqualValues(t, 2, b.listShows.Load(), "shows list was reloaded after the delete")
}

func TestCreateShow_InvalidatesShowList(t *testing.T) {
	s, b, id := setup(t)
	ctx := context.Background()

	got, err := s.ListUpcomingShows(ctx, id)
	require.NoError(t, err)
	require.Empty(t, got)
	_, _ = s.ListUpcomingShows(ctx, id)
	require.EqualValues(t, 1, b.listShows.Load(), "second read is cached")

	_, err = s.CreateShow(ctx, db.CreateShowParams{EventID: id, ScreenID: uuid.New(), StartsAt: time.Now()})
	require.NoError(t, err)

	got, err = s.ListUpcomingShows(ctx, id)
	require.NoError(t, err)
	require.Len(t, got, 1, "the new show is visible immediately")
}

func TestCreateShow_FailureDoesNotInvalidate(t *testing.T) {
	s, b, id := setup(t)
	ctx := context.Background()
	b.createShow = func(db.CreateShowParams) error { return pgx.ErrTxClosed }

	_, _ = s.ListUpcomingShows(ctx, id)
	_, err := s.CreateShow(ctx, db.CreateShowParams{EventID: id})
	require.Error(t, err)
	_, _ = s.ListUpcomingShows(ctx, id)
	require.EqualValues(t, 1, b.listShows.Load(), "nothing changed, so the cache stays")
}

func TestVenueAndScreenAreCached(t *testing.T) {
	s, b, _ := setup(t)
	ctx := context.Background()
	venue, screen := uuid.New(), uuid.New()
	for i := 0; i < 3; i++ {
		_, err := s.GetVenue(ctx, venue)
		require.NoError(t, err)
		sc, err := s.GetScreen(ctx, screen)
		require.NoError(t, err)
		require.Contains(t, string(sc.Layout), "prime", "layout JSON survives the cache round trip")
	}
	require.EqualValues(t, 1, b.getVenues.Load())
	require.EqualValues(t, 1, b.getScreens.Load())
}

func TestCities_CachedAndInvalidatedOnCreate(t *testing.T) {
	s, b, _ := setup(t)
	ctx := context.Background()
	// Other tests share the Redis container; start from a clean key.
	require.NoError(t, rdb.Del(ctx, "catalog:v1:cities").Err())

	_, _ = s.ListCities(ctx)
	_, _ = s.ListCities(ctx)
	require.EqualValues(t, 1, b.listCities.Load())

	_, err := s.CreateCity(ctx, db.CreateCityParams{Name: "Goa", State: "Goa"})
	require.NoError(t, err)
	_, _ = s.ListCities(ctx)
	require.EqualValues(t, 2, b.listCities.Load(), "list reloaded after a city was added")
}

func TestCityEvents_CachedPerCityAndCategory(t *testing.T) {
	s, b, _ := setup(t)
	ctx := context.Background()
	city, movie, concert := uuid.New(), "movie", "concert"

	for i := 0; i < 3; i++ {
		_, err := s.ListCityEvents(ctx, db.ListCityEventsParams{CityID: city, Category: &movie})
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, b.cityEvents.Load())

	_, _ = s.ListCityEvents(ctx, db.ListCityEventsParams{CityID: city, Category: &concert})
	_, _ = s.ListCityEvents(ctx, db.ListCityEventsParams{CityID: city})
	require.EqualValues(t, 3, b.cityEvents.Load(), "each category is its own key")
}

func (b *backend) SyncEventPoster(context.Context, uuid.UUID) error { return nil }
func (b *backend) ListEventCities(context.Context, uuid.UUID) ([]uuid.UUID, error) {
	return b.eventCities, nil
}

func TestSyncEventPoster_RefreshesTheListingsThatShowIt(t *testing.T) {
	s, b, id := setup(t)
	ctx := context.Background()
	here, elsewhere, concert := uuid.New(), uuid.New(), "concert"
	b.events[id] = db.Event{ID: id, Category: concert}
	b.eventCities = []uuid.UUID{here}
	read := func() {
		for _, arg := range []db.ListCityEventsParams{{CityID: here}, {CityID: here, Category: &concert}, {CityID: elsewhere}} {
			_, err := s.ListCityEvents(ctx, arg)
			require.NoError(t, err)
		}
	}
	read()
	read()
	require.EqualValues(t, 3, b.cityEvents.Load(), "cached")

	require.NoError(t, s.SyncEventPoster(ctx, id))
	read()
	require.EqualValues(t, 5, b.cityEvents.Load(), "both listings of the event's city reload; the other city does not")
}

// The show detail page is read by every seat-map view and by booking; it must
// not cost a database round trip each time.
func TestShowDetailAndPrices_AreCached(t *testing.T) {
	s, b, _ := setup(t)
	ctx := context.Background()
	id := uuid.New()
	for i := 0; i < 5; i++ {
		d, err := s.GetShowDetail(ctx, id)
		require.NoError(t, err)
		require.Equal(t, "PVR", d.VenueName)
		p, err := s.ListShowPrices(ctx, id)
		require.NoError(t, err)
		require.Equal(t, int32(45000), p[0].PricePaise)
	}
	require.EqualValues(t, 1, b.getShows.Load())
	require.EqualValues(t, 1, b.getPrices.Load())
}
