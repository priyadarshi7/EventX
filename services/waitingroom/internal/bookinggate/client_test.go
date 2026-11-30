package bookinggate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestItSendsTheAdminsTokenAndTheRule(t *testing.T) {
	var got []string
	booking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer booking.Close()
	c, err := New(booking.URL + "/")
	require.NoError(t, err)
	event := uuid.New()

	require.NoError(t, c.Require(context.Background(), "tok", event, 4, time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC)))
	require.NoError(t, c.Lift(context.Background(), "tok", event))
	require.Equal(t, []string{
		"PUT /internal/gates/" + event.String() + ` Bearer tok {"expires_at":"2026-12-02T06:30:00Z","max_tickets":4}`,
		"DELETE /internal/gates/" + event.String() + " Bearer tok ",
	}, got)
}

func TestAnythingButSuccessIsAnError(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the token followed a redirect")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer elsewhere.Close()

	for _, status := range []int{200, 302, 307, 403, 404, 500, 503} {
		booking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", elsewhere.URL)
			w.WriteHeader(status)
		}))
		c, err := New(booking.URL)
		require.NoError(t, err)
		require.Error(t, c.Require(context.Background(), "tok", uuid.New(), 4, time.Now()), "status %d", status)
		booking.Close()
	}

	c, err := New("http://127.0.0.1:1")
	require.NoError(t, err)
	require.Error(t, c.Lift(context.Background(), "tok", uuid.New()), "nobody listening")
}

func TestTheAddressMustBeAURL(t *testing.T) {
	for _, bad := range []string{"", "booking:8082", "/booking", "ftp://x"} {
		_, err := New(bad)
		require.Error(t, err, bad)
	}
}

func TestListReadsTheGates(t *testing.T) {
	event := uuid.New()
	booking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/internal/gates" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"event_id":"` + event.String() + `","max_tickets":4,"expires_at":"2026-12-02T06:30:00Z"}]}`))
	}))
	defer booking.Close()
	c, err := New(booking.URL)
	require.NoError(t, err)
	got, err := c.List(context.Background(), "tok")
	require.NoError(t, err)
	require.Equal(t, []Gate{{EventID: event, MaxTickets: 4, ExpiresAt: time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC)}}, got)

	_, err = c.List(context.Background(), "someone else")
	require.Error(t, err, "a refusal must not read as 'nothing is closed'")
}
