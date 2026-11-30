package token

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const AccessTTL = 15 * time.Minute

// Claims is our payload. RegisteredClaims embeds the standard fields
// (sub, exp, iat, jti) so the library validates them for us.
type Claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

type Manager struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

var ErrInvalidToken = errors.New("invalid token")

// NewManager derives the key pair from a base64 32-byte seed.
func NewManager(seedB64 string) (*Manager, error) {
	seed, err := base64.StdEncoding.DecodeString(seedB64)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("JWT_SEED must be base64 of %d bytes", ed25519.SeedSize)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return &Manager{priv: priv, pub: priv.Public().(ed25519.PublicKey)}, nil
}

// Issue signs an access token for a user.
func (m *Manager) Issue(userID uuid.UUID, role string) (string, error) {
	now := time.Now()
	claims := Claims{
		Role: role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			ID:        uuid.NewString(), // jti
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(AccessTTL)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(m.priv)
}

func (m *Manager) Verify(tokenStr string) (*Claims, error) {
	claims := &Claims{}
	tok, err := jwt.ParseWithClaims(tokenStr, claims,
		func(t *jwt.Token) (any, error) { return m.pub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}),
		jwt.WithExpirationRequired(),
	)
	if err != nil || !tok.Valid {
		return nil, ErrInvalidToken
	}

	return claims, nil
}

// PublicKeyB64 is what other services need to verify our tokens. It is public
// by design; never share the seed.
func (m *Manager) PublicKeyB64() string {
	return base64.StdEncoding.EncodeToString(m.pub)
}
