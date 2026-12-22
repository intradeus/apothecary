package s3blobs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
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
	b.staleAfter = time.Second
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

// Only <prefix>/sweep/<sha> is a claim the sweep may clean up: an
// operator's file under sweep/, a key with more segments, and the blobs and
// claims of a store whose prefix is <prefix>/sweep all stay, however old.
func TestOnlyClaimsAreCleanedUp(t *testing.T) {
	bucket := s3test.Bucket(t)
	a, nested := open(t, bucket, "a"), open(t, bucket, "a/sweep")
	a.staleAfter = time.Second
	inA := filestore.NewBlobsOn(a, blobtest.Grace)
	inNested := filestore.NewBlobsOn(nested, blobtest.Grace)
	live := put(t, inNested, "a live blob of a/sweep/")
	stale := put(t, inA, "a blob of a/ whose sweep died")
	raw(t, a, a.claim(stale), nil)
	foreign := []string{
		"a/sweep/operator-readme", "a/sweep/" + stale + "/more", "a/sweep/" + strings.ToUpper(stale),
		nested.claim(live),
	}
	for _, key := range foreign {
		raw(t, a, key, []byte("not a's"))
	}
	time.Sleep(a.staleAfter + 1500*time.Millisecond)
	if _, err := inA.Sweep(map[string]bool{stale: true}); err != nil {
		t.Fatal(err)
	}
	if !inNested.Has(live) {
		t.Error("sweeping a/ took a blob of a/sweep/")
	}
	for _, key := range append(foreign, nested.key(live)) {
		if _, err := a.client.HeadObject(context.Background(), &s3.HeadObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(key),
		}); err != nil {
			t.Errorf("%s: %v, want it left alone", key, err)
		}
	}
	if _, err := a.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(a.claim(stale)),
	}); status(err) != http.StatusNotFound {
		t.Errorf("a/'s own stale claim: %v, want it removed", err)
	}
}

// A prefix holding what looks percent-encoded, or other reserved
// characters, names the same keys in every call: Retain's self-copy
// included, whose source the store URL-decodes.
func TestAPrefixOfReservedCharacters(t *testing.T) {
	for _, prefix := range []string{"tenant%2Fprod", "a b+c&d=e;f,g@h$i!j'k(l)m*n:o", "q?r#s/é%", "100%"} {
		b := open(t, s3test.Bucket(t), prefix)
		blobs := filestore.NewBlobsOn(b, time.Hour)
		sha := put(t, blobs, "under "+prefix)
		if _, err := b.client.HeadObject(context.Background(), &s3.HeadObjectInput{
			Bucket: aws.String(b.bucket), Key: aws.String(prefix + "/" + sha[:2] + "/" + sha),
		}); err != nil {
			t.Errorf("%q: the blob is not at its literal key: %v", prefix, err)
		}
		if err := blobs.Retain(sha); err != nil {
			t.Errorf("%q: Retain = %v", prefix, err)
		}
		data, err := blobs.Bytes(sha)
		if err != nil || string(data) != "under "+prefix {
			t.Errorf("%q: Bytes = %q, %v", prefix, data, err)
		}
	}
}

// skewed moves every time the store sends — its Date, Last-Modified and
// the LastModified of listed and copied objects — by shift, as from a store
// whose clock is that far off the engine's; noDate drops the Date instead.
type skewed struct {
	base   http.RoundTripper
	shift  time.Duration
	noDate bool
}

var xmlTime = regexp.MustCompile(`<LastModified>([^<]+)</LastModified>`)

func (s skewed) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	for _, h := range []string{"Date", "Last-Modified"} {
		if t, err := http.ParseTime(resp.Header.Get(h)); err == nil {
			resp.Header.Set(h, t.Add(s.shift).UTC().Format(http.TimeFormat))
		}
	}
	if s.noDate {
		resp.Header.Del("Date")
	}
	if r.Method == http.MethodHead || resp.Body == nil {
		return resp, nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	body = xmlTime.ReplaceAllFunc(body, func(m []byte) []byte {
		t, err := time.Parse(time.RFC3339Nano, string(xmlTime.FindSubmatch(m)[1]))
		if err != nil {
			return m
		}
		return []byte("<LastModified>" + t.Add(s.shift).UTC().Format("2006-01-02T15:04:05.000Z") + "</LastModified>")
	})
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return resp, nil
}

// skew has b talk to the store through s.
func skew(b *Backend, s skewed) {
	s.base = http.DefaultTransport.(*http.Transport).Clone()
	o := b.client.Options()
	o.HTTPClient = &http.Client{Transport: s}
	b.client = s3.New(o)
}

// Claim age is the store's clock against itself: whichever way, and
// however far, the engine's clock is off, a fresh claim holds Retain and
// is not cleaned up, and a stale one is.
func TestClaimAgeIsTheStoresClock(t *testing.T) {
	for _, shift := range []time.Duration{-11 * time.Minute, 11 * time.Minute} {
		t.Run(shift.String(), func(t *testing.T) {
			b := open(t, s3test.Bucket(t), "")
			skew(b, skewed{shift: shift})
			blobs := filestore.NewBlobsOn(b, blobtest.Grace)
			for _, kept := range []bool{true, false} {
				sha := put(t, blobs, shift.String()+" kept="+strconv.FormatBool(kept))
				raw(t, b, b.claim(sha), nil)
				done := make(chan error, 1)
				go func() { done <- blobs.Retain(sha) }()
				select {
				case err := <-done:
					t.Fatalf("kept=%v: Retain returned under a live sweep's claim: %v", kept, err)
				case <-time.After(5 * b.poll):
				}
				if _, err := blobs.Sweep(nil); err != nil {
					t.Fatal(err)
				}
				if _, err := b.client.HeadObject(context.Background(), &s3.HeadObjectInput{
					Bucket: aws.String(b.bucket), Key: aws.String(b.claim(sha)),
				}); err != nil {
					t.Fatalf("kept=%v: a sweep took a live claim: %v", kept, err)
				}
				if !kept {
					// The claiming sweep deletes the blob, then its claim.
					remove(t, b, b.key(sha))
				}
				remove(t, b, b.claim(sha))
				err := <-done
				if kept && err != nil {
					t.Errorf("claim released, blob kept: %v", err)
				}
				if !kept && !errors.Is(err, filestore.ErrContentGone) {
					t.Errorf("claim released, blob deleted: Retain = %v", err)
				}
			}

			sha := put(t, blobs, shift.String()+" a dead sweep's claim")
			raw(t, b, b.claim(sha), nil)
			b.staleAfter = time.Second
			time.Sleep(b.staleAfter + 1500*time.Millisecond)
			start := time.Now()
			if err := blobs.Retain(sha); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took > time.Second {
				t.Errorf("Retain waited %v on a stale claim", took)
			}
			if _, err := blobs.Sweep(nil); err != nil {
				t.Fatal(err)
			}
			if _, err := b.client.HeadObject(context.Background(), &s3.HeadObjectInput{
				Bucket: aws.String(b.bucket), Key: aws.String(b.claim(sha)),
			}); status(err) != http.StatusNotFound {
				t.Errorf("the stale claim is still there: %v", err)
			}
		})
	}
}

// A store that sends no Date proves no claim stale: Retain waits until it
// has watched the same claim for the stale bound itself, and the sweep
// leaves the claim be.
func TestAStoreWithNoDate(t *testing.T) {
	b := open(t, s3test.Bucket(t), "")
	skew(b, skewed{shift: -time.Hour, noDate: true})
	b.staleAfter = time.Second
	blobs := filestore.NewBlobsOn(b, blobtest.Grace)
	sha := put(t, blobs, "no date")
	raw(t, b, b.claim(sha), nil)
	start := time.Now()
	if err := blobs.Retain(sha); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < b.staleAfter {
		t.Errorf("Retain waited %v, less than the stale bound, on a claim it could not date", took)
	}
	if _, err := blobs.Sweep(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(b.claim(sha)),
	}); err != nil {
		t.Errorf("a claim with no proven age was removed: %v", err)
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
