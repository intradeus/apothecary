package s3blobs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/filestore/blobtest"
	"apothecary/internal/platform/filestore/s3blobs/s3test"
)

// open is a backend on a new bucket of the test server.
func open(t *testing.T, bucket, prefix string) *Backend {
	t.Helper()
	b, err := New(context.Background(), Config{
		Endpoint: s3test.Endpoint(t), Bucket: bucket, Prefix: prefix, PathStyle: true,
		AccessKeyID: s3test.AccessKey, SecretAccessKey: s3test.SecretKey,
		SpoolDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// raw writes a key with no condition, beneath the backend.
func raw(t *testing.T, b *Backend, key string, data []byte) {
	t.Helper()
	if _, err := b.client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(key), Body: bytes.NewReader(data),
	}); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, b *Backend, key string) {
	t.Helper()
	if _, err := b.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(key),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestS3BackendContract(t *testing.T) {
	blobtest.RunContract(t, func(t *testing.T) blobtest.Fixture {
		b := open(t, s3test.Bucket(t), "blobs")
		return blobtest.Fixture{
			Backend: b,
			Corrupt: func(t *testing.T, sha string, data []byte) { raw(t, b, b.key(sha), data) },
			Remove:  func(t *testing.T, sha string) { remove(t, b, b.key(sha)) },
		}
	})
}

func put(t *testing.T, blobs *filestore.Blobs, s string) string {
	t.Helper()
	sha, err := blobs.Put([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

// A claim a live sweep holds makes Retain wait for the sweep's decision:
// the blob kept, Retain succeeds; the blob deleted, it is gone.
func TestRetainWaitsOutAFreshClaim(t *testing.T) {
	b := open(t, s3test.Bucket(t), "")
	blobs := filestore.NewBlobsOn(b, time.Hour)
	for _, kept := range []bool{true, false} {
		sha := put(t, blobs, "claimed, kept="+map[bool]string{true: "yes", false: "no"}[kept])
		raw(t, b, b.claim(sha), nil)
		done := make(chan error, 1)
		go func() { done <- blobs.Retain(sha) }()
		select {
		case err := <-done:
			t.Fatalf("kept=%v: Retain returned under a claim: %v", kept, err)
		case <-time.After(5 * b.poll):
		}
		if !kept {
			remove(t, b, b.key(sha))
		}
		remove(t, b, b.claim(sha))
		err := <-done
		if kept && err != nil {
			t.Errorf("claim released, blob kept: %v", err)
		}
		if !kept && !errors.Is(err, filestore.ErrContentGone) {
			t.Errorf("claim released, blob deleted: %v", err)
		}
	}
}

// A claim older than the stale bound was left by a sweep that died: Retain
// does not wait for it, a sweep removes it, and one already holding it is
// skipped until then.
func TestAStaleClaimIsSettled(t *testing.T) {
	b := open(t, s3test.Bucket(t), "p")
	blobs := filestore.NewBlobsOn(b, blobtest.Grace)
	sha := put(t, blobs, "stale claim")
	raw(t, b, b.claim(sha), nil)
	time.Sleep(blobtest.Grace + 1500*time.Millisecond)

	// Fresh, the claim is another sweep's: this one leaves the blob be.
	if n, err := blobs.Sweep(nil); n != 0 || err != nil {
		t.Fatalf("sweep under another's claim = %d, %v", n, err)
	}
	if !blobs.Has(sha) {
		t.Fatal("a claimed blob went")
	}
	b.stale = time.Second
	start := time.Now()
	if err := blobs.Retain(sha); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("Retain waited %v on a stale claim", took)
	}
	// The sweep removes the stale claim; the blob, just retained, stays.
	if n, err := blobs.Sweep(nil); n != 0 || err != nil {
		t.Errorf("sweep = %d, %v", n, err)
	}
	if _, err := b.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(b.claim(sha)),
	}); status(err) != 404 {
		t.Errorf("the stale claim is still there: %v", err)
	}
	if !blobs.Has(sha) {
		t.Error("a retained blob went")
	}
}

// Two prefixes in one bucket are two stores; keys under the prefix that
// are not blobs are neither listed nor swept.
func TestPrefixesAndForeignKeys(t *testing.T) {
	bucket := s3test.Bucket(t)
	a, nested := open(t, bucket, "/a/"), open(t, bucket, "a/b")
	inA := filestore.NewBlobsOn(a, blobtest.Grace)
	inNested := filestore.NewBlobsOn(nested, blobtest.Grace)
	sha := put(t, inA, "only in a")
	if inNested.Has(sha) {
		t.Error("a blob of a/ is had by a/b/")
	}
	put(t, inNested, "only in a/b")
	for _, key := range []string{"a/readme", "a/zz/" + sha, "a/" + sha[:2] + "/" + strings.ToUpper(sha), "a/x/y/z"} {
		raw(t, a, key, []byte("foreign"))
	}
	var listed []string
	if err := inA.List(func(sha string, _ time.Time) error { listed = append(listed, sha); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0] != sha {
		t.Errorf("a/ lists %v, want only %s", listed, sha)
	}
	time.Sleep(blobtest.Grace + 1500*time.Millisecond)
	if n, err := inA.Sweep(nil); n != 1 || err != nil {
		t.Errorf("sweep of a/ = %d, %v; want its one blob", n, err)
	}
	out, err := a.client.ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	if err != nil {
		t.Fatal(err)
	}
	if n := aws.ToInt32(out.KeyCount); n != 5 {
		t.Errorf("%d keys left, want the 4 foreign ones and a/b's blob", n)
	}
}

// Spooled files are unlinked as they are made: none outlives its handle.
func TestTheSpoolStaysEmpty(t *testing.T) {
	b := open(t, s3test.Bucket(t), "")
	blobs := filestore.NewBlobsOn(b, time.Hour)
	sha, _, err := blobs.PutStream(strings.NewReader("spooled"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := blobs.PutStream(strings.NewReader("too large"), 3); !errors.Is(err, filestore.ErrTooLarge) {
		t.Fatal(err)
	}
	f, err := blobs.Open(sha)
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(b.spool); len(left) != 0 {
		t.Errorf("spool holds %d files with a handle open", len(left))
	}
	if data, _ := io.ReadAll(f); string(data) != "spooled" {
		t.Errorf("read %q", data)
	}
	f.Close()
}

// A store that cannot be reached is an error, never "content gone": the
// bytes may be there.
func TestAnUnreachableStore(t *testing.T) {
	b := open(t, s3test.Bucket(t), "")
	blobs := filestore.NewBlobsOn(b, time.Hour)
	sha := put(t, blobs, "out of reach")
	b.client = s3.New(s3.Options{
		BaseEndpoint: aws.String("http://127.0.0.1:1"), Region: "us-east-1", UsePathStyle: true,
		Credentials: b.client.Options().Credentials, RetryMaxAttempts: 1,
	})
	if blobs.Has(sha) {
		t.Error("Has through a dead endpoint")
	}
	for name, err := range map[string]error{
		"put":    func() error { _, err := blobs.Put([]byte("new")); return err }(),
		"stream": func() error { _, _, err := blobs.PutStream(strings.NewReader("new"), 10); return err }(),
		"open":   func() error { _, err := blobs.Open(sha); return err }(),
		"retain": blobs.Retain(sha),
		"list":   blobs.List(func(string, time.Time) error { return nil }),
		"sweep":  func() error { _, err := blobs.Sweep(nil); return err }(),
	} {
		if err == nil || errors.Is(err, filestore.ErrContentGone) {
			t.Errorf("%s = %v, want an error that is not ErrContentGone", name, err)
		}
	}
	if _, err := New(context.Background(), Config{
		Endpoint: "http://127.0.0.1:1", Bucket: "nowhere", AccessKeyID: "id", SecretAccessKey: "hush",
	}); err == nil || !strings.Contains(err.Error(), `"nowhere"`) || !strings.Contains(err.Error(), "127.0.0.1:1") || strings.Contains(err.Error(), "hush") {
		t.Errorf("New = %v", err)
	}
}

// A bucket that is not there refuses New, and so does no bucket.
func TestNewChecksTheBucket(t *testing.T) {
	endpoint := s3test.Endpoint(t)
	for _, bucket := range []string{"no-such-bucket", ""} {
		if _, err := New(context.Background(), Config{
			Endpoint: endpoint, Bucket: bucket, PathStyle: true,
			AccessKeyID: s3test.AccessKey, SecretAccessKey: s3test.SecretKey, SpoolDir: t.TempDir(),
		}); err == nil {
			t.Errorf("New on bucket %q succeeded", bucket)
		}
	}
}
