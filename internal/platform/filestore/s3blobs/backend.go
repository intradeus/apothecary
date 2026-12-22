package s3blobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"apothecary/internal/platform/filestore"
)

var _ filestore.Backend = (*Backend)(nil)

func (b *Backend) key(sha string) string   { return b.prefix + sha[:2] + "/" + sha }
func (b *Backend) claim(sha string) string { return b.prefix + "sweep/" + sha }

// shaOf is the sha a key under the prefix stores, if it is a blob's:
// claims, and anything else someone put beside the blobs, are not.
func (b *Backend) shaOf(key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, b.prefix)
	if !ok {
		return "", false
	}
	shard, sha, ok := strings.Cut(rest, "/")
	if !ok || !filestore.ValidSHA(sha) || shard != sha[:2] {
		return "", false
	}
	return sha, true
}

func meta() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), metaTimeout)
}

func transfer() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), transferTimeout)
}

// status is the HTTP status an S3 call failed with, 0 when it got none.
func status(err error) int {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}
	return 0
}

// Put uploads data unless the key is already there.
func (b *Backend) Put(sha string, data []byte) error {
	if b.Has(sha) {
		return nil
	}
	return b.upload(sha, bytes.NewReader(data), int64(len(data)))
}

// upload creates the blob's key, never overwriting one: If-None-Match makes
// a concurrent upload of the same bytes a no-op, and the SHA-256 checksum
// has the store check what arrived against the name.
func (b *Backend) upload(sha string, body io.ReadSeeker, size int64) error {
	sum, err := hex.DecodeString(sha)
	if err != nil {
		return err
	}
	ctx, cancel := transfer()
	defer cancel()
	_, err = b.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(b.key(sha)),
		Body: body, ContentLength: aws.Int64(size),
		ContentType:    aws.String("application/octet-stream"),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum)),
		IfNoneMatch:    aws.String("*"),
	})
	switch status(err) {
	case http.StatusPreconditionFailed:
		return nil // stored already
	case http.StatusConflict:
		// Another write of the key raced this one; it stands if it landed.
		if b.Has(sha) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("blobs: upload %s: %w", sha, err)
	}
	return nil
}

// spoolFile is an unlinked temp file in the spool directory: closing it is
// all the cleanup there is.
func (b *Backend) spoolFile() (*os.File, error) {
	f, err := os.CreateTemp(b.spool, "blob-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// PutStream spools r to local disk, hashing it, then uploads it under its
// sha: the key is not known until the last byte, and a multipart upload to
// a temporary key would leave objects and uploads to reap.
func (b *Backend) PutStream(r io.Reader, max int64) (sha string, size int64, err error) {
	tmp, err := b.spoolFile()
	if err != nil {
		return "", 0, err
	}
	defer tmp.Close()
	h := sha256.New()
	// Read at most max+1: max+1 means the source had more than the cap.
	n, err := io.Copy(tmp, io.LimitReader(io.TeeReader(r, h), max+1))
	if err != nil {
		return "", 0, err
	}
	if n > max {
		return "", 0, filestore.ErrTooLarge
	}
	sha = hex.EncodeToString(h.Sum(nil))
	if b.Has(sha) {
		return sha, n, nil // dedup: identical content already stored
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	if err := b.upload(sha, tmp, n); err != nil {
		return "", 0, err
	}
	return sha, n, nil
}

// Has asks for the blob's head.
func (b *Backend) Has(sha string) bool {
	ctx, cancel := meta()
	defer cancel()
	_, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(b.key(sha))})
	return err == nil
}

// Open downloads the blob into a spool file, which Blobs hashes and serves
// from; closing it drops it.
func (b *Backend) Open(sha string) (io.ReadSeekCloser, error) {
	tmp, err := b.spoolFile()
	if err != nil {
		return nil, err
	}
	ctx, cancel := transfer()
	defer cancel()
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(b.key(sha))})
	if err != nil {
		tmp.Close()
		if status(err) == http.StatusNotFound {
			return nil, filestore.ErrContentGone
		}
		return nil, fmt.Errorf("blobs: open %s: %w", sha, err)
	}
	_, err = io.Copy(tmp, out.Body)
	out.Body.Close()
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		tmp.Close()
		return nil, fmt.Errorf("blobs: open %s: %w", sha, err)
	}
	return tmp, nil
}

// Refresh copies the blob onto itself, which makes its LastModified the
// store's now, then waits out any sweep that holds a claim on it: that
// sweep may have read the old time, and Blobs.Retain must not return until
// it has either kept the blob or deleted it (which Retain's Open then
// reports). The order — refresh, then look for a claim — is what makes
// that hold: a sweep that claims after the refresh reads the fresh time.
func (b *Backend) Refresh(sha string) error {
	ctx, cancel := meta()
	defer cancel()
	_, err := b.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(b.key(sha)),
		CopySource: aws.String(b.bucket + "/" + b.key(sha)),
		// A self-copy must change something to be allowed: the metadata.
		MetadataDirective: types.MetadataDirectiveReplace,
		Metadata:          map[string]string{"retained-at": time.Now().UTC().Format(time.RFC3339Nano)},
		ContentType:       aws.String("application/octet-stream"),
	})
	if status(err) == http.StatusNotFound {
		return filestore.ErrContentGone
	}
	if err != nil {
		return fmt.Errorf("blobs: refresh %s: %w", sha, err)
	}
	for {
		held, err := b.held(sha)
		if err != nil || !held {
			return err
		}
		time.Sleep(b.poll)
	}
}

// held reports whether a live sweep holds a claim on the blob; one older
// than the stale bound was left by a sweep that died, and does not count.
func (b *Backend) held(sha string) (bool, error) {
	ctx, cancel := meta()
	defer cancel()
	head, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(b.claim(sha))})
	if status(err) == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("blobs: claim on %s: %w", sha, err)
	}
	return head.LastModified != nil && time.Since(*head.LastModified) < b.stale, nil
}

// list pages through the keys under prefix.
func (b *Backend) list(prefix string, each func(types.Object) error) error {
	pages := s3.NewListObjectsV2Paginator(b.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(b.bucket), Prefix: aws.String(prefix),
	})
	for pages.HasMorePages() {
		ctx, cancel := meta()
		page, err := pages.NextPage(ctx)
		cancel()
		if err != nil {
			return fmt.Errorf("blobs: list: %w", err)
		}
		for _, o := range page.Contents {
			if o.Key == nil || o.LastModified == nil {
				continue
			}
			if err := each(o); err != nil {
				return err
			}
		}
	}
	return nil
}

// List lists the blobs under the prefix, claims and foreign keys left out.
func (b *Backend) List(each func(sha string, modified time.Time) error) error {
	return b.list(b.prefix, func(o types.Object) error {
		if sha, ok := b.shaOf(*o.Key); ok {
			return each(sha, *o.LastModified)
		}
		return nil
	})
}

// Sweep first drops the claims sweeps that died left behind, then claims
// each unreferenced blob older than the grace by creating its claim key
// (If-None-Match: one sweep wins), reads the blob's time again under the
// claim and decides on it against the claim's own time — both the store's
// clock — and deletes the blob before the claim, so a Retain that saw no
// claim also refreshed before this read.
func (b *Backend) Sweep(live map[string]bool, grace time.Duration) (removed int, err error) {
	if err := b.list(b.prefix+"sweep/", func(o types.Object) error {
		if time.Since(*o.LastModified) >= b.stale {
			// Its blob is listed below and claimed afresh.
			b.delete(*o.Key)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-grace)
	err = b.list(b.prefix, func(o types.Object) error {
		sha, ok := b.shaOf(*o.Key)
		if !ok || live[sha] || !o.LastModified.Before(cutoff) {
			return nil
		}
		if b.settle(sha, grace) {
			removed++
		}
		return nil
	})
	return removed, err
}

// settle claims one blob and decides it; reports whether it deleted it. A
// claim that cannot be made — another sweep's, or a failure — skips the
// blob until the next sweep.
func (b *Backend) settle(sha string, grace time.Duration) bool {
	ctx, cancel := meta()
	defer cancel()
	claim := aws.String(b.claim(sha))
	if _, err := b.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(b.bucket), Key: claim, Body: bytes.NewReader(nil), ContentLength: aws.Int64(0),
		IfNoneMatch: aws.String("*"),
	}); err != nil {
		return false
	}
	defer b.delete(*claim)
	claimed, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.bucket), Key: claim})
	if err != nil || claimed.LastModified == nil {
		return false
	}
	blob, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(b.key(sha))})
	if err != nil || blob.LastModified == nil || !blob.LastModified.Before(claimed.LastModified.Add(-grace)) {
		return false // gone already, unreadable, or refreshed since the listing
	}
	_, err = b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(b.key(sha))})
	return err == nil
}

// delete removes a key, best effort: a claim left behind goes stale and is
// removed by a later sweep.
func (b *Backend) delete(key string) {
	ctx, cancel := meta()
	defer cancel()
	_, _ = b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(key)})
}
