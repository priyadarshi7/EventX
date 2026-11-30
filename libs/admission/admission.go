// Package admission is the waiting room's entry pass: a short-lived signed statement that
// "this account may choose seats for this event until this time".
//
// The waiting room signs it with a private key. Booking checks it with the public key, so it
// needs no call to the waiting room or to Redis: a buyer who holds a pass can finish even if the
// queue is broken, and nobody can make a pass without the private key.
//
// The key pair is NOT the one that signs access tokens. With one shared key, a pass could be
// presented as a login token. Both services refuse to start if the two keys are equal.
package admission

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	// Header carries the pass on requests to booking, beside the usual Authorization header.
	Header = "X-Admission-Pass"
	// audience says what the token is for. Anything signed for another purpose is refused.
	audience = "eventx:admission"
	// Leeway forgives a small disagreement between the clocks of two machines.
	Leeway = 5 * time.Second
)

// ErrInvalidPass covers every reason to refuse: callers must not learn which one.
var ErrInvalidPass = errors.New("invalid admission pass")

// ErrExpired is a genuine pass that has run out (it also matches ErrInvalidPass). It is for
// metrics: expired passes are everyday, badly signed ones mean something is wrong.
var ErrExpired = fmt.Errorf("%w: expired", ErrInvalidPass)

// Pass is what the signature vouches for.
type Pass struct {
	User, Event uuid.UUID
	Expires     time.Time
}

type claims struct {
	Event string `json:"evt"`
	jwt.RegisteredClaims
}

// Signer makes passes. Only the waiting room holds one.
type Signer struct{ priv ed25519.PrivateKey }

// NewSigner builds a signer from a base64 seed of 32 random bytes.
func NewSigner(seedB64 string) (*Signer, error) {
	seed, err := base64.StdEncoding.DecodeString(seedB64)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("PASS_SEED must be base64 of %d bytes", ed25519.SeedSize)
	}
	return &Signer{priv: ed25519.NewKeyFromSeed(seed)}, nil
}

// PublicKey is the base64 key that verifies this signer's passes.
func (s *Signer) PublicKey() string {
	return base64.StdEncoding.EncodeToString(s.priv.Public().(ed25519.PublicKey))
}

func (s *Signer) Sign(p Pass) (string, error) {
	if p.User == uuid.Nil || p.Event == uuid.Nil || p.Expires.IsZero() {
		return "", errors.New("a pass needs a user, an event and an expiry")
	}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims{
		Event: p.Event.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   p.User.String(),
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(p.Expires),
		},
	}).SignedString(s.priv)
}

// Verifier checks passes. It holds only the public key, so it cannot make them.
type Verifier struct {
	pub ed25519.PublicKey
	now func() time.Time
}

func NewVerifier(pubB64 string) (*Verifier, error) {
	pub, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("PASS_PUBLIC_KEY must be base64 of %d bytes", ed25519.PublicKeySize)
	}
	return &Verifier{pub: pub, now: time.Now}, nil
}

// Verify checks the signature, the purpose and the expiry. Whether the pass belongs to the
// caller and to the event being booked is the caller's check: compare User and Event.
func (v *Verifier) Verify(raw string) (Pass, error) {
	c := &claims{}
	tok, err := jwt.ParseWithClaims(raw, c,
		func(*jwt.Token) (any, error) { return v.pub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), // never let the token choose how it is checked
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(Leeway),
		jwt.WithTimeFunc(v.now),
	)
	// "Expired" is believed only when everything else about the token is right.
	if errors.Is(err, jwt.ErrTokenExpired) && !errors.Is(err, jwt.ErrTokenSignatureInvalid) && !errors.Is(err, jwt.ErrTokenInvalidAudience) {
		return Pass{}, ErrExpired
	}
	if err != nil || !tok.Valid {
		return Pass{}, ErrInvalidPass
	}
	user, err1 := uuid.Parse(c.Subject)
	event, err2 := uuid.Parse(c.Event)
	if err1 != nil || err2 != nil || user == uuid.Nil || event == uuid.Nil {
		return Pass{}, ErrInvalidPass
	}
	return Pass{User: user, Event: event, Expires: c.ExpiresAt.Time}, nil
}
