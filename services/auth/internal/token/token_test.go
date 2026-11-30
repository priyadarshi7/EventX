package token

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func newTestManager(t *testing.T, seedByte byte) *Manager {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = seedByte
	}
	m, err := NewManager(base64.StdEncoding.EncodeToString(seed))
	require.NoError(t, err)
	return m
}

// signWith signs arbitrary claims, so tests can forge hostile tokens.
func signWith(t *testing.T, method jwt.SigningMethod, key any, c Claims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, c).SignedString(key)
	require.NoError(t, err)
	return s
}

func claimsExpiringAt(exp time.Time) Claims {
	return Claims{
		Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   uuid.NewString(),
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(exp.Add(-time.Hour)),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
}

func TestNewManager_RejectsBadSeed(t *testing.T) {
	for name, seed := range map[string]string{
		"empty":      "",
		"not base64": "%%%not-base64%%%",
		"too short":  base64.StdEncoding.EncodeToString([]byte("short")),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewManager(seed)
			require.Error(t, err)
		})
	}
}

func TestIssueVerify_RoundTrip(t *testing.T) {
	m := newTestManager(t, 1)
	id := uuid.New()

	tok, err := m.Issue(id, "user")
	require.NoError(t, err)

	c, err := m.Verify(tok)
	require.NoError(t, err)
	require.Equal(t, id.String(), c.Subject)
	require.Equal(t, "user", c.Role)
	require.NotEmpty(t, c.ID, "jti is needed for the logout denylist")
	require.WithinDuration(t, time.Now().Add(AccessTTL), c.ExpiresAt.Time, 5*time.Second)
}

func TestIssue_UniqueJTI(t *testing.T) {
	m := newTestManager(t, 1)
	a, _ := m.Issue(uuid.New(), "user")
	b, _ := m.Issue(uuid.New(), "user")
	ca, _ := m.Verify(a)
	cb, _ := m.Verify(b)
	require.NotEqual(t, ca.ID, cb.ID)
}

func TestVerify_Rejects(t *testing.T) {
	m := newTestManager(t, 1)
	other := newTestManager(t, 2)
	future := time.Now().Add(time.Hour)

	valid, err := m.Issue(uuid.New(), "user")
	require.NoError(t, err)

	// Flip one character of the payload: signature no longer matches.
	parts := strings.Split(valid, ".")
	tampered := parts[0] + "." + parts[1][:len(parts[1])-1] + "A." + parts[2]
	if tampered == valid { // last char was already 'A'
		tampered = parts[0] + "." + parts[1][:len(parts[1])-1] + "B." + parts[2]
	}

	cases := map[string]string{
		"garbage":   "not-a-jwt",
		"empty":     "",
		"tampered":  tampered,
		"expired":   signWith(t, jwt.SigningMethodEdDSA, m.priv, claimsExpiringAt(time.Now().Add(-time.Minute))),
		"wrong key": signWith(t, jwt.SigningMethodEdDSA, other.priv, claimsExpiringAt(future)),
		// alg=none: attacker strips the signature entirely.
		"alg none": signWith(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claimsExpiringAt(future)),
		// Algorithm confusion: HS256 "signed" using the PUBLIC key as the secret.
		"alg confusion HS256": signWith(t, jwt.SigningMethodHS256, []byte(m.pub), claimsExpiringAt(future)),
		"no exp": signWith(t, jwt.SigningMethodEdDSA, m.priv, Claims{
			Role:             "admin",
			RegisteredClaims: jwt.RegisteredClaims{Subject: uuid.NewString()},
		}),
	}

	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := m.Verify(tok)
			require.ErrorIs(t, err, ErrInvalidToken)
			require.Nil(t, c)
		})
	}
}
