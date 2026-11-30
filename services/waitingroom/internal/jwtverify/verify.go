// Package jwtverify checks access tokens issued by the auth service. It holds only the PUBLIC
// key: the waiting room can verify tokens but can never mint them.
//
// Copied from booking on purpose (each service is its own module); a shared package is on the
// list in docs/PROGRESS.md.
package jwtverify

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var ErrInvalidToken = errors.New("invalid token")

type Claims struct {
	UserID uuid.UUID
	Role   string
}

type claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

type Verifier struct{ pub ed25519.PublicKey }

func New(pubB64 string) (*Verifier, error) {
	b, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("JWT_PUBLIC_KEY must be base64 of %d bytes", ed25519.PublicKeySize)
	}
	return &Verifier{pub: b}, nil
}

func (v *Verifier) Verify(raw string) (Claims, error) {
	c := &claims{}
	tok, err := jwt.ParseWithClaims(raw, c,
		func(*jwt.Token) (any, error) { return v.pub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}),
		jwt.WithExpirationRequired(),
	)
	if err != nil || !tok.Valid {
		return Claims{}, ErrInvalidToken
	}
	id, err := uuid.Parse(c.Subject)
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	return Claims{UserID: id, Role: c.Role}, nil
}
