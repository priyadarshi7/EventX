// Package media is where picture files live. Catalog never receives them from the browser:
// it hands out a short-lived upload link, the browser sends the file straight to storage, and
// catalog then reads what arrived, checks it, and keeps a copy of its own.
//
// Two places, on purpose:
//   - PRIVATE: uploads, and catalog's checked copy of every picture not yet approved. Reading
//     one needs a signed link that expires.
//   - PUBLIC: approved pictures, which anyone may read.
//
// An upload link can be used again until it expires, so whatever it points at can still
// change. No upload link is ever made for a checked or published name: a picture cannot be
// swapped after it was checked.
package media

import (
	"context"
	"errors"
)

var (
	// ErrNotFound: nothing was uploaded under that name.
	ErrNotFound = errors.New("media: file not found")
	// ErrTooLarge: the file is bigger than the caller is willing to read.
	ErrTooLarge = errors.New("media: file too large")
)

// ContentType is the only kind of file stored. The browser converts every picture to JPEG
// before uploading; CleanJPEG then makes sure no camera data survives.
const ContentType = "image/jpeg"

// Upload is permission to write one file: send an HTTP PUT to URL with exactly these headers.
type Upload struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// Store is the part of object storage catalog needs. S3 implements it.
type Store interface {
	// PresignUpload allows an upload of name into the private area for a few minutes.
	PresignUpload(ctx context.Context, name string) (Upload, error)
	// ReadPrivate returns a private file's bytes, refusing anything over limit.
	ReadPrivate(ctx context.Context, name string, limit int64) ([]byte, error)
	// WritePrivate stores data where only a signed link can read it.
	WritePrivate(ctx context.Context, name string, data []byte) error
	// PrivateLink is an address that shows one private file for a few minutes.
	PrivateLink(ctx context.Context, name string) (string, error)
	// DeletePrivate removes a private file. A missing file is not an error.
	DeletePrivate(ctx context.Context, name string) error
	// Publish stores data under name where the public can read it, and returns its address.
	Publish(ctx context.Context, name string, data []byte) (string, error)
	// Unpublish removes the public copy. A missing file is not an error.
	Unpublish(ctx context.Context, name string) error
}
