// Command storagecheck tries the picture storage settings against the real service, so a
// wrong key or bucket setting shows up here and not on a partner's first upload.
//
//	python scripts/run_service.py storagecheck
//
// It writes a few test files, checks what can and cannot be done with them, and deletes
// them again.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
)

func main() {
	if err := run(); err != nil {
		fmt.Println("FAILED:", err)
		os.Exit(1)
	}
	fmt.Println("\nPicture storage is set up correctly.")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run() error {
	cfg := media.Config{
		Endpoint:     os.Getenv("S3_ENDPOINT"),
		Region:       os.Getenv("S3_REGION"),
		AccessKey:    os.Getenv("S3_ACCESS_KEY_ID"),
		SecretKey:    os.Getenv("S3_SECRET_ACCESS_KEY"),
		UploadBucket: envOr("S3_UPLOAD_BUCKET", "event-uploads"),
		PublicBucket: envOr("S3_PUBLIC_BUCKET", "event-images"),
		PublicURL:    os.Getenv("S3_PUBLIC_URL"),
	}
	store, err := media.NewS3(cfg)
	if err != nil {
		return fmt.Errorf("%w (set the S3_ values in .env)", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	origin := envOr("FRONTEND_URL", "http://localhost:3000")
	name := "storagecheck/" + uuid.NewString() + ".jpg"
	kept, oversized := "checked/"+name, "storagecheck/"+uuid.NewString()+"-big.jpg"
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		return err
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		for _, private := range []string{name, kept, oversized} {
			if err := store.DeletePrivate(cleanup, private); err != nil {
				fmt.Println("warning: test file not removed:", err)
			}
		}
		if err := store.Unpublish(cleanup, name); err != nil {
			fmt.Println("warning: test picture not removed:", err)
		}
	}()

	up, err := store.PresignUpload(ctx, name)
	if err != nil {
		return err
	}
	// 1. The browser asks permission before a cross-origin PUT (CORS).
	pre, err := call(ctx, http.MethodOptions, up.URL, nil, map[string]string{
		"Origin": origin, "Access-Control-Request-Method": "PUT", "Access-Control-Request-Headers": "content-type",
	})
	if err != nil {
		return fmt.Errorf("reach storage: %w", err)
	}
	if allow := pre.header.Get("Access-Control-Allow-Origin"); pre.status >= 300 || (allow != "*" && allow != origin) {
		return fmt.Errorf("storage does not let %s upload from a browser (status %d, allow-origin %q)", origin, pre.status, allow)
	}
	step("browsers at " + origin + " may upload")

	// 2. The upload itself, exactly as the browser sends it.
	headers := map[string]string{"Origin": origin}
	for k, v := range up.Headers {
		headers[k] = v
	}
	res, err := call(ctx, http.MethodPut, up.URL, picture.Bytes(), headers)
	if err != nil {
		return err
	}
	if res.status >= 300 {
		return fmt.Errorf("upload refused (status %d): %s. Check the keys, region and that bucket %q exists", res.status, res.body, cfg.UploadBucket)
	}
	step("upload link works")

	data, err := store.ReadPrivate(ctx, name, 1<<20)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, picture.Bytes()) {
		return fmt.Errorf("the file read back differs from the file sent (%d bytes, sent %d)", len(data), picture.Len())
	}
	step("the upload can be read back unchanged")

	// 3. Uploads must NOT be readable by the public.
	public := strings.TrimRight(cfg.PublicURL, "/")
	if private, ok := strings.CutSuffix(public, "/"+cfg.PublicBucket); ok {
		res, err := call(ctx, http.MethodGet, private+"/"+cfg.UploadBucket+"/"+name, nil, nil)
		if err != nil {
			return err
		}
		if res.status < 300 {
			return fmt.Errorf("bucket %q is public: make it private", cfg.UploadBucket)
		}
		step("uploads are private")
	}

	// 4. Unapproved pictures are kept privately and viewed through a signed link.
	if err := store.WritePrivate(ctx, kept, data); err != nil {
		return err
	}
	link, err := store.PrivateLink(ctx, kept)
	if err != nil {
		return err
	}
	res, err = call(ctx, http.MethodGet, link, nil, nil)
	if err != nil {
		return err
	}
	if res.status != http.StatusOK || !bytes.Equal([]byte(res.body), data) {
		return fmt.Errorf("a signed link does not show a private file (status %d): %s", res.status, res.body)
	}
	if t := res.header.Get("Content-Type"); t != media.ContentType {
		return fmt.Errorf("a private picture is served as %q, want %q", t, media.ContentType)
	}
	if unsigned, _, _ := strings.Cut(link, "?"); unsigned != link {
		res, err = call(ctx, http.MethodGet, unsigned, nil, nil)
		if err != nil {
			return err
		}
		if res.status < 300 {
			return fmt.Errorf("a private file can be read without a signature: make bucket %q private", cfg.UploadBucket)
		}
	}
	step("unapproved pictures show only through signed links")

	// 5. Storage itself must refuse a file that is too big: an upload link does not limit size.
	big, err := store.PresignUpload(ctx, oversized)
	if err != nil {
		return err
	}
	// The answer is not trusted either way (storage may just drop the connection): what
	// matters is whether the file is there afterwards.
	_, sendErr := call(ctx, http.MethodPut, big.URL, make([]byte, 4<<20), big.Headers)
	switch _, err := store.ReadPrivate(ctx, oversized, 8<<20); {
	case err == nil:
		return fmt.Errorf("bucket %q accepted a 4 MB file: set its file size limit to 3 MB", cfg.UploadBucket)
	case !errors.Is(err, media.ErrNotFound):
		return fmt.Errorf("could not tell whether an oversized upload was refused (send: %v): %w", sendErr, err)
	}
	step("uploads over the size limit are refused")

	// 6. Published pictures must be readable by anyone.
	address, err := store.Publish(ctx, name, data)
	if err != nil {
		return fmt.Errorf("%w. Check that bucket %q exists", err, cfg.PublicBucket)
	}
	res, err = call(ctx, http.MethodGet, address, nil, nil)
	if err != nil {
		return err
	}
	if res.status != http.StatusOK || !bytes.Equal([]byte(res.body), data) {
		return fmt.Errorf("the published picture cannot be read at %s (status %d): make bucket %q public and check S3_PUBLIC_URL", address, res.status, cfg.PublicBucket)
	}
	if t := res.header.Get("Content-Type"); t != media.ContentType {
		return fmt.Errorf("published picture is served as %q, want %q", t, media.ContentType)
	}
	step("published pictures are public")
	return nil
}

type reply struct {
	status int
	header http.Header
	body   string
}

func call(ctx context.Context, method, url string, body []byte, headers map[string]string) (reply, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return reply{}, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return reply{resp.StatusCode, resp.Header, string(b)}, err
}

func step(what string) { fmt.Println("  ok  ", what) }
