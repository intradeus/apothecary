package filestore

import (
	"fmt"
	"math"
	"time"
)

// CopyResult counts what CopyBlobs did with each blob of the source.
type CopyResult struct {
	Copied  int // stored on the destination and read back intact
	Present int // already on the destination: left as it is
	Failed  int // reported, and left out
}

// CopyBlobs copies every blob of src that dst does not have — moving a
// store from the runs volume to a bucket. It is idempotent: a blob already
// there is skipped, so a re-run costs one Has per blob and copies only what
// is new. Each copy is read verified from src and checked on dst by opening
// it there (its bytes hash to its name). A blob that fails — corrupt or gone
// on src, refused by dst — is reported and the copy goes on; the error at
// the end counts them. Nothing is ever deleted from src.
func CopyBlobs(src, dst *Blobs, report func(sha string, err error)) (CopyResult, error) {
	var res CopyResult
	err := src.List(func(sha string, _ time.Time) error {
		if dst.Has(sha) {
			res.Present++
			return nil
		}
		if err := copyBlob(src, dst, sha); err != nil {
			res.Failed++
			report(sha, err)
			return nil
		}
		res.Copied++
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("list the source: %w", err)
	}
	if res.Failed > 0 {
		return res, fmt.Errorf("%d of %d blobs failed to copy", res.Failed, res.Copied+res.Present+res.Failed)
	}
	return res, nil
}

func copyBlob(src, dst *Blobs, sha string) error {
	f, err := src.Open(sha)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	defer f.Close()
	// No cap: the source's caps applied when the blob was stored.
	if _, _, err := dst.PutStream(f, math.MaxInt64-1); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	// Opened under its name, verified: the bytes arrived, and they are the
	// ones the name says.
	check, err := dst.Open(sha)
	if err != nil {
		return fmt.Errorf("check: %w", err)
	}
	return check.Close()
}
