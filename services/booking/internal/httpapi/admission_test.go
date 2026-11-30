package httpapi_test

// The waiting room's gate as booking enforces it: real handler, real passes, real Postgres.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/libs/admission"
	"github.com/priyadarshi7/eventx/services/booking/internal/gate"
	"github.com/priyadarshi7/eventx/services/booking/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/booking/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

type gated struct {
	h      http.Handler
	signer *admission.Signer
	gates  *gate.Store
	store  *reservation.Store
}

// gatedAPI is booking with the waiting room wired in. The gate cache is off (TTL 0) so a test
// sees its own changes at once; the cache has its own test.
func gatedAPI(t *testing.T, holdFor time.Duration) gated {
	t.Helper()
	p := pool(t)
	seed := make([]byte, 32)
	_, err := rand.Read(seed)
	require.NoError(t, err)
	signer, err := admission.NewSigner(base64.StdEncoding.EncodeToString(seed))
	require.NoError(t, err)
	passes, err := admission.NewVerifier(signer.PublicKey())
	require.NoError(t, err)
	tokens, err := jwtverify.New(base64.StdEncoding.EncodeToString(keyPub))
	require.NoError(t, err)
	g := gated{signer: signer, gates: gate.New(p, 0), store: reservation.NewStore(p)}
	g.h = httpapi.New(httpapi.Deps{
		Reservations: g.store, Verifier: tokens, HoldFor: holdFor, Gates: g.gates, Passes: passes,
	}).Routes()
	return g
}

func (g gated) pass(t *testing.T, user, event uuid.UUID, valid time.Duration) string {
	t.Helper()
	raw, err := g.signer.Sign(admission.Pass{User: user, Event: event, Expires: time.Now().Add(valid)})
	require.NoError(t, err)
	return raw
}

// send is call plus the admission pass header.
func send(h http.Handler, method, path, bodyStr, tok, pass, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(bodyStr))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if pass != "" {
		req.Header.Set(admission.Header, pass)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func eventOf(t *testing.T, show uuid.UUID) (event uuid.UUID) {
	t.Helper()
	require.NoError(t, pool(t).QueryRow(context.Background(), `SELECT event_id FROM shows WHERE id=$1`, show).Scan(&event))
	return event
}

// gatedShow seeds a show of n seats and puts its event behind the queue.
func (g gated) gatedShow(t *testing.T, n, maxTickets int) (show, event uuid.UUID, seats []uuid.UUID) {
	t.Helper()
	show, seats = seedShow(t, n)
	event = eventOf(t, show)
	require.NoError(t, g.gates.Put(context.Background(), event, maxTickets, time.Now().Add(time.Hour)))
	return show, event, seats
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Error struct{ Code string }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out.Error.Code
}

func TestGate_OnlyTheRightPassOpensIt(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, event, seats := g.gatedShow(t, 4, 4)
	me, other := uuid.New(), uuid.New()
	tok := tokenFor(t, me)

	stranger := gatedAPI(t, time.Minute) // another signing key
	accessToken := tok                   // a login token is not a pass

	refused := map[string]string{
		"no pass":                   "",
		"somebody else's pass":      g.pass(t, other, event, time.Minute),
		"a pass for another event":  g.pass(t, me, uuid.New(), time.Minute),
		"an expired pass":           g.pass(t, me, event, -time.Minute),
		"a pass signed by a forger": stranger.pass(t, me, event, time.Minute),
		"the login token as a pass": accessToken,
		"nonsense":                  "let-me-in",
	}
	seatPath := "/shows/" + show.String() + "/seats"
	for name, pass := range refused {
		for _, rec := range []*httptest.ResponseRecorder{
			send(g.h, "GET", seatPath, "", tok, pass, ""),
			send(g.h, "POST", "/orders", body(show, seats[0]), tok, pass, uuid.NewString()),
		} {
			require.Equal(t, http.StatusForbidden, rec.Code, name)
			require.Equal(t, "admission_required", errorCode(t, rec), name)
			require.Contains(t, rec.Body.String(), event.String(), "the page needs the event to find its queue")
			require.NotContains(t, rec.Body.String(), seats[0].String(), "a refusal must not carry the map")
		}
	}
	var orders int
	require.NoError(t, pool(t).QueryRow(context.Background(), `SELECT count(*) FROM orders WHERE show_id=$1`, show).Scan(&orders))
	require.Zero(t, orders, "a refused request must leave nothing behind")

	good := g.pass(t, me, event, time.Minute)
	rec := send(g.h, "GET", seatPath, "", tok, good, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	rec = send(g.h, "POST", "/orders", body(show, seats[0]), tok, good, uuid.NewString())
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// The hold is the proof from here on: no pass to look at the order or give it up. The order
	// names its own seats, because its owner can no longer read the seat map.
	order := decode(t, rec)
	seen := send(g.h, "GET", "/orders/"+order.ID.String(), "", tok, "", "")
	require.Equal(t, http.StatusOK, seen.Code)
	require.Contains(t, seen.Body.String(), `"seat_labels":["S1"]`)
	require.Equal(t, http.StatusNoContent, send(g.h, "POST", "/orders/"+order.ID.String()+"/cancel", "", tok, "", "").Code)
}

func TestGate_APassAloneIsNotALogin(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, event, _ := g.gatedShow(t, 1, 4)
	me := uuid.New()
	pass := g.pass(t, me, event, time.Minute)
	require.Equal(t, http.StatusUnauthorized, send(g.h, "GET", "/shows/"+show.String()+"/seats", "", "", pass, "").Code)
	require.Equal(t, http.StatusUnauthorized, send(g.h, "GET", "/orders", "", pass, "", "").Code, "as a bearer token")
}

func TestGate_OtherShowsStayOpen(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	g.gatedShow(t, 1, 1)
	show, seats := seedShow(t, 6) // another event, no queue

	require.Equal(t, http.StatusOK, send(g.h, "GET", "/shows/"+show.String()+"/seats", "", "", "", "").Code)
	rec := send(g.h, "POST", "/orders", body(show, seats[:6]...), tokenFor(t, uuid.New()), "", uuid.NewString())
	require.Equal(t, http.StatusCreated, rec.Code, "no cap of the queue's applies: %s", rec.Body)
}

func TestGate_TicketCapCoversEveryShowOfTheEvent(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, event, seats := g.gatedShow(t, 8, 4)
	var second uuid.UUID
	require.NoError(t, pool(t).QueryRow(context.Background(),
		`INSERT INTO shows (event_id, venue, starts_at) VALUES ($1, 'PVR', now() + interval '2 days') RETURNING id`, event).Scan(&second))
	var seat2 uuid.UUID
	require.NoError(t, pool(t).QueryRow(context.Background(),
		`INSERT INTO seats (show_id, label, price_paise) VALUES ($1, 'S1', 100) RETURNING id`, second).Scan(&seat2))

	me := uuid.New()
	tok, pass := tokenFor(t, me), g.pass(t, me, event, time.Minute)
	order := func(show uuid.UUID, key string, ids ...uuid.UUID) *httptest.ResponseRecorder {
		return send(g.h, "POST", "/orders", body(show, ids...), tok, pass, key)
	}

	require.Equal(t, http.StatusConflict, order(show, "five", seats[:5]...).Code, "over the cap in one go")
	first := order(show, "three", seats[:3]...)
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())

	rec := order(show, "two-more", seats[3:5]...)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, "ticket_limit_reached", errorCode(t, rec))
	require.Contains(t, rec.Body.String(), "4 tickets")

	require.Equal(t, http.StatusCreated, order(second, "one-elsewhere", seat2).Code, "the fourth ticket")
	require.Equal(t, http.StatusConflict, order(show, "a-fifth", seats[3]).Code, "the other show counts too")

	// A retry of an order that succeeded is answered, not counted again.
	again := order(show, "three", seats[:3]...)
	require.Equal(t, http.StatusCreated, again.Code, again.Body.String())
	require.Equal(t, decode(t, first).ID, decode(t, again).ID)

	// Another account has its own allowance.
	you := uuid.New()
	rec = send(g.h, "POST", "/orders", body(show, seats[5]), tokenFor(t, you), g.pass(t, you, event, time.Minute), uuid.NewString())
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// A confirmed order still counts; a cancelled one stops counting.
	id := decode(t, first).ID
	_, err := g.store.Confirm(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, order(show, "after-paying", seats[3]).Code)
	require.NoError(t, g.store.Cancel(context.Background(), id, me))
	require.Equal(t, http.StatusCreated, order(show, "after-cancelling", seats[:3]...).Code)
}

// Ten simultaneous requests of two seats under a cap of four: without the per-buyer lock they
// would all count zero.
func TestGate_TicketCapHoldsUnderConcurrency(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, event, seats := g.gatedShow(t, 40, 4)
	for round := range 3 {
		me := uuid.New()
		tok, pass := tokenFor(t, me), g.pass(t, me, event, time.Minute)
		mine := seats[round*12:]
		codes := make([]int, 6)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i] = send(g.h, "POST", "/orders", body(show, mine[2*i], mine[2*i+1]), tok, pass, uuid.NewString()).Code
			}()
		}
		wg.Wait()
		count := map[int]int{}
		for _, c := range codes {
			count[c]++
		}
		require.Equal(t, map[int]int{201: 2, 409: 4}, count, "round %d", round)
	}
}

// A lapsed hold can still be confirmed by a late payment until the sweeper closes it. If it
// stopped counting the moment it lapsed, a buyer could collect two sets of tickets.
func TestGate_ALapsedHoldCountsUntilItIsClosed(t *testing.T) {
	g := gatedAPI(t, 50*time.Millisecond)
	show, event, seats := g.gatedShow(t, 4, 2)
	me := uuid.New()
	tok, pass := tokenFor(t, me), g.pass(t, me, event, time.Minute)
	require.Equal(t, http.StatusCreated, send(g.h, "POST", "/orders", body(show, seats[:2]...), tok, pass, "one").Code)
	time.Sleep(100 * time.Millisecond)

	require.Equal(t, http.StatusConflict, send(g.h, "POST", "/orders", body(show, seats[2:]...), tok, pass, "two").Code)
	_, err := g.store.ExpireStale(context.Background(), 1000)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, send(g.h, "POST", "/orders", body(show, seats[2:]...), tok, pass, "three").Code)
}

func TestGate_OnlyAnAdminSwitchesIt(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, _ := seedShow(t, 1)
	event := eventOf(t, show)
	path := "/internal/gates/" + event.String()
	seatPath := "/shows/" + show.String() + "/seats"
	admin := signRole(t, "admin")
	valid := `{"max_tickets":4,"expires_at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`

	for _, who := range []string{"", signRole(t, "user"), signRole(t, "partner")} {
		for _, method := range []string{"PUT", "DELETE"} {
			code := send(g.h, method, path, valid, who, "", "").Code
			require.Contains(t, []int{401, 403}, code, "%s by %q", method, who)
		}
	}
	require.Equal(t, http.StatusOK, send(g.h, "GET", seatPath, "", "", "", "").Code, "still open")

	for _, bad := range []string{"", "{", `{"max_tickets":0,"expires_at":"2999-01-01T00:00:00Z"}`,
		`{"max_tickets":11,"expires_at":"2999-01-01T00:00:00Z"}`, `{"max_tickets":4,"expires_at":"2001-01-01T00:00:00Z"}`,
		`{"max_tickets":4}`, `{"max_ticket":4,"expires_at":"2999-01-01T00:00:00Z"}`} {
		require.Equal(t, http.StatusBadRequest, send(g.h, "PUT", path, bad, admin, "", "").Code, "body %q", bad)
	}

	for range 2 { // safe to repeat
		require.Equal(t, http.StatusNoContent, send(g.h, "PUT", path, valid, admin, "", "").Code)
	}
	require.Equal(t, http.StatusUnauthorized, send(g.h, "GET", seatPath, "", "", "", "").Code)
	for range 2 {
		require.Equal(t, http.StatusNoContent, send(g.h, "DELETE", path, "", admin, "", "").Code)
	}
	require.Equal(t, http.StatusOK, send(g.h, "GET", seatPath, "", "", "", "").Code, "open again")
}

func TestGate_AnExpiredGateIsOpen(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, _ := seedShow(t, 1)
	require.NoError(t, g.gates.Put(context.Background(), eventOf(t, show), 4, time.Now().Add(-time.Second)))
	require.Equal(t, http.StatusOK, send(g.h, "GET", "/shows/"+show.String()+"/seats", "", "", "", "").Code)
}

// Booking without the pass key: gated events stay shut, and no new gate can be made.
func TestGate_WithoutAKeyNobodyPasses(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, event, _ := g.gatedShow(t, 1, 4)
	tokens, err := jwtverify.New(base64.StdEncoding.EncodeToString(keyPub))
	require.NoError(t, err)
	h := httpapi.New(httpapi.Deps{Reservations: g.store, Verifier: tokens, HoldFor: time.Minute, Gates: g.gates}).Routes()
	me := uuid.New()
	rec := send(h, "GET", "/shows/"+show.String()+"/seats", "", tokenFor(t, me), g.pass(t, me, event, time.Minute), "")
	require.Equal(t, http.StatusForbidden, rec.Code)
	rec = send(h, "PUT", "/internal/gates/"+uuid.NewString(), `{"max_tickets":4,"expires_at":"2999-01-01T00:00:00Z"}`, signRole(t, "admin"), "", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type brokenGates struct{ httpapi.Gates }

func (brokenGates) ForShow(context.Context, uuid.UUID) (gate.Rule, bool, error) {
	return gate.Rule{}, false, errors.New("database is down")
}

func TestGate_UnknownIsNotOpen(t *testing.T) {
	tokens, err := jwtverify.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	require.NoError(t, err)
	h := httpapi.New(httpapi.Deps{Gates: brokenGates{}, Verifier: tokens}).Routes() // no store: reaching it would panic
	rec := send(h, "GET", "/shows/"+uuid.NewString()+"/seats", "", "", "", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.NotContains(t, rec.Body.String(), "database is down")
}

func TestGate_CacheIsShortAndPerReplica(t *testing.T) {
	ctx := context.Background()
	show, _ := seedShow(t, 1)
	event := eventOf(t, show)
	a, b := gate.New(pool(t), 300*time.Millisecond), gate.New(pool(t), 300*time.Millisecond)
	isGated := func(s *gate.Store) bool {
		_, yes, err := s.ForShow(ctx, show)
		require.NoError(t, err)
		return yes
	}
	require.False(t, isGated(a))
	require.False(t, isGated(b))
	require.NoError(t, a.Put(ctx, event, 4, time.Now().Add(time.Hour)))
	require.True(t, isGated(a), "the replica that changed it knows at once")
	require.False(t, isGated(b), "another answers from its cache for a moment")
	require.Eventually(t, func() bool { return isGated(b) }, 2*time.Second, 20*time.Millisecond)
}

func signRole(t *testing.T, role string) string {
	t.Helper()
	pool(t)
	raw, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"sub": uuid.NewString(), "role": role, "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(keyPriv)
	require.NoError(t, err)
	return raw
}
