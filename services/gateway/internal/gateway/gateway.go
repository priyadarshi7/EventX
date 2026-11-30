// Package gateway is the single front door: it decides which backend a public path goes
// to, refuses what must never be public, limits abusers, and tells the backends who the
// caller really is.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/gateway/internal/clientip"
	"github.com/priyadarshi7/eventx/services/gateway/internal/limiter"
)

type Config struct {
	Auth, Catalog, Booking, Payment string // upstream base URLs
	Queue                           string // the waiting room
	Trusted                         []netip.Prefix
	Limiter                         limiter.Limiter

	GlobalPerMin  int   // every request, per client
	WritePerMin   int   // POST/PUT/PATCH/DELETE, per client (on top of the global limit)
	WebhookPerMin int   // payment-provider callbacks, per source
	QueuePerMin   int   // waiting room requests, per client; separate from the two above
	MaxBody       int64 // bytes

	Transport http.RoundTripper // nil = a tuned default; tests inject their own
}

type upstream struct {
	name string
	url  *url.URL
}

type gw struct {
	cfg                             Config
	auth, catalog, booking, payment upstream
	queue                           upstream
	proxy                           *httputil.ReverseProxy
}

func New(c Config) (http.Handler, error) {
	parse := func(name, raw string) (upstream, error) {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return upstream{}, errors.New(name + " upstream URL is invalid: " + raw)
		}
		return upstream{name, u}, nil
	}
	g := &gw{cfg: c}
	var err error
	for _, s := range []struct {
		dst  *upstream
		name string
		raw  string
	}{{&g.auth, "auth", c.Auth}, {&g.catalog, "catalog", c.Catalog}, {&g.booking, "booking", c.Booking}, {&g.payment, "payment", c.Payment}, {&g.queue, "waitingroom", c.Queue}} {
		if *s.dst, err = parse(s.name, s.raw); err != nil {
			return nil, err
		}
	}
	if c.Transport == nil {
		c.Transport = &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ResponseHeaderTimeout: 15 * time.Second, // a hung backend must not hold a connection forever
			MaxIdleConnsPerHost:   100,
			IdleConnTimeout:       90 * time.Second,
		}
	}
	g.proxy = &httputil.ReverseProxy{
		Rewrite:        g.rewrite,
		Transport:      c.Transport,
		ErrorHandler:   g.proxyError,
		FlushInterval:  -1,
		ModifyResponse: func(r *http.Response) error { r.Header.Del("Server"); return nil },
	}
	return g.chain(), nil
}

// ---- routing ------------------------------------------------------------------

type target struct {
	up     upstream
	path   string
	class  string // "api", "webhook" or "queue": picks the rate limit
	public string // the route label for logs
}

// route maps a PUBLIC path to a backend path, or reports that it is not public.
// Anything not listed here does not exist as far as the internet is concerned.
func (g *gw) route(method, p string) (target, bool) {
	switch {
	case p == "/webhooks/razorpay":
		if method != http.MethodPost {
			return target{}, false
		}
		return target{g.payment, p, "webhook", "webhook"}, true
	case strings.HasPrefix(p, "/auth/"):
		return target{g.auth, p, "api", "auth"}, true
	case strings.HasPrefix(p, "/catalog/"):
		return stripped(g.catalog, p, "/catalog")
	case strings.HasPrefix(p, "/booking/"):
		return stripped(g.booking, p, "/booking")
	case p == "/payment/payments" || strings.HasPrefix(p, "/payment/payments/"):
		// Only the customer routes. The payment service also has /webhooks and health.
		return target{g.payment, strings.TrimPrefix(p, "/payment"), "api", "payment"}, true
	case p == "/queue/admin/queues" || strings.HasPrefix(p, "/queue/admin/queues/"):
		// The admin screen. The waiting room itself demands an admin's token; these count against
		// the ordinary limits, not the crowd's allowance.
		event := strings.TrimPrefix(strings.TrimPrefix(p, "/queue/admin/queues"), "/")
		one := event != "" && !strings.Contains(event, "/")
		list := p == "/queue/admin/queues"
		if !(list && method == http.MethodGet || one && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)) {
			return target{}, false
		}
		return target{g.queue, strings.TrimPrefix(p, "/queue"), "api", "waitingroom"}, true
	case strings.HasPrefix(p, "/queue/queues/"):
		// Only the buyer's two routes.
		event, action, _ := strings.Cut(strings.TrimPrefix(p, "/queue/queues/"), "/")
		if event == "" || !(method == http.MethodPost && action == "join" || method == http.MethodGet && action == "me") {
			return target{}, false
		}
		return target{g.queue, strings.TrimPrefix(p, "/queue"), "queue", "waitingroom"}, true
	}
	return target{}, false
}

func stripped(up upstream, p, prefix string) (target, bool) {
	rest := strings.TrimPrefix(p, prefix)
	// Service-to-service and operational routes exist on every backend. They are protected
	// there too, but a second lock costs nothing: they are simply not reachable from here.
	for _, blocked := range []string{"/internal", "/healthz", "/readyz", "/metrics", "/debug"} {
		if rest == blocked || strings.HasPrefix(rest, blocked+"/") {
			return target{}, false
		}
	}
	return target{up, rest, "api", up.name}, true
}

type ctxKey int

const (
	keyTarget ctxKey = iota
	keyIP
)

func (g *gw) rewrite(pr *httputil.ProxyRequest) {
	t := pr.In.Context().Value(keyTarget).(target)
	ip := pr.In.Context().Value(keyIP).(string)
	pr.SetURL(t.up.url)
	pr.Out.URL.Path = t.path
	pr.Out.URL.RawPath = ""
	pr.Out.Host = t.up.url.Host

	// Rewrite starts from a copy with the Forwarded headers already removed; we then set
	// the ones backends may rely on. Anything the client sent is gone, by construction.
	h := pr.Out.Header
	h.Del("X-Internal-Token") // only OUR services may speak with it, never a caller
	h.Del("X-Client-IP")
	h.Del("X-Real-IP")
	h.Set("X-Forwarded-For", ip)
	h.Set("X-Forwarded-Host", pr.In.Host)
	h.Set("X-Request-Id", obs.RequestID(pr.In.Context()))
}

func (g *gw) proxyError(w http.ResponseWriter, r *http.Request, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large")
	case errors.Is(err, context.Canceled):
		w.WriteHeader(499) // the caller went away; nobody is listening for the body
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		slog.Error("upstream timeout", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusGatewayTimeout, "upstream_timeout", "the service took too long to answer")
	default:
		slog.Error("upstream unavailable", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusBadGateway, "upstream_unavailable", "the service is unavailable")
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// ---- middleware chain -----------------------------------------------------------

type labelKey struct{}

func withLabelHolder(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var label string
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), labelKey{}, &label)))
	})
}

func setRouteLabel(r *http.Request, label string) {
	if p, ok := r.Context().Value(labelKey{}).(*string); ok {
		*p = label
	}
}

func (g *gw) chain() http.Handler {
	var h http.Handler = http.HandlerFunc(g.serve)
	h = g.accessLog(h)
	// Metrics + request id. The route label is only known once routing has happened inside
	// serve, so serve writes it into a holder that this wrapper reads afterwards.
	h = obs.MiddlewareWith("gateway", func(r *http.Request) string {
		if p, ok := r.Context().Value(labelKey{}).(*string); ok && *p != "" {
			return *p
		}
		return "unmatched"
	})(h)
	h = withLabelHolder(h)
	h = recoverer(h)
	return h
}

func (g *gw) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz", "/readyz":
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if !safePath(r) {
		writeError(w, http.StatusBadRequest, "bad_path", "invalid request path")
		return
	}
	t, ok := g.route(r.Method, r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
		return
	}
	setLabel(w, t.public)
	setRouteLabel(r, t.public)

	ip := clientip.Resolve(r, g.cfg.Trusted)
	key := clientip.RateKey(ip)
	if !g.allow(w, r, t, key) {
		return
	}

	if r.ContentLength > g.cfg.MaxBody {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large")
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, g.cfg.MaxBody) // also covers chunked bodies with no length
	}
	ctx := context.WithValue(context.WithValue(r.Context(), keyTarget, t), keyIP, ip)
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (g *gw) allow(w http.ResponseWriter, r *http.Request, t target, key string) bool {
	check := func(name string, limit int) bool {
		ok, retry, err := g.cfg.Limiter.Allow(r.Context(), "gw:"+name+":"+key, limit, time.Minute)
		if err != nil {
			return true // the Fallback limiter never errors; a custom one that does is not a reason to refuse customers
		}
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int((retry+time.Second-1)/time.Second))))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests, slow down")
		}
		return ok
	}
	if t.class == "webhook" {
		return check("webhook", g.cfg.WebhookPerMin)
	}
	if t.class == "queue" {
		// A waiting page asks again and again, and a whole office or mobile network can share one
		// address. Its own allowance: waiting must not use up the budget for buying, or the reverse.
		return check("queue", g.cfg.QueuePerMin)
	}
	if !check("all", g.cfg.GlobalPerMin) {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return check("write", g.cfg.WritePerMin)
}

// safePath refuses paths that could be read differently by us and by a backend. Doing the
// check once, at the edge, means no backend ever sees an ambiguous path.
func safePath(r *http.Request) bool {
	p := r.URL.Path
	if p == "" || p[0] != '/' || strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return false
	}
	if c := path.Clean(p); c != p && c+"/" != p {
		return false // "..", "//", "/./"
	}
	raw := strings.ToLower(r.URL.EscapedPath())
	return !strings.Contains(raw, "%2f") && !strings.Contains(raw, "%5c") && !strings.Contains(raw, "%00") && !strings.Contains(raw, "%2e")
}

type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
	label  string
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter } // keeps Flush working for streaming

func setLabel(w http.ResponseWriter, label string) {
	if r, ok := w.(*recorder); ok {
		r.label = label
	}
}

func (g *gw) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			return
		}
		slog.Info("request",
			"request_id", obs.RequestID(r.Context()),
			"method", r.Method,
			"path", r.URL.Path, // never the query string: it can carry codes and tokens
			"route", rec.label,
			"status", rec.status,
			"bytes", rec.bytes,
			"duration_ms", time.Since(start).Milliseconds(),
			"client_ip", clientip.Resolve(r, g.cfg.Trusted),
		)
	})
}

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil && v != http.ErrAbortHandler {
				slog.Error("panic in gateway", "panic", v, "path", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
