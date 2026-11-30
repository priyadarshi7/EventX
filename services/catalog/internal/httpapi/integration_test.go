package httpapi_test

// Integration tests: real Postgres (Testcontainers), real migrations, real sqlc
// queries, real HTTP handlers. Skipped with `go test -short`.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/httpapi"
)

var (
	setupOnce sync.Once
	setupErr  error
	pool      *pgxpool.Pool
	container *postgres.PostgresContainer
)

// TestMain terminates the shared container after all tests in the package ran.
func TestMain(m *testing.M) {
	code := m.Run()
	if pool != nil {
		pool.Close()
	}
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
	os.Exit(code)
}

// testDB lazily starts one Postgres per test run and applies every *.up.sql
// migration in order, so the test schema is exactly the production schema.
func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}

	setupOnce.Do(func() {
		ctx := context.Background()
		container, setupErr = postgres.Run(ctx, "postgres:17-alpine",
			postgres.WithDatabase("eventx"),
			postgres.WithUsername("eventx"),
			postgres.WithPassword("eventx"),
			postgres.BasicWaitStrategies(),
		)
		if setupErr != nil {
			return
		}
		var url string
		if url, setupErr = container.ConnectionString(ctx, "sslmode=disable"); setupErr != nil {
			return
		}
		if pool, setupErr = pgxpool.New(ctx, url); setupErr != nil {
			return
		}
		files, _ := filepath.Glob("../../migrations/*.up.sql")
		sort.Strings(files)
		for _, f := range files {
			sqlText, err := os.ReadFile(f)
			if err != nil {
				setupErr = err
				return
			}
			if _, err := pool.Exec(ctx, string(sqlText)); err != nil {
				setupErr = fmt.Errorf("apply %s: %w", f, err)
				return
			}
		}
	})
	require.NoError(t, setupErr, "test database setup failed (is Docker running?)")

	_, err := pool.Exec(context.Background(), "TRUNCATE events, venues CASCADE")
	require.NoError(t, err)
	return pool
}

// testPool is the shared database WITHOUT emptying it: for a test that has already set up
// its data and needs to reach underneath the API.
func testPool(t *testing.T) *pgxpool.Pool {
	require.NotNil(t, pool, "call testDB first")
	return pool
}

func newServer(t *testing.T, pool *pgxpool.Pool) *httptest.Server {
	t.Helper()
	// Same authenticated router as production, mounted so these older tests can
	// keep using paths relative to /events.
	inner := asAdmin(t, db.New(pool))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = "/events" + r.URL.Path
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func send(t *testing.T, method, url, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, b
}

type page struct {
	Items      []db.Event `json:"items"`
	Limit      int32      `json:"limit"`
	NextCursor string     `json:"next_cursor"`
}

func TestIntegration_CreateGetDelete(t *testing.T) {
	srv := newServer(t, testDB(t))

	status, body := send(t, http.MethodPost, srv.URL+"/",
		`{"title":"Coldplay","description":"World tour","category":"concert","language":"English","duration_minutes":150}`)
	require.Equal(t, http.StatusCreated, status, string(body))

	var created db.Event
	require.NoError(t, json.Unmarshal(body, &created))
	assert.NotEqual(t, uuid.Nil, created.ID)
	require.NotNil(t, created.Description)
	assert.Equal(t, "World tour", *created.Description)

	status, body = send(t, http.MethodGet, srv.URL+"/"+created.ID.String(), "")
	require.Equal(t, http.StatusOK, status)
	var fetched db.Event
	require.NoError(t, json.Unmarshal(body, &fetched))
	assert.Equal(t, created.ID, fetched.ID)
	assert.Equal(t, "Coldplay", fetched.Title)

	status, _ = send(t, http.MethodDelete, srv.URL+"/"+created.ID.String(), "")
	assert.Equal(t, http.StatusNoContent, status)

	status, _ = send(t, http.MethodGet, srv.URL+"/"+created.ID.String(), "")
	assert.Equal(t, http.StatusNotFound, status, "deleted event must be gone")

	status, _ = send(t, http.MethodDelete, srv.URL+"/"+created.ID.String(), "")
	assert.Equal(t, http.StatusNotFound, status, "deleting twice is a 404, not a 500")
}

// The key correctness test for keyset pagination: rows that share the exact
// same created_at must still each appear once, in a stable order, across pages.
func TestIntegration_Pagination_NoDuplicatesNoGaps_WithTimestampTies(t *testing.T) {
	pool := testDB(t)
	srv := newServer(t, pool)
	ctx := context.Background()

	sameInstant := time.Now().UTC().Truncate(time.Microsecond)
	want := map[uuid.UUID]bool{}
	for i := 0; i < 7; i++ { // 7 rows, one identical timestamp
		var id uuid.UUID
		err := pool.QueryRow(ctx,
			`INSERT INTO events (title, category, language, duration_minutes, created_at, status)
			 VALUES ($1, 'movie', 'en', 90, $2, 'approved') RETURNING id`,
			fmt.Sprintf("tie-%d", i), sameInstant).Scan(&id)
		require.NoError(t, err)
		want[id] = true
	}
	for i := 0; i < 5; i++ { // 5 older rows with distinct timestamps
		var id uuid.UUID
		err := pool.QueryRow(ctx,
			`INSERT INTO events (title, category, language, duration_minutes, created_at, status)
			 VALUES ($1, 'movie', 'en', 90, $2, 'approved') RETURNING id`,
			fmt.Sprintf("old-%d", i), sameInstant.Add(-time.Duration(i+1)*time.Hour)).Scan(&id)
		require.NoError(t, err)
		want[id] = true
	}

	seen := map[uuid.UUID]bool{}
	var order []db.Event
	cursor := ""
	pages := 0
	for {
		url := srv.URL + "/?limit=3"
		if cursor != "" {
			url += "&cursor=" + cursor
		}
		status, body := send(t, http.MethodGet, url, "")
		require.Equal(t, http.StatusOK, status, string(body))

		var p page
		require.NoError(t, json.Unmarshal(body, &p))
		for _, e := range p.Items {
			assert.False(t, seen[e.ID], "duplicate across pages: %s", e.Title)
			seen[e.ID] = true
			order = append(order, e)
		}
		pages++
		require.LessOrEqual(t, pages, 10, "pagination did not terminate")
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}

	assert.Equal(t, want, seen, "every row exactly once")
	assert.Equal(t, 4, pages, "12 rows / 3 per page")
	for i := 1; i < len(order); i++ {
		prev, cur := order[i-1], order[i]
		ok := prev.CreatedAt.After(cur.CreatedAt) ||
			(prev.CreatedAt.Equal(cur.CreatedAt) && prev.ID.String() > cur.ID.String())
		assert.True(t, ok, "order must be (created_at DESC, id DESC) at index %d", i)
	}
}

func TestIntegration_ExactMultipleOfPageSize_HasNoPhantomNextPage(t *testing.T) {
	pool := testDB(t)
	srv := newServer(t, pool)
	for i := 0; i < 4; i++ {
		_, err := pool.Exec(context.Background(),
			`INSERT INTO events (title, category, language, duration_minutes, status) VALUES ($1,'movie','en',90,'approved')`,
			fmt.Sprintf("e%d", i))
		require.NoError(t, err)
	}

	_, body := send(t, http.MethodGet, srv.URL+"/?limit=4", "")
	var p page
	require.NoError(t, json.Unmarshal(body, &p))
	assert.Len(t, p.Items, 4)
	assert.Empty(t, p.NextCursor, "limit+1 lookahead: no extra page when rows == limit")
}

func TestIntegration_CategoryFilter(t *testing.T) {
	pool := testDB(t)
	srv := newServer(t, pool)
	for _, cat := range []string{"movie", "movie", "concert", "sports"} {
		_, err := pool.Exec(context.Background(),
			`INSERT INTO events (title, category, language, duration_minutes, status) VALUES ('x',$1,'en',90,'approved')`, cat)
		require.NoError(t, err)
	}

	_, body := send(t, http.MethodGet, srv.URL+"/?category=movie", "")
	var p page
	require.NoError(t, json.Unmarshal(body, &p))
	assert.Len(t, p.Items, 2)
	for _, e := range p.Items {
		assert.Equal(t, "movie", e.Category)
	}

	_, body = send(t, http.MethodGet, srv.URL+"/", "")
	require.NoError(t, json.Unmarshal(body, &p))
	assert.Len(t, p.Items, 4, "no filter returns all")
}

func TestIntegration_UpdatedAtTrigger(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()

	var id uuid.UUID
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO events (title, category, language, duration_minutes) VALUES ('t','movie','en',90) RETURNING id`).Scan(&id))
	time.Sleep(20 * time.Millisecond)

	_, err := pool.Exec(ctx, `UPDATE events SET title = 'renamed' WHERE id = $1`, id)
	require.NoError(t, err)

	var created, updated time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT created_at, updated_at FROM events WHERE id=$1`, id).Scan(&created, &updated))
	assert.True(t, updated.After(created), "trigger must bump updated_at")
}

// The database is the last line of defence: even if the API validation had a
// bug, bad data must not get in.
func TestIntegration_DatabaseConstraintsRejectBadRows(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()

	for name, q := range map[string]string{
		"bad category":  `INSERT INTO events (title, category, language, duration_minutes) VALUES ('t','circus','en',90)`,
		"zero duration": `INSERT INTO events (title, category, language, duration_minutes) VALUES ('t','movie','en',0)`,
		"blank title":   `INSERT INTO events (title, category, language, duration_minutes) VALUES ('  ','movie','en',90)`,
		"null language": `INSERT INTO events (title, category, language, duration_minutes) VALUES ('t','movie',NULL,90)`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := pool.Exec(ctx, q)
			assert.Error(t, err)
		})
	}
}

func TestIntegration_Readiness(t *testing.T) {
	pool := testDB(t)
	rec := httptest.NewRecorder()
	httpapi.Readiness(pool)(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
}
