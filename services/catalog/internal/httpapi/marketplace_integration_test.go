package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/httpapi"
)

// asAdmin wraps the real, fully authenticated router and adds an admin token
// to every request, so older tests exercise the production auth path.
func asAdmin(t *testing.T, store httpapi.FullStore) http.Handler {
	k := newKeys(t)
	tok := k.token(t, uuid.New(), "admin", time.Now().Add(time.Hour))
	inner := httpapi.NewRouter(store, k.auth(t))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		inner.ServeHTTP(w, r)
	})
}

type world struct {
	t     *testing.T
	srv   *httptest.Server
	admin string
	pia   string // partner who owns the venue
	raj   string // another partner, an organiser of live events
	sam   string // a partner with nothing
	piaID uuid.UUID
	rajID uuid.UUID
}

func newWorld(t *testing.T) *world {
	k := newKeys(t)
	hour := time.Now().Add(time.Hour)
	w := &world{t: t, piaID: uuid.New(), rajID: uuid.New()}
	w.admin = k.token(t, uuid.New(), "admin", hour)
	w.pia = k.token(t, w.piaID, "partner", hour)
	w.raj = k.token(t, w.rajID, "partner", hour)
	w.sam = k.token(t, uuid.New(), "partner", hour)
	w.srv = httptest.NewServer(httpapi.NewRouter(db.New(testDB(t)), k.auth(t)))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *world) call(method, path, body, tok string) (int, []byte) {
	req, err := http.NewRequest(method, w.srv.URL+path, strings.NewReader(body))
	require.NoError(w.t, err)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(w.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (w *world) create(path, body, tok string, into any) {
	w.t.Helper()
	code, b := w.call("POST", path, body, tok)
	require.Equal(w.t, http.StatusCreated, code, path+": "+string(b))
	require.NoError(w.t, json.Unmarshal(b, into))
}

func (w *world) status(method, path, body, tok string) int {
	w.t.Helper()
	code, _ := w.call(method, path, body, tok)
	return code
}

// review is the admin deciding a pending venue or event ("venues" or "events").
func (w *world) review(kind, id string, approve bool, note string) int {
	body := `{"approve":` + fmt.Sprint(approve)
	if note != "" {
		body += `,"note":"` + note + `"`
	}
	return w.status("POST", "/admin/reviews/"+kind+"/"+id, body+"}", w.admin)
}

func showBody(screen uuid.UUID, at time.Time, prices string) string {
	return `{"screen_id":"` + screen.String() + `","starts_at":"` + at.Format(time.RFC3339) +
		`","language":"Hindi","format":"2d","prices":` + prices + `}`
}

const twoTiers = `{"recliner":90000,"prime":45000}`

func TestMarketplace_FullFlow(t *testing.T) {
	w := newWorld(t)

	// Admin: a city and a movie. Pia (partner): a venue with a screen.
	var city db.City
	w.create("/cities/", `{"name":"Testville `+uuid.NewString()[:8]+`","state":"TS"}`, w.admin, &city)
	var movie db.Event
	w.create("/events/", `{"title":"Big Movie","category":"movie","language":"Hindi","duration_minutes":120}`, w.admin, &movie)

	var venue db.Venue
	w.create("/venues/", `{"name":"PVR Test","city_id":"`+city.ID.String()+`","address":"Mall Road"}`, w.pia, &venue)
	require.NotNil(t, venue.PartnerID)
	require.Equal(t, w.piaID, *venue.PartnerID, "owner comes from the token")

	// A partner's venue is not public, and cannot host shows, until an admin verifies it.
	require.Equal(t, "pending", venue.Status)
	require.Equal(t, 404, w.status("GET", "/venues/"+venue.ID.String(), "", ""), "pending venues are invisible")
	_, b0 := w.call("GET", "/cities/"+city.ID.String()+"/venues", "", "")
	require.NotContains(t, string(b0), venue.ID.String())
	require.Equal(t, 403, w.status("POST", "/admin/reviews/venues/"+venue.ID.String(), `{"approve":true}`, w.pia), "only admins review")
	require.Equal(t, 422, w.review("venues", venue.ID.String(), false, ""), "a rejection must say why")

	layout := `{"name":"Audi 1","layout":[{"row":"A","seats":8,"tier":"recliner"},{"row":"B","seats":12,"tier":"prime"},{"row":"C","seats":12,"tier":"prime"}]}`
	var screen db.Screen
	w.create("/venues/"+venue.ID.String()+"/screens", layout, w.pia, &screen)
	require.EqualValues(t, 32, screen.Capacity)

	// Screens can be prepared while pending, but a show cannot be scheduled yet.
	require.Equal(t, 404, w.status("POST", "/events/"+movie.ID.String()+"/shows",
		showBody(screen.ID, time.Now().Add(48*time.Hour), twoTiers), w.pia), "venue not verified yet")
	require.Equal(t, 200, w.review("venues", venue.ID.String(), true, "verified"))
	require.Equal(t, 409, w.review("venues", venue.ID.String(), true, ""), "already decided")
	code0, b0 := w.call("GET", "/venues/"+venue.ID.String(), "", "")
	require.Equal(t, 200, code0)
	require.NotContains(t, string(b0), "partner_id", "the public never sees the owner account id")

	// Duplicate screen name, and a layout that is nonsense, are rejected.
	require.Equal(t, 409, w.status("POST", "/venues/"+venue.ID.String()+"/screens", layout, w.pia))
	require.Equal(t, 422, w.status("POST", "/venues/"+venue.ID.String()+"/screens",
		`{"name":"Audi 2","layout":[{"row":"A","seats":0,"tier":"x"}]}`, w.pia))

	// Sam owns nothing here: the venue does not exist as far as he can tell.
	require.Equal(t, 404, w.status("POST", "/venues/"+venue.ID.String()+"/screens",
		`{"name":"Hack","layout":[{"row":"A","seats":5,"tier":"x"}]}`, w.sam))

	start := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	showsPath := "/events/" + movie.ID.String() + "/shows"

	// Price validation: every tier priced, no invented tiers.
	require.Equal(t, 422, w.status("POST", showsPath, showBody(screen.ID, start, `{"prime":45000}`), w.pia), "missing tier")
	require.Equal(t, 422, w.status("POST", showsPath, showBody(screen.ID, start, `{"recliner":1,"prime":1,"vip":1}`), w.pia), "unknown tier")
	require.Equal(t, 422, w.status("POST", showsPath, showBody(screen.ID, start, `{"recliner":0,"prime":1}`), w.pia), "zero price")

	// Only the venue owner (or an admin) can schedule a MOVIE on the screen.
	require.Equal(t, 404, w.status("POST", showsPath, showBody(screen.ID, start, twoTiers), w.sam))
	require.Equal(t, 404, w.status("POST", showsPath, showBody(screen.ID, start, twoTiers), w.raj))

	var show db.CreateShowRow
	w.create(showsPath, showBody(screen.ID, start, twoTiers), w.pia, &show)
	require.Equal(t, start.Add(2*time.Hour), show.EndsAt.UTC())
	require.Equal(t, "2d", show.Format)

	// The screen cannot run two shows at once; back-to-back is fine.
	code, b := w.call("POST", showsPath, showBody(screen.ID, start.Add(time.Hour), twoTiers), w.pia)
	require.Equal(t, 409, code, string(b))
	require.Contains(t, string(b), "screen_busy")
	var second db.CreateShowRow
	w.create(showsPath, showBody(screen.ID, start.Add(2*time.Hour), twoTiers), w.pia, &second)

	// Show detail has prices and the layout (what the seat-map page needs).
	code, b = w.call("GET", "/shows/"+show.ID.String(), "", "")
	require.Equal(t, 200, code)
	var detail struct {
		ID     uuid.UUID        `json:"id"`
		Prices []db.ShowPrice   `json:"prices"`
		Layout []map[string]any `json:"layout"`
		Venue  string           `json:"venue_name"`
		Screen string           `json:"screen_name"`
	}
	require.NoError(t, json.Unmarshal(b, &detail))
	require.Len(t, detail.Prices, 2)
	require.EqualValues(t, 45000, detail.Prices[0].PricePaise, "cheapest first")
	require.Len(t, detail.Layout, 3)
	require.Equal(t, "PVR Test", detail.Venue)
	require.Equal(t, "Audi 1", detail.Screen)

	// Browse: "Movies in <city>" finds it; another city does not.
	code, b = w.call("GET", "/cities/"+city.ID.String()+"/events?category=movie", "", "")
	require.Equal(t, 200, code)
	require.Contains(t, string(b), movie.ID.String())
	var other db.City
	w.create("/cities/", `{"name":"Elsewhere `+uuid.NewString()[:8]+`","state":"TS"}`, w.admin, &other)
	_, b = w.call("GET", "/cities/"+other.ID.String()+"/events", "", "")
	require.JSONEq(t, `{"items":[]}`, string(b))

	// Show list: filter by city and by date, with the cheapest price.
	_, b = w.call("GET", showsPath+"?city="+city.ID.String(), "", "")
	var list struct {
		Items []db.ListUpcomingShowsRow `json:"items"`
	}
	require.NoError(t, json.Unmarshal(b, &list))
	require.Len(t, list.Items, 2)
	require.Equal(t, int32(45000), list.Items[0].MinPricePaise)
	require.Equal(t, "PVR Test", list.Items[0].VenueName)

	_, b = w.call("GET", showsPath+"?city="+other.ID.String(), "", "")
	require.JSONEq(t, `{"items":[]}`, string(b))
	day := start.In(time.FixedZone("IST", 5*3600+1800)).Format("2006-01-02")
	_, b = w.call("GET", showsPath+"?date="+day, "", "")
	require.NoError(t, json.Unmarshal(b, &list))
	require.NotEmpty(t, list.Items)
	require.Equal(t, 400, w.status("GET", showsPath+"?date=tomorrow", "", ""))

	// Movies are admin content: a partner cannot add or delete them.
	require.Equal(t, 403, w.status("POST", "/events/",
		`{"title":"Pirate","category":"movie","language":"en","duration_minutes":90}`, w.raj))
	require.Equal(t, 404, w.status("DELETE", "/events/"+movie.ID.String(), "", w.pia))
}

func TestMarketplace_LiveEventsAndOwnership(t *testing.T) {
	w := newWorld(t)

	var city db.City
	w.create("/cities/", `{"name":"Liveville `+uuid.NewString()[:8]+`","state":"TS"}`, w.admin, &city)

	// Admin onboards a venue on behalf of Pia; a partner cannot name another owner.
	var venue db.Venue
	w.create("/venues/", `{"name":"Arena","city_id":"`+city.ID.String()+`","address":"Stadium Rd","partner_id":"`+w.piaID.String()+`"}`, w.admin, &venue)
	require.Equal(t, w.piaID, *venue.PartnerID)
	require.Equal(t, 403, w.status("POST", "/venues/",
		`{"name":"Other","city_id":"`+city.ID.String()+`","address":"x","partner_id":"`+uuid.NewString()+`"}`, w.raj))
	require.Equal(t, 422, w.status("POST", "/venues/",
		`{"name":"Ghost","city_id":"`+uuid.NewString()+`","address":"x"}`, w.raj), "unknown city")

	var screen db.Screen
	w.create("/venues/"+venue.ID.String()+"/screens",
		`{"name":"Main","layout":[{"row":"A","seats":10,"tier":"gold"},{"row":"B","seats":20,"tier":"silver"}]}`, w.pia, &screen)

	// "My venues": a partner sees only their own, an admin sees all, no token is refused,
	// and the answer is never cached.
	code, b := w.call("GET", "/venues/mine", "", w.pia)
	require.Equal(t, 200, code)
	require.Contains(t, string(b), venue.ID.String())
	code, b = w.call("GET", "/venues/mine", "", w.raj)
	require.Equal(t, 200, code)
	require.NotContains(t, string(b), venue.ID.String())
	require.Contains(t, string(b), `"items":[]`)
	code, b = w.call("GET", "/venues/mine", "", w.admin)
	require.Equal(t, 200, code)
	require.Contains(t, string(b), venue.ID.String())
	require.Equal(t, 401, w.status("GET", "/venues/mine", "", ""))

	// Raj organises a concert; the owner is the token user and the body cannot say otherwise.
	var concert db.Event
	w.create("/events/", `{"title":"Rock Night","category":"concert","language":"English","duration_minutes":150}`, w.raj, &concert)
	require.Equal(t, w.rajID, *concert.OrganiserID)

	// A partner's event is pending: invisible to the public, and no venue can be asked yet.
	require.Equal(t, "pending", concert.Status)
	require.Equal(t, 404, w.status("GET", "/events/"+concert.ID.String(), "", ""))
	_, bl := w.call("GET", "/events?limit=100", "", "")
	require.NotContains(t, string(bl), "Rock Night")
	require.Equal(t, 404, w.status("POST", "/events/"+concert.ID.String()+"/hosting-requests",
		showBody(screen.ID, time.Now().Add(72*time.Hour), `{"gold":500000,"silver":250000}`), w.raj), "event not approved yet")
	require.Equal(t, 403, w.status("POST", "/admin/reviews/events/"+concert.ID.String(), `{"approve":true}`, w.raj))
	require.Equal(t, 200, w.review("events", concert.ID.String(), true, ""))
	require.Equal(t, 200, w.status("GET", "/events/"+concert.ID.String(), "", ""), "approval is visible at once (the cached 404 was dropped)")
	_, bq := w.call("GET", "/admin/reviews/events?status=approved", "", w.admin)
	require.Contains(t, string(bq), "Rock Night")
	require.Equal(t, 400, w.status("POST", "/events/",
		`{"title":"x","category":"concert","language":"en","duration_minutes":60,"organiser_id":"`+uuid.NewString()+`"}`, w.raj))

	start := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	prices := `{"gold":500000,"silver":250000}`
	path := "/events/" + concert.ID.String() + "/shows"

	// A venue owner may NOT put someone else's live event on sale, and an organiser may NOT
	// put theirs on someone else's screen: neither has the other's consent. Same answer as
	// "does not exist" so ids cannot be probed.
	require.Equal(t, 404, w.status("POST", path, showBody(screen.ID, start, prices), w.pia), "venue owner, not the organiser")
	require.Equal(t, 404, w.status("POST", path, showBody(screen.ID, start, prices), w.raj), "organiser, not the venue owner")
	require.Equal(t, 404, w.status("POST", path, showBody(screen.ID, start, prices), w.sam))

	// The consent flow: Raj asks Pia's venue; Pia decides.
	hostPath := "/events/" + concert.ID.String() + "/hosting-requests"
	require.Equal(t, 404, w.status("POST", hostPath, showBody(screen.ID, start, prices), w.pia), "only the organiser may ask")
	require.Equal(t, 422, w.status("POST", hostPath, showBody(screen.ID, start, `{"gold":500000}`), w.raj), "every tier needs a price")
	var req db.HostingRequest
	w.create(hostPath, showBody(screen.ID, start, prices), w.raj, &req)
	require.Equal(t, "pending", req.Status)
	require.Equal(t, 409, w.status("POST", hostPath, showBody(screen.ID, start, prices), w.raj), "no duplicate open request")

	// Visibility: Pia sees it as incoming; Raj as outgoing; Sam sees neither.
	_, b = w.call("GET", "/hosting-requests?box=incoming&status=pending", "", w.pia)
	require.Contains(t, string(b), req.ID.String())
	require.Contains(t, string(b), "Rock Night")
	_, b = w.call("GET", "/hosting-requests?box=outgoing", "", w.raj)
	require.Contains(t, string(b), req.ID.String())
	_, b = w.call("GET", "/hosting-requests?box=incoming", "", w.sam)
	require.NotContains(t, string(b), req.ID.String())
	_, b = w.call("GET", "/hosting-requests?box=outgoing", "", w.pia)
	require.NotContains(t, string(b), req.ID.String())
	require.Equal(t, 400, w.status("GET", "/hosting-requests", "", w.pia), "box is required")

	// Only the venue decides: not the organiser, not a stranger.
	decide := "/hosting-requests/" + req.ID.String() + "/decision"
	require.Equal(t, 404, w.status("POST", decide, `{"approve":true}`, w.raj))
	require.Equal(t, 404, w.status("POST", decide, `{"approve":true}`, w.sam))
	require.Equal(t, 422, w.status("POST", decide, `{}`, w.pia), "approve is required")

	// A show on the screen at that time appears first: approval hits the overlap and stays pending.
	var clash db.CreateShowRow
	var movie db.Event
	w.create("/events/", `{"title":"Blocker","category":"movie","language":"Hindi","duration_minutes":150}`, w.admin, &movie)
	w.create("/events/"+movie.ID.String()+"/shows", showBody(screen.ID, start, prices), w.pia, &clash)
	require.Equal(t, 409, w.status("POST", decide, `{"approve":true}`, w.pia), "screen is busy")
	_, b = w.call("GET", "/hosting-requests?box=incoming&status=pending", "", w.pia)
	require.Contains(t, string(b), req.ID.String(), "a failed approval changes nothing")

	// The organiser withdraws the clashing request and asks for another night; the owner approves.
	require.Equal(t, 200, w.status("POST", "/hosting-requests/"+req.ID.String()+"/cancel", "", w.raj))
	var req2 db.HostingRequest
	w.create(hostPath, showBody(screen.ID, start.Add(24*time.Hour), prices), w.raj, &req2)
	decide = "/hosting-requests/" + req2.ID.String() + "/decision"
	code, b = w.call("POST", decide, `{"approve":true,"note":"see you there"}`, w.pia)
	require.Equal(t, 200, code, string(b))
	var done db.HostingRequest
	require.NoError(t, json.Unmarshal(b, &done))
	require.Equal(t, "approved", done.Status)
	require.NotNil(t, done.ShowID)
	require.Equal(t, 200, w.status("GET", "/shows/"+done.ShowID.String(), "", ""), "the show is public and priced")
	require.Equal(t, 409, w.status("POST", decide, `{"approve":false}`, w.pia), "already decided")

	// Reject and cancel paths.
	var r2, r3 db.HostingRequest
	w.create(hostPath, showBody(screen.ID, start.Add(48*time.Hour), prices), w.raj, &r2)
	w.create(hostPath, showBody(screen.ID, start.Add(96*time.Hour), prices), w.raj, &r3)
	require.Equal(t, 200, w.status("POST", "/hosting-requests/"+r2.ID.String()+"/decision", `{"approve":false,"note":"dark that night"}`, w.pia))
	require.Equal(t, 404, w.status("POST", "/hosting-requests/"+r3.ID.String()+"/cancel", "", w.pia), "only the requester cancels")
	require.Equal(t, 200, w.status("POST", "/hosting-requests/"+r3.ID.String()+"/cancel", "", w.raj))
	require.Equal(t, 404, w.status("POST", "/hosting-requests/"+r3.ID.String()+"/cancel", "", w.raj), "no longer pending")

	// Movies need no consent: hosting a movie is refused outright, exhibitors schedule them directly.
	var film db.Event
	w.create("/events/", `{"title":"Shared Film","category":"movie","language":"Hindi","duration_minutes":120}`, w.admin, &film)
	require.Equal(t, 404, w.status("POST", "/events/"+film.ID.String()+"/hosting-requests", showBody(screen.ID, start, prices), w.admin))
	var s1 db.CreateShowRow
	w.create("/events/"+film.ID.String()+"/shows", showBody(screen.ID, start.Add(240*time.Hour), prices), w.pia, &s1)

	// Venue owner sees their shows; others do not.
	_, b = w.call("GET", "/venues/"+venue.ID.String()+"/shows", "", w.pia)
	require.Contains(t, string(b), "Rock Night")
	require.Contains(t, string(b), "Shared Film")
	_, b = w.call("GET", "/venues/"+venue.ID.String()+"/shows", "", w.sam)
	require.Contains(t, string(b), `"items":[]`)

	// Organisers browse venues by city (public).
	_, b = w.call("GET", "/cities/"+city.ID.String()+"/venues", "", "")
	require.Contains(t, string(b), `"screen_count":1`)
	require.Contains(t, string(b), venue.ID.String())

	// "My events".
	_, b = w.call("GET", "/events/mine", "", w.raj)
	require.Contains(t, string(b), "Rock Night")
	_, b = w.call("GET", "/events/mine", "", w.sam)
	require.Contains(t, string(b), `"items":[]`)

	// An event with shows cannot be deleted (its shows may hold bookings, which live in another
	// service); one without shows can, by its owner only.
	require.Equal(t, 404, w.status("DELETE", "/events/"+concert.ID.String(), "", w.sam))
	require.Equal(t, 404, w.status("DELETE", "/events/"+concert.ID.String(), "", w.pia))
	require.Equal(t, 409, w.status("DELETE", "/events/"+concert.ID.String(), "", w.raj), "has shows")
	require.Equal(t, 409, w.status("DELETE", "/events/"+concert.ID.String(), "", w.admin), "admins too")
	var draft db.Event
	w.create("/events/", `{"title":"Draft Gig","category":"comedy","language":"English","duration_minutes":60}`, w.raj, &draft)
	require.Equal(t, 404, w.status("DELETE", "/events/"+draft.ID.String(), "", w.sam))
	require.Equal(t, 204, w.status("DELETE", "/events/"+draft.ID.String(), "", w.raj))
	require.Equal(t, 200, w.status("GET", "/shows/"+done.ShowID.String(), "", ""), "the show is untouched")

	// Venues and screens are public to read.
	code, b = w.call("GET", "/venues/"+venue.ID.String()+"/screens", "", "")
	require.Equal(t, 200, code)
	require.Contains(t, string(b), "Main")
	require.Equal(t, 200, w.status("GET", "/screens/"+screen.ID.String(), "", ""))
	require.Equal(t, 404, w.status("GET", "/screens/"+uuid.NewString(), "", ""))
}
