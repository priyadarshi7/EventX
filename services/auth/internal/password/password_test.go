package password

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct-horse")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(h, "$argon2id$"))
	require.NotContains(t, h, "correct-horse")

	ok, err := Verify("correct-horse", h)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = Verify("wrong-horse", h)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestHash_SaltIsRandom(t *testing.T) {
	a, _ := Hash("same-password")
	b, _ := Hash("same-password")
	require.NotEqual(t, a, b, "same password must hash differently (unique salt)")
}

func TestVerify_MalformedHash(t *testing.T) {
	for name, enc := range map[string]string{
		"empty":         "",
		"not phc":       "plaintext",
		"wrong alg":     "$bcrypt$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA",
		"too few parts": "$argon2id$v=19$m=65536,t=3,p=2",
		"bad base64":    "$argon2id$v=19$m=65536,t=3,p=2$!!!$!!!",
	} {
		t.Run(name, func(t *testing.T) {
			ok, err := Verify("whatever", enc)
			require.False(t, ok)
			require.Error(t, err)
		})
	}
}
