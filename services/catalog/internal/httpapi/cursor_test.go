package httpapi

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCursor_RoundTrip(t *testing.T) {
	// Postgres keeps microseconds; make sure sub-second precision survives.
	at := time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC)
	id := uuid.New()

	gotAt, gotID, err := decodeCursor(encodeCursor(at, id))

	require.NoError(t, err)
	assert.True(t, at.Equal(gotAt))
	assert.Equal(t, id, gotID)
}

func TestCursor_NonUTCInputIsNormalised(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	at := time.Date(2026, 3, 4, 10, 0, 0, 0, ist)

	gotAt, _, err := decodeCursor(encodeCursor(at, uuid.New()))

	require.NoError(t, err)
	assert.True(t, at.Equal(gotAt), "same instant regardless of zone")
}

func TestDecodeCursor_Invalid(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

	for name, in := range map[string]string{
		"not base64":    "%%%",
		"no separator":  enc("hello"),
		"bad time":      enc("yesterday|" + uuid.NewString()),
		"bad uuid":      enc("2026-01-01T00:00:00Z|nope"),
		"empty":         "",
		"padded base64": enc("x") + "==", // RawURLEncoding rejects padding
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := decodeCursor(in)
			assert.Error(t, err)
		})
	}
}
