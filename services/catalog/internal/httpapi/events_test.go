package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

// fakeStore implements Store. Each test sets only the funcs it needs; calling
// an unset one fails the test, which proves a handler did NOT reach the DB.
type fakeStore struct {
	t           *testing.T
	getEvent    func(ctx context.Context, id uuid.UUID) (db.Event, error)
	createEvent func(ctx context.Context, arg db.CreateEventParams) (db.Event, error)
	listEvents  func(ctx context.Context, arg db.ListEventsParams) ([]db.Event, error)
	deleteEvent func(ctx context.Context, arg db.DeleteEventParams) (int64, error)
}

func (f *fakeStore) GetEvent(ctx context.Context, id uuid.UUID) (db.Event, error) {
	if f.getEvent == nil {
		f.t.Fatal("unexpected call to GetEvent")
	}
	return f.getEvent(ctx, id)
}

func (f *fakeStore) CreateEvent(ctx context.Context, arg db.CreateEventParams) (db.Event, error) {
	if f.createEvent == nil {
		f.t.Fatal("unexpected call to CreateEvent")
	}
	return f.createEvent(ctx, arg)
}

func (f *fakeStore) ListEvents(ctx context.Context, arg db.ListEventsParams) ([]db.Event, error) {
	if f.listEvents == nil {
		f.t.Fatal("unexpected call to ListEvents")
	}
	return f.listEvents(ctx, arg)
}

func (f *fakeStore) GetOwnEvent(context.Context, db.GetOwnEventParams) (db.Event, error) {
	return db.Event{}, pgx.ErrNoRows // used only to tell "has shows" from "not yours" after a zero-row delete
}

func (f *fakeStore) ListEventsByOrganiser(context.Context, *uuid.UUID) ([]db.Event, error) {
	f.t.Fatal("unexpected call to ListEventsByOrganiser")
	return nil, nil
}

func (f *fakeStore) DeleteEvent(ctx context.Context, arg db.DeleteEventParams) (int64, error) {
	if f.deleteEvent == nil {
		f.t.Fatal("unexpected call to DeleteEvent")
	}
	return f.deleteEvent(ctx, arg)
}

// do sends a request through the real router and returns the recorder.
func do(t *testing.T, store Store, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, rdr)
	rec := httptest.NewRecorder()
	New(store).Routes().ServeHTTP(rec, req)
	return rec
}

// errCode extracts error.code from the standard error envelope.
func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b errorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &b), "body: %s", rec.Body.String())
	return b.Error.Code
}

const validBody = `{"title":"Coldplay","category":"concert","language":"English","duration_minutes":150}`

func TestGetEvent(t *testing.T) {
	id := uuid.New()

	tests := []struct {
		name       string
		path       string
		store      func(t *testing.T) *fakeStore
		wantStatus int
		wantCode   string
	}{
		{
			name:       "invalid uuid never reaches the database",
			path:       "/not-a-uuid",
			store:      func(t *testing.T) *fakeStore { return &fakeStore{t: t} },
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_id",
		},
		{
			name: "not found",
			path: "/" + id.String(),
			store: func(t *testing.T) *fakeStore {
				return &fakeStore{t: t, getEvent: func(context.Context, uuid.UUID) (db.Event, error) {
					return db.Event{}, pgx.ErrNoRows
				}}
			},
			wantStatus: http.StatusNotFound,
			wantCode:   "not_found",
		},
		{
			name: "database failure is a generic 500",
			path: "/" + id.String(),
			store: func(t *testing.T) *fakeStore {
				return &fakeStore{t: t, getEvent: func(context.Context, uuid.UUID) (db.Event, error) {
					return db.Event{}, errors.New("connection reset: secret-host:5432")
				}}
			},
			wantStatus: http.StatusInternalServerError,
			wantCode:   "internal",
		},
		{
			name: "ok",
			path: "/" + id.String(),
			store: func(t *testing.T) *fakeStore {
				return &fakeStore{t: t, getEvent: func(_ context.Context, got uuid.UUID) (db.Event, error) {
					assert.Equal(t, id, got)
					return db.Event{ID: id, Title: "Coldplay"}, nil
				}}
			},
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, tc.store(t), http.MethodGet, tc.path, "")
			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
			if tc.wantCode != "" {
				assert.Equal(t, tc.wantCode, errCode(t, rec))
			}
			// Internal error details must never reach the client.
			assert.NotContains(t, rec.Body.String(), "secret-host")
		})
	}
}

func TestCreateEvent_Validation(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"empty body", ``, http.StatusBadRequest, "invalid_json"},
		{"malformed json", `{bad`, http.StatusBadRequest, "invalid_json"},
		{"unknown field", `{"title":"a","category":"movie","language":"en","duration_minutes":1,"foo":1}`, http.StatusBadRequest, "invalid_json"},
		{"trailing second object", validBody + `{"title":"x"}`, http.StatusBadRequest, "invalid_json"},
		{"wrong type", `{"title":"a","category":"movie","language":"en","duration_minutes":"ten"}`, http.StatusBadRequest, "invalid_json"},
		{"blank title", `{"title":"   ","category":"movie","language":"en","duration_minutes":10}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"title too long", `{"title":"` + strings.Repeat("a", 256) + `","category":"movie","language":"en","duration_minutes":10}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"bad category", `{"title":"a","category":"circus","language":"en","duration_minutes":10}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"blank language", `{"title":"a","category":"movie","language":" ","duration_minutes":10}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"duration zero", `{"title":"a","category":"movie","language":"en","duration_minutes":0}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"duration too long", `{"title":"a","category":"movie","language":"en","duration_minutes":1441}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"body over 1MB", `{"title":"` + strings.Repeat("a", 2<<20) + `"}`, http.StatusRequestEntityTooLarge, "body_too_large"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// fakeStore with no funcs: any DB call fails the test.
			rec := do(t, &fakeStore{t: t}, http.MethodPost, "/", tc.body)
			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Equal(t, tc.wantCode, errCode(t, rec))
		})
	}
}

func TestCreateEvent_Success(t *testing.T) {
	var got db.CreateEventParams
	store := &fakeStore{t: t, createEvent: func(_ context.Context, arg db.CreateEventParams) (db.Event, error) {
		got = arg
		return db.Event{ID: uuid.New(), Title: arg.Title, Category: arg.Category}, nil
	}}

	rec := do(t, store, http.MethodPost, "/", validBody)

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "Coldplay", got.Title)
	assert.Equal(t, int32(150), got.DurationMinutes)
	assert.Nil(t, got.Description)
}

func TestCreateEvent_StoreError(t *testing.T) {
	store := &fakeStore{t: t, createEvent: func(context.Context, db.CreateEventParams) (db.Event, error) {
		return db.Event{}, errors.New("boom")
	}}
	rec := do(t, store, http.MethodPost, "/", validBody)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "internal", errCode(t, rec))
}

func TestDeleteEvent(t *testing.T) {
	id := uuid.New()

	tests := []struct {
		name       string
		path       string
		rows       int64
		err        error
		wantStatus int
	}{
		{"deleted", "/" + id.String(), 1, nil, http.StatusNoContent},
		{"nothing deleted is 404", "/" + id.String(), 0, nil, http.StatusNotFound},
		{"store error", "/" + id.String(), 0, errors.New("boom"), http.StatusInternalServerError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{t: t, deleteEvent: func(context.Context, db.DeleteEventParams) (int64, error) {
				return tc.rows, tc.err
			}}
			rec := do(t, store, http.MethodDelete, tc.path, "")
			assert.Equal(t, tc.wantStatus, rec.Code)
		})
	}

	t.Run("invalid id", func(t *testing.T) {
		rec := do(t, &fakeStore{t: t}, http.MethodDelete, "/xyz", "")
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestListEvents_BadParams(t *testing.T) {
	for _, target := range []string{
		"/?limit=0", "/?limit=101", "/?limit=abc", "/?limit=-5",
		"/?category=circus", "/?cursor=%25%25%25", "/?cursor=bm90LWEtY3Vyc29y", // not base64; valid base64 but wrong content
	} {
		t.Run(target, func(t *testing.T) {
			rec := do(t, &fakeStore{t: t}, http.MethodGet, target, "")
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}

func TestListEvents_EmptyIsArrayNotNull(t *testing.T) {
	store := &fakeStore{t: t, listEvents: func(context.Context, db.ListEventsParams) ([]db.Event, error) {
		return nil, nil
	}}
	rec := do(t, store, http.MethodGet, "/", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"items":[]`)
	assert.NotContains(t, rec.Body.String(), "next_cursor")
}

func TestListEvents_Pagination(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	mk := func(i int) db.Event {
		return db.Event{ID: uuid.New(), CreatedAt: base.Add(-time.Duration(i) * time.Minute)}
	}

	t.Run("asks for limit+1 and trims; sets next_cursor from the last returned row", func(t *testing.T) {
		rows := []db.Event{mk(0), mk(1), mk(2)} // limit=2 -> store returns 3
		var gotLimit int32
		store := &fakeStore{t: t, listEvents: func(_ context.Context, arg db.ListEventsParams) ([]db.Event, error) {
			gotLimit = arg.Limit
			return rows, nil
		}}

		rec := do(t, store, http.MethodGet, "/?limit=2", "")

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, int32(3), gotLimit)

		var resp struct {
			Items      []db.Event `json:"items"`
			NextCursor string     `json:"next_cursor"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Len(t, resp.Items, 2)

		at, id, err := decodeCursor(resp.NextCursor)
		require.NoError(t, err)
		assert.Equal(t, rows[1].ID, id, "cursor must point at the LAST row returned, not the extra one")
		assert.True(t, rows[1].CreatedAt.Equal(at))
	})

	t.Run("last page has no next_cursor", func(t *testing.T) {
		store := &fakeStore{t: t, listEvents: func(context.Context, db.ListEventsParams) ([]db.Event, error) {
			return []db.Event{mk(0), mk(1)}, nil // limit=2 -> only 2 came back
		}}
		rec := do(t, store, http.MethodGet, "/?limit=2", "")
		assert.NotContains(t, rec.Body.String(), "next_cursor")
	})

	t.Run("cursor and category are passed to the store", func(t *testing.T) {
		id := uuid.New()
		cur := encodeCursor(base, id)
		var got db.ListEventsParams
		store := &fakeStore{t: t, listEvents: func(_ context.Context, arg db.ListEventsParams) ([]db.Event, error) {
			got = arg
			return nil, nil
		}}

		rec := do(t, store, http.MethodGet, "/?category=movie&cursor="+cur, "")

		require.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, got.Category)
		assert.Equal(t, "movie", *got.Category)
		require.NotNil(t, got.CursorID)
		assert.Equal(t, id, *got.CursorID)
		assert.True(t, got.CursorCreatedAt.Equal(base))
		assert.Equal(t, int32(21), got.Limit, "default limit 20, +1 lookahead")
	})
}
