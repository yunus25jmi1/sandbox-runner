// Package objstore stores job logs in an S3-compatible object store.
package objstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Config describes the S3-compatible bucket and credentials.
type Config struct {
	Endpoint  string
	AccessKey string
	SecretKey string
	Bucket    string
	Region    string
	UseSSL    bool
}

// Client is an S3-compatible log store backed by minio-go.
type Client struct {
	mc     *minio.Client
	bucket string
}

// LogKey returns the attempt-fenced object key for a job log. Each attempt
// writes its own object, so a worker that lost its lease cannot overwrite the
// live attempt's log.
func LogKey(tenantID, jobID string, attempt int) string {
	return "logs/" + tenantID + "/" + jobID + "/attempt-" + strconv.Itoa(attempt) + ".log"
}

// New constructs a path-style S3 client. Endpoint may be a bare host:port or an
// http(s) URL; an explicit URL scheme determines TLS.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, errors.New("objstore: bucket is required")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("objstore: access key and secret key are required")
	}
	host, secure, err := parseEndpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, err
	}
	mc, err := minio.New(host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       secure,
		Region:       cfg.Region,
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("objstore: create client: %w", err)
	}
	return &Client{mc: mc, bucket: cfg.Bucket}, nil
}

func parseEndpoint(raw string, useSSL bool) (string, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, errors.New("objstore: endpoint is required")
	}
	if !strings.Contains(raw, "://") {
		if strings.Contains(raw, "/") {
			return "", false, fmt.Errorf("objstore: invalid endpoint %q", raw)
		}
		return raw, useSSL, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false, fmt.Errorf("objstore: parse endpoint: %w", err)
	}
	if u.Host == "" {
		return "", false, fmt.Errorf("objstore: endpoint %q has no host", raw)
	}
	if u.Path != "" && u.Path != "/" {
		return "", false, fmt.Errorf("objstore: endpoint %q must not include a path", raw)
	}
	switch u.Scheme {
	case "http":
		return u.Host, false, nil
	case "https":
		return u.Host, true, nil
	default:
		return "", false, fmt.Errorf("objstore: unsupported endpoint scheme %q", u.Scheme)
	}
}

// PutLog uploads one log object of exactly size bytes.
func (c *Client) PutLog(ctx context.Context, key string, r io.Reader, size int64) error {
	if r == nil {
		return errors.New("put log: nil reader")
	}
	if _, err := c.mc.PutObject(ctx, c.bucket, key, r, size, minio.PutObjectOptions{
		ContentType: "text/plain; charset=utf-8",
	}); err != nil {
		return fmt.Errorf("put log %q: %w", key, err)
	}
	return nil
}

// PresignGet returns a presigned GET URL for one log object.
func (c *Client) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	u, err := c.mc.PresignedGetObject(ctx, c.bucket, key, ttl, nil)
	if err != nil {
		return "", fmt.Errorf("presign get %q: %w", key, err)
	}
	if u == nil {
		return "", fmt.Errorf("presign get %q: empty URL", key)
	}
	return u.String(), nil
}
