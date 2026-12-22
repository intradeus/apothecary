package filestore_test

import (
	"os"
	"path/filepath"
	"testing"

	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/filestore/blobtest"
)

func TestFSBackendContract(t *testing.T) {
	blobtest.RunContract(t, func(t *testing.T) blobtest.Fixture {
		dir := filepath.Join(t.TempDir(), "blobs")
		path := func(sha string) string { return filepath.Join(dir, sha[:2], sha) }
		return blobtest.Fixture{
			Backend: filestore.NewFSBackend(dir),
			Corrupt: func(t *testing.T, sha string, data []byte) {
				if err := os.WriteFile(path(sha), data, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			Remove: func(t *testing.T, sha string) {
				if err := os.Remove(path(sha)); err != nil {
					t.Fatal(err)
				}
			},
		}
	})
}
