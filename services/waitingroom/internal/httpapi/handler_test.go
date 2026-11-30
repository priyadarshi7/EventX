package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/libs/admission"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/bookinggate"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/queue"
)

var (
	buyerID = uuid.New()
	adminID = uuid.New()
	now     = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
)

type fakeTokens struct{}

func (fakeTokens) Verify(raw string) (jwtverify.Claims, error) {
	switch raw {
	case "buyer":
		return jwtverify.Claims{UserID: buyerID, Role: "user"}, nil
	case "partner":
		return jwtverify.Claims{UserID: uuid.New(), Role: "partner"}, nil
	case "admin":
		return jwtverify.Claims{UserID: adminID, Role: "admin"}, nil
	}
	return jwtverify.Claims{}, jwtverify.ErrInvalidToken
}

type fakeQueue struct {
	place      queue.Place
	config     queue.Config
	err        error
	asked      uuid.UUID // the user the handler asked about
	joined     bool
	configured *queue.Config
	removed    bool
	// The same fake stands in for booking's gate, so one log shows the order of the steps.
	steps   []string
	gateErr error
	queues  []queue.Summary
	gates   *fakeGates
}

// fakeGates is what booking would list; fakeQueue.List is the queue's side.
type fakeGates struct {
	items []bookinggate.Gate
	err   error
}

type fakeDoor struct{ *fakeQueue }

func (d fakeDoor) List(_ context.Context, token string) ([]bookinggate.Gate, error) {
	d.steps = append(d.steps, "gates "+token)
	if d.gates == nil {
		return nil, nil
	}
	return d.gates.items, d.gates.err
}

func (f *fakeQueue) List(context.Context) ([]queue.Summary, error) { return f.queues, f.err }

func (f *fakeQueue) Require(_ context.Context, token string, _ uuid.UUID, max int, until time.Time) error {
	f.steps = append(f.steps, fmt.Sprintf("require %s %d %s", token, max, until.UTC().Format(time.RFC3339)))
	return f.gateErr
}
func (f *fakeQueue) Lift(_ context.Context, token string, _ uuid.UUID) error {
	f.steps = append(f.steps, "lift "+token)
	return f.gateErr
}

func (f *fakeQueue) Join(_ context.Context, _, user uuid.UUID) (queue.Place, error) {
	f.asked, f.joined = user, true
	return f.place, f.err
}
func (f *fakeQueue) Status(_ context.Context, _, user uuid.UUID) (queue.Place, error) {
	f.asked = user
	return f.place, f.err
}
func (f *fakeQueue) Configure(_ context.Context, _ uuid.UUID, c queue.Config) error {
	f.steps = append(f.steps, "configure")
	f.configured = &c
	return f.err
}
func (f *fakeQueue) Config(context.Context, uuid.UUID) (queue.Config, bool, error) {
	return f.config, f.config.AdmitPerMinute > 0, f.err
}
func (f *fakeQueue) Counts(context.Context, uuid.UUID) (int64, int64, error) { return 7, 2, f.err }
func (f *fakeQueue) Remove(context.Context, uuid.UUID) error {
	f.steps, f.removed = append(f.steps, "remove"), true
	return f.err
}

func call(t *testing.T, f *fakeQueue, method, path, token, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	h := New(f, fakeTokens{}, fakeDoor{f}, testSigner)
	h.now = func() time.Time { return now }
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

var testSigner = func() *admission.Signer {
	s, err := admission.NewSigner(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		panic(err)
	}
	return s
}()

var (
	event = "/queues/" + uuid.New().String()
	admin = "/admin/queues/" + uuid.New().String()
)

func TestEverythingNeedsAToken(t *testing.T) {
	for _, r := range [][2]string{{"POST", event + "/join"}, {"GET", event + "/me"}, {"PUT", admin}, {"GET", admin}, {"DELETE", admin}} {
		for _, token := range []string{"", "forged"} {
			rec, _ := call(t, &fakeQueue{}, r[0], r[1], token, "")
			require.Equal(t, http.StatusUnauthorized, rec.Code, "%s %s with %q", r[0], r[1], token)
		}
	}
}

func TestOnlyAnAdminSwitchesAQueue(t *testing.T) {
	for _, method := range []string{"PUT", "GET", "DELETE"} {
		for _, token := range []string{"buyer", "partner"} {
			f := &fakeQueue{}
			rec, _ := call(t, f, method, admin, token, `{"admit_per_minute":60}`)
			require.Equal(t, http.StatusForbidden, rec.Code, "%s as %s", method, token)
			require.Nil(t, f.configured)
			require.False(t, f.removed)
		}
	}
}

func TestTheBuyerComesFromTheTokenOnly(t *testing.T) {
	f := &fakeQueue{place: queue.Place{State: queue.Lobby, At: now.Add(time.Hour)}}
	rec, _ := call(t, f, "POST", event+"/join", "buyer", `{"user_id":"`+uuid.NewString()+`"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, buyerID, f.asked)
	require.True(t, f.joined)

	f = &fakeQueue{place: queue.Place{State: queue.None}}
	call(t, f, "GET", event+"/me", "buyer", "")
	require.False(t, f.joined, "looking must not join")
}

func TestQueuedSaysPositionWaitAndWhenToAskAgain(t *testing.T) {
	f := &fakeQueue{place: queue.Place{State: queue.Queued, Position: 600}, config: queue.Config{AdmitPerMinute: 120}}
	rec, body := call(t, f, "GET", event+"/me", "buyer", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "queued", body["state"])
	require.EqualValues(t, 600, body["position"])
	require.EqualValues(t, 300, body["approx_wait_seconds"]) // 600 ahead at 2 a second
	require.EqualValues(t, 30, body["poll_after_seconds"])
	require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
}

func TestNeverAsksToWaitLongerThanTheIdleLimit(t *testing.T) {
	h := New(&fakeQueue{}, fakeTokens{}, fakeDoor{&fakeQueue{}}, testSigner)
	h.now = func() time.Time { return now }
	for _, p := range []queue.Place{
		{State: queue.NotOpen, At: now.Add(24 * time.Hour)},
		{State: queue.None},
		{State: queue.Lobby, At: now.Add(time.Hour)},
		{State: queue.Queued, Position: 5_000_000},
	} {
		wait := time.Duration(h.respond(p, 1).PollAfterSeconds) * time.Second
		require.Positive(t, wait, p.State)
		require.Less(t, wait, queue.IdleLimit/2, "an obedient buyer must never be dropped as absent (%s)", p.State)
	}
}

func TestSettingsGetTheDefaults(t *testing.T) {
	f := &fakeQueue{}
	rec, body := call(t, f, "PUT", admin, "admin", `{"sale_starts_at":"2026-12-01T12:00:00+05:30","admit_per_minute":300}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, queue.DefaultWindow, f.configured.Window)
	require.Equal(t, queue.DefaultMaxTickets, f.configured.MaxTickets)
	require.Equal(t, "2026-12-01T06:30:00Z", body["sale_starts_at"])
}

func TestBadSettingsAreRefused(t *testing.T) {
	for _, body := range []string{"", "{", `{"admit_per_minte":5}`, `{"admit_per_minute":5}`,
		`{"sale_starts_at":"2026-12-01T12:00:00Z","admit_per_minute":0}`} {
		f := &fakeQueue{}
		rec, _ := call(t, f, "PUT", admin, "admin", body)
		require.Equal(t, http.StatusBadRequest, rec.Code, "body %q", body)
		require.Empty(t, f.steps, "settings that cannot be used must not shut the event: %q", body)
	}
}

func TestAdminSeesCountsAndCanSwitchOff(t *testing.T) {
	f := &fakeQueue{config: queue.Config{AdmitPerMinute: 60, Window: time.Minute, MaxTickets: 4}}
	rec, body := call(t, f, "GET", admin, "admin", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.EqualValues(t, 7, body["waiting"])
	require.EqualValues(t, 2, body["admitted"])

	rec, _ = call(t, &fakeQueue{}, "GET", admin, "admin", "")
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec, _ = call(t, f, "DELETE", admin, "admin", "")
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.True(t, f.removed)
}

func TestRedisDownMeansRetryNotLost(t *testing.T) {
	f := &fakeQueue{err: errors.New("dial tcp: connection refused")}
	rec, body := call(t, f, "GET", event+"/me", "buyer", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Equal(t, "2", rec.Header().Get("Retry-After"))
	require.NotContains(t, rec.Body.String(), "dial tcp", "internal errors must not reach the client")
	require.Equal(t, "queue_unavailable", body["error"].(map[string]any)["code"])
}

func TestAJunkEventIDIsNotFound(t *testing.T) {
	rec, _ := call(t, &fakeQueue{}, "GET", "/queues/1/me", "buyer", "")
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestAnAdmittedBuyerGetsAPassForThemselvesAndThisEvent(t *testing.T) {
	until := time.Now().Add(3 * time.Minute).Truncate(time.Second)
	f := &fakeQueue{place: queue.Place{State: queue.Admitted, At: until}, config: queue.Config{AdmitPerMinute: 60, MaxTickets: 4}}
	id := uuid.New()
	rec, body := call(t, f, "GET", "/queues/"+id.String()+"/me", "buyer", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.EqualValues(t, 4, body["max_tickets"])

	verifier, err := admission.NewVerifier(testSigner.PublicKey())
	require.NoError(t, err)
	pass, err := verifier.Verify(body["pass"].(string))
	require.NoError(t, err)
	require.Equal(t, buyerID, pass.User)
	require.Equal(t, id, pass.Event)
	require.True(t, until.Equal(pass.Expires), "the pass ends when the admission does")
}

func TestNobodyElseGetsAPass(t *testing.T) {
	for _, state := range []queue.State{queue.NoQueue, queue.NotOpen, queue.None, queue.Lobby, queue.Queued} {
		f := &fakeQueue{place: queue.Place{State: state, At: now.Add(time.Hour), Position: 1}}
		for _, r := range [][2]string{{"POST", event + "/join"}, {"GET", event + "/me"}} {
			rec, body := call(t, f, r[0], r[1], "buyer", "")
			require.Equal(t, http.StatusOK, rec.Code)
			require.NotContains(t, body, "pass", state)
		}
	}
}

const settings = `{"sale_starts_at":"2026-12-01T12:00:00Z","admit_per_minute":60}`

func TestBookingIsShutBeforeTheQueueForms(t *testing.T) {
	f := &fakeQueue{}
	rec, _ := call(t, f, "PUT", admin, "admin", settings)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"require admin 4 2026-12-02T12:00:00Z", "configure"}, f.steps)

	f = &fakeQueue{gateErr: errors.New("booking: connection refused")}
	rec, body := call(t, f, "PUT", admin, "admin", settings)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, "booking_unavailable", body["error"].(map[string]any)["code"])
	require.NotContains(t, rec.Body.String(), "connection refused")
	require.Nil(t, f.configured, "no queue without a gate")
}

func TestSwitchingOffOpensBookingFirst(t *testing.T) {
	f := &fakeQueue{}
	call(t, f, "DELETE", admin, "admin", "")
	require.Equal(t, []string{"lift admin", "remove"}, f.steps)

	f = &fakeQueue{err: errors.New("redis is down")}
	rec, _ := call(t, f, "DELETE", admin, "admin", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Equal(t, []string{"lift admin", "remove"}, f.steps, "booking is opened even when Redis is broken")

	f = &fakeQueue{gateErr: errors.New("booking is down")}
	rec, _ = call(t, f, "DELETE", admin, "admin", "")
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.False(t, f.removed, "the queue stays while the gate does")
}

// listed returns the admin list, keyed by event.
func listed(t *testing.T, f *fakeQueue) (map[string]map[string]any, []any) {
	t.Helper()
	rec, body := call(t, f, "GET", "/admin/queues", "admin", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	out := map[string]map[string]any{}
	for _, raw := range body["items"].([]any) {
		item := raw.(map[string]any)
		out[item["event_id"].(string)] = item
	}
	return out, body["unreachable"].([]any)
}

func summary(sale time.Time) queue.Summary {
	return queue.Summary{Event: uuid.New(), Waiting: 9, Admitted: 3,
		Config: queue.Config{SaleStartsAt: sale, AdmitPerMinute: 60, Window: 4 * time.Minute, MaxTickets: 4}}
}

func TestOnlyAnAdminSeesTheList(t *testing.T) {
	for token, want := range map[string]int{"": 401, "buyer": 403, "partner": 403, "admin": 200} {
		rec, _ := call(t, &fakeQueue{}, "GET", "/admin/queues", token, "")
		require.Equal(t, want, rec.Code, token)
	}
}

func TestTheListSaysWhereEachSaleStands(t *testing.T) {
	later, lobby, live := summary(now.Add(48*time.Hour)), summary(now.Add(30*time.Minute)), summary(now.Add(-time.Minute))
	f := &fakeQueue{queues: []queue.Summary{later, lobby, live}, gates: &fakeGates{}}
	for _, q := range f.queues {
		f.gates.items = append(f.gates.items, bookinggate.Gate{EventID: q.Event, MaxTickets: 4, ExpiresAt: q.Config.ExpiresAt()})
	}
	items, unreachable := listed(t, f)
	require.Empty(t, unreachable)
	require.Equal(t, "scheduled", items[later.Event.String()]["state"])
	require.Equal(t, "lobby", items[lobby.Event.String()]["state"])
	require.Equal(t, "selling", items[live.Event.String()]["state"])
	require.EqualValues(t, 9, items[live.Event.String()]["waiting"])
	require.EqualValues(t, 3, items[live.Event.String()]["admitted"])
	require.EqualValues(t, 240, items[live.Event.String()]["window_seconds"])
	require.Contains(t, f.steps, "gates admin", "booking is asked with the admin's own token")
}

func TestTheListShowsWhereTheTwoServicesDisagree(t *testing.T) {
	unguarded := summary(now.Add(-time.Minute))
	stranded := bookinggate.Gate{EventID: uuid.New(), MaxTickets: 2, ExpiresAt: now.Add(time.Hour)}
	f := &fakeQueue{queues: []queue.Summary{unguarded}, gates: &fakeGates{items: []bookinggate.Gate{stranded}}}
	items, _ := listed(t, f)
	require.Equal(t, "unguarded", items[unguarded.Event.String()]["state"], "a queue booking does not enforce")
	require.Equal(t, "stranded", items[stranded.EventID.String()]["state"], "a closed event nobody can be let into")
	require.EqualValues(t, 2, items[stranded.EventID.String()]["max_tickets"])
}

func TestTheListStillWorksWhenOneSideIsDown(t *testing.T) {
	// Redis down: the gates must still show, because the admin may need to lift one.
	g := bookinggate.Gate{EventID: uuid.New(), MaxTickets: 4, ExpiresAt: now.Add(time.Hour)}
	f := &fakeQueue{err: errors.New("redis down"), gates: &fakeGates{items: []bookinggate.Gate{g}}}
	items, unreachable := listed(t, f)
	require.Equal(t, []any{"queue"}, unreachable)
	require.Equal(t, "unknown", items[g.EventID.String()]["state"], "we cannot say its queue is missing")

	// Booking down: the queues show, and nothing is called unguarded on no evidence.
	q := summary(now.Add(-time.Minute))
	f = &fakeQueue{queues: []queue.Summary{q}, gates: &fakeGates{err: errors.New("booking down")}}
	items, unreachable = listed(t, f)
	require.Equal(t, []any{"booking"}, unreachable)
	require.Equal(t, "selling", items[q.Event.String()]["state"])

	rec, _ := call(t, &fakeQueue{err: errors.New("x"), gates: &fakeGates{err: errors.New("y")}}, "GET", "/admin/queues", "admin", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
