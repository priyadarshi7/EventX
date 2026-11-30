package service_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

func newPartners(t *testing.T) (*service.Partners, *service.Service) {
	t.Helper()
	return service.NewPartners(testDB(t)), newService(t)
}

func roleOf(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var role string
	require.NoError(t, testDB(t).QueryRow(context.Background(),
		"SELECT role FROM users WHERE id = $1", id).Scan(&role))
	return role
}

func setRole(t *testing.T, id uuid.UUID, role string) {
	t.Helper()
	_, err := testDB(t).Exec(context.Background(), "UPDATE users SET role = $2 WHERE id = $1", id, role)
	require.NoError(t, err)
}

func TestPartners_ApplyApproveFlow(t *testing.T) {
	p, svc := newPartners(t)
	ctx := context.Background()
	user, _ := registerAndLogin(t, svc)
	admin, _ := registerAndLogin(t, svc)
	setRole(t, admin, "admin")

	app, err := p.Apply(ctx, user, "  PVR Cinemas  ", "theatre", nil)
	require.NoError(t, err)
	require.Equal(t, "pending", app.Status)
	require.Equal(t, "PVR Cinemas", app.OrgName, "trimmed")
	require.Equal(t, "user", roleOf(t, user), "applying changes nothing yet")

	// One pending application at a time.
	_, err = p.Apply(ctx, user, "PVR again", "theatre", nil)
	require.ErrorIs(t, err, service.ErrApplicationPending)

	mine, err := p.Mine(ctx, user)
	require.NoError(t, err)
	require.Len(t, mine, 1)

	pending, err := p.ListByStatus(ctx, "pending")
	require.NoError(t, err)
	found := false
	for _, a := range pending {
		found = found || a.ID == app.ID
	}
	require.True(t, found, "admin queue contains it")

	note := "welcome"
	decided, err := p.Decide(ctx, app.ID, admin, true, &note)
	require.NoError(t, err)
	require.Equal(t, "approved", decided.Status)
	require.Equal(t, admin, *decided.DecidedBy)
	require.NotNil(t, decided.DecidedAt)
	require.Equal(t, "partner", roleOf(t, user), "approval promotes in the same transaction")

	// Decisions are final, and partners cannot apply again.
	_, err = p.Decide(ctx, app.ID, admin, false, nil)
	require.ErrorIs(t, err, service.ErrApplicationDecided)
	require.Equal(t, "partner", roleOf(t, user), "a late rejection must not undo the approval")
	_, err = p.Apply(ctx, user, "More", "theatre", nil)
	require.ErrorIs(t, err, service.ErrNotApplicable)
}

func TestPartners_RejectKeepsRoleAndAllowsReapply(t *testing.T) {
	p, svc := newPartners(t)
	ctx := context.Background()
	user, _ := registerAndLogin(t, svc)
	admin, _ := registerAndLogin(t, svc)
	setRole(t, admin, "admin")

	app, err := p.Apply(ctx, user, "Shady Events", "organiser", nil)
	require.NoError(t, err)
	_, err = p.Decide(ctx, app.ID, admin, false, nil)
	require.NoError(t, err)
	require.Equal(t, "user", roleOf(t, user))

	// The pending slot is free again.
	_, err = p.Apply(ctx, user, "Better Events", "organiser", nil)
	require.NoError(t, err)
}

func TestPartners_Validation(t *testing.T) {
	p, svc := newPartners(t)
	ctx := context.Background()
	user, _ := registerAndLogin(t, svc)

	for name, args := range map[string][2]string{
		"blank org":    {"   ", "theatre"},
		"unknown kind": {"Org", "studio"},
	} {
		_, err := p.Apply(ctx, user, args[0], args[1], nil)
		require.ErrorIs(t, err, service.ErrInvalidApplication, name)
	}

	// Admins already have everything a partner has.
	admin, _ := registerAndLogin(t, svc)
	setRole(t, admin, "admin")
	_, err := p.Apply(ctx, admin, "Org", "theatre", nil)
	require.ErrorIs(t, err, service.ErrNotApplicable)

	_, err = p.Decide(ctx, uuid.New(), admin, true, nil)
	require.ErrorIs(t, err, service.ErrApplicationNotFound)
}

// Two admins deciding at once: exactly one wins, the other sees "already decided".
func TestPartners_ConcurrentDecisions(t *testing.T) {
	p, svc := newPartners(t)
	ctx := context.Background()
	user, _ := registerAndLogin(t, svc)
	a1, _ := registerAndLogin(t, svc)
	a2, _ := registerAndLogin(t, svc)
	setRole(t, a1, "admin")
	setRole(t, a2, "admin")

	app, err := p.Apply(ctx, user, "Race Co", "theatre", nil)
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, adm := range []struct {
		id      uuid.UUID
		approve bool
	}{{a1, true}, {a2, false}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = p.Decide(ctx, app.ID, adm.id, adm.approve, nil)
		}()
	}
	wg.Wait()

	ok, decided := 0, 0
	for _, e := range errs {
		switch e {
		case nil:
			ok++
		default:
			require.ErrorIs(t, e, service.ErrApplicationDecided)
			decided++
		}
	}
	require.Equal(t, 1, ok)
	require.Equal(t, 1, decided)
}

func TestPartners_ApprovalNeverDemotesAnAdmin(t *testing.T) {
	p, svc := newPartners(t)
	ctx := context.Background()
	applicant, _ := registerAndLogin(t, svc)
	admin, _ := registerAndLogin(t, svc)
	setRole(t, admin, "admin")

	app, err := p.Apply(ctx, applicant, "Org", "theatre", nil)
	require.NoError(t, err)
	// The applicant is made an admin by hand before the decision arrives.
	setRole(t, applicant, "admin")
	_, err = p.Decide(ctx, app.ID, admin, true, nil)
	require.NoError(t, err)
	require.Equal(t, "admin", roleOf(t, applicant))
}

func TestPartners_RevokeDemotesAndEndsSessions(t *testing.T) {
	p, svc := newPartners(t)
	ctx := context.Background()
	user, _ := registerAndLogin(t, svc)
	admin, _ := registerAndLogin(t, svc)
	setRole(t, admin, "admin")

	app, err := p.Apply(ctx, user, "Acme Cinemas", "theatre", nil)
	require.NoError(t, err)
	_, err = p.Decide(ctx, app.ID, admin, true, nil)
	require.NoError(t, err)
	require.Equal(t, "partner", roleOf(t, user))

	list, err := p.List(ctx)
	require.NoError(t, err)
	var seen bool
	for _, row := range list {
		if row.ID == user {
			seen = true
			require.Equal(t, "Acme Cinemas", row.OrgName)
			require.Equal(t, "theatre", row.Kind)
		}
	}
	require.True(t, seen, "the partner list shows who they were approved as")

	var live int
	count := func() int {
		require.NoError(t, testDB(t).QueryRow(ctx, "SELECT count(*) FROM refresh_tokens WHERE user_id=$1 AND revoked_at IS NULL", user).Scan(&live))
		return live
	}
	require.Positive(t, count(), "the partner has a live session")

	require.NoError(t, p.Revoke(ctx, user))
	require.Equal(t, "user", roleOf(t, user))
	require.Zero(t, count(), "every session is ended, so a refresh cannot restore the role")
	require.ErrorIs(t, p.Revoke(ctx, user), service.ErrNotPartner, "second revoke finds nobody")
	require.ErrorIs(t, p.Revoke(ctx, admin), service.ErrNotPartner, "an admin is never demoted through this")
	require.Equal(t, "admin", roleOf(t, admin))

	// They can apply again from scratch.
	_, err = p.Apply(ctx, user, "Acme Again", "theatre", nil)
	require.NoError(t, err)
}
