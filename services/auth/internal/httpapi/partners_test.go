package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

type fakePartners struct {
	applyErr, decideErr error
	revokeErr           error
	revoked             uuid.UUID
	gotUser, gotAdmin   uuid.UUID
	gotApprove          bool
	decideCalls         int
}

func (f *fakePartners) Apply(_ context.Context, u uuid.UUID, org, kind string, _ *string) (db.PartnerApplication, error) {
	f.gotUser = u
	return db.PartnerApplication{ID: uuid.New(), UserID: u, OrgName: org, Kind: kind, Status: "pending"}, f.applyErr
}
func (f *fakePartners) List(context.Context) ([]db.ListPartnersRow, error) { return nil, nil }
func (f *fakePartners) Revoke(_ context.Context, id uuid.UUID) error {
	f.revoked = id
	return f.revokeErr
}
func (f *fakePartners) Mine(context.Context, uuid.UUID) ([]db.PartnerApplication, error) {
	return nil, nil
}
func (f *fakePartners) ListByStatus(context.Context, string) ([]db.ListApplicationsByStatusRow, error) {
	return nil, nil
}
func (f *fakePartners) Decide(_ context.Context, id, admin uuid.UUID, approve bool, _ *string) (db.PartnerApplication, error) {
	f.decideCalls++
	f.gotAdmin, f.gotApprove = admin, approve
	return db.PartnerApplication{ID: id, Status: "approved"}, f.decideErr
}

func partnerEnv(t *testing.T, fp *fakePartners) (http.Handler, *token.Manager) {
	t.Helper()
	tm, err := token.NewManager("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	require.NoError(t, err)
	h := httpapi.New(httpapi.Deps{
		Service: &fakeSvc{}, Tokens: tm, Limiter: &fakeLimiter{}, Denylist: &fakeDenylist{},
		Partners: fp,
	}).Routes()
	return h, tm
}

func req(h http.Handler, method, path, body, tok string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestPartnerApplication_Apply(t *testing.T) {
	fp := &fakePartners{}
	h, tm := partnerEnv(t, fp)
	uid := uuid.New()
	tok, err := tm.Issue(uid, "user")
	require.NoError(t, err)
	body := `{"org_name":"PVR","kind":"theatre"}`

	require.Equal(t, 401, req(h, "POST", "/partner-applications", body, "").Code)
	rec := req(h, "POST", "/partner-applications", body, tok)
	require.Equal(t, 201, rec.Code, rec.Body.String())
	require.Equal(t, uid, fp.gotUser, "applicant comes from the token")

	require.Equal(t, 400, req(h, "POST", "/partner-applications", `{"org_name":"x","kind":"theatre","user_id":"`+uuid.NewString()+`"}`, tok).Code, "no user_id in the body")

	for err, want := range map[error]int{
		service.ErrInvalidApplication: 422,
		service.ErrNotApplicable:      409,
		service.ErrApplicationPending: 409,
	} {
		fp.applyErr = err
		require.Equal(t, want, req(h, "POST", "/partner-applications", body, tok).Code, err.Error())
	}
}

func TestPartnerApplication_AdminRoutes(t *testing.T) {
	fp := &fakePartners{}
	h, tm := partnerEnv(t, fp)
	adminID := uuid.New()
	admin, _ := tm.Issue(adminID, "admin")
	partner, _ := tm.Issue(uuid.New(), "partner")
	user, _ := tm.Issue(uuid.New(), "user")
	path := "/admin/partner-applications/" + uuid.NewString() + "/decision"

	// Only admins reach the queue or the decision.
	for _, tok := range []string{user, partner} {
		require.Equal(t, 403, req(h, "GET", "/admin/partner-applications", "", tok).Code)
		require.Equal(t, 403, req(h, "POST", path, `{"approve":true}`, tok).Code)
	}
	require.Equal(t, 401, req(h, "GET", "/admin/partner-applications", "", "").Code)
	require.Zero(t, fp.decideCalls)

	require.Equal(t, 200, req(h, "GET", "/admin/partner-applications", "", admin).Code)
	require.Equal(t, 400, req(h, "GET", "/admin/partner-applications?status=weird", "", admin).Code)

	// "approve" must be present: a missing field is not a silent rejection.
	require.Equal(t, 422, req(h, "POST", path, `{}`, admin).Code)
	require.Equal(t, 400, req(h, "POST", "/admin/partner-applications/nope/decision", `{"approve":true}`, admin).Code)

	require.Equal(t, 200, req(h, "POST", path, `{"approve":true}`, admin).Code)
	require.Equal(t, adminID, fp.gotAdmin, "the decider is the token user")
	require.True(t, fp.gotApprove)
	require.Equal(t, 200, req(h, "POST", path, `{"approve":false,"note":"incomplete"}`, admin).Code)
	require.False(t, fp.gotApprove)

	for err, want := range map[error]int{
		service.ErrApplicationNotFound: 404,
		service.ErrApplicationDecided:  409,
	} {
		fp.decideErr = err
		require.Equal(t, want, req(h, "POST", path, `{"approve":true}`, admin).Code, err.Error())
	}
}

func TestPartnerRoutes_AbsentWhenDisabled(t *testing.T) {
	h, _ := setup(t, &fakeSvc{})
	require.Equal(t, 404, req(h, "POST", "/partner-applications", `{}`, "").Code)
}

func TestPartnerAdmin_ListAndRevoke(t *testing.T) {
	fp := &fakePartners{}
	h, tm := partnerEnv(t, fp)
	admin, _ := tm.Issue(uuid.New(), "admin")
	partner, _ := tm.Issue(uuid.New(), "partner")
	target := uuid.New()
	revoke := "/admin/partners/" + target.String() + "/revoke"

	// Only an admin may see or suspend partners; a partner cannot suspend a rival.
	require.Equal(t, 401, req(h, "GET", "/admin/partners", "", "").Code)
	require.Equal(t, 403, req(h, "GET", "/admin/partners", "", partner).Code)
	require.Equal(t, 403, req(h, "POST", revoke, "", partner).Code)
	require.Equal(t, uuid.Nil, fp.revoked)

	require.Equal(t, 200, req(h, "GET", "/admin/partners", "", admin).Code)
	require.Equal(t, 204, req(h, "POST", revoke, "", admin).Code)
	require.Equal(t, target, fp.revoked)
	require.Equal(t, 400, req(h, "POST", "/admin/partners/nope/revoke", "", admin).Code)

	fp.revokeErr = service.ErrNotPartner
	require.Equal(t, 404, req(h, "POST", revoke, "", admin).Code, "not a partner (or an admin: never demoted here)")
}
