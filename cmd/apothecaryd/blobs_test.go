package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"apothecary/internal/platform/config"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/filestore/s3blobs/s3test"
)

// With nothing configured the blobs are where they always were: under
// <RunsDir>/blobs.
func TestBlobsDefaultToTheRunsVolume(t *testing.T) {
	dir := t.TempDir()
	blobs, err := openBlobs(context.Background(), &config.Boot{RunsDir: dir, Blobs: config.Blobs{Backend: config.BlobsFilesystem}})
	if err != nil {
		t.Fatal(err)
	}
	sha, err := blobs.Put([]byte("on the volume"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "blobs", sha[:2], sha)); err != nil {
		t.Errorf("the blob is not on the volume: %v", err)
	}
}

// A bucket that cannot be reached refuses boot, naming the bucket and the
// endpoint and never the secret key.
func TestAnUnreachableBucketRefusesBoot(t *testing.T) {
	boot := &config.Boot{RunsDir: t.TempDir(), Blobs: config.Blobs{Backend: config.BlobsS3, S3: config.S3Bucket{
		Endpoint: "http://127.0.0.1:1", Bucket: "files", PathStyle: true, AccessKeyID: "id", SecretAccessKey: "hush",
	}}}
	_, err := openBlobs(context.Background(), boot)
	if err == nil || !strings.Contains(err.Error(), `"files"`) || !strings.Contains(err.Error(), "http://127.0.0.1:1") || strings.Contains(err.Error(), "hush") {
		t.Errorf("err = %v", err)
	}
}

// bucketEnv points the environment the CLI reads at a new bucket of the
// test server, with a runs volume of its own.
func bucketEnv(t *testing.T) (runs, bucket string) {
	t.Helper()
	runs, bucket = t.TempDir(), s3test.Bucket(t)
	for k, v := range map[string]string{
		"APOTHECARY_POSTGRES_DSN": "postgres://unused@localhost/db", "APOTHECARY_RUNS_DIR": runs,
		"APOTHECARY_BLOBS_S3_ENDPOINT": s3test.Endpoint(t), "APOTHECARY_BLOBS_S3_BUCKET": bucket,
		"APOTHECARY_BLOBS_S3_PREFIX": "blobs", "APOTHECARY_BLOBS_S3_PATH_STYLE": "on",
		"APOTHECARY_BLOBS_S3_ACCESS_KEY_ID": s3test.AccessKey, "APOTHECARY_BLOBS_S3_SECRET_ACCESS_KEY": s3test.SecretKey,
	} {
		t.Setenv(k, v)
	}
	return runs, bucket
}

func bucketKeys(t *testing.T, bucket string) []string {
	t.Helper()
	out, err := s3test.Client(t).ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range out.Contents {
		keys = append(keys, aws.ToString(o.Key))
	}
	return keys
}

// Configured for S3, the engine's blobs land in the bucket, not on the
// volume.
func TestBlobsOnS3LandInTheBucket(t *testing.T) {
	runs, bucket := bucketEnv(t)
	boot, err := config.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := openBlobs(context.Background(), boot)
	if err != nil {
		t.Fatal(err)
	}
	sha, err := blobs.Put([]byte("in the bucket"))
	if err != nil {
		t.Fatal(err)
	}
	if keys := bucketKeys(t, bucket); len(keys) != 1 || keys[0] != "blobs/"+sha[:2]+"/"+sha {
		t.Errorf("bucket keys = %v", keys)
	}
	if _, err := os.Stat(filepath.Join(runs, "blobs")); !os.IsNotExist(err) {
		t.Errorf("the volume got a blob store: %v", err)
	}
}

// `blobs copy` takes the volume's blobs to the bucket, then finds them
// there when run again; the volume keeps its copies.
func TestBlobsCopyCommand(t *testing.T) {
	runs, bucket := bucketEnv(t)
	// The engine still serves from the volume: the copy goes regardless.
	t.Setenv("APOTHECARY_BLOBS_BACKEND", "filesystem")
	volume := filestore.NewBlobs(runs)
	var shas []string
	for _, s := range []string{"a", "b", "c"} {
		sha, err := volume.Put([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		shas = append(shas, sha)
	}
	if got := stdout(t, func() {
		if err := cmdBlobs([]string{"copy"}); err != nil {
			t.Error(err)
		}
	}); !strings.Contains(got, "3 copied, 0 already in the bucket, 0 failed") {
		t.Errorf("first copy = %q", got)
	}
	if keys := bucketKeys(t, bucket); len(keys) != 3 {
		t.Errorf("bucket keys = %v", keys)
	}
	if got := stdout(t, func() {
		if err := cmdBlobs([]string{"copy"}); err != nil {
			t.Error(err)
		}
	}); !strings.Contains(got, "0 copied, 3 already in the bucket") {
		t.Errorf("second copy = %q", got)
	}
	for _, sha := range shas {
		if !volume.Has(sha) {
			t.Errorf("the copy took %s off the volume", sha)
		}
	}
}

// The command needs its one argument and a bucket to copy to.
func TestBlobsCopyRefusals(t *testing.T) {
	clearBlobsEnv(t)
	t.Setenv("APOTHECARY_POSTGRES_DSN", "postgres://unused@localhost/db")
	t.Setenv("APOTHECARY_RUNS_DIR", t.TempDir())
	for _, args := range [][]string{nil, {"move"}, {"copy", "now"}} {
		if err := cmdBlobs(args); err == nil || !strings.Contains(err.Error(), "usage: apothecaryd blobs copy") {
			t.Errorf("%v = %v", args, err)
		}
	}
	if err := cmdBlobs([]string{"copy"}); err == nil || !strings.Contains(err.Error(), "APOTHECARY_BLOBS_S3_BUCKET") {
		t.Errorf("no bucket = %v", err)
	}
	t.Setenv("APOTHECARY_BLOBS_BACKEND", "gcs")
	if err := cmdBlobs([]string{"copy"}); err == nil || !strings.Contains(err.Error(), "APOTHECARY_BLOBS_BACKEND") {
		t.Errorf("a bad config = %v", err)
	}
	t.Setenv("APOTHECARY_BLOBS_BACKEND", "")
	t.Setenv("APOTHECARY_BLOBS_S3_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("APOTHECARY_BLOBS_S3_BUCKET", "files")
	// A key pair, so no credential chain is asked (instance metadata waits).
	t.Setenv("APOTHECARY_BLOBS_S3_ACCESS_KEY_ID", "id")
	t.Setenv("APOTHECARY_BLOBS_S3_SECRET_ACCESS_KEY", "hush")
	if err := cmdBlobs([]string{"copy"}); err == nil || !strings.Contains(err.Error(), `"files"`) {
		t.Errorf("an unreachable bucket = %v", err)
	}
}

func clearBlobsEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"BACKEND", "S3_ENDPOINT", "S3_REGION", "S3_BUCKET", "S3_PREFIX", "S3_PATH_STYLE", "S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY"} {
		t.Setenv("APOTHECARY_BLOBS_"+k, "")
	}
}
