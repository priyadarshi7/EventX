package service

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

var (
	// ErrInvalidRefresh covers unknown, expired and already-used tokens. One
	// error for all of them: the client must not learn which.
	ErrInvalidRefresh = errors.New("invalid refresh token")
)

// Meta is optional request context stored for auditing.
type Meta struct {
	UserAgent *string
	IP        *netip.Addr
}

// IssueRefresh starts a NEW family (called at login) and returns the raw token.
func (s *Service) IssueRefresh(ctx context.Context, userID uuid.UUID, m Meta) (string, error) {
	raw, _, err := s.newRefreshRow(ctx, s.store, userID, uuid.New(), m)
	return raw, err
}

// newRefreshRow generates a token and inserts its hash. Shared by login (new
// family) and rotation (existing family).
func (s *Service) newRefreshRow(ctx context.Context, st Store, userID, familyID uuid.UUID, m Meta) (string, db.RefreshToken, error) {
	raw, hash, err := token.NewRefresh()
	if err != nil {
		return "", db.RefreshToken{}, err
	}
	row, err := st.CreateRefreshToken(ctx, db.CreateRefreshTokenParams{
		UserID:    userID,
		TokenHash: hash,
		FamilyID:  familyID,
		ExpiresAt: time.Now().Add(token.RefreshTTL),
		UserAgent: m.UserAgent,
		Ip:        m.IP,
	})
	if err != nil {
		return "", db.RefreshToken{}, fmt.Errorf("create refresh token: %w", err)
	}
	return raw, row, nil
}

// Logout revokes the whole family of the presented token. It is idempotent:
// an unknown token is not an error (the client is logged out either way).
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	row, err := s.store.GetRefreshTokenByHash(ctx, token.HashRefresh(rawToken))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get refresh token: %w", err)
	}
	if err := s.store.RevokeFamily(ctx, row.FamilyID); err != nil {
		return fmt.Errorf("revoke family: %w", err)
	}
	return nil
}

// Refresh rotates a refresh token: it returns the user and a NEW raw token.
// The caller issues the access token.
func (s *Service) Refresh(ctx context.Context, rawToken string, m Meta) (db.User, string, error) {
	hash := token.HashRefresh(rawToken)

	var (
		user   db.User
		newRaw string
		reused bool // set inside the tx, acted on after it commits
	)

	err := s.store.InTx(ctx, func(st Store) error {
		// One atomic statement: only one concurrent caller can claim a live token.
		old, err := st.ClaimRefreshToken(ctx, hash)
		if err == nil {
			raw, row, err := s.newRefreshRow(ctx, st, old.UserID, old.FamilyID, m)
			if err != nil {
				return err
			}
			if err := st.SetReplacedBy(ctx, db.SetReplacedByParams{ID: old.ID, ReplacedBy: &row.ID}); err != nil {
				return fmt.Errorf("set replaced_by: %w", err)
			}
			u, err := st.GetUserByID(ctx, old.UserID)
			if err != nil {
				return fmt.Errorf("get user: %w", err)
			}
			user, newRaw = u, raw
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("claim refresh token: %w", err)
		}

		// Claim failed: unknown, expired, or already used. Find out which.
		row, err := st.GetRefreshTokenByHash(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidRefresh
		}
		if err != nil {
			return fmt.Errorf("get refresh token: %w", err)
		}
		if row.RevokedAt != nil {
			// REUSE: a spent token came back, so it may be stolen. Kill the family.
			// We return nil (not an error) on purpose: an error from InTx rolls
			// the transaction back, which would UNDO this revoke.
			if err := st.RevokeFamily(ctx, row.FamilyID); err != nil {
				return fmt.Errorf("revoke family: %w", err)
			}
			reused = true
			return nil
		}
		return ErrInvalidRefresh // expired
	})
	if err != nil {
		return db.User{}, "", err
	}
	if reused {
		return db.User{}, "", ErrInvalidRefresh // reported only after COMMIT
	}
	return user, newRaw, nil
}
