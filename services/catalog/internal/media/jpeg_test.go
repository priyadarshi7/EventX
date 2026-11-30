package media_test

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
)

// picture is a real JPEG with some detail, so that its compressed data contains 0xFF bytes.
func picture(t testing.TB) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 120, 90))
	for y := range 90 {
		for x := range 120 {
			img.Set(x, y, color.RGBA{uint8(x * 7), uint8(y * 11), uint8(x * y), 255})
		}
	}
	var b bytes.Buffer
	require.NoError(t, jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}))
	return b.Bytes()
}

func segment(marker byte, body string) []byte {
	n := len(body) + 2
	return append([]byte{0xFF, marker, byte(n >> 8), byte(n)}, body...)
}

// afterStart inserts segments right after the start-of-image marker, where cameras put them.
func afterStart(data []byte, segments ...[]byte) []byte {
	out := bytes.Clone(data[:2])
	for _, s := range segments {
		out = append(out, s...)
	}
	return append(out, data[2:]...)
}

func pixels(t *testing.T, data []byte) image.Image {
	img, err := jpeg.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	return img
}

func TestCleanJPEG_RemovesWhatIsNotThePicture(t *testing.T) {
	original := picture(t)
	dirty := afterStart(original,
		segment(0xE0, "JFIF\x00\x01\x02\x00\x00\x01\x00\x01\x01\x01SECRET-preview-in-jfif"),
		segment(0xE0, "JFXX\x00SECRET-extension-preview"),
		segment(0xE1, "Exif\x00\x00SECRET-gps-position"),
		segment(0xE1, "http://ns.adobe.com/xap/1.0/\x00SECRET-xmp"),
		segment(0xE2, "MPF\x00SECRET-second-picture"),
		segment(0xED, "Photoshop 3.0\x00SECRET-caption"),
		segment(0xFE, "SECRET-comment"),
		segment(0xE2, "ICC_PROFILE\x00\x01\x01colour-profile"),
	)
	dirty = append(dirty, "SECRET-appended-after-the-picture"...)

	clean, err := media.CleanJPEG(dirty)
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "SECRET")
	assert.Contains(t, string(clean), "colour-profile")
	assert.Contains(t, string(clean), "JFIF")
	assert.Equal(t, []byte{0xFF, 0xD9}, clean[len(clean)-2:])
	assert.Equal(t, pixels(t, original), pixels(t, clean), "not one pixel changed")
}

func TestCleanJPEG_LeavesACleanPictureAlone(t *testing.T) {
	original := picture(t)
	clean, err := media.CleanJPEG(original)
	require.NoError(t, err)
	assert.Equal(t, original, clean)
}

func TestCleanJPEG_SeveralScansAndRestartMarkers(t *testing.T) {
	// A hand-made stream: two scans with restart markers and stuffed bytes, a comment
	// between them, and padding before the end marker. Only its structure matters here.
	var in []byte
	in = append(in, 0xFF, 0xD8)
	in = append(in, segment(0xDA, "scan-one")...)
	in = append(in, 0x01, 0xFF, 0x00, 0x02, 0xFF, 0xD0, 0x03, 0xFF, 0xFF, 0xD1, 0x04)
	in = append(in, segment(0xFE, "SECRET")...)
	in = append(in, segment(0xC4, "table")...)
	in = append(in, segment(0xDA, "scan-two")...)
	in = append(in, 0x05, 0x06, 0xFF, 0xFF, 0xD9)

	var want []byte
	want = append(want, 0xFF, 0xD8)
	want = append(want, segment(0xDA, "scan-one")...)
	want = append(want, 0x01, 0xFF, 0x00, 0x02, 0xFF, 0xD0, 0x03, 0xFF, 0xFF, 0xD1, 0x04)
	want = append(want, segment(0xC4, "table")...)
	want = append(want, segment(0xDA, "scan-two")...)
	want = append(want, 0x05, 0x06, 0xFF, 0xFF, 0xD9)

	got, err := media.CleanJPEG(in)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestCleanJPEG_RefusesBrokenData(t *testing.T) {
	good := picture(t)
	for name, data := range map[string][]byte{
		"empty":                 nil,
		"not a picture":         []byte("<script>alert(1)</script>"),
		"cut off":               good[:len(good)/2],
		"no end marker":         good[:len(good)-2],
		"length past the end":   {0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF, 'x'},
		"length too small":      {0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x01, 0xFF, 0xD9},
		"junk between segments": {0xFF, 0xD8, 'x', 0xFF, 0xD9},
		"a second start marker": {0xFF, 0xD8, 0xFF, 0xD8, 0xFF, 0xD9},
	} {
		_, err := media.CleanJPEG(data)
		assert.ErrorIs(t, err, media.ErrNotJPEG, name)
	}
}

// FuzzCleanJPEG: whatever arrives, no crash; and what is accepted does not grow and is
// already clean.
func FuzzCleanJPEG(f *testing.F) {
	f.Add(picture(f))
	f.Add(afterStart(picture(f), segment(0xE1, "Exif\x00\x00secret")))
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x00, 0xFF, 0xFF, 0xD9})
	f.Fuzz(func(t *testing.T, data []byte) {
		clean, err := media.CleanJPEG(data)
		if err != nil {
			return
		}
		require.LessOrEqual(t, len(clean), len(data))
		again, err := media.CleanJPEG(clean)
		require.NoError(t, err)
		require.Equal(t, clean, again)
	})
}
