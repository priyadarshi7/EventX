package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
)

// memStore is object storage in memory: private and published files kept apart, as in S3.
type memStore struct {
	mu        sync.Mutex
	private   map[string][]byte
	published map[string][]byte
	broken    bool // publishing fails, as when storage is unreachable
}

func newMemStore() *memStore {
	return &memStore{private: map[string][]byte{}, published: map[string][]byte{}}
}

func (m *memStore) PresignUpload(_ context.Context, name string) (media.Upload, error) {
	return media.Upload{URL: "https://up.example/" + name, Headers: map[string]string{"Content-Type": media.ContentType}}, nil
}

func (m *memStore) ReadPrivate(_ context.Context, name string, limit int64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.private[name]
	if !ok {
		return nil, media.ErrNotFound
	}
	if int64(len(data)) > limit {
		return nil, media.ErrTooLarge
	}
	return data, nil
}

func (m *memStore) WritePrivate(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.private[name] = bytes.Clone(data)
	return nil
}

func (m *memStore) PrivateLink(_ context.Context, name string) (string, error) {
	return "https://private.example/" + name + "?signature=x", nil
}

func (m *memStore) DeletePrivate(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.private, name)
	return nil
}

func (m *memStore) Publish(_ context.Context, name string, data []byte) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return "", errors.New("storage is down")
	}
	m.published[name] = bytes.Clone(data)
	return "https://cdn.example/" + name, nil
}

func (m *memStore) Unpublish(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.published, name)
	return nil
}

// put is the browser using an upload link.
func (m *memStore) put(url string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.private[strings.TrimPrefix(url, "https://up.example/")] = data
}

func (m *memStore) counts() (private, published int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.private), len(m.published)
}

// at is what a visitor gets from a published address.
func (m *memStore) at(t *testing.T, address *string) []byte {
	t.Helper()
	require.NotNil(t, address)
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.published[strings.TrimPrefix(*address, "https://cdn.example/")]
	require.True(t, ok, "nothing published at %s", *address)
	return data
}

func (m *memStore) setBroken(b bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.broken = b
}

func jpegOf(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	require.NoError(t, jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil))
	return b.Bytes()
}

func pngOf(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))))
	return b.Bytes()
}

type picture struct {
	ID         uuid.UUID `json:"id"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	Review     string    `json:"review"`
	URL        *string   `json:"url"`
	EventTitle string    `json:"event_title"`
}

type reserved struct {
	Image   picture                 `json:"image"`
	Uploads map[string]media.Upload `json:"uploads"`
}

type gallery struct {
	*world
	files *memStore
}

func newGallery(t *testing.T, opts ...httpapi.Option) *gallery {
	w := newWorld(t)
	files := newMemStore()
	k := newKeys(t)
	hour := time.Now().Add(time.Hour)
	w.admin = k.token(t, uuid.New(), "admin", hour)
	w.pia = k.token(t, w.piaID, "partner", hour)
	w.raj = k.token(t, w.rajID, "partner", hour)
	w.srv.Close()
	w.srv = httptest.NewServer(httpapi.NewRouter(db.New(testDB(t)), k.auth(t), append(opts, httpapi.WithMedia(files))...))
	t.Cleanup(w.srv.Close)
	return &gallery{w, files}
}

func (g *gallery) event(tok string) db.Event {
	var e db.Event
	g.create("/events/", `{"title":"Arena Night `+uuid.NewString()[:8]+`","category":"concert","language":"English","duration_minutes":90}`, tok, &e)
	return e
}

func (g *gallery) reserve(event uuid.UUID, kind, tok string) reserved {
	g.t.Helper()
	var r reserved
	g.create("/events/"+event.String()+"/images", `{"kind":"`+kind+`"}`, tok, &r)
	return r
}

func (g *gallery) completePath(event uuid.UUID, img uuid.UUID) string {
	return "/events/" + event.String() + "/images/" + img.String() + "/complete"
}

// upload does what the browser does: reserve, send both files, say so.
func (g *gallery) upload(event uuid.UUID, kind, tok string) picture {
	g.t.Helper()
	r := g.reserve(event, kind, tok)
	g.files.put(r.Uploads["full"].URL, jpegOf(g.t, 900, 1100))
	g.files.put(r.Uploads["thumb"].URL, jpegOf(g.t, 300, 360))
	code, body := g.call("POST", g.completePath(event, r.Image.ID), "", tok)
	require.Equal(g.t, 200, code, string(body))
	var p picture
	require.NoError(g.t, json.Unmarshal(body, &p))
	return p
}

func (g *gallery) list(path, tok string) []picture {
	g.t.Helper()
	code, body := g.call("GET", path, "", tok)
	require.Equal(g.t, 200, code, string(body))
	var out struct {
		Items []picture `json:"items"`
	}
	require.NoError(g.t, json.Unmarshal(body, &out))
	return out.Items
}

func (g *gallery) public(event uuid.UUID) []picture {
	return g.list("/events/"+event.String()+"/images", "")
}

func (g *gallery) poster(event uuid.UUID, tok string) *string {
	g.t.Helper()
	code, body := g.call("GET", "/events/mine", "", tok)
	require.Equal(g.t, 200, code)
	var out struct {
		Items []db.Event `json:"items"`
	}
	require.NoError(g.t, json.Unmarshal(body, &out))
	for _, e := range out.Items {
		if e.ID == event {
			return e.PosterUrl
		}
	}
	g.t.Fatalf("event %s not listed", event)
	return nil
}

func TestImages_PartnerPicturesWaitForReview(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)

	poster := g.upload(ev.ID, "poster", g.raj)
	banner := g.upload(ev.ID, "banner", g.raj)
	assert.Equal(t, "ready", poster.State)
	assert.Equal(t, "pending", poster.Review)
	assert.Nil(t, g.poster(ev.ID, g.raj), "an unreviewed poster is not the event's poster")
	private, published := g.files.counts()
	assert.Zero(t, published, "nothing unapproved is stored where the public can read it")
	assert.Equal(t, 4, private, "two checked copies of two files; the uploads are gone")
	for _, p := range g.list("/events/"+ev.ID.String()+"/images/mine", g.raj) {
		require.NotNil(t, p.URL)
		assert.True(t, strings.HasPrefix(*p.URL, "https://private.example/checked/"), "the owner gets a signed link: %s", *p.URL)
	}
	assert.Empty(t, g.public(ev.ID))
	assert.Empty(t, g.list("/admin/reviews/images", g.admin), "pictures of an unreviewed event are decided with it")

	// The admin approves the event having seen only the poster.
	body := `{"approve":true,"image_ids":["` + poster.ID.String() + `"]}`
	require.Equal(t, 200, g.status("POST", "/admin/reviews/events/"+ev.ID.String(), body, g.admin))

	shown := g.public(ev.ID)
	require.Len(t, shown, 1, "the banner was not shown to the admin, so it is not published")
	assert.Equal(t, poster.ID, shown[0].ID)
	g.files.at(t, shown[0].URL)
	private, published = g.files.counts()
	assert.Equal(t, 2, published, "the approved poster and its small copy")
	assert.Equal(t, 2, private, "only the banner is still private")
	require.NotNil(t, g.poster(ev.ID, g.raj))
	assert.Equal(t, *shown[0].URL, *g.poster(ev.ID, g.raj))
	code, evBody := g.call("GET", "/events/"+ev.ID.String(), "", "")
	require.Equal(t, 200, code)
	assert.Contains(t, string(evBody), *shown[0].URL, "public event carries the poster")

	// The banner is now in the picture queue.
	queue := g.list("/admin/reviews/images", g.admin)
	require.Len(t, queue, 1)
	assert.Equal(t, banner.ID, queue[0].ID)
	assert.NotEmpty(t, queue[0].EventTitle)
	require.NotNil(t, queue[0].URL, "the admin can look at it")
	assert.Contains(t, *queue[0].URL, "https://private.example/")
	path := "/admin/reviews/images/" + banner.ID.String()
	assert.Equal(t, 403, g.status("POST", path, `{"approve":true}`, g.raj), "partners cannot approve their own")
	assert.Equal(t, 422, g.status("POST", path, `{"approve":false}`, g.admin), "a rejection says why")
	assert.Equal(t, 200, g.status("POST", path, `{"approve":true}`, g.admin))
	assert.Equal(t, 409, g.status("POST", path, `{"approve":true}`, g.admin), "already decided")
	assert.Len(t, g.public(ev.ID), 2)

	// A new picture on a live event waits again.
	late := g.upload(ev.ID, "gallery", g.raj)
	assert.Equal(t, "pending", late.Review)
	assert.Len(t, g.public(ev.ID), 2)
	assert.Equal(t, 200, g.status("POST", "/admin/reviews/images/"+late.ID.String(), `{"approve":false,"note":"blurry"}`, g.admin))
	assert.Len(t, g.public(ev.ID), 2, "rejected pictures are never public")
	private, published = g.files.counts()
	assert.Equal(t, 4, published, "nor stored in public")
	assert.Equal(t, 2, private)
	mine := g.list("/events/"+ev.ID.String()+"/images/mine", g.raj)
	require.Len(t, mine, 3, "the owner still sees the rejected one")
	for _, p := range mine {
		if p.ID == late.ID {
			require.NotNil(t, p.URL)
			assert.Contains(t, *p.URL, "https://private.example/")
		}
	}
	assert.Equal(t, 204, g.status("DELETE", "/events/"+ev.ID.String()+"/images/"+late.ID.String(), "", g.raj))
	private, _ = g.files.counts()
	assert.Zero(t, private, "deleting removes the private copy")
}

func TestImages_ReplacingAndDeletingThePoster(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.admin) // an admin's event and pictures need no review

	first := g.upload(ev.ID, "poster", g.admin)
	assert.Equal(t, "approved", first.Review)
	require.NotNil(t, g.poster(ev.ID, g.admin))
	assert.Equal(t, *first.URL, *g.poster(ev.ID, g.admin))

	second := g.upload(ev.ID, "poster", g.admin)
	assert.Equal(t, *second.URL, *g.poster(ev.ID, g.admin), "the newest approved poster wins")

	assert.Equal(t, 204, g.status("DELETE", "/events/"+ev.ID.String()+"/images/"+second.ID.String(), "", g.admin))
	assert.Equal(t, *first.URL, *g.poster(ev.ID, g.admin), "falls back to the previous one")
	assert.Equal(t, 204, g.status("DELETE", "/events/"+ev.ID.String()+"/images/"+first.ID.String(), "", g.admin))
	assert.Nil(t, g.poster(ev.ID, g.admin))
	uploads, published := g.files.counts()
	assert.Zero(t, uploads)
	assert.Zero(t, published, "deleting removes the files")
}

func TestImages_OldLinkedPosterSurvivesOtherPictures(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.admin)
	_, err := testPool(t).Exec(context.Background(), "UPDATE events SET poster_url = 'https://old.example/p.jpg' WHERE id = $1", ev.ID)
	require.NoError(t, err)

	g.upload(ev.ID, "gallery", g.admin)
	require.NotNil(t, g.poster(ev.ID, g.admin))
	assert.Equal(t, "https://old.example/p.jpg", *g.poster(ev.ID, g.admin))
}

func TestImages_OnlyTheOwner(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)
	r := g.reserve(ev.ID, "poster", g.raj)
	base := "/events/" + ev.ID.String() + "/images"

	assert.Equal(t, 401, g.status("POST", base, `{"kind":"poster"}`, ""))
	assert.Equal(t, 404, g.status("POST", base, `{"kind":"poster"}`, g.pia))
	assert.Equal(t, 404, g.status("GET", base+"/mine", "", g.pia))
	assert.Equal(t, 404, g.status("POST", g.completePath(ev.ID, r.Image.ID), "", g.pia))
	assert.Equal(t, 404, g.status("DELETE", base+"/"+r.Image.ID.String(), "", g.pia))

	// Pia cannot reach Raj's picture through an event of her own either.
	own := g.event(g.pia)
	assert.Equal(t, 404, g.status("DELETE", "/events/"+own.ID.String()+"/images/"+r.Image.ID.String(), "", g.pia))
	assert.Equal(t, 422, g.status("POST", base, `{"kind":"wallpaper"}`, g.raj))
}

func TestImages_NothingTheBrowserSaysIsBelieved(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)
	good := jpegOf(t, 900, 1100)
	thumb := jpegOf(t, 300, 360)

	r := g.reserve(ev.ID, "poster", g.raj)
	code, body := g.call("POST", g.completePath(ev.ID, r.Image.ID), "", g.raj)
	assert.Equal(t, 409, code, "nothing was uploaded")
	assert.Contains(t, string(body), "not_uploaded")
	g.files.put(r.Uploads["full"].URL, good)
	assert.Equal(t, 409, g.status("POST", g.completePath(ev.ID, r.Image.ID), "", g.raj), "the small copy is missing")
	assert.Equal(t, 204, g.status("DELETE", "/events/"+ev.ID.String()+"/images/"+r.Image.ID.String(), "", g.raj))

	for name, files := range map[string][2][]byte{
		"not a picture":    {[]byte("<script>alert(1)</script>"), thumb},
		"a PNG":            {pngOf(t, 900, 1100), thumb},
		"too small":        {jpegOf(t, 200, 200), thumb},
		"too wide":         {jpegOf(t, 2500, 600), thumb},
		"too many bytes":   {append(bytes.Clone(good), make([]byte, 3<<20)...), thumb},
		"oversized thumb":  {good, jpegOf(t, 900, 1100)},
		"thumb not a jpeg": {good, []byte("no")},
	} {
		r := g.reserve(ev.ID, "poster", g.raj)
		g.files.put(r.Uploads["full"].URL, files[0])
		g.files.put(r.Uploads["thumb"].URL, files[1])
		code, body := g.call("POST", g.completePath(ev.ID, r.Image.ID), "", g.raj)
		assert.Equal(t, 422, code, name+": "+string(body))
		uploads, published := g.files.counts()
		assert.Zero(t, uploads, name+": the refused files are removed")
		assert.Zero(t, published, name+": and never published")
		assert.Empty(t, g.list("/events/"+ev.ID.String()+"/images/mine", g.raj), name+": the place is free again")
	}
}

func TestImages_CheckedPictureCannotBeSwapped(t *testing.T) {
	g := newGallery(t)
	for name, tok := range map[string]string{"an admin's, published at once": g.admin, "a partner's, approved later": g.raj} {
		ev := g.event(tok)
		r := g.reserve(ev.ID, "poster", tok)
		original := jpegOf(t, 900, 1100)
		g.files.put(r.Uploads["full"].URL, original)
		g.files.put(r.Uploads["thumb"].URL, jpegOf(t, 300, 360))
		require.Equal(t, 200, g.status("POST", g.completePath(ev.ID, r.Image.ID), "", tok), name)

		// The upload link still works for a few minutes: use it again, then "complete" again.
		g.files.put(r.Uploads["full"].URL, jpegOf(t, 1000, 1200))
		require.Equal(t, 200, g.status("POST", g.completePath(ev.ID, r.Image.ID), "", tok), name)
		if tok == g.raj {
			require.Equal(t, 200, g.status("POST", "/admin/reviews/events/"+ev.ID.String(),
				`{"approve":true,"image_ids":["`+r.Image.ID.String()+`"]}`, g.admin))
		}

		shown := g.public(ev.ID)
		require.Len(t, shown, 1, name)
		assert.Equal(t, original, g.files.at(t, shown[0].URL), name)
	}
}

func TestImages_CameraDataIsRemoved(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.admin)
	r := g.reserve(ev.ID, "poster", g.admin)
	// An EXIF segment, as a camera writes it, straight after the start of the picture.
	exif := []byte("Exif\x00\x00SECRET-gps-position")
	withExif := func(data []byte) []byte {
		out := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
		return append(out, data[2:]...)
	}
	g.files.put(r.Uploads["full"].URL, withExif(jpegOf(t, 900, 1100)))
	g.files.put(r.Uploads["thumb"].URL, withExif(jpegOf(t, 300, 360)))
	require.Equal(t, 200, g.status("POST", g.completePath(ev.ID, r.Image.ID), "", g.admin))

	_, published := g.files.counts()
	require.Equal(t, 2, published)
	g.files.mu.Lock()
	defer g.files.mu.Unlock()
	for name, data := range g.files.published {
		assert.NotContains(t, string(data), "SECRET", name)
		_, err := jpeg.Decode(bytes.NewReader(data))
		assert.NoError(t, err, name)
	}
}

func TestImages_StorageFailureLeavesThePicturePending(t *testing.T) {
	g := newGallery(t)
	live := g.event(g.raj)
	require.Equal(t, 200, g.status("POST", "/admin/reviews/events/"+live.ID.String(), `{"approve":true}`, g.admin))
	p := g.upload(live.ID, "poster", g.raj)
	path := "/admin/reviews/images/" + p.ID.String()

	g.files.setBroken(true)
	code, body := g.call("POST", path, `{"approve":true}`, g.admin)
	assert.Equal(t, 502, code, string(body))
	assert.Contains(t, string(body), "storage_unavailable")
	assert.Empty(t, g.public(live.ID))
	require.Len(t, g.list("/admin/reviews/images", g.admin), 1, "still waiting")

	// Approving an event while storage is down approves the event; its picture waits.
	second := g.event(g.raj)
	q := g.upload(second.ID, "poster", g.raj)
	require.Equal(t, 200, g.status("POST", "/admin/reviews/events/"+second.ID.String(),
		`{"approve":true,"image_ids":["`+q.ID.String()+`"]}`, g.admin))
	assert.Empty(t, g.public(second.ID))
	assert.Len(t, g.list("/admin/reviews/images", g.admin), 2)

	g.files.setBroken(false)
	assert.Equal(t, 200, g.status("POST", path, `{"approve":true}`, g.admin), "trying again works")
	assert.Len(t, g.public(live.ID), 1)
}

func TestImages_ApprovingAtOnceMakesOneCopy(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)
	require.Equal(t, 200, g.status("POST", "/admin/reviews/events/"+ev.ID.String(), `{"approve":true}`, g.admin))
	p := g.upload(ev.ID, "poster", g.raj)

	codes := make(chan int, 10)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := g.call("POST", "/admin/reviews/images/"+p.ID.String(), `{"approve":true}`, g.admin)
			codes <- code
		}()
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	assert.Equal(t, map[int]int{200: 1, 409: 9}, got)
	private, published := g.files.counts()
	assert.Equal(t, 2, published, "the losers removed their copies")
	assert.Zero(t, private)
	shown := g.public(ev.ID)
	require.Len(t, shown, 1)
	g.files.at(t, shown[0].URL) // the one that is recorded still exists
}

func TestImages_PartnerStorageAllowance(t *testing.T) {
	const room = 4
	g := newGallery(t, httpapi.WithStorageLimit(room*httpapi.MaxPictureBytes))
	events := []db.Event{g.event(g.raj), g.event(g.raj), g.event(g.raj)}
	gallery := func(e db.Event) string { return "/events/" + e.ID.String() + "/images" }
	body := `{"kind":"gallery"}`

	// 30 uploads at once, spread over the partner's events: only as many as fit.
	type taken struct {
		event db.Event
		image uuid.UUID
	}
	codes := make(chan int, 30)
	got := make(chan taken, 30)
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e := events[i%len(events)]
			code, raw := g.call("POST", gallery(e), body, g.raj)
			codes <- code
			var r reserved
			if code == 201 && json.Unmarshal(raw, &r) == nil {
				got <- taken{e, r.Image.ID}
			}
		}()
	}
	wg.Wait()
	close(codes)
	count := map[int]int{}
	for c := range codes {
		count[c]++
	}
	require.Equal(t, map[int]int{201: room, 409: 30 - room}, count)
	code, raw := g.call("POST", gallery(events[0]), body, g.raj)
	assert.Equal(t, 409, code)
	assert.Contains(t, string(raw), "storage_limit")

	other := g.event(g.pia)
	assert.Equal(t, 201, g.status("POST", gallery(other), body, g.pia), "each partner has their own allowance")

	// Deleting frees room.
	first := <-got
	require.Equal(t, 204, g.status("DELETE", gallery(first.event)+"/"+first.image.String(), "", g.raj))
	assert.Equal(t, 201, g.status("POST", gallery(events[0]), body, g.raj))
	assert.Equal(t, 409, g.status("POST", gallery(events[0]), body, g.raj))

	// The admin is not limited.
	assert.Equal(t, 201, g.status("POST", gallery(events[0]), body, g.admin))

	// Abandoned uploads stop counting, whichever of the partner's events they were for.
	_, err := testPool(t).Exec(context.Background(),
		"UPDATE event_images SET created_at = now() - interval '2 hours' WHERE event_id = ANY($1)",
		[]uuid.UUID{events[0].ID, events[1].ID, events[2].ID})
	require.NoError(t, err)
	fresh := g.event(g.raj)
	assert.Equal(t, 201, g.status("POST", gallery(fresh), body, g.raj))
}

func TestImages_FinishedPicturesCountAtTheirRealSize(t *testing.T) {
	g := newGallery(t, httpapi.WithStorageLimit(2*httpapi.MaxPictureBytes))
	ev := g.event(g.raj)
	base := "/events/" + ev.ID.String() + "/images"
	g.upload(ev.ID, "gallery", g.raj) // a few kilobytes once finished, not a whole picture's worth
	assert.Equal(t, 201, g.status("POST", base, `{"kind":"gallery"}`, g.raj))
	assert.Equal(t, 409, g.status("POST", base, `{"kind":"gallery"}`, g.raj),
		"one finished plus one in flight leaves less than a whole picture")
}

func TestImages_LimitHoldsUnderConcurrency(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)

	codes := make(chan int, 30)
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := g.call("POST", "/events/"+ev.ID.String()+"/images", `{"kind":"gallery"}`, g.raj)
			codes <- code
		}()
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	assert.Equal(t, map[int]int{201: 8, 409: 22}, got)
}

func TestImages_AbandonedUploadsFreeTheirPlace(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)
	base := "/events/" + ev.ID.String() + "/images"
	first := g.reserve(ev.ID, "poster", g.raj)
	g.reserve(ev.ID, "poster", g.raj)
	require.Equal(t, 409, g.status("POST", base, `{"kind":"poster"}`, g.raj))

	g.files.put(first.Uploads["full"].URL, jpegOf(t, 900, 1100))
	_, err := testPool(t).Exec(context.Background(), "UPDATE event_images SET created_at = now() - interval '2 hours' WHERE id = $1", first.Image.ID)
	require.NoError(t, err)

	assert.Equal(t, 201, g.status("POST", base, `{"kind":"poster"}`, g.raj))
	uploads, _ := g.files.counts()
	assert.Zero(t, uploads, "the abandoned file is removed too")
}

func TestImages_DeletingTheEventRemovesFiles(t *testing.T) {
	g := newGallery(t)
	ev := g.event(g.raj)
	g.upload(ev.ID, "poster", g.raj)
	g.upload(ev.ID, "gallery", g.admin) // published at once

	assert.Equal(t, 404, g.status("DELETE", "/events/"+ev.ID.String(), "", g.pia), "someone else's")
	private, published := g.files.counts()
	assert.Equal(t, 2, private, "a refused deletion removes nothing")
	assert.Equal(t, 2, published)
	assert.Equal(t, 204, g.status("DELETE", "/events/"+ev.ID.String(), "", g.raj))
	private, published = g.files.counts()
	assert.Zero(t, private)
	assert.Zero(t, published)
}

// announced records the events the website would be told about.
type announced struct {
	mu     sync.Mutex
	events []uuid.UUID
}

func (a *announced) EventChanged(id uuid.UUID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, id)
}

// take returns what was announced since the last call.
func (a *announced) take() []uuid.UUID {
	a.mu.Lock()
	defer a.mu.Unlock()
	got := a.events
	a.events = nil
	return got
}

func TestImages_WebsiteIsToldOnlyOfPublicChanges(t *testing.T) {
	site := &announced{}
	g := newGallery(t, httpapi.WithRefresher(site))
	ev := g.event(g.raj)
	one := []uuid.UUID{ev.ID}
	images := "/events/" + ev.ID.String() + "/images/"

	poster := g.upload(ev.ID, "poster", g.raj)
	assert.Empty(t, site.take(), "an unreviewed picture changes nothing the public sees")

	require.Equal(t, 200, g.status("POST", "/admin/reviews/events/"+ev.ID.String(),
		`{"approve":true,"image_ids":["`+poster.ID.String()+`"]}`, g.admin))
	assert.Equal(t, one, site.take(), "the event went live")

	late := g.upload(ev.ID, "gallery", g.raj)
	bad := g.upload(ev.ID, "gallery", g.raj)
	assert.Empty(t, site.take())
	require.Equal(t, 200, g.status("POST", "/admin/reviews/images/"+late.ID.String(), `{"approve":true}`, g.admin))
	assert.Equal(t, one, site.take(), "approved")
	require.Equal(t, 200, g.status("POST", "/admin/reviews/images/"+bad.ID.String(), `{"approve":false,"note":"blurry"}`, g.admin))
	require.Equal(t, 204, g.status("DELETE", images+bad.ID.String(), "", g.raj))
	assert.Empty(t, site.take(), "rejecting and deleting an unpublished picture")

	require.Equal(t, 204, g.status("DELETE", images+poster.ID.String(), "", g.raj))
	assert.Equal(t, one, site.take(), "a public picture was removed")
	g.upload(ev.ID, "banner", g.admin)
	assert.Equal(t, one, site.take(), "an admin's upload is public at once")
	require.Equal(t, 204, g.status("DELETE", "/events/"+ev.ID.String(), "", g.raj))
	assert.Equal(t, one, site.take(), "the event is gone")
}

func TestImages_WithoutStorage(t *testing.T) {
	w := newWorld(t)
	var ev db.Event
	w.create("/events/", `{"title":"No Storage","category":"concert","language":"English","duration_minutes":90}`, w.raj, &ev)
	code, body := w.call("POST", "/events/"+ev.ID.String()+"/images", `{"kind":"poster"}`, w.raj)
	assert.Equal(t, 503, code)
	assert.Contains(t, string(body), "uploads_not_configured")
	assert.Equal(t, 200, w.status("GET", "/events/"+ev.ID.String()+"/images", "", ""))

	assert.Equal(t, 400, w.status("POST", "/events/",
		`{"title":"Linked","category":"concert","language":"English","duration_minutes":90,"poster_url":"https://img.example/p.jpg"}`, w.raj),
		"posters can no longer be linked")
}
