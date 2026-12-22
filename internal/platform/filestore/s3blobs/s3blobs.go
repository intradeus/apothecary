// Package s3blobs is a blob backend (filestore.Backend) on any S3-compatible
// object store: AWS S3, R2, RustFS and the like. Keys keep the volume's
// layout, <prefix>/<sha[:2]>/<sha>; a sweep's claims live beside them under
// <prefix>/sweep/<sha>. Object storage has no rename and no settable mtime,
// so freshness is an object's LastModified (a self-copy refreshes it) and a
// sweep claims a blob with a conditional create
// (docs/notes/2026-12-22-file-blobs-can-live-in-object-storage.md).
package s3blobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Config is where the blobs live and how to reach them.
type Config struct {
	// Endpoint is the store's URL (https://s3.example.com); "" is AWS S3's
	// own for the region.
	Endpoint string
	Region   string
	Bucket   string
	// Prefix is prepended to every key, so several stores can share a
	// bucket; "" keeps them at its root. Slashes at either end are dropped.
	Prefix string
	// PathStyle addresses the bucket in the path (endpoint/bucket/key), as
	// most self-hosted stores want, rather than as a host name.
	PathStyle bool
	// AccessKeyID and SecretAccessKey are a static key pair; both empty,
	// the SDK's default chain is asked (env, shared config, web identity —
	// IRSA —, pod identity, instance metadata).
	AccessKeyID     string
	SecretAccessKey string
	// SpoolDir is the local directory Open and PutStream spool through:
	// each file is unlinked as it is made, so nothing is left behind.
	SpoolDir string
}

// Backend is the S3 blob backend.
type Backend struct {
	client *s3.Client
	bucket string
	prefix string // "" or ending in "/"
	spool  string
	// staleAfter is how old, by the store's clock, a claim must be to have
	// been left by a sweep that died: Retain stops waiting for it and the
	// next sweep removes it. One blob's claim, check and delete take
	// milliseconds, bounded by metaTimeout.
	staleAfter time.Duration
	// poll is how often Retain looks again at a claim it waits for.
	poll time.Duration
}

// DefaultRegion is the region when none is set: what AWS signs for when the
// store has no regions, as most self-hosted ones do not.
const DefaultRegion = "us-east-1"

// Request deadlines: the Blobs API carries no context, so each call bounds
// its own. A transfer moves up to a capped file; everything else is a
// header's worth.
const (
	metaTimeout     = 30 * time.Second
	transferTimeout = 10 * time.Minute
)

// New connects to the bucket and checks it is there (HeadBucket), so a
// wrong endpoint, bucket or key refuses boot rather than the first upload.
// Errors name the bucket and endpoint, never the keys.
func New(ctx context.Context, cfg Config) (*Backend, error) {
	where := cfg.Endpoint
	if where == "" {
		where = "the region's AWS endpoint"
	}
	if cfg.Bucket == "" {
		return nil, errors.New("blobs: no bucket configured")
	}
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	if cfg.SpoolDir == "" {
		cfg.SpoolDir = os.TempDir()
	}
	if err := os.MkdirAll(cfg.SpoolDir, 0o700); err != nil {
		return nil, fmt.Errorf("blobs: spool directory: %w", err)
	}
	opts := []func(*config.LoadOptions) error{config.WithRegion(cfg.Region)}
	if cfg.AccessKeyID != "" {
		opts = append(opts, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, "")))
	}
	awsCfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("blobs: bucket %q at %s: %w", cfg.Bucket, where, err)
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
		}
		o.UsePathStyle = cfg.PathStyle
		// Checksums only where the API demands one: third-party stores
		// differ on the newer defaults. Put sends its own SHA-256, and Open
		// verifies every byte it serves.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	b := &Backend{
		client: client, bucket: cfg.Bucket, spool: cfg.SpoolDir,
		staleAfter: 10 * time.Minute, poll: 100 * time.Millisecond,
	}
	if p := strings.Trim(cfg.Prefix, "/"); p != "" {
		b.prefix = p + "/"
	}
	hctx, cancel := context.WithTimeout(ctx, metaTimeout)
	defer cancel()
	if _, err := client.HeadBucket(hctx, &s3.HeadBucketInput{Bucket: aws.String(cfg.Bucket)}); err != nil {
		return nil, fmt.Errorf("blobs: bucket %q at %s: %w", cfg.Bucket, where, err)
	}
	return b, nil
}
