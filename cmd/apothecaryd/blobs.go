package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"apothecary/internal/platform/config"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/filestore/s3blobs"
)

// openBlobs is the blob store the boot configuration names: the runs
// volume, as ever, unless the S3 backend is chosen.
func openBlobs(ctx context.Context, boot *config.Boot) (*filestore.Blobs, error) {
	if boot.Blobs.Backend != config.BlobsS3 {
		return filestore.NewBlobs(boot.RunsDir), nil
	}
	b, err := openBucket(ctx, boot)
	if err != nil {
		return nil, err
	}
	return filestore.NewBlobsOn(b, filestore.SweepGrace), nil
}

// openBucket is the S3 backend on the configured bucket, spooling under
// the runs volume. Its error names the bucket and endpoint, never the keys.
func openBucket(ctx context.Context, boot *config.Boot) (*s3blobs.Backend, error) {
	s := boot.Blobs.S3
	return s3blobs.New(ctx, s3blobs.Config{
		Endpoint: s.Endpoint, Region: s.Region, Bucket: s.Bucket, Prefix: s.Prefix, PathStyle: s.PathStyle,
		AccessKeyID: s.AccessKeyID, SecretAccessKey: s.SecretAccessKey,
		SpoolDir: filepath.Join(boot.RunsDir, "tmp", "blobs"),
	})
}

// cmdBlobs is `apothecaryd blobs copy`: every blob on the runs volume that
// the bucket lacks is copied there and checked. Re-runnable; it deletes
// nothing. It reads the bucket from APOTHECARY_BLOBS_S3_* whatever
// APOTHECARY_BLOBS_BACKEND says, so the copy can run while the engine still
// serves from the volume (docs/notes/2026-12-22-file-blobs-can-live-in-object-storage.md).
func cmdBlobs(args []string) error {
	if len(args) != 1 || args[0] != "copy" {
		return errors.New("usage: apothecaryd blobs copy")
	}
	boot, err := config.FromEnv()
	if err != nil {
		return err
	}
	if boot.Blobs.S3.Bucket == "" {
		return errors.New("blobs copy: no bucket to copy to: set APOTHECARY_BLOBS_S3_BUCKET and the rest of APOTHECARY_BLOBS_S3_*")
	}
	bucket, err := openBucket(context.Background(), boot)
	if err != nil {
		return err
	}
	src := filestore.NewBlobs(boot.RunsDir)
	res, err := filestore.CopyBlobs(src, filestore.NewBlobsOn(bucket, filestore.SweepGrace), func(sha string, err error) {
		fmt.Fprintf(os.Stderr, "blob %s: %v\n", sha, err)
	})
	fmt.Printf("blobs copy: %d copied, %d already in the bucket, %d failed\n", res.Copied, res.Present, res.Failed)
	return err
}
