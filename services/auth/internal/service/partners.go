package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
)

var (
	ErrNotApplicable        = errors.New("only regular users can apply")
	ErrApplicationPending   = errors.New("you already have a pending application")
	ErrApplicationNotFound  = errors.New("application not found")
	ErrApplicationDecided   = errors.New("application was already decided")
	ErrInvalidApplication   = errors.New("invalid application")
	ApplicationKinds        = []string{"theatre", "organiser"}
	maxOrgName              = 200
	maxNote                 = 2000
	pgUniqueViolationPrefix = "23505"
)

// Partners runs the apply -> approve/reject flow. Approving promotes the
// applicant to the "partner" role in the same transaction as the decision.
type Partners struct {
	pool *pgxpool.Pool
	q    *db.Queries
}

func NewPartners(pool *pgxpool.Pool) *Partners {
	return &Partners{pool: pool, q: db.New(pool)}
}

// Apply files an application for userID. Only role "user" may apply (partners
// and admins already have access), and only one may be pending at a time.
func (p *Partners) Apply(ctx context.Context, userID uuid.UUID, orgName, kind string, note *string) (db.PartnerApplication, error) {
	orgName = strings.TrimSpace(orgName)
	if orgName == "" || len(orgName) > maxOrgName || !contains(ApplicationKinds, kind) ||
		(note != nil && len(*note) > maxNote) {
		return db.PartnerApplication{}, ErrInvalidApplication
	}
	u, err := p.q.GetUserByID(ctx, userID)
	if err != nil {
		return db.PartnerApplication{}, fmt.Errorf("get user: %w", err)
	}
	if u.Role != "user" {
		return db.PartnerApplication{}, ErrNotApplicable
	}
	app, err := p.q.CreatePartnerApplication(ctx, db.CreatePartnerApplicationParams{
		UserID: userID, OrgName: orgName, Kind: kind, Note: note,
	})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == pgUniqueViolationPrefix {
		return db.PartnerApplication{}, ErrApplicationPending // the partial unique index
	}
	if err != nil {
		return db.PartnerApplication{}, fmt.Errorf("create application: %w", err)
	}
	return app, nil
}

func (p *Partners) Mine(ctx context.Context, userID uuid.UUID) ([]db.PartnerApplication, error) {
	return p.q.ListUserApplications(ctx, userID)
}

func (p *Partners) ListByStatus(ctx context.Context, status string) ([]db.ListApplicationsByStatusRow, error) {
	return p.q.ListApplicationsByStatus(ctx, status)
}

// Decide approves or rejects a pending application. The row is locked first,
// so two admins deciding at once cannot both succeed; the loser sees
// ErrApplicationDecided. Approval promotes the user in the same transaction.
func (p *Partners) Decide(ctx context.Context, appID, adminID uuid.UUID, approve bool, note *string) (db.PartnerApplication, error) {
	if note != nil && len(*note) > maxNote {
		return db.PartnerApplication{}, ErrInvalidApplication
	}
	var out db.PartnerApplication
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return out, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := p.q.WithTx(tx)

	app, err := q.LockApplication(ctx, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrApplicationNotFound
	}
	if err != nil {
		return out, fmt.Errorf("lock application: %w", err)
	}
	if app.Status != "pending" {
		return out, ErrApplicationDecided
	}

	status := "rejected"
	if approve {
		status = "approved"
	}
	out, err = q.DecideApplication(ctx, db.DecideApplicationParams{
		ID: appID, Status: status, DecidedBy: &adminID, DecisionNote: note,
	})
	if err != nil {
		return db.PartnerApplication{}, fmt.Errorf("decide: %w", err)
	}
	if approve {
		// 0 rows is fine: the user may already have been promoted by hand.
		if _, err := q.PromoteToPartner(ctx, app.UserID); err != nil {
			return db.PartnerApplication{}, fmt.Errorf("promote: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return db.PartnerApplication{}, fmt.Errorf("commit: %w", err)
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

var ErrNotPartner = errors.New("user is not a partner")

// List returns every partner with the organisation they were approved as.
func (p *Partners) List(ctx context.Context) ([]db.ListPartnersRow, error) {
	return p.q.ListPartners(ctx)
}

// Revoke takes the partner role away and ends the user's sessions, in one transaction,
// so there is no moment where the role is gone but a refresh could still restore it.
func (p *Partners) Revoke(ctx context.Context, userID uuid.UUID) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := p.q.WithTx(tx)
	n, err := q.DemotePartner(ctx, userID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotPartner
	}
	if err := q.RevokeUserRefreshTokens(ctx, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
