package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// The blob backends APOTHECARY_BLOBS_BACKEND names.
const (
	BlobsFilesystem = "filesystem"
	BlobsS3         = "s3"
)

// maxS3Object is the most one S3 PUT stores: the S3 backend uploads each
// blob in one, so no cap may exceed it.
const maxS3Object = 5 << 30

// Blobs is the blob store's part of the boot configuration. Never print it
// whole: it holds the secret key.
type Blobs struct {
	// Backend is BlobsFilesystem (under RunsDir, the default) or BlobsS3
	// (APOTHECARY_BLOBS_BACKEND). Unset, it is s3 when a bucket is set; set
	// to filesystem, the S3 settings are still read — `blobs copy` copies
	// to them while the engine serves from the volume.
	Backend string
	S3      S3Bucket
}

// S3Bucket is the bucket: APOTHECARY_BLOBS_S3_*.
type S3Bucket struct {
	Endpoint string // _ENDPOINT, an http(s) URL; "" is AWS S3's own
	Region   string // _REGION; "" is us-east-1 (s3blobs.DefaultRegion)
	Bucket   string // _BUCKET
	// Prefix is prepended to every key (_PREFIX), slashes at either end
	// dropped; "" keeps the blobs at the bucket's root.
	Prefix    string
	PathStyle bool // _PATH_STYLE, on|off (default off)
	// AccessKeyID and SecretAccessKey (_ACCESS_KEY_ID, _SECRET_ACCESS_KEY)
	// are a static key pair, both or neither; neither, the SDK's default
	// chain is asked (IRSA, pod identity, instance metadata).
	AccessKeyID     string
	SecretAccessKey string
}

// blobsFromEnv reads APOTHECARY_BLOBS_*. Its errors never quote the keys.
func (b *Boot) blobsFromEnv() error {
	env := func(name string) string { return strings.TrimSpace(os.Getenv("APOTHECARY_BLOBS_" + name)) }
	s3 := S3Bucket{
		Endpoint:        env("S3_ENDPOINT"),
		Region:          env("S3_REGION"),
		Bucket:          env("S3_BUCKET"),
		Prefix:          strings.Trim(env("S3_PREFIX"), "/"),
		AccessKeyID:     env("S3_ACCESS_KEY_ID"),
		SecretAccessKey: env("S3_SECRET_ACCESS_KEY"),
	}
	if s3.Endpoint != "" {
		u, err := url.Parse(s3.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("config: APOTHECARY_BLOBS_S3_ENDPOINT must be an http(s) URL, got %q", s3.Endpoint)
		}
	}
	if s3.Prefix != "" {
		for seg := range strings.SplitSeq(s3.Prefix, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return fmt.Errorf("config: APOTHECARY_BLOBS_S3_PREFIX must be path segments with no empty, . or .. one, got %q", s3.Prefix)
			}
		}
	}
	switch v := env("S3_PATH_STYLE"); v {
	case "", "off":
	case "on":
		s3.PathStyle = true
	default:
		return fmt.Errorf("config: APOTHECARY_BLOBS_S3_PATH_STYLE must be on or off, got %q", v)
	}
	if (s3.AccessKeyID == "") != (s3.SecretAccessKey == "") {
		return errors.New("config: APOTHECARY_BLOBS_S3_ACCESS_KEY_ID and APOTHECARY_BLOBS_S3_SECRET_ACCESS_KEY go together: set both, or neither for the ambient credentials")
	}
	backend := env("BACKEND")
	switch backend {
	case "":
		backend = BlobsFilesystem
		if s3.Bucket != "" {
			backend = BlobsS3
		}
	case BlobsFilesystem:
	case BlobsS3:
		if s3.Bucket == "" {
			return errors.New("config: APOTHECARY_BLOBS_BACKEND=s3 needs APOTHECARY_BLOBS_S3_BUCKET")
		}
	default:
		return fmt.Errorf("config: APOTHECARY_BLOBS_BACKEND must be filesystem or s3, got %q", backend)
	}
	if s3.Bucket != "" && max(b.UploadMaxBytes, b.SnapshotMaxBytes) > maxS3Object {
		return errors.New("config: with an S3 bucket, APOTHECARY_UPLOAD_MAX_BYTES and APOTHECARY_SNAPSHOT_MAX_BYTES must be at most 5 GiB (one PUT per blob)")
	}
	b.Blobs = Blobs{Backend: backend, S3: s3}
	return nil
}
