package media_test

// These tests check what the client SENDS to an S3-compatible service. They do not check
// signatures: only a real service can do that.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
)

type seen struct {
	method, path string
	header       http.Header
	body         []byte
}

type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	log     []seen
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, seen{r.Method, r.URL.Path, r.Header.Clone(), body})
	switch r.Method {
	case http.MethodPut:
		f.objects[r.URL.Path] = body
	case http.MethodGet:
		data, ok := f.objects[r.URL.Path]
		if !ok {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<?xml version="1.0"?><Error><Code>NoSuchKey</Code><Message>gone</Message></Error>`))
			return
		}
		_, _ = w.Write(data)
	case http.MethodDelete:
		delete(f.objects, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}
}

func newStore(t *testing.T) (*media.S3, *fakeS3, string) {
	f := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	s, err := media.NewS3(media.Config{
		Endpoint: srv.URL + "/storage/v1/s3", Region: "ap-south-1", AccessKey: "id", SecretKey: "secret",
		UploadBucket: "up", PublicBucket: "pub", PublicURL: "https://cdn.example/pub/",
	})
	require.NoError(t, err)
	return s, f, srv.URL
}

func TestPresignUpload(t *testing.T) {
	s, f, base := newStore(t)
	up, err := s.PresignUpload(context.Background(), "events/e/i.jpg")
	require.NoError(t, err)

	u, err := url.Parse(up.URL)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(up.URL, base+"/storage/v1/s3/up/events/e/i.jpg?"), "path style, in the PRIVATE bucket: %s", up.URL)
	q := u.Query()
	assert.NotEmpty(t, q.Get("X-Amz-Signature"))
	assert.Equal(t, "600", q.Get("X-Amz-Expires"), "ten minutes")
	assert.Contains(t, q.Get("X-Amz-SignedHeaders"), "content-type", "the type is part of what was signed")
	assert.NotContains(t, strings.ToLower(up.URL), "checksum", "a browser could not supply a checksum")
	assert.Equal(t, map[string]string{"Content-Type": "image/jpeg"}, up.Headers, "everything the browser must send")
	assert.NotContains(t, up.URL, "secret")
	assert.Empty(t, f.log, "signing talks to nobody")
}

func TestPublishReadAndDelete(t *testing.T) {
	s, f, _ := newStore(t)
	ctx := context.Background()

	addr, err := s.Publish(ctx, "events/e/i.jpg", []byte("picture"))
	require.NoError(t, err)
	assert.Equal(t, "https://cdn.example/pub/events/e/i.jpg", addr)
	put := f.log[0]
	assert.Equal(t, "/storage/v1/s3/pub/events/e/i.jpg", put.path)
	assert.Equal(t, "picture", string(put.body), "the body is the file itself, not a chunked encoding of it")
	assert.Equal(t, "image/jpeg", put.header.Get("Content-Type"))
	assert.Equal(t, "public, max-age=86400, immutable", put.header.Get("Cache-Control"), "a deleted picture lasts a day at most in caches")
	for name := range put.header {
		assert.NotContains(t, strings.ToLower(name), "checksum", "Supabase does not implement these")
	}

	_, err = s.ReadPrivate(ctx, "events/e/i.jpg", 100)
	require.ErrorIs(t, err, media.ErrNotFound, "publishing writes nothing private")

	require.NoError(t, s.WritePrivate(ctx, "events/e/i.jpg", []byte("0123456789")))
	assert.Equal(t, "0123456789", string(f.objects["/storage/v1/s3/up/events/e/i.jpg"]), "in the PRIVATE bucket")
	data, err := s.ReadPrivate(ctx, "events/e/i.jpg", 10)
	require.NoError(t, err)
	assert.Equal(t, "0123456789", string(data))
	_, err = s.ReadPrivate(ctx, "events/e/i.jpg", 9)
	require.ErrorIs(t, err, media.ErrTooLarge)

	require.NoError(t, s.DeletePrivate(ctx, "events/e/i.jpg"))
	require.NoError(t, s.Unpublish(ctx, "events/e/i.jpg"))
	require.NoError(t, s.Unpublish(ctx, "events/e/i.jpg"), "deleting twice is fine")
	assert.Empty(t, f.objects)
}

func TestPrivateLink(t *testing.T) {
	s, f, base := newStore(t)
	link, err := s.PrivateLink(context.Background(), "checked/events/e/i.jpg")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(link, base+"/storage/v1/s3/up/checked/events/e/i.jpg?"), link)
	u, err := url.Parse(link)
	require.NoError(t, err)
	assert.NotEmpty(t, u.Query().Get("X-Amz-Signature"))
	assert.Equal(t, "900", u.Query().Get("X-Amz-Expires"), "fifteen minutes")
	assert.Equal(t, "host", u.Query().Get("X-Amz-SignedHeaders"), "an <img> tag sends no special headers")
	assert.Empty(t, f.log, "signing talks to nobody")
}

func TestConfigIsChecked(t *testing.T) {
	good := media.Config{Endpoint: "https://x.example/s3", Region: "r", AccessKey: "a", SecretKey: "s",
		UploadBucket: "up", PublicBucket: "pub", PublicURL: "https://x.example/public/pub"}
	_, err := media.NewS3(good)
	require.NoError(t, err)

	for name, spoil := range map[string]func(*media.Config){
		"missing secret":   func(c *media.Config) { c.SecretKey = "" },
		"one bucket":       func(c *media.Config) { c.PublicBucket = c.UploadBucket },
		"not an address":   func(c *media.Config) { c.Endpoint = "x.example" },
		"missing read URL": func(c *media.Config) { c.PublicURL = "" },
	} {
		c := good
		spoil(&c)
		_, err := media.NewS3(c)
		assert.Error(t, err, name)
	}
}
