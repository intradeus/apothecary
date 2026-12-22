// Package blobtest is the blob backend contract (filestore.Backend), run
// against every implementation: the filesystem backend in filestore's own
// tests, the S3 one in s3blobs' against a real S3 server. It drives each
// through filestore.Blobs, the way the engine does, so what it asserts is
// what attachments, snapshots and skills get from either.
package blobtest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"apothecary/internal/platform/filestore"
)

// Grace is the sweep grace the contract runs with: short enough to wait out
// for real, since an object store's modified time cannot be set back.
const Grace = 3 * time.Second

// age outlasts Grace by more than a second: an object store's modified
// time is whole seconds, so a blob can read up to a second older than it is
// and a claim (s3blobs) up to a second younger.
const age = Grace + 1500*time.Millisecond

// Fixture is one empty store: its backend, and two hooks beneath it for
// what the engine never does to a blob — change its bytes in place, or lose
// them.
type Fixture struct {
	Backend filestore.Backend
	// Corrupt replaces the bytes stored under sha with data.
	Corrupt func(t *testing.T, sha string, data []byte)
	// Remove deletes the blob stored under sha.
	Remove func(t *testing.T, sha string)
}

// RunContract runs the contract; open returns a new, empty store for each
// subtest, which may run in parallel.
func RunContract(t *testing.T, open func(t *testing.T) Fixture) {
	t.Helper()
	store := func(t *testing.T) (*filestore.Blobs, Fixture) {
		t.Helper()
		f := open(t)
		return filestore.NewBlobsOn(f.Backend, Grace), f
	}

	t.Run("put and dedup", func(t *testing.T) {
		t.Parallel()
		b, _ := store(t)
		sha := put(t, b, "hello")
		if sum := sha256.Sum256([]byte("hello")); sha != hex.EncodeToString(sum[:]) {
			t.Errorf("sha = %s, not the content's SHA-256", sha)
		}
		if again := put(t, b, "hello"); again != sha {
			t.Errorf("the same bytes twice = %s, %s", sha, again)
		}
		if n := count(t, b); n != 1 {
			t.Errorf("stored %d blobs for one content", n)
		}
		empty := put(t, b, "")
		for sha, want := range map[string]string{sha: "hello", empty: ""} {
			if got, err := b.Bytes(sha); err != nil || string(got) != want {
				t.Errorf("Bytes(%s) = %q, %v; want %q", sha, got, err, want)
			}
		}
	})

	t.Run("put stream", func(t *testing.T) {
		t.Parallel()
		b, _ := store(t)
		sha, n, err := b.PutStream(strings.NewReader("1234"), 4)
		if err != nil || n != 4 {
			t.Fatalf("at the cap = %d, %v", n, err)
		}
		if got, err := b.Bytes(sha); err != nil || string(got) != "1234" {
			t.Errorf("stored = %q, %v", got, err)
		}
		if _, _, err := b.PutStream(strings.NewReader("12345"), 4); !errors.Is(err, filestore.ErrTooLarge) {
			t.Errorf("one past the cap = %v", err)
		}
		if _, _, err := b.PutStream(io.MultiReader(strings.NewReader("part"), failing{}), 10); err == nil || !strings.Contains(err.Error(), "went away") {
			t.Errorf("a failing reader = %v", err)
		}
		if n := count(t, b); n != 1 {
			t.Errorf("stored %d blobs, want only the one that fit", n)
		}
		viaPut := put(t, b, "same bytes")
		viaStream, n, err := b.PutStream(strings.NewReader("same bytes"), 100)
		if err != nil || viaStream != viaPut || n != int64(len("same bytes")) {
			t.Errorf("stream of stored bytes = %s, %d, %v; want %s", viaStream, n, err, viaPut)
		}
		if n := count(t, b); n != 2 {
			t.Errorf("stored %d blobs, want 2", n)
		}
	})

	t.Run("has", func(t *testing.T) {
		t.Parallel()
		b, _ := store(t)
		sha := put(t, b, "here")
		if !b.Has(sha) {
			t.Error("a stored blob is not had")
		}
		for _, sha := range append(malformed, shaOf("never stored")) {
			if b.Has(sha) {
				t.Errorf("Has(%q) = true", sha)
			}
		}
	})

	t.Run("open", func(t *testing.T) {
		t.Parallel()
		b, f := store(t)
		for _, sha := range append(malformed, shaOf("never stored")) {
			if _, err := b.Open(sha); !errors.Is(err, filestore.ErrContentGone) {
				t.Errorf("Open(%q) = %v", sha, err)
			}
		}
		sha := put(t, b, "seekable")
		h, err := b.Open(sha)
		if err != nil {
			t.Fatal(err)
		}
		first, _ := io.ReadAll(h)
		if _, err := h.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		second, _ := io.ReadAll(h)
		if err := h.Close(); err != nil {
			t.Error(err)
		}
		if string(first) != "seekable" || string(second) != "seekable" {
			t.Errorf("read %q, then %q after a seek", first, second)
		}

		corrupt, gone := put(t, b, "to corrupt"), put(t, b, "to lose")
		f.Corrupt(t, corrupt, []byte("tampered!"))
		if _, err := b.Open(corrupt); !errors.Is(err, filestore.ErrContentCorrupt) {
			t.Errorf("corrupt = %v", err)
		}
		if _, err := b.Bytes(corrupt); !errors.Is(err, filestore.ErrContentCorrupt) {
			t.Errorf("corrupt bytes = %v", err)
		}
		f.Remove(t, gone)
		if _, err := b.Open(gone); !errors.Is(err, filestore.ErrContentGone) {
			t.Errorf("removed = %v", err)
		}
	})

	t.Run("retain", func(t *testing.T) {
		t.Parallel()
		b, f := store(t)
		if err := b.Retain(shaOf("never stored")); !errors.Is(err, filestore.ErrContentGone) {
			t.Errorf("missing = %v", err)
		}
		for _, sha := range malformed {
			if err := b.Retain(sha); !errors.Is(err, filestore.ErrContentGone) {
				t.Errorf("Retain(%q) = %v", sha, err)
			}
		}
		corrupt := put(t, b, "to corrupt")
		f.Corrupt(t, corrupt, []byte("tampered!"))
		if err := b.Retain(corrupt); !errors.Is(err, filestore.ErrContentCorrupt) {
			t.Errorf("corrupt = %v", err)
		}
		if err := b.Retain(put(t, b, "intact")); err != nil {
			t.Errorf("intact = %v", err)
		}
	})

	t.Run("sweep keeps the live and the fresh", func(t *testing.T) {
		t.Parallel()
		b, _ := store(t)
		if n, err := b.Sweep(nil); n != 0 || err != nil {
			t.Errorf("sweep of an empty store = %d, %v", n, err)
		}
		live, dead := put(t, b, "referenced"), put(t, b, "orphan")
		if n, err := b.Sweep(map[string]bool{}); n != 0 || err != nil {
			t.Errorf("fresh sweep = %d, %v", n, err)
		}
		if !b.Has(dead) {
			t.Fatal("a fresh unreferenced blob went within the grace")
		}
		time.Sleep(age)
		if n, err := b.Sweep(map[string]bool{live: true}); n != 1 || err != nil {
			t.Errorf("aged sweep = %d, %v; want 1", n, err)
		}
		if _, err := b.Open(dead); !errors.Is(err, filestore.ErrContentGone) {
			t.Errorf("the orphan = %v, want gone", err)
		}
		if got, err := b.Bytes(live); err != nil || string(got) != "referenced" {
			t.Errorf("the live blob = %q, %v", got, err)
		}
		if n, err := b.Sweep(map[string]bool{live: true}); n != 0 || err != nil {
			t.Errorf("second sweep = %d, %v", n, err)
		}
	})

	t.Run("retain after the grace", func(t *testing.T) {
		t.Parallel()
		b, _ := store(t)
		sha := put(t, b, "kept again")
		time.Sleep(age)
		if err := b.Retain(sha); err != nil {
			t.Fatal(err)
		}
		if n, err := b.Sweep(map[string]bool{}); n != 0 || err != nil {
			t.Errorf("sweep after a retain = %d, %v", n, err)
		}
		if _, err := b.Bytes(sha); err != nil {
			t.Errorf("a retained blob = %v", err)
		}
	})

	t.Run("retain against sweep", func(t *testing.T) {
		t.Parallel()
		b, _ := store(t)
		for round := range 2 {
			retainAgainstSweep(t, b, round)
		}
	})
}

// retainAgainstSweep ages a batch of blobs, then retains each while sweeps
// run: a blob whose Retain returned nil must still open after them and
// after one more sweep — the one guarantee the claim protocol exists for.
func retainAgainstSweep(t *testing.T, b *filestore.Blobs, round int) {
	t.Helper()
	const n = 8
	shas := make([]string, n)
	for i := range shas {
		shas[i] = put(t, b, strings.Repeat("r", round+1)+string(rune('a'+i)))
	}
	time.Sleep(age)

	// The retains are spread out and the sweeps start halfway through them,
	// so some land before any sweep, some against one, some after.
	const spread = 25 * time.Millisecond
	start := time.Now()
	stop := make(chan struct{})
	swept := make(chan error, 1)
	go func() {
		time.Sleep(n / 2 * spread)
		for {
			select {
			case <-stop:
				swept <- nil
				return
			default:
			}
			if _, err := b.Sweep(map[string]bool{}); err != nil {
				swept <- err
				return
			}
		}
	}()
	retained := make([]error, n)
	var wg sync.WaitGroup
	for i, sha := range shas {
		wg.Go(func() {
			time.Sleep(time.Duration(i) * spread)
			retained[i] = b.Retain(sha)
		})
	}
	wg.Wait()
	close(stop)
	if err := <-swept; err != nil {
		t.Fatalf("racing sweep: %v", err)
	}
	if _, err := b.Sweep(map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	// Past the grace less its second of rounding, a retained blob is
	// legitimately old again and the check would prove nothing.
	if took := time.Since(start); took >= Grace-time.Second {
		t.Fatalf("the race took %v, too long against a %v grace to tell", took, Grace)
	}
	kept := 0
	for i, err := range retained {
		switch {
		case err == nil:
			kept++
			if _, err := b.Bytes(shas[i]); err != nil {
				t.Errorf("round %d: blob %d was retained, then %v", round, i, err)
			}
		case !errors.Is(err, filestore.ErrContentGone):
			t.Errorf("round %d: retain %d = %v", round, i, err)
		}
	}
	t.Logf("round %d: %d of %d retained before their sweep", round, kept, n)
}

// malformed are references that must never reach a backend.
var malformed = []string{"", "bad", "../../etc/passwd", strings.Repeat("Z", 64)}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("the client went away") }

func shaOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func put(t *testing.T, b *filestore.Blobs, s string) string {
	t.Helper()
	sha, err := b.Put([]byte(s))
	if err != nil {
		t.Fatalf("put %q: %v", s, err)
	}
	return sha
}

func count(t *testing.T, b *filestore.Blobs) int {
	t.Helper()
	n := 0
	if err := b.List(func(string, time.Time) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	return n
}
