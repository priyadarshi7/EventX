package admission

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func pair(t *testing.T) (*Signer, *Verifier) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	_, err := rand.Read(seed)
	require.NoError(t, err)
	s, err := NewSigner(base64.StdEncoding.EncodeToString(seed))
	require.NoError(t, err)
	v, err := NewVerifier(s.PublicKey())
	require.NoError(t, err)
	v.now = func() time.Time { return now }
	return s, v
}

// sign makes any token at all with the right key, to prove each check on its own.
func sign(t *testing.T, s *Signer, c jwt.MapClaims) string {
	t.Helper()
	raw, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, c).SignedString(s.priv)
	require.NoError(t, err)
	return raw
}

func good() jwt.MapClaims {
	return jwt.MapClaims{
		"sub": uuid.NewString(), "evt": uuid.NewString(), "aud": audience,
		"exp": now.Add(time.Minute).Unix(),
	}
}

func TestAPassSurvivesTheTrip(t *testing.T) {
	s, v := pair(t)
	in := Pass{User: uuid.New(), Event: uuid.New(), Expires: now.Add(4 * time.Minute)}
	raw, err := s.Sign(in)
	require.NoError(t, err)
	out, err := v.Verify(raw)
	require.NoError(t, err)
	require.Equal(t, in.User, out.User)
	require.Equal(t, in.Event, out.Event)
	require.True(t, in.Expires.Equal(out.Expires))
}

func TestSigningNeedsEveryField(t *testing.T) {
	s, _ := pair(t)
	full := Pass{User: uuid.New(), Event: uuid.New(), Expires: now}
	for name, p := range map[string]Pass{
		"user": {Event: full.Event, Expires: now}, "event": {User: full.User, Expires: now}, "expiry": {User: full.User, Event: full.Event},
	} {
		_, err := s.Sign(p)
		require.Error(t, err, "without %s", name)
	}
}

func TestEveryCheckRefusesOnItsOwn(t *testing.T) {
	s, v := pair(t)
	_, err := v.Verify(sign(t, s, good()))
	require.NoError(t, err, "the template itself must pass, or the cases below prove nothing")

	for name, change := range map[string]func(jwt.MapClaims){
		"no audience":              func(c jwt.MapClaims) { delete(c, "aud") },
		"meant for something else": func(c jwt.MapClaims) { c["aud"] = "eventx:access" },
		"no expiry":                func(c jwt.MapClaims) { delete(c, "exp") },
		"expired":                  func(c jwt.MapClaims) { c["exp"] = now.Add(-Leeway - time.Second).Unix() },
		"no user":                  func(c jwt.MapClaims) { delete(c, "sub") },
		"no event":                 func(c jwt.MapClaims) { delete(c, "evt") },
		"event is not an id":       func(c jwt.MapClaims) { c["evt"] = "all" },
		"the nil event":            func(c jwt.MapClaims) { c["evt"] = uuid.Nil.String() },
	} {
		c := good()
		change(c)
		_, err := v.Verify(sign(t, s, c))
		require.ErrorIs(t, err, ErrInvalidPass, name)
	}
}

func TestASmallClockDifferenceIsForgiven(t *testing.T) {
	s, v := pair(t)
	c := good()
	c["exp"] = now.Add(-Leeway + time.Second).Unix()
	_, err := v.Verify(sign(t, s, c))
	require.NoError(t, err)
}

func TestForgeriesAreRefused(t *testing.T) {
	s, v := pair(t)
	stranger, _ := pair(t)
	_, err := v.Verify(sign(t, stranger, good()))
	require.ErrorIs(t, err, ErrInvalidPass, "signed with another key")

	// The classic forgery: declare HMAC and use the PUBLIC key, which everyone knows, as the secret.
	hmac, err := jwt.NewWithClaims(jwt.SigningMethodHS256, good()).SignedString([]byte(v.pub))
	require.NoError(t, err)
	_, err = v.Verify(hmac)
	require.ErrorIs(t, err, ErrInvalidPass)

	none, err := jwt.NewWithClaims(jwt.SigningMethodNone, good()).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	_, err = v.Verify(none)
	require.ErrorIs(t, err, ErrInvalidPass)

	// A real pass with another event written into it: the signature no longer matches.
	real, other := sign(t, s, good()), sign(t, s, good())
	r, o := strings.Split(real, "."), strings.Split(other, ".")
	_, err = v.Verify(r[0] + "." + o[1] + "." + r[2])
	require.ErrorIs(t, err, ErrInvalidPass)

	for _, junk := range []string{"", "x", "a.b.c"} {
		_, err = v.Verify(junk)
		require.ErrorIs(t, err, ErrInvalidPass)
	}
}

func TestKeysMustBeTheRightSize(t *testing.T) {
	for _, bad := range []string{"", "!!!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		_, err := NewSigner(bad)
		require.Error(t, err)
		_, err = NewVerifier(bad)
		require.Error(t, err)
	}
}

func TestExpiredIsToldApartOnlyForGenuinePasses(t *testing.T) {
	s, v := pair(t)
	stranger, _ := pair(t)
	old := func() jwt.MapClaims {
		c := good()
		c["exp"] = now.Add(-time.Hour).Unix()
		return c
	}
	_, err := v.Verify(sign(t, s, old()))
	require.ErrorIs(t, err, ErrExpired)
	require.ErrorIs(t, err, ErrInvalidPass, "still a refusal")

	_, err = v.Verify(sign(t, stranger, old()))
	require.ErrorIs(t, err, ErrInvalidPass)
	require.NotErrorIs(t, err, ErrExpired, "a forgery is not 'expired'")

	wrong := old()
	wrong["aud"] = "eventx:access"
	_, err = v.Verify(sign(t, s, wrong))
	require.NotErrorIs(t, err, ErrExpired, "nor is a token made for something else")
}
