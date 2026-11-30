package obs_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/libs/obs"
)

func router(svc string) http.Handler {
	r := chi.NewRouter()
	r.Use(obs.Middleware(svc))
	r.Get("/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Id", obs.RequestID(r.Context()))
		_, _ = w.Write([]byte("ok"))
	})
	r.Post("/boom", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", 500) })
	return r
}

func scrape(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	obs.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	require.Equal(t, 200, w.Code)
	return w.Body.String()
}

func TestRoutesAreLabelledByPatternNotByPath(t *testing.T) {
	h := router("t1")
	for _, id := range []string{"a", "b", "c"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/orders/"+id, nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/boom", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/wp-admin/xmlrpc.php", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/another/random/probe", nil))

	out := scrape(t)
	require.Contains(t, out, `eventx_http_requests_total{method="GET",route="/orders/{id}",service="t1",status="200"} 3`,
		"three different ids are ONE series")
	require.Contains(t, out, `eventx_http_requests_total{method="POST",route="/boom",service="t1",status="500"} 1`)
	require.Contains(t, out, `eventx_http_requests_total{method="GET",route="unmatched",service="t1",status="404"} 2`,
		"scanner traffic collapses into one series instead of one per URL")
	require.NotContains(t, out, "wp-admin")
	require.Contains(t, out, `eventx_http_request_duration_seconds_bucket{method="GET",route="/orders/{id}",service="t1",le="0.005"}`)
}

func TestRequestIDIsKeptOrGenerated(t *testing.T) {
	h := router("t2")
	do := func(id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/orders/1", nil)
		if id != "" {
			r.Header.Set("X-Request-Id", id)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := do("req-abc_123")
	require.Equal(t, "req-abc_123", w.Header().Get("X-Request-Id"))
	require.Equal(t, "req-abc_123", w.Header().Get("X-Seen-Id"), "handlers see the same id through the context")

	for _, bad := range []string{"has space", "new\nline", strings.Repeat("a", 65)} {
		got := do(bad).Header().Get("X-Request-Id")
		require.NotEqual(t, bad, got)
		require.Len(t, got, 24)
	}
	require.Len(t, do("").Header().Get("X-Request-Id"), 24)
}

func TestContextWithoutAnIDIsEmpty(t *testing.T) {
	require.Empty(t, obs.RequestID(httptest.NewRequest("GET", "/", nil).Context()))
}
