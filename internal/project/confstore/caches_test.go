package confstore

import (
	"errors"
	"strings"
	"testing"

	"apothecary/internal/ports/envport"
)

func TestValidateCaches(t *testing.T) {
	w := WorkspaceConfig{Caches: []CacheConfig{
		{Name: " pnpm-store ", Path: " ~/.local/share/pnpm/store ", MaxSize: " 4GiB "},
		{Name: "turbo", Path: ".turbo/cache"},
	}}
	if err := validateCaches(&w); err != nil {
		t.Fatal(err)
	}
	if w.Caches[0] != (CacheConfig{Name: "pnpm-store", Path: "~/.local/share/pnpm/store", MaxSize: "4GiB"}) {
		t.Errorf("not trimmed: %+v", w.Caches[0])
	}
	got := w.CacheFolders()
	want := []envport.CacheFolder{{Name: "pnpm-store", Path: "~/.local/share/pnpm/store", MaxBytes: 4 << 30},
		{Name: "turbo", Path: ".turbo/cache", MaxBytes: 4 << 30}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("CacheFolders = %+v", got)
	}
	bad := WorkspaceConfig{Caches: []CacheConfig{{Name: "c", Path: "~/.claude"}}}
	err := validateCaches(&bad)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "project: workspace.caches[0] (c)") {
		t.Errorf("a refused path = %v", err)
	}
	if bad.CacheFolders() != nil || (WorkspaceConfig{}).CacheFolders() != nil {
		t.Error("a list that does not read, or none, gave folders")
	}
}
