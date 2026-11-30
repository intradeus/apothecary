// Package rundir names the run directory: the folder beside the checkouts
// where a run's own files live — stage outputs, the human's files, the
// journal tool's files, manual-stage briefs — so a checkout holds the
// repository and nothing else.
//
// Two spellings of one file. The logical path (artifacts/plan.md) is what
// is recorded: flows, events, snapshots, the API and the UI. The physical
// path (/apothecary/run/artifacts/plan.md) is what the workspace is handed:
// the provisioner port, scripts, prompts. This package is the one place
// that turns one into the other.
package rundir

import (
	"path"
	"strings"
)

// Dir is the run directory, at the same path in every workspace: a folder
// on the run's volume, next to the checkout, mounted (devcontainer) or
// linked (custom definition) here.
const Dir = "/apothecary/run"

// EnvVar names the run directory in every process the engine starts.
const EnvVar = "APOTHECARY_RUN_DIR"

// The run directory's folders, by their logical names.
const (
	// Artifacts holds stage outputs: every flow output is under it.
	Artifacts = "artifacts"
	// Inbox holds the human's files: the ticket's, ping answers', a
	// take-over's and the Ask pane's, read-only.
	Inbox = "inbox"
	// Journal holds the files the journal_read tool writes.
	Journal = "journal"
	// Briefs holds the manual stages' briefs.
	Briefs = "briefs"
)

// Folders are the run directory's folders, which bootstrap creates.
var Folders = []string{Artifacts, Inbox, Journal, Briefs}

// Physical is where a logical path lives in the workspace.
func Physical(logical string) string {
	return Dir + "/" + strings.TrimPrefix(logical, "./")
}

// Logical is the logical path of a path under the run directory, cleaned
// first: false for one that is not under it, or leaves it once cleaned
// (/apothecary/run/../run.env).
func Logical(p string) (string, bool) {
	rel, ok := strings.CutPrefix(path.Clean(p), Dir+"/")
	if !ok || rel == "" {
		return "", false
	}
	return rel, true
}

// IsRunRef reports whether a relative path names a run file — its first
// folder is artifacts/ or inbox/ — rather than a file of the primary
// checkout: how a path an agent hands back, or a ref the engine carries,
// is read. The journal's and the briefs' folders are the engine's own and
// are never named this way.
func IsRunRef(rel string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(rel, "./"), "/")
	return first == Artifacts || first == Inbox
}
