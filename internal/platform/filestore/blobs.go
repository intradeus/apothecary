// Package filestore is the file subsystem (DESIGN-FILES): content-addressed
// blobs under one roof, with two typed stores over them — Attachments (files
// a human gave the factory; upload policy) and Snapshots (the engine-captured
// record; capture policy). The old internal/artifacts fused both into one
// scope-switched struct; here the invalid states are unrepresentable — an
// attachment has no stage fields to misuse, a snapshot's constructor demands
// a coherent attribution, and delivery code that iterates attachments cannot
// pick up snapshots.
package filestore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"
)

var (
	ErrTooLarge = errors.New("file exceeds the size limit")
	ErrMimeType = errors.New("file type is not allowed")
	ErrNotFound = errors.New("not found")
	// ErrContentGone marks a reference whose bytes are no longer on disk —
	// swept by retention, or lost with the volume. The metadata (row/event)
	// still stands; callers render "content expired" rather than 500
	// (DESIGN-FILES §3.1: records outlive bytes).
	ErrContentGone = errors.New("content is no longer stored")
	// ErrContentCorrupt marks bytes that no longer hash to their name.
	// Mismatched bytes are never served (§7 F4).
	ErrContentCorrupt = errors.New("content failed its integrity check")
)

// Backend is where a Blobs keeps the bytes: the runs volume (FSBackend) or
// an object store (s3blobs). It stores and lists them by sha and is the one
// that deletes them, in Sweep; Blobs checks shas, hashes what it is given
// and verifies what it serves, so a backend never decides what a blob is.
type Backend interface {
	// Put stores data under sha, its hash, unless something is stored
	// there already: existing content is left in place.
	Put(sha string, data []byte) error
	// PutStream stores r capped at max bytes (ErrTooLarge beyond it, and
	// nothing stored), hashing as it streams and never holding the whole
	// content in memory. Returns the sha and the byte count; identical
	// content already stored is kept as it is.
	PutStream(r io.Reader, max int64) (sha string, size int64, err error)
	// Has reports whether bytes are stored under sha; a failure to tell is
	// false.
	Has(sha string) bool
	// Refresh makes a stored blob fresh, so Sweep's grace window covers it
	// again, and returns once no sweep that could still take it holds it.
	// ErrContentGone when nothing is stored under sha.
	Refresh(sha string) error
	// Open returns the stored bytes as they are, at their start, for Blobs
	// to verify. ErrContentGone when nothing is stored under sha.
	Open(sha string) (io.ReadSeekCloser, error)
	// List calls each for every stored blob, with the time it was last
	// written or refreshed; an error from each stops it and is returned.
	List(each func(sha string, modified time.Time) error) error
	// Sweep deletes every blob whose sha is not in live and that has not
	// been written or refreshed for grace, never one a Refresh that
	// returned nil was made for (Blobs.Sweep). It reports how many went.
	Sweep(live map[string]bool, grace time.Duration) (removed int, err error)
}

// Blobs is the content-addressed byte store: <sha256[:2]>/<sha256> on its
// backend. Identity IS the hash, so identical content stores once and every
// reference (attachment or snapshot row) points at it by sha. Blobs carry no
// semantics and are deleted only by Sweep — never on row deletion or a
// failed insert, because another reference may share the bytes (§3.1).
type Blobs struct {
	backend Backend
	grace   time.Duration
}

// NewBlobs roots the store at <runsDir>/blobs on the runs volume.
func NewBlobs(runsDir string) *Blobs {
	return NewBlobsOn(NewFSBackend(filepath.Join(runsDir, "blobs")), SweepGrace)
}

// NewBlobsOn builds the store on any backend, with the age an unreferenced
// blob must reach before Sweep may take it (SweepGrace outside tests).
func NewBlobsOn(backend Backend, grace time.Duration) *Blobs {
	return &Blobs{backend: backend, grace: grace}
}

// ValidSHA guards key construction: a sha is 64 lowercase hex chars, and
// anything else must not reach a path or an object key.
func ValidSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for _, r := range sha {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Put stores bytes already in hand (captures) and returns their sha.
// Idempotent: existing content is left in place.
func (b *Blobs) Put(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if err := b.backend.Put(sha, data); err != nil {
		return "", err
	}
	return sha, nil
}

// PutStream stores a reader capped at max bytes (ErrTooLarge beyond it),
// hashing as it streams — the upload path, which must never buffer a whole
// file in memory. Returns the sha and the byte count.
func (b *Blobs) PutStream(r io.Reader, max int64) (sha string, size int64, err error) {
	return b.backend.PutStream(r, max)
}

// Has reports whether a blob's bytes are stored (a list row's "still
// stored"); it does not hash them — Open does, before serving.
func (b *Blobs) Has(sha string) bool { return ValidSHA(sha) && b.backend.Has(sha) }

// List calls each for every stored blob, with the time it was last written
// or refreshed (the copy between backends walks it).
func (b *Blobs) List(each func(sha string, modified time.Time) error) error {
	return b.backend.List(each)
}

// Retain readies a blob for a new reference to bytes already stored (an
// attachment made from a snapshot): it makes them fresh, so Sweep's grace
// window covers a blob that a sweep marked dead just before the new row
// lands, then checks they are there and still match their name
// (ErrContentGone, ErrContentCorrupt). The refresh comes first because it is
// what Sweep settles on: a sweep that claimed the blob before it leaves
// nothing to refresh or open (ErrContentGone), and one that claims it after
// reads the fresh time and puts the blob back.
func (b *Blobs) Retain(sha string) error {
	if !ValidSHA(sha) {
		return fmt.Errorf("%w: invalid blob reference", ErrContentGone)
	}
	if err := b.backend.Refresh(sha); err != nil {
		return err
	}
	f, err := b.Open(sha)
	if err != nil {
		return err
	}
	return f.Close()
}

// Open returns a verified handle on a blob, positioned at the start. The
// whole content is hashed before the handle is handed out — bounded by the
// upload/capture caps, so affordable — and bytes that no longer match their
// name are never served (ErrContentCorrupt). A missing blob is
// ErrContentGone: the reference outlives the bytes by design.
func (b *Blobs) Open(sha string) (io.ReadSeekCloser, error) {
	if !ValidSHA(sha) {
		return nil, fmt.Errorf("%w: invalid blob reference", ErrContentGone)
	}
	f, err := b.backend.Open(sha)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		f.Close()
		return nil, err
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		f.Close()
		return nil, ErrContentCorrupt
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Bytes is Open for callers that want the content in hand (delivery).
func (b *Blobs) Bytes(sha string) ([]byte, error) {
	f, err := b.Open(sha)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// SweepGrace is how old an unreferenced blob must be before Sweep may take
// it. The write protocol is blob-first-row-second, so a fresh blob whose row
// insert is still in flight is briefly unreferenced BY DESIGN — an age guard
// (on the time a blob was written or refreshed) closes that race without any
// coordination. One hour dwarfs any insert latency and delays reclamation by
// at most one sweep period.
const SweepGrace = time.Hour

// Sweep removes every blob whose sha is not in live and that was written or
// refreshed longer ago than the grace window — the ONE place blobs are
// deleted (orphaned uploads, retention-expired snapshot content, and the
// garbage of crashed writes all end here). Idempotent and crash-safe: a pass
// that dies mid-sweep leaves strictly less garbage for the next one, and a
// blob it had claimed is settled by the next one.
//
// The age check is not the decision: a Retain may refresh the blob right
// after it. So the backend first claims the blob and decides on its age as
// read after the claim. Every Retain is then ordered against the claim:
// before it, the blob is fresh and stays; after it, Retain finds no blob and
// fails, so no attachment is made over bytes about to go.
func (b *Blobs) Sweep(live map[string]bool) (removed int, err error) {
	return b.backend.Sweep(live, b.grace)
}
