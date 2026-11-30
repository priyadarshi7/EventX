package media

import (
	"bytes"
	"errors"
)

// ErrNotJPEG: the data is not a complete JPEG picture.
var ErrNotJPEG = errors.New("media: not a complete JPEG picture")

// JPEG marker codes (the byte after 0xFF).
const (
	markerSOF0  = 0xC0 // first of the frame and table markers, 0xC0..0xCF
	markerSOFn  = 0xCF
	markerSOI   = 0xD8 // start of image
	markerEOI   = 0xD9 // end of image
	markerSOS   = 0xDA // start of scan: compressed picture data follows
	markerDQT   = 0xDB
	markerDNL   = 0xDC
	markerDRI   = 0xDD
	markerAPP0  = 0xE0 // JFIF
	markerAPP2  = 0xE2 // colour profile
	markerAPP14 = 0xEE // Adobe colour transform
)

// CleanJPEG returns the picture with only what is needed to show it. A JPEG is a list of
// labelled segments, and cameras put the location, device and time in some of them. This
// keeps the segments on an ALLOW list and drops every other: EXIF and XMP, comments, preview
// pictures, and anything appended after the end of the image.
//
// The compressed picture data is copied untouched, so it costs almost no processing and loses
// no quality. It does not prove that data can be decoded.
//
// Dropping EXIF also drops its "rotate me" flag. The web app turns pictures upright before
// uploading.
func CleanJPEG(data []byte) ([]byte, error) {
	if len(data) < 2 || data[0] != 0xFF || data[1] != markerSOI {
		return nil, ErrNotJPEG
	}
	out := make([]byte, 0, len(data))
	out = append(out, 0xFF, markerSOI)
	for i := 2; ; {
		// A marker is 0xFF, possibly more 0xFF as padding, then its code.
		if i >= len(data) || data[i] != 0xFF {
			return nil, ErrNotJPEG
		}
		for i < len(data) && data[i] == 0xFF {
			i++
		}
		if i >= len(data) {
			return nil, ErrNotJPEG
		}
		marker := data[i]
		i++
		if marker == markerEOI {
			return append(out, 0xFF, markerEOI), nil // whatever follows is left behind
		}
		// Every other marker that may appear here is followed by a length that counts itself.
		if marker < markerSOF0 || (marker >= 0xD0 && marker <= markerSOI) || i+2 > len(data) {
			return nil, ErrNotJPEG
		}
		n := int(data[i])<<8 | int(data[i+1])
		if n < 2 || i+n > len(data) {
			return nil, ErrNotJPEG
		}
		body := data[i+2 : i+n]
		i += n
		if kept, ok := wanted(marker, body); ok {
			size := len(kept) + 2
			out = append(out, 0xFF, marker, byte(size>>8), byte(size))
			out = append(out, kept...)
		}
		if marker == markerSOS {
			// The data runs to the next real marker. Inside it, 0xFF00 stands for a plain
			// 0xFF byte and 0xFFD0..D7 are restart points; both belong to the data.
			start := i
			for i+1 < len(data) {
				if next := data[i+1]; data[i] == 0xFF && next != 0x00 && next != 0xFF && (next < 0xD0 || next > 0xD7) {
					break
				}
				i++
			}
			out = append(out, data[start:i]...)
		}
	}
}

// wanted decides whether a segment is kept, and in what form.
func wanted(marker byte, body []byte) ([]byte, bool) {
	switch {
	case marker >= markerSOF0 && marker <= markerSOFn, // frame headers and Huffman tables
		marker == markerSOS, marker == markerDQT, marker == markerDNL, marker == markerDRI:
		return body, true
	case marker == markerAPP0 && len(body) >= 14 && bytes.HasPrefix(body, []byte("JFIF\x00")):
		// Keep the header, but not the preview picture it may carry: the last two bytes are
		// the preview's width and height.
		return append(bytes.Clone(body[:12]), 0, 0), true
	case marker == markerAPP2 && bytes.HasPrefix(body, []byte("ICC_PROFILE\x00")):
		return body, true // without it some colours would look wrong
	case marker == markerAPP14 && len(body) >= 12 && bytes.HasPrefix(body, []byte("Adobe")):
		return body[:12], true
	}
	return nil, false
}
