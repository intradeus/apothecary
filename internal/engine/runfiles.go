package engine

// Run files: where the engine finds a file it carries (D3 of the
// run-directory plan). The engine carries every file as a ref — what
// flow.FilePath gives: a run file by its logical path (artifacts/plan.md,
// inbox/ticket/a.png), a file of the primary checkout by its own
// (docs/design.md, or repo:artifacts/x.json for one whose first folder
// names a run folder). Refs are what is recorded and compared. The
// provisioner, scripts and prompts get the physical path, wsPath's; what
// comes back from a listing turns into refs again. Nothing recorded ever
// holds rundir.Dir.

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"apothecary/internal/flow"
	"apothecary/internal/platform/logs"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run/event"
	"apothecary/internal/workspace/rundir"
)

// wsPath is where a ref lives in the workspace: a run file under the run
// directory, a file of the primary checkout relative to it — the port's
// convention, and how a prompt names the file to the agent.
func wsPath(ref string) string {
	if p, ok := strings.CutPrefix(ref, flow.RepoPrefix); ok {
		return p
	}
	if rundir.IsRunRef(ref) {
		return rundir.Physical(ref)
	}
	return ref
}

// refOf is the ref of a path the provisioner gave back: a run file's
// logical path, else a file of the checkout, as listed under dir (a ref).
func refOf(dir, p string) string {
	if l, ok := rundir.Logical(p); ok {
		return l
	}
	if strings.HasPrefix(dir, flow.RepoPrefix) {
		return flow.FilePath(flow.RepoPrefix + p)
	}
	return p
}

// readFile reads a ref from the run's workspace.
func (x *exec) readFile(ref string) ([]byte, error) {
	return x.res.Envp.ReadFile(x.ctx, x.rs.EnvID, wsPath(ref))
}

// writeFile writes a ref in the run's workspace.
func (x *exec) writeFile(ref string, data []byte, mode fs.FileMode) error {
	return x.res.Envp.WriteFile(x.ctx, x.rs.EnvID, wsPath(ref), data, mode)
}

// dirFiles is what a files port's directory holds, each file by its ref. A
// directory that is not there holds nothing; one that cannot be listed (it
// resolves outside its root) is an error, and holds nothing either.
func (x *exec) dirFiles(dir string) ([]envport.FileEntry, error) {
	files, err := x.res.Envp.ListFiles(x.ctx, x.rs.EnvID, wsPath(dir))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	for i := range files {
		files[i].Path = refOf(dir, files[i].Path)
	}
	return files, nil
}

// agentRef is the ref of a file an agent hands back (ask_human's
// artifacts), which it writes one of three ways:
//   - a run file: artifacts/…, inbox/…, or its path under rundir.Dir —
//     recorded logical;
//   - any other relative path: a file of the primary checkout
//     (docs/design.md);
//   - any other absolute path: refused, and so is a path that leaves its
//     root (..), or names a run folder that is not the agent's to show.
//
// Agents never write repo:, so a repository's own artifacts/ file cannot be
// handed back.
func agentRef(p string) (string, error) {
	if strings.HasPrefix(p, "/") {
		l, ok := rundir.Logical(p)
		if !ok || !rundir.IsRunRef(l) {
			return "", fmt.Errorf("artifact %q: an absolute path must be a file under %s/%s/ or %s/%s/", p, rundir.Dir, rundir.Artifacts, rundir.Dir, rundir.Inbox)
		}
		return l, nil
	}
	rel := strings.TrimPrefix(p, "./")
	if !flow.ValidArtifactPath(rel) {
		return "", fmt.Errorf("artifact %q must be a relative path (a file of the repository, or artifacts/…) with no . or .. segments, or a file under %s", p, rundir.Dir)
	}
	return rel, nil
}

// expectedAt is a missing run file named for the agent that must write it:
// the ref, and where it was looked for (O2 of the plan) — a relative write
// lands in the checkout, where nothing reads it.
func expectedAt(ref string) string {
	if p := wsPath(ref); p != ref && !strings.HasPrefix(ref, flow.RepoPrefix) {
		return fmt.Sprintf("%s (expected at %s)", ref, strings.TrimSuffix(p, "/"))
	}
	return ref
}

// runDirGuard wraps script so it acts only on the paths whose folder lies
// inside the run directory: each of paths (physical, under rundir.Dir) is
// offered to script as "$__p", one at a time. The folder is judged by its
// deepest part that exists, resolved (readlink -f): what does not exist yet
// is no link, so a script may make it (mkdir -p) and it lands under that
// part. A path whose folder resolves out of the run directory — a link
// planted in the way — is skipped and said so, before script does anything,
// so not even a folder is made outside. The leaf is never followed: rm
// removes a link, not what it points at. Exits 0.
func runDirGuard(script string, paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = shell.Quote(p)
	}
	return fmt.Sprintf(`__root=$(cd %[1]s 2>/dev/null && pwd -P) || exit 0
for __p in %[2]s; do
  __a=$(dirname -- "$__p")
  until __d=$(readlink -f -- "$__a" 2>/dev/null); do __n=$(dirname -- "$__a"); [ "$__n" != "$__a" ] || break; __a=$__n; done
  case "$__d" in "$__root"|"$__root"/*) ;; *) echo "skipped $__p: it resolves outside %[1]s" >&2; continue ;; esac
  %[3]s
done
`, rundir.Dir, strings.Join(quoted, " "), script)
}

// strayRunFoldersScript prints each run folder (artifacts/, inbox/) that
// is new and untracked at a checkout's top: the commit about to stage
// everything would take it.
var strayRunFoldersScript = fmt.Sprintf(
	`git status --porcelain --untracked-files=normal -- %[1]s/ %[2]s/ | sed -n 's|^?? \(%[1]s/\)$|\1|p; s|^?? \(%[2]s/\)$|\1|p'`,
	rundir.Artifacts, rundir.Inbox)

// noteStrayRunFolders warns, in the run's record, of a run folder written
// into a checkout rather than the run directory (O2 of the plan): an agent
// or a command that still writes a relative artifacts/x. The commit takes
// it, and the output contract finds nothing where it looks. A warning, not
// a failure: a repository may gain an artifacts/ folder of its own.
// Best effort.
func (x *exec) noteStrayRunFolders(st *flow.Stage, dir string) {
	res, err := x.gitIn(dir, strayRunFoldersScript)
	if err != nil || res.ExitCode != 0 {
		return
	}
	folders := strings.Fields(res.Output)
	if len(folders) == 0 {
		return
	}
	text := fmt.Sprintf("~/%s: this commit takes %s, new at the top of the checkout and untracked: "+
		"a run's files go in the run directory (%s), so a stage that wrote one of these meant it there.",
		dir, strings.Join(folders, " and "), rundir.Dir)
	if err := x.append(&event.AgentNotice{StageID: st.ID, Attempt: x.rs.Attempts[st.ID], Text: text}); err != nil {
		x.e.log.WarnContext(x.bg, "noting a stray run folder", logs.RunID, x.rs.RunID, "err", err)
	}
}
