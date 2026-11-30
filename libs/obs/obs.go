// Package obs is the observability kit every eventX service shares: Prometheus request
// metrics (rate, errors, duration: the "RED" method) and a request id that follows a
// request across services, logs and events.
//
// It lives in one module because by now five services need it; copying it five times would
// let the copies drift apart, and a dashboard that means different things per service is
// worse than no dashboard.
package obs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_http_requests_total",
		Help: "HTTP requests handled, by service, method, route pattern and status code.",
	}, []string{"service", "method", "route", "status"})

	duration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "eventx_http_request_duration_seconds",
		Help:    "Time to answer an HTTP request.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, []string{"service", "method", "route"})

	inFlight = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "eventx_http_in_flight_requests",
		Help: "Requests being handled right now.",
	}, []string{"service"})
)

// Handler serves /metrics. It is NOT public: the gateway has no route to it, and in
// production only the metrics scraper may reach the service port.
func Handler() http.Handler { return promhttp.Handler() }

// RouteFunc names the route a request matched. It is called AFTER the request was
// served, because that is when the router knows. It must return a LOW-CARDINALITY label:
// the route pattern ("/orders/{id}"), never the raw path ("/orders/8f3c..."), or every
// distinct id would create a new time series and exhaust Prometheus' memory.
type RouteFunc func(r *http.Request) string

// ChiRoute labels by chi's matched pattern; a request no route matched becomes "unmatched",
// so scanners probing random URLs cannot create unlimited series either.
func ChiRoute(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	return "unmatched"
}

type recorder struct {
	http.ResponseWriter
	status int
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
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Middleware records request metrics and makes sure every request carries a request id.
// Install it FIRST (outermost) so it also measures requests the later middleware rejects.
func Middleware(service string) func(http.Handler) http.Handler {
	return MiddlewareWith(service, ChiRoute)
}

func MiddlewareWith(service string, route RouteFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		g := inFlight.WithLabelValues(service)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get(RequestIDHeader)
			if !ValidRequestID(id) {
				id = NewRequestID()
			}
			// Written back into the request so other middleware (chi's RequestID, the
			// access log) agree with this one on what the id is.
			r.Header.Set(RequestIDHeader, id)
			w.Header().Set(RequestIDHeader, id)
			r = r.WithContext(WithRequestID(r.Context(), id))

			g.Inc()
			defer g.Dec()
			start := time.Now()
			rec := &recorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)

			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			label := route(r)
			requests.WithLabelValues(service, r.Method, label, strconv.Itoa(status)).Inc()
			duration.WithLabelValues(service, r.Method, label).Observe(time.Since(start).Seconds())
		})
	}
}

// ---- request id ------------------------------------------------------------------

const RequestIDHeader = "X-Request-Id"

type ridKey struct{}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ridKey{}, id)
}

// RequestID returns the id of the request this context belongs to, or "" (a background job).
func RequestID(ctx context.Context) string {
	s, _ := ctx.Value(ridKey{}).(string)
	return s
}

func NewRequestID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ValidRequestID accepts only boring ids: they end up in logs, headers and event streams, so
// a caller must not be able to smuggle line breaks or giant values through them.
func ValidRequestID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
