package confstore

import (
	"strings"

	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/cachefolder"
)

// validateCaches checks the workshop's cached folders (trimmed in place):
// each name a slug and unique, each path one a cache may hold, none inside
// another, each size readable.
func validateCaches(w *WorkspaceConfig) error {
	for i := range w.Caches {
		c := &w.Caches[i]
		c.Name, c.Path, c.MaxSize = strings.TrimSpace(c.Name), strings.TrimSpace(c.Path), strings.TrimSpace(c.MaxSize)
	}
	if _, err := cachefolder.CheckRows(cacheRows(w.Caches)); err != nil {
		return invalidf("project: workspace.%v", err)
	}
	return nil
}

func cacheRows(cs []CacheConfig) []cachefolder.Row {
	rows := make([]cachefolder.Row, len(cs))
	for i, c := range cs {
		rows[i] = cachefolder.Row{Name: c.Name, Path: c.Path, MaxSize: c.MaxSize}
	}
	return rows
}

// CacheFolders is the workshop's cached folders as the provisioner takes
// them. A list that no longer reads (it was checked when saved) is none:
// a cache only ever buys speed.
func (w WorkspaceConfig) CacheFolders() []envport.CacheFolder {
	folders, err := cachefolder.CheckRows(cacheRows(w.Caches))
	if err != nil || len(folders) == 0 {
		return nil
	}
	out := make([]envport.CacheFolder, len(folders))
	for i, f := range folders {
		out[i] = envport.CacheFolder{Name: f.Name, Path: f.Path.String(), MaxBytes: f.MaxBytes}
	}
	return out
}
