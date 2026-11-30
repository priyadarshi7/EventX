package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// uploadTTL is how long an upload link works: long enough for a slow connection to send a few
// megabytes, short enough that a leaked link is soon useless.
const uploadTTL = 10 * time.Minute

// viewTTL is how long a link to an unapproved picture works: long enough to look through a
// review page.
const viewTTL = 15 * time.Minute

// Config describes any S3-compatible storage (Supabase Storage, AWS S3, a local stand-in).
type Config struct {
	Endpoint  string // Supabase: https://<ref>.storage.supabase.co/storage/v1/s3
	Region    string
	AccessKey string // full access to every bucket: only catalog may hold it
	SecretKey string
	// UploadBucket receives uploads and holds unapproved pictures. It must be PRIVATE.
	UploadBucket string
	// PublicBucket holds approved pictures and is readable by anyone.
	PublicBucket string
	// PublicURL is the address under which PublicBucket's files are read.
	// Supabase: https://<ref>.supabase.co/storage/v1/object/public/<bucket>
	PublicURL string
}

func (c Config) validate() error {
	var missing []string
	for name, v := range map[string]string{
		"endpoint": c.Endpoint, "region": c.Region, "access key": c.AccessKey, "secret key": c.SecretKey,
		"upload bucket": c.UploadBucket, "public bucket": c.PublicBucket, "public URL": c.PublicURL,
	} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("media: missing %s", strings.Join(missing, ", "))
	}
	for _, u := range []string{c.Endpoint, c.PublicURL} {
		p, err := url.Parse(u)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			return fmt.Errorf("media: %q is not an http(s) address", u)
		}
	}
	if c.UploadBucket == c.PublicBucket {
		// With one bucket the upload link would point at the public file itself.
		return errors.New("media: the upload bucket and the public bucket must be different")
	}
	return nil
}

// S3 implements Store.
type S3 struct {
	cfg     Config
	client  *s3.Client
	presign *s3.PresignClient
}

func NewS3(cfg Config) (*S3, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(cfg.Endpoint),
		Region:       cfg.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		UsePathStyle: true, // host/bucket/key: S3-compatible services rarely offer bucket subdomains
		// Newer SDKs add checksum headers by default, which compatible services (Supabase among
		// them) do not implement, and which a browser would have to reproduce for a presigned PUT.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &S3{cfg: cfg, client: client, presign: s3.NewPresignClient(client)}, nil
}

func (s *S3) PresignUpload(ctx context.Context, name string) (Upload, error) {
	req, err := s.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.UploadBucket),
		Key:         aws.String(name),
		ContentType: aws.String(ContentType),
	}, s3.WithPresignExpires(uploadTTL))
	if err != nil {
		return Upload{}, fmt.Errorf("media: presign %s: %w", name, err)
	}
	headers := map[string]string{"Content-Type": ContentType}
	for k, v := range req.SignedHeader {
		// The browser sets Host and Content-Length itself and refuses to let a page do it.
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Content-Type") || len(v) == 0 {
			continue
		}
		headers[k] = v[0]
	}
	return Upload{URL: req.URL, Headers: headers}, nil
}

func (s *S3) PrivateLink(ctx context.Context, name string) (string, error) {
	req, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.cfg.UploadBucket),
		Key:    aws.String(name),
	}, s3.WithPresignExpires(viewTTL))
	if err != nil {
		return "", fmt.Errorf("media: link to %s: %w", name, err)
	}
	return req.URL, nil
}

func (s *S3) WritePrivate(ctx context.Context, name string, data []byte) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.UploadBucket),
		Key:         aws.String(name),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(ContentType),
	})
	if err != nil {
		return fmt.Errorf("media: write %s: %w", name, err)
	}
	return nil
}

func (s *S3) ReadPrivate(ctx context.Context, name string, limit int64) ([]byte, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.cfg.UploadBucket), Key: aws.String(name)})
	if err != nil {
		var noKey *types.NoSuchKey
		if errors.As(err, &noKey) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("media: read %s: %w", name, err)
	}
	defer out.Body.Close()
	if out.ContentLength != nil && *out.ContentLength > limit {
		return nil, ErrTooLarge
	}
	// The declared length is not trusted: read at most one byte past the limit.
	data, err := io.ReadAll(io.LimitReader(out.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("media: read %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

func (s *S3) Publish(ctx context.Context, name string, data []byte) (string, error) {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.PublicBucket),
		Key:         aws.String(name),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(ContentType),
		// A name is never reused for different bytes, so a copy cannot go out of date. It can
		// outlive a deletion, though, so browsers and CDNs may keep it for a day, not a year.
		CacheControl: aws.String("public, max-age=86400, immutable"),
	})
	if err != nil {
		return "", fmt.Errorf("media: publish %s: %w", name, err)
	}
	return strings.TrimRight(s.cfg.PublicURL, "/") + "/" + name, nil
}

func (s *S3) DeletePrivate(ctx context.Context, name string) error {
	return s.delete(ctx, s.cfg.UploadBucket, name)
}

func (s *S3) Unpublish(ctx context.Context, name string) error {
	return s.delete(ctx, s.cfg.PublicBucket, name)
}

func (s *S3) delete(ctx context.Context, bucket, name string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(name)})
	var noKey *types.NoSuchKey
	if err == nil || errors.As(err, &noKey) {
		return nil
	}
	return fmt.Errorf("media: delete %s/%s: %w", bucket, name, err)
}
