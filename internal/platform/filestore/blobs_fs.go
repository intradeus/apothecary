package filestore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FSBackend keeps blobs on a filesystem, the runs volume:
// <dir>/<sha256[:2]>/<sha256>. A write lands in a put-* temp file and is
// renamed into place, a refresh sets the mtime, and a sweep claims a blob by
// renaming it aside (tombSuffix).
type FSBackend struct {
	dir string
}

// NewFSBackend roots the backend at dir.
func NewFSBackend(dir string) *FSBackend { return &FSBackend{dir: dir} }

func (f *FSBackend) path(sha string) string { return filepath.Join(f.dir, sha[:2], sha) }

// Put writes data to a temp file and renames it into place.
func (f *FSBackend) Put(sha string, data []byte) error {
	if f.Has(sha) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f.path(sha)), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(f.dir, "put-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmpName)
		return errors.Join(werr, cerr)
	}
	if err := os.Rename(tmpName, f.path(sha)); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// PutStream streams into a temp file beside the shards, hashing as it goes,
// and renames it into place once the sha is known.
func (f *FSBackend) PutStream(r io.Reader, max int64) (sha string, size int64, err error) {
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return "", 0, err
	}
	tmp, err := os.CreateTemp(f.dir, "put-*")
	if err != nil {
		return "", 0, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed away

	h := sha256.New()
	// Read at most max+1: max+1 means the source had more than the cap.
	n, err := io.Copy(tmp, io.LimitReader(io.TeeReader(r, h), max+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	if n > max {
		return "", 0, ErrTooLarge
	}
	sha = hex.EncodeToString(h.Sum(nil))
	if f.Has(sha) {
		return sha, n, nil // dedup: identical content already stored
	}
	if err := os.MkdirAll(filepath.Dir(f.path(sha)), 0o755); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpName, f.path(sha)); err != nil {
		return "", 0, err
	}
	return sha, n, nil
}

// Has stats the blob's file.
func (f *FSBackend) Has(sha string) bool {
	_, err := os.Stat(f.path(sha))
	return err == nil
}

// Refresh sets the blob's mtime to now. A blob a sweep has claimed is not
// under its name, so it is ErrContentGone, as a missing one is; the sweep
// settles it on the mtime read after the claim (settle).
func (f *FSBackend) Refresh(sha string) error {
	now := time.Now()
	if os.Chtimes(f.path(sha), now, now) != nil {
		return ErrContentGone
	}
	return nil
}

// Open opens the blob's file.
func (f *FSBackend) Open(sha string) (io.ReadSeekCloser, error) {
	file, err := os.Open(f.path(sha))
	if err != nil {
		return nil, ErrContentGone
	}
	return file, nil
}

// List walks the shards; temp files and claimed blobs are not listed.
func (f *FSBackend) List(each func(sha string, modified time.Time) error) error {
	shards, err := os.ReadDir(f.dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, shard := range shards {
		if !shard.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(f.dir, shard.Name()))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !ValidSHA(e.Name()) || e.Name()[:2] != shard.Name() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue // swept meanwhile
			}
			if err := each(e.Name(), info.ModTime()); err != nil {
				return err
			}
		}
	}
	return nil
}

// tombSuffix names a blob Sweep has claimed: moved aside, out of Open's and
// Retain's reach, until its mtime is read again and settles it.
const tombSuffix = ".sweep"

// Sweep claims each unreferenced blob older than the grace by renaming it
// (atomic, on a shared volume too) and decides on the claimed file's mtime,
// read after the rename (settle).
func (f *FSBackend) Sweep(live map[string]bool, grace time.Duration) (removed int, err error) {
	cutoff := time.Now().Add(-grace)
	shards, err := os.ReadDir(f.dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	old := func(e os.DirEntry) bool {
		info, err := e.Info()
		return err == nil && info.ModTime().Before(cutoff)
	}
	for _, shard := range shards {
		if !shard.IsDir() {
			// Stray temp files from crashed writes age out here too.
			if strings.HasPrefix(shard.Name(), "put-") && old(shard) {
				os.Remove(filepath.Join(f.dir, shard.Name()))
			}
			continue
		}
		dir := filepath.Join(f.dir, shard.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if sha, ok := strings.CutSuffix(e.Name(), tombSuffix); ok {
				// A claim a crashed or concurrent sweep has not settled.
				if settle(dir, sha, live[sha], cutoff) {
					removed++
				}
				continue
			}
			if live[e.Name()] || !old(e) {
				continue
			}
			if os.Rename(filepath.Join(dir, e.Name()), filepath.Join(dir, e.Name()+tombSuffix)) != nil {
				continue
			}
			if settle(dir, e.Name(), false, cutoff) {
				removed++
			}
		}
	}
	return removed, nil
}

// settle decides a claimed blob on its mtime as it is now: still unreferenced
// and old, it is removed; referenced, or refreshed by a Retain since the age
// check, it goes back under its name. Reports whether it removed the blob.
func settle(dir, sha string, live bool, cutoff time.Time) bool {
	tomb := filepath.Join(dir, sha+tombSuffix)
	info, err := os.Stat(tomb)
	if err != nil {
		return false // another sweep settled it
	}
	if live || !info.ModTime().Before(cutoff) {
		// Identical bytes stored again meanwhile are overwritten by themselves.
		os.Rename(tomb, filepath.Join(dir, sha))
		return false
	}
	return os.Remove(tomb) == nil
}
