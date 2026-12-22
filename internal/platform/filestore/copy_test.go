package filestore_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"apothecary/internal/platform/filestore"
)

func listed(t *testing.T, b *filestore.Blobs) []string {
	t.Helper()
	var shas []string
	if err := b.List(func(sha string, _ time.Time) error { shas = append(shas, sha); return nil }); err != nil {
		t.Fatal(err)
	}
	return shas
}

// A copy takes every blob over, checked; run again it finds them all there;
// a corrupt source blob is reported and left out, and fails the run, while
// the rest still go.
func TestCopyBlobs(t *testing.T) {
	srcDir := t.TempDir()
	src, dst := filestore.NewBlobs(srcDir), filestore.NewBlobs(t.TempDir())
	want := map[string]string{}
	for _, s := range []string{"one", "two", ""} {
		sha, err := src.Put([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		want[sha] = s
	}
	noReport := func(sha string, err error) { t.Errorf("reported %s: %v", sha, err) }
	if res, err := filestore.CopyBlobs(src, dst, noReport); err != nil || res != (filestore.CopyResult{Copied: 3}) {
		t.Fatalf("copy = %+v, %v", res, err)
	}
	for sha, s := range want {
		if got, err := dst.Bytes(sha); err != nil || string(got) != s {
			t.Errorf("%s on the destination = %q, %v", sha, got, err)
		}
	}
	if res, err := filestore.CopyBlobs(src, dst, noReport); err != nil || res != (filestore.CopyResult{Present: 3}) {
		t.Errorf("re-run = %+v, %v", res, err)
	}

	bad, err := src.Put([]byte("to corrupt"))
	if err != nil {
		t.Fatal(err)
	}
	good, err := src.Put([]byte("fine"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "blobs", bad[:2], bad), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	var reported []string
	res, err := filestore.CopyBlobs(src, dst, func(sha string, err error) {
		if !errors.Is(err, filestore.ErrContentCorrupt) {
			t.Errorf("%s: %v", sha, err)
		}
		reported = append(reported, sha)
	})
	if err == nil || !strings.Contains(err.Error(), "1 of 5") || res != (filestore.CopyResult{Copied: 1, Present: 3, Failed: 1}) {
		t.Errorf("copy with a corrupt blob = %+v, %v", res, err)
	}
	if len(reported) != 1 || reported[0] != bad {
		t.Errorf("reported %v, want %s", reported, bad)
	}
	if !dst.Has(good) || dst.Has(bad) {
		t.Errorf("destination has good=%v bad=%v", dst.Has(good), dst.Has(bad))
	}
	if n := len(listed(t, src)); n != 5 {
		t.Errorf("the source holds %d blobs after the copies, want its 5", n)
	}
}

// A destination that refuses the bytes, or a source that cannot be listed,
// fails the copy.
func TestCopyBlobsFailures(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	src := filestore.NewBlobs(t.TempDir())
	if _, err := src.Put([]byte("x")); err != nil {
		t.Fatal(err)
	}
	failed := 0
	if _, err := filestore.CopyBlobs(src, filestore.NewBlobs(file), func(string, error) { failed++ }); err == nil || failed != 1 {
		t.Errorf("copy to an unusable root = %v, %d reported", err, failed)
	}
	unlistable := filestore.NewBlobsOn(filestore.NewFSBackend(file), filestore.SweepGrace)
	if _, err := filestore.CopyBlobs(unlistable, src, nil); err == nil || !strings.Contains(err.Error(), "list the source") {
		t.Errorf("copy from an unlistable source = %v", err)
	}
}
