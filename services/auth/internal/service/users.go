package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/password"
	"strings"
)

var (
	ErrEmailTaken         = errors.New("email already registered")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrUserNotFound       = errors.New("user not found")
)

// UserByID is for service-to-service lookups (e.g. notifications need an address).
func (s *Service) UserByID(ctx context.Context, id uuid.UUID) (db.User, error) {
	u, err := s.store.GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.User{}, ErrUserNotFound
	}
	return u, err
}

type Store interface {
	CreateUser(ctx context.Context, arg db.CreateUserParams) (db.User, error)
	GetUserByEmail(ctx context.Context, email string) (db.User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (db.User, error)
	GetUserByIdentity(ctx context.Context, arg db.GetUserByIdentityParams) (db.User, error)
	CreateIdentity(ctx context.Context, arg db.CreateIdentityParams) error

	CreateRefreshToken(ctx context.Context, arg db.CreateRefreshTokenParams) (db.RefreshToken, error)
	ClaimRefreshToken(ctx context.Context, tokenHash []byte) (db.RefreshToken, error)
	GetRefreshTokenByHash(ctx context.Context, tokenHash []byte) (db.RefreshToken, error)
	RevokeFamily(ctx context.Context, familyID uuid.UUID) error
	SetReplacedBy(ctx context.Context, arg db.SetReplacedByParams) error

	// InTx runs fn atomically: commit if fn returns nil, roll back otherwise.
	InTx(ctx context.Context, fn func(Store) error) error
}

type Service struct {
	store     Store
	dummyHash string
}

func New(store Store) (*Service, error) {
	h, err := password.Hash("dummy-password-for-timing")
	if err != nil {
		return nil, fmt.Errorf("init dummy hash: %w", err)
	}
	return &Service{store: store, dummyHash: h}, nil
}

func (s *Service) Login(ctx context.Context, email, pw string) (db.User, error) {
	u, err := s.store.GetUserByEmail(ctx, email)

	if errors.Is(err, pgx.ErrNoRows) {
		_, _ = password.Verify(pw, s.dummyHash) // burn the same CPU resource as real check
		return db.User{}, ErrInvalidCredentials
	}

	if err != nil {
		return db.User{}, fmt.Errorf("get user: %w", err)
	}

	// Social-only account (no password): same answer and same CPU cost as a
	// wrong password, so login cannot reveal "this email signs in with Google".
	if u.PasswordHash == nil {
		_, _ = password.Verify(pw, s.dummyHash)
		return db.User{}, ErrInvalidCredentials
	}

	ok, err := password.Verify(pw, *u.PasswordHash)

	if err != nil {
		return db.User{}, fmt.Errorf("verify password: %w", err)
	}

	if !ok {
		return db.User{}, ErrInvalidCredentials
	}

	return u, nil
}

func (s *Service) Register(ctx context.Context, email, name, pw string) (db.User, error) {
	email = strings.TrimSpace(email)

	p, err := password.Hash(pw)
	if err != nil {
		return db.User{}, fmt.Errorf("hash password: %w", err)
	}

	u, err := s.store.CreateUser(ctx, db.CreateUserParams{
		Email:        email,
		Name:         name,
		PasswordHash: &p,
	})

	if err != nil {
		var pgErr *pgconn.PgError

		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return db.User{}, ErrEmailTaken
		}

		return db.User{}, fmt.Errorf("create user: %w", err)
	}

	return u, nil
}
