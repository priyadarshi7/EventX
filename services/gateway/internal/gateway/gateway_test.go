package gateway_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/gateway/internal/gateway"
	"github.com/priyadarshi7/eventx/services/gateway/internal/limiter"
)

type seen struct {
	Path, Query, Method, Body string
	Header                    http.Header
}

// backend records the last request it received and answers 200 {"from":name}.
type backend struct {
	srv  *httptest.Server
	last seen
	hits int
}

func newBackend(t *testing.T, name string) *backend {
	t.Helper()
	b := &backend{}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		b.hits++
		b.last = seen{r.URL.Path, r.URL.RawQuery, r.Method, string(body), r.Header.Clone()}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"` + name + `"}`))
	}))
	t.Cleanup(b.srv.Close)
	return b
}

type fixture struct {
	h                               http.Handler
	auth, catalog, booking, payment *backend
	queue                           *backend
}

func setup(t *testing.T, mod func(*gateway.Config)) fixture {
	t.Helper()
	var f fixture
	f.auth, f.catalog, f.booking, f.payment = newBackend(t, "auth"), newBackend(t, "catalog"), newBackend(t, "booking"), newBackend(t, "payment")
	f.queue = newBackend(t, "waitingroom")
	cfg := gateway.Config{
		Queue: f.queue.srv.URL, QueuePerMin: 1000,
		Auth: f.auth.srv.URL, Catalog: f.catalog.srv.URL, Booking: f.booking.srv.URL, Payment: f.payment.srv.URL,
		Limiter: limiter.NewLocal(), GlobalPerMin: 1000, WritePerMin: 1000, WebhookPerMin: 1000, MaxBody: 1 << 20,
	}
	if mod != nil {
		mod(&cfg)
	}
	h, err := gateway.New(cfg)
	require.NoError(t, err)
	f.h = h
	return f
}

func (f fixture) do(method, target string, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func TestRoutingAndPrefixStripping(t *testing.T) {
	f := setup(t, nil)

	require.Equal(t, 200, f.do("GET", "/catalog/events?category=movie&limit=1", "").Code)
	require.Equal(t, "/events", f.catalog.last.Path, "the public prefix is removed")
	require.Equal(t, "category=movie&limit=1", f.catalog.last.Query, "the query string survives untouched")

	require.Equal(t, 200, f.do("GET", "/booking/shows/abc/seats", "").Code)
	require.Equal(t, "/shows/abc/seats", f.booking.last.Path)

	require.Equal(t, 200, f.do("POST", "/auth/login", `{}`).Code)
	require.Equal(t, "/auth/login", f.auth.last.Path, "auth keeps its own /auth prefix")

	require.Equal(t, 200, f.do("POST", "/payment/payments", `{}`).Code)
	require.Equal(t, "/payments", f.payment.last.Path)
	require.Equal(t, 200, f.do("GET", "/payment/payments/p-1", "").Code)
	require.Equal(t, "/payments/p-1", f.payment.last.Path)
}

func TestWebhookBodyAndSignatureArriveByteForByte(t *testing.T) {
	f := setup(t, nil)
	raw := "{ \"event\" :\"payment.captured\",\n  \"payload\":{\"a\":1}  }" // odd spacing on purpose: a signature covers these exact bytes
	w := f.do("POST", "/webhooks/razorpay", raw, "X-Razorpay-Signature", "abc123")
	require.Equal(t, 200, w.Code)
	require.Equal(t, "/webhooks/razorpay", f.payment.last.Path)
	require.Equal(t, raw, f.payment.last.Body)
	require.Equal(t, "abc123", f.payment.last.Header.Get("X-Razorpay-Signature"))
}

func TestWhatIsNotPublicDoesNotExist(t *testing.T) {
	f := setup(t, nil)
	for _, tc := range [][2]string{
		{"POST", "/booking/internal/orders/1/confirm"},
		{"POST", "/booking/internal/orders/1/begin-payment"},
		{"GET", "/catalog/healthz"},
		{"GET", "/booking/readyz"},
		{"GET", "/booking/metrics"},
		{"GET", "/payment/webhooks/razorpay"},
		{"POST", "/payment/webhooks/razorpay"},
		{"GET", "/payment/healthz"},
		{"GET", "/webhooks/razorpay"}, // right path, wrong method
		{"GET", "/internal/users/1"},
		{"GET", "/auth"}, // no such route
		{"GET", "/"},
		{"GET", "/anything-else"},
	} {
		w := f.do(tc[0], tc[1], "")
		require.Equal(t, 404, w.Code, "%s %s", tc[0], tc[1])
		require.Contains(t, w.Body.String(), `"not_found"`)
	}
	require.Zero(t, f.auth.hits+f.catalog.hits+f.booking.hits+f.payment.hits, "nothing reached a backend")
}

func TestAmbiguousPathsAreRefusedAtTheEdge(t *testing.T) {
	f := setup(t, nil)
	for _, p := range []string{
		"/booking/../auth/login",
		"/booking//internal/orders/1/confirm",
		"/booking/shows/%2e%2e/internal/x",
		"/booking/internal%2forders",
		"/catalog/events/..%5cx",
	} {
		require.Equal(t, 400, f.do("GET", p, "").Code, p)
	}
	require.Zero(t, f.auth.hits+f.catalog.hits+f.booking.hits+f.payment.hits)
}

func TestHeadersAreSanitisedBeforeTheBackendSeesThem(t *testing.T) {
	// Not behind a trusted proxy: a client-supplied X-Forwarded-For is a lie and is replaced.
	f := setup(t, nil)
	f.do("GET", "/catalog/events", "",
		"X-Internal-Token", "stolen-or-guessed", "X-Forwarded-For", "1.2.3.4", "X-Real-IP", "5.6.7.8", "X-Client-IP", "9.9.9.9")
	h := f.catalog.last.Header
	require.Empty(t, h.Get("X-Internal-Token"), "a caller can never present the service secret")
	require.Empty(t, h.Get("X-Real-IP"))
	require.Empty(t, h.Get("X-Client-IP"))
	require.Equal(t, "192.0.2.1", h.Get("X-Forwarded-For"), "the TCP peer, not what the client claimed")

	// Behind a trusted proxy (our Next server): the address it vouches for is passed on.
	g := setup(t, func(c *gateway.Config) { c.Trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")} })
	g.do("GET", "/catalog/events", "", "X-Forwarded-For", "198.51.100.7")
	require.Equal(t, "198.51.100.7", g.catalog.last.Header.Get("X-Forwarded-For"))
}

func TestRequestIDIsPropagatedOrReplaced(t *testing.T) {
	f := setup(t, nil)
	w := f.do("GET", "/catalog/events", "", "X-Request-Id", "abc-123")
	require.Equal(t, "abc-123", w.Header().Get("X-Request-Id"))
	require.Equal(t, "abc-123", f.catalog.last.Header.Get("X-Request-Id"), "the same id in every service log")

	w = f.do("GET", "/catalog/events", "", "X-Request-Id", "bad id\nInjected: yes")
	id := w.Header().Get("X-Request-Id")
	require.NotContains(t, id, "Injected")
	require.Len(t, id, 24, "an unusable id is replaced by a generated one")
}

func TestRateLimits(t *testing.T) {
	f := setup(t, func(c *gateway.Config) {
		c.GlobalPerMin, c.WritePerMin = 5, 2
		c.Trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	})
	as := func(ip string) []string { return []string{"X-Forwarded-For", ip} }

	for i := 0; i < 2; i++ {
		require.Equal(t, 200, f.do("POST", "/booking/orders", `{}`, as("198.51.100.1")...).Code)
	}
	w := f.do("POST", "/booking/orders", `{}`, as("198.51.100.1")...)
	require.Equal(t, 429, w.Code, "writes have their own, tighter limit")
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	require.Contains(t, w.Body.String(), "rate_limited")

	require.Equal(t, 200, f.do("GET", "/catalog/events", "", as("198.51.100.1")...).Code, "reads are still allowed")
	require.Equal(t, 200, f.do("POST", "/booking/orders", `{}`, as("198.51.100.2")...).Code, "another client is unaffected")

	hits := f.booking.hits
	for i := 0; i < 10; i++ {
		f.do("GET", "/catalog/events", "", as("198.51.100.1")...)
	}
	require.Equal(t, hits, f.booking.hits)
	require.Equal(t, 429, f.do("GET", "/catalog/events", "", as("198.51.100.1")...).Code, "the global limit also applies")
}

func TestSpoofingTheHeaderDoesNotEscapeTheLimit(t *testing.T) {
	f := setup(t, func(c *gateway.Config) { c.GlobalPerMin = 3 }) // no trusted proxies
	var last int
	for i := 0; i < 6; i++ {
		last = f.do("GET", "/catalog/events", "", "X-Forwarded-For", "10.0."+string(rune('0'+i))+".1").Code
	}
	require.Equal(t, 429, last, "rotating the claimed address changes nothing: the peer is what counts")
}

func TestWebhooksHaveTheirOwnBucket(t *testing.T) {
	f := setup(t, func(c *gateway.Config) { c.GlobalPerMin, c.WebhookPerMin = 1, 3 })
	f.do("GET", "/catalog/events", "")
	require.Equal(t, 429, f.do("GET", "/catalog/events", "").Code)
	require.Equal(t, 200, f.do("POST", "/webhooks/razorpay", `{}`).Code, "a busy client cannot starve the payment provider")
}

func TestBodyLimit(t *testing.T) {
	f := setup(t, func(c *gateway.Config) { c.MaxBody = 100 })
	require.Equal(t, 413, f.do("POST", "/booking/orders", strings.Repeat("x", 101)).Code)
	require.Equal(t, 200, f.do("POST", "/booking/orders", strings.Repeat("x", 100)).Code)

	// No Content-Length (chunked): still bounded while streaming.
	r := httptest.NewRequest("POST", "/booking/orders", io.NopCloser(strings.NewReader(strings.Repeat("x", 500))))
	r.ContentLength = -1
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	require.Equal(t, 413, w.Code)
}

func TestBackendOutageAndSlowness(t *testing.T) {
	f := setup(t, func(c *gateway.Config) {
		c.Transport = &http.Transport{ResponseHeaderTimeout: 100 * time.Millisecond}
	})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(400 * time.Millisecond) }))
	defer slow.Close()
	h, err := gateway.New(gateway.Config{
		Auth: f.auth.srv.URL, Catalog: slow.URL, Booking: "http://127.0.0.1:1", Payment: f.payment.srv.URL, Queue: f.queue.srv.URL,
		Limiter: limiter.NewLocal(), GlobalPerMin: 100, WritePerMin: 100, WebhookPerMin: 100, MaxBody: 1000,
		Transport: &http.Transport{ResponseHeaderTimeout: 100 * time.Millisecond},
	})
	require.NoError(t, err)
	get := func(p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		return w
	}
	down := get("/booking/shows/x/seats")
	require.Equal(t, 502, down.Code)
	require.Contains(t, down.Body.String(), "upstream_unavailable")
	require.NotContains(t, down.Body.String(), "127.0.0.1", "internal addresses never leak to callers")

	timeout := get("/catalog/events")
	require.Equal(t, 504, timeout.Code)
	require.Contains(t, timeout.Body.String(), "upstream_timeout")
}

func TestHealthIsAnsweredLocally(t *testing.T) {
	f := setup(t, nil)
	require.Equal(t, 200, f.do("GET", "/healthz", "").Code)
	require.Zero(t, f.auth.hits+f.catalog.hits+f.booking.hits+f.payment.hits)
}

func TestInvalidUpstreamConfigFailsAtStartup(t *testing.T) {
	_, err := gateway.New(gateway.Config{Auth: "not a url", Catalog: "http://x", Booking: "http://x", Payment: "http://x"})
	require.Error(t, err)
}

func TestOnlyTheListedQueueRoutesArePublic(t *testing.T) {
	f := setup(t, nil)
	require.Equal(t, 200, f.do("POST", "/queue/queues/e1/join", "", "Authorization", "Bearer tok").Code)
	require.Equal(t, "/queues/e1/join", f.queue.last.Path)
	require.Equal(t, "Bearer tok", f.queue.last.Header.Get("Authorization"))
	require.Equal(t, 200, f.do("GET", "/queue/queues/e1/me", "").Code)
	require.Equal(t, "/queues/e1/me", f.queue.last.Path)

	before := f.queue.hits
	for _, tc := range [][2]string{
		{"POST", "/queue/admin/queues/e1"}, {"PATCH", "/queue/admin/queues/e1"}, {"PUT", "/queue/admin/queues"},
		{"DELETE", "/queue/admin/queues"}, {"GET", "/queue/admin/queues/"}, {"GET", "/queue/admin/queues/e1/x"},
		{"GET", "/queue/admin"}, {"GET", "/queue/admin/queuesx"},
		{"GET", "/queue/queues/e1/join"}, {"POST", "/queue/queues/e1/me"}, {"DELETE", "/queue/queues/e1/me"},
		{"GET", "/queue/queues/e1"}, {"GET", "/queue/queues//me"}, {"GET", "/queue/queues/e1/me/x"},
		{"GET", "/queue/metrics"}, {"GET", "/queue/healthz"}, {"GET", "/queues/e1/me"},
	} {
		code := f.do(tc[0], tc[1], "").Code
		require.Contains(t, []int{404, 400}, code, "%s %s", tc[0], tc[1])
	}
	require.Equal(t, before, f.queue.hits, "nothing reached the waiting room")
}

func TestTheQueueHasItsOwnAllowance(t *testing.T) {
	f := setup(t, func(c *gateway.Config) { c.GlobalPerMin, c.WritePerMin, c.QueuePerMin = 2, 1, 3 })
	for range 3 {
		require.Equal(t, 200, f.do("POST", "/queue/queues/e1/join", "").Code, "not held to the write limit")
	}
	w := f.do("GET", "/queue/queues/e1/me", "")
	require.Equal(t, 429, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	for range 2 {
		require.Equal(t, 200, f.do("GET", "/catalog/events", "").Code, "waiting did not use up browsing")
	}
}

func TestTheAdminRoutesReachTheWaitingRoom(t *testing.T) {
	f := setup(t, func(c *gateway.Config) { c.QueuePerMin = 0 }) // not the crowd's allowance
	for _, tc := range [][3]string{
		{"GET", "/queue/admin/queues", "/admin/queues"},
		{"GET", "/queue/admin/queues/e1", "/admin/queues/e1"},
		{"PUT", "/queue/admin/queues/e1", "/admin/queues/e1"},
		{"DELETE", "/queue/admin/queues/e1", "/admin/queues/e1"},
	} {
		require.Equal(t, 200, f.do(tc[0], tc[1], "", "Authorization", "Bearer admin").Code, "%s %s", tc[0], tc[1])
		require.Equal(t, tc[2], f.queue.last.Path)
		require.Equal(t, tc[0], f.queue.last.Method)
		require.Equal(t, "Bearer admin", f.queue.last.Header.Get("Authorization"))
	}
}

// The admission pass is booking's to check: it must arrive as sent.
func TestTheAdmissionPassReachesBooking(t *testing.T) {
	f := setup(t, nil)
	require.Equal(t, 200, f.do("GET", "/booking/shows/s1/seats", "", "X-Admission-Pass", "p.a.ss").Code)
	require.Equal(t, "p.a.ss", f.booking.last.Header.Get("X-Admission-Pass"))
}
