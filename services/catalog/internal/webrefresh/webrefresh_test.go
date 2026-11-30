package webrefresh_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/webrefresh"
)

const secret = "a-secret-of-enough-length"

func TestSendsTheEventWithTheSecret(t *testing.T) {
	var mu sync.Mutex
	var got []string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
	}))
	defer site.Close()
	c, err := webrefresh.New(site.URL+"/hooks/catalog-changed", secret)
	require.NoError(t, err)

	id := uuid.New()
	c.EventChanged(id)
	c.Wait()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{`POST /hooks/catalog-changed Bearer ` + secret + ` {"event_id":"` + id.String() + `"}`}, got)
}

func TestDoesNotFollowRedirects(t *testing.T) {
	reached := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer elsewhere.Close()
	site := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer site.Close()
	c, err := webrefresh.New(site.URL, secret)
	require.NoError(t, err)

	c.EventChanged(uuid.New())
	c.Wait()
	assert.False(t, reached)
}

func TestAnUnreachableWebsiteIsNotAnError(t *testing.T) {
	site := httptest.NewServer(http.NotFoundHandler())
	site.Close()
	c, err := webrefresh.New(site.URL, secret)
	require.NoError(t, err)
	c.EventChanged(uuid.New()) // logs and returns
	c.Wait()
}

func TestSettingsAreChecked(t *testing.T) {
	_, err := webrefresh.New("localhost:3000/hook", secret)
	assert.Error(t, err, "no scheme")
	_, err = webrefresh.New("https://example.com/hook", "short")
	assert.Error(t, err)
}
