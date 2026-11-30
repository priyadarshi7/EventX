package httpapi_test

// End-to-end through the real HTTP handler, real JWT verification and a real
// Postgres: the same stack a client hits, minus the network socket.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/priyadarshi7/eventx/services/booking/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/booking/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

var (
	dbOnce  sync.Once
	dbErr   error
	dbPool  *pgxpool.Pool
	dbBox   *postgres.PostgresContainer
	keyPub  ed25519.PublicKey
	keyPriv ed25519.PrivateKey
)

func TestMain(m *testing.M) {
	code := m.Run()
	if dbPool != nil {
		dbPool.Close()
	}
	if dbBox != nil {
		_ = testcontainers.TerminateContainer(dbBox)
	}
	os.Exit(code)
}

func pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	dbOnce.Do(func() {
		ctx := context.Background()
		keyPub, keyPriv, dbErr = ed25519.GenerateKey(rand.Reader)
		if dbErr != nil {
			return
		}
		dbBox, dbErr = postgres.Run(ctx, "postgres:17-alpine",
			postgres.WithDatabase("booking"), postgres.WithUsername("eventx"), postgres.WithPassword("eventx"),
			postgres.BasicWaitStrategies())
		if dbErr != nil {
			return
		}
		var url string
		if url, dbErr = dbBox.ConnectionString(ctx, "sslmode=disable", "pool_max_conns=50"); dbErr != nil {
			return
		}
		if dbPool, dbErr = pgxpool.New(ctx, url); dbErr != nil {
			return
		}
		files, _ := filepath.Glob("../../migrations/*.up.sql")
		sort.Strings(files)
		for _, f := range files {
			sqlText, err := os.ReadFile(f)
			if err != nil {
				dbErr = err
				return
			}
			if _, err := dbPool.Exec(ctx, string(sqlText)); err != nil {
				dbErr = fmt.Errorf("apply %s: %w", f, err)
				return
			}
		}
	})
	require.NoError(t, dbErr)
	return dbPool
}

// api builds the real handler stack; holdFor lets a test use a tiny hold.
func api(t *testing.T, holdFor time.Duration) http.Handler {
	t.Helper()
	pool(t) // initialises the database and the signing keys
	v, err := jwtverify.New(base64.StdEncoding.EncodeToString(keyPub))
	require.NoError(t, err)
	return httpapi.New(httpapi.Deps{
		Reservations: reservation.NewStore(pool(t)), Verifier: v, HoldFor: holdFor,
	}).Routes()
}

func tokenFor(t *testing.T, user uuid.UUID) string {
	t.Helper()
	pool(t)
	return sign(t, user.String(), time.Now().Add(time.Hour), jwt.SigningMethodEdDSA, keyPriv)
}

func seedShow(t *testing.T, n int) (uuid.UUID, []uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	var show uuid.UUID
	require.NoError(t, pool(t).QueryRow(ctx,
		`INSERT INTO shows (event_id, venue, starts_at) VALUES (gen_random_uuid(), 'PVR', now() + interval '1 day') RETURNING id`).Scan(&show))
	rows, err := pool(t).Query(ctx,
		`INSERT INTO seats (show_id, label, price_paise) SELECT $1, 'S' || g, 25000 FROM generate_series(1, $2) g RETURNING id`, show, n)
	require.NoError(t, err)
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return show, ids
}

func call(h http.Handler, method, path, bodyStr, tok, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(bodyStr))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type orderJSON struct {
	ID      uuid.UUID   `json:"id"`
	Status  string      `json:"status"`
	SeatIDs []uuid.UUID `json:"seat_ids"`
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) orderJSON {
	t.Helper()
	var o orderJSON
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &o), rec.Body.String())
	return o
}

func seatStatuses(t *testing.T, h http.Handler, show uuid.UUID) map[uuid.UUID]string {
	t.Helper()
	rec := call(h, "GET", "/shows/"+show.String()+"/seats", "", "", "")
	require.Equal(t, 200, rec.Code)
	var out struct {
		Seats []struct {
			ID     uuid.UUID `json:"id"`
			Status string    `json:"status"`
		} `json:"seats"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	m := map[uuid.UUID]string{}
	for _, s := range out.Seats {
		m[s.ID] = s.Status
	}
	return m
}

// 200 different users click the same seat at once: exactly one wins.
func TestHTTP_OneSeatManyUsers(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 1)

	const n = 200
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := call(h, "POST", "/orders", body(show, seats[0]), tokenFor(t, uuid.New()), uuid.NewString())
			codes[i] = rec.Code
		}()
	}
	wg.Wait()

	count := map[int]int{}
	for _, c := range codes {
		count[c]++
	}
	require.Equal(t, 1, count[201], "exactly one winner, got %v", count)
	require.Equal(t, n-1, count[409], "everyone else gets 409, got %v", count)
	require.Equal(t, "held", seatStatuses(t, h, show)[seats[0]])

	var orders int
	require.NoError(t, pool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM orders WHERE show_id=$1`, show).Scan(&orders))
	require.Equal(t, 1, orders, "losers must leave no orders behind")
}

// A double-click or network retry: same user, same key, same body, in parallel.
// Every call must return the same order, and only one order may exist.
func TestHTTP_SameKeyInParallel(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 3)
	tok := tokenFor(t, uuid.New())
	b := body(show, seats[0], seats[1])

	const n = 25
	recs := make([]*httptest.ResponseRecorder, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recs[i] = call(h, "POST", "/orders", b, tok, "same-key")
		}()
	}
	wg.Wait()

	first := decode(t, recs[0])
	for _, r := range recs {
		require.Equal(t, 201, r.Code, r.Body.String())
		require.Equal(t, first.ID, decode(t, r).ID)
	}
	var orders int
	require.NoError(t, pool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM orders WHERE show_id=$1`, show).Scan(&orders))
	require.Equal(t, 1, orders)
}

// The same key belongs to one user only: another user reusing the string is
// just a new request for them, not a replay of someone elses order.
func TestHTTP_KeysAreScopedPerUser(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 2)

	a := call(h, "POST", "/orders", body(show, seats[0]), tokenFor(t, uuid.New()), "shared")
	b := call(h, "POST", "/orders", body(show, seats[1]), tokenFor(t, uuid.New()), "shared")
	require.Equal(t, 201, a.Code)
	require.Equal(t, 201, b.Code)
	require.NotEqual(t, decode(t, a).ID, decode(t, b).ID)
}

func TestHTTP_FullLifecycle(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 2)
	user := uuid.New()
	tok := tokenFor(t, user)

	rec := call(h, "POST", "/orders", body(show, seats[0], seats[1]), tok, "k1")
	require.Equal(t, 201, rec.Code, rec.Body.String())
	o := decode(t, rec)
	require.Equal(t, "pending", o.Status)
	require.Equal(t, "held", seatStatuses(t, h, show)[seats[0]])

	require.Equal(t, 200, call(h, "GET", "/orders/"+o.ID.String(), "", tok, "").Code)
	require.Equal(t, 404, call(h, "GET", "/orders/"+o.ID.String(), "", tokenFor(t, uuid.New()), "").Code,
		"another user must not see this order")
	require.Equal(t, 404, call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", tokenFor(t, uuid.New()), "").Code,
		"another user must not cancel this order")

	require.Equal(t, 204, call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", tok, "").Code)
	require.Equal(t, 204, call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", tok, "").Code, "cancel is idempotent")
	require.Equal(t, "available", seatStatuses(t, h, show)[seats[0]])

	// Same key after cancel replays the (cancelled) order; a NEW key books again.
	replay := call(h, "POST", "/orders", body(show, seats[0], seats[1]), tok, "k1")
	require.Equal(t, 201, replay.Code)
	require.Equal(t, "cancelled", decode(t, replay).Status)
	require.Equal(t, o.ID, decode(t, replay).ID)

	again := call(h, "POST", "/orders", body(show, seats[0], seats[1]), tok, "k2")
	require.Equal(t, 201, again.Code)
	require.Equal(t, "pending", decode(t, again).Status)
}

// No sweeper is running here: the hold lapses purely by the clock, and both
// the seat map and the next booking must already treat the seat as free.
func TestHTTP_LapsedHoldIsFreeWithoutSweeper(t *testing.T) {
	short := api(t, 200*time.Millisecond)
	long := api(t, 10*time.Minute)
	show, seats := seedShow(t, 1)

	require.Equal(t, 201, call(short, "POST", "/orders", body(show, seats[0]), tokenFor(t, uuid.New()), "a").Code)
	require.Equal(t, "held", seatStatuses(t, long, show)[seats[0]])

	time.Sleep(350 * time.Millisecond)
	require.Equal(t, "available", seatStatuses(t, long, show)[seats[0]], "seat map applies lazy expiry")
	require.Equal(t, 201, call(long, "POST", "/orders", body(show, seats[0]), tokenFor(t, uuid.New()), "b").Code)
}

func TestHTTP_ValidationNeverReachesDatabase(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 12)
	tok := tokenFor(t, uuid.New())

	require.Equal(t, 400, call(h, "POST", "/orders", body(show), tok, "k").Code, "zero seats")
	require.Equal(t, 400, call(h, "POST", "/orders", body(show, seats[0], seats[0]), tok, "k").Code, "duplicate seats")
	require.Equal(t, 400, call(h, "POST", "/orders", body(show, seats[:11]...), tok, "k").Code, "more than 10 seats")

	var orders int
	require.NoError(t, pool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM orders WHERE show_id=$1`, show).Scan(&orders))
	require.Zero(t, orders)
}

// "My bookings": own orders only, newest first, keyset pages that neither skip
// nor repeat, a lapsed hold shown as expired, and bad input refused.
func TestHTTP_MyBookings(t *testing.T) {
	h := api(t, 10*time.Minute)
	short := api(t, 150*time.Millisecond)
	show, seats := seedShow(t, 6)
	me, other := uuid.New(), uuid.New()
	tok := tokenFor(t, me)

	var made []uuid.UUID // oldest first
	for i := 0; i < 4; i++ {
		rec := call(h, "POST", "/orders", body(show, seats[i]), tok, fmt.Sprintf("k%d", i))
		require.Equal(t, 201, rec.Code, rec.Body.String())
		made = append(made, decode(t, rec).ID)
	}
	// One that lapses by the clock alone (no sweeper in this test).
	rec := call(short, "POST", "/orders", body(show, seats[4], seats[5]), tok, "lapse")
	require.Equal(t, 201, rec.Code)
	lapsed := decode(t, rec).ID
	made = append(made, lapsed)
	// Someone else's order on another seat set must never show up for me.
	show2, seats2 := seedShow(t, 1)
	require.Equal(t, 201, call(h, "POST", "/orders", body(show2, seats2[0]), tokenFor(t, other), "theirs").Code)

	type page struct {
		Items []struct {
			ID        uuid.UUID `json:"id"`
			Status    string    `json:"status"`
			SeatCount int       `json:"seat_count"`
		} `json:"items"`
		Next *string `json:"next_cursor"`
	}
	get := func(q string) (int, page) {
		rec := call(h, "GET", "/orders"+q, "", tok, "")
		var p page
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return rec.Code, p
	}

	time.Sleep(300 * time.Millisecond)
	code, p1 := get("?limit=2")
	require.Equal(t, 200, code)
	require.Len(t, p1.Items, 2)
	require.NotNil(t, p1.Next)
	require.Equal(t, lapsed, p1.Items[0].ID, "newest first")
	require.Equal(t, "expired", p1.Items[0].Status, "a lapsed hold reads as expired")
	require.Equal(t, 2, p1.Items[0].SeatCount)

	var ids []uuid.UUID
	for _, it := range p1.Items {
		ids = append(ids, it.ID)
	}
	cursor := *p1.Next
	for cursor != "" {
		code, p := get("?limit=2&cursor=" + cursor)
		require.Equal(t, 200, code)
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		cursor = ""
		if p.Next != nil {
			cursor = *p.Next
		}
	}
	want := make([]uuid.UUID, len(made))
	for i, id := range made {
		want[len(made)-1-i] = id
	}
	require.Equal(t, want, ids, "every order exactly once, newest first, no foreign orders")

	require.Equal(t, 400, call(h, "GET", "/orders?limit=0", "", tok, "").Code)
	require.Equal(t, 400, call(h, "GET", "/orders?limit=51", "", tok, "").Code)
	require.Equal(t, 400, call(h, "GET", "/orders?cursor=garbage", "", tok, "").Code)
	require.Equal(t, 401, call(h, "GET", "/orders", "", "", "").Code)

	_, none := get("")
	require.NotEmpty(t, none.Items)
	rec = call(h, "GET", "/orders", "", tokenFor(t, uuid.New()), "")
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"items":[]`)
}

// A paid (confirmed) order can be cancelled by its owner while the show is far enough away.
// (Payment confirms through gRPC now; here the store plays that part.)
func TestHTTP_CancelConfirmed(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 2)
	user := uuid.New()
	tok := tokenFor(t, user)
	rec := call(h, "POST", "/orders", body(show, seats[0]), tok, "pay1")
	require.Equal(t, 201, rec.Code)
	o := decode(t, rec)
	_, err := reservation.NewStore(pool(t)).Confirm(context.Background(), o.ID)
	require.NoError(t, err)
	require.Equal(t, "confirmed", decode(t, call(h, "GET", "/orders/"+o.ID.String(), "", tok, "")).Status)

	other := tokenFor(t, uuid.New())
	require.Equal(t, 404, call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", other, "").Code, "not yours")
	require.Equal(t, 204, call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", tok, "").Code)
	require.Equal(t, 204, call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", tok, "").Code, "idempotent")
	require.Equal(t, "available", seatStatuses(t, h, show)[seats[0]])
}

// Inside the cutoff a confirmed booking stays: 409 with a code the UI can explain.
func TestHTTP_CancelConfirmed_TooLate(t *testing.T) {
	h := api(t, 10*time.Minute)
	show, seats := seedShow(t, 1)
	user := uuid.New()
	tok := tokenFor(t, user)
	rec := call(h, "POST", "/orders", body(show, seats[0]), tok, "late1")
	require.Equal(t, 201, rec.Code)
	o := decode(t, rec)
	_, err := reservation.NewStore(pool(t)).Confirm(context.Background(), o.ID)
	require.NoError(t, err)

	_, err = pool(t).Exec(context.Background(), `UPDATE shows SET starts_at = now() + interval '30 minutes' WHERE id = $1`, show)
	require.NoError(t, err)

	got := call(h, "POST", "/orders/"+o.ID.String()+"/cancel", "", tok, "")
	require.Equal(t, 409, got.Code)
	require.Contains(t, got.Body.String(), "too_late_to_cancel")
	require.Equal(t, "booked", seatStatuses(t, h, show)[seats[0]])
}

func decodeOrder(t *testing.T, rec *httptest.ResponseRecorder) orderJSON { return decode(t, rec) }

// The service-to-service routes no longer exist on the public HTTP surface: they moved to gRPC.
func TestHTTP_NoInternalRoutes(t *testing.T) {
	h := api(t, time.Minute)
	for _, path := range []string{"/internal/orders/" + uuid.NewString() + "/confirm", "/internal/orders/" + uuid.NewString() + "/begin-payment"} {
		req := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		req.Header.Set("X-Internal-Token", "anything")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, 404, rec.Code, path)
	}
}
