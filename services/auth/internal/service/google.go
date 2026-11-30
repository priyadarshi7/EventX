package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
)

// ErrAccountExists: the Google email belongs to an account we did not create
// through Google. We refuse to link it. Until emails are verified at signup
// (Phase 6), linking would let someone who pre-registered a victim's email
// with their own password keep access after the victim signs in with Google.
var ErrAccountExists = errors.New("an account with this email already exists")

const providerGoogle = "google"

// LoginWithGoogle returns the user for a verified Google identity, creating
// the user and the identity link on first sight. The caller must already have
// verified the ID token and that the email is verified.
func (s *Service) LoginWithGoogle(ctx context.Context, subject, email, name string) (db.User, error) {
	// Two first-time logins can race: the loser hits a unique violation. By the
	// time we retry, the winner has committed, so the second pass just finds it.
	for attempt := 0; attempt < 2; attempt++ {
		u, err := s.loginWithGoogleOnce(ctx, subject, strings.TrimSpace(email), name)
		if isUniqueViolation(err) {
			continue
		}
		return u, err
	}
	return db.User{}, errors.New("google login: concurrent signup did not settle")
}

func (s *Service) loginWithGoogleOnce(ctx context.Context, subject, email, name string) (db.User, error) {
	var out db.User

	err := s.store.InTx(ctx, func(st Store) error {
		// 1. Known identity: link on the provider's stable id, NEVER on email.
		u, err := st.GetUserByIdentity(ctx, db.GetUserByIdentityParams{Provider: providerGoogle, Subject: subject})
		if err == nil {
			out = u
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("get identity: %w", err)
		}

		// 2. New to us. A same-email account that is not already linked to this
		// Google id is never taken over.
		if _, err := st.GetUserByEmail(ctx, email); err == nil {
			return ErrAccountExists
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("get user by email: %w", err)
		}

		// 3. Create user (no password) and identity atomically.
		u, err = st.CreateUser(ctx, db.CreateUserParams{Email: email, Name: displayName(name, email), PasswordHash: nil})
		if err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		if err := st.CreateIdentity(ctx, db.CreateIdentityParams{
			UserID: u.ID, Provider: providerGoogle, Subject: subject, Email: email,
		}); err != nil {
			return fmt.Errorf("create identity: %w", err)
		}
		out = u
		return nil
	})
	if err != nil {
		return db.User{}, err
	}
	return out, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// displayName falls back to the email's local part and caps the length so
// provider data can never violate our own 1..100 rule.
func displayName(name, email string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name, _, _ = strings.Cut(email, "@")
	}
	if utf8.RuneCountInString(name) > 100 {
		name = string([]rune(name)[:100])
	}
	return name
}
