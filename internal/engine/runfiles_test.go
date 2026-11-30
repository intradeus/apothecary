package engine

import (
	"os"
	oexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"apothecary/internal/workspace/rundir"
)

// A ref is where the engine finds it: a run file under the run directory,
// a file of the checkout relative to it, repo: dropped.
func TestWsPathAndRefOf(t *testing.T) {
	for ref, want := range map[string]string{
		"artifacts/plan.md":           "/apothecary/run/artifacts/plan.md",
		"artifacts/shots/":            "/apothecary/run/artifacts/shots/",
		"inbox/ticket/a.png":          "/apothecary/run/inbox/ticket/a.png",
		"docs/design.md":              "docs/design.md",
		"repo:artifacts/fixture.json": "artifacts/fixture.json",
		"/apothecary/run.env":         "/apothecary/run.env",
	} {
		if got := wsPath(ref); got != want {
			t.Errorf("wsPath(%q) = %q, want %q", ref, got, want)
		}
	}
	for _, c := range []struct{ dir, path, want string }{
		{"artifacts/shots/", "/apothecary/run/artifacts/shots/a.png", "artifacts/shots/a.png"},
		{"repo:docs/shots/", "docs/shots/a.png", "docs/shots/a.png"},
		{"repo:artifacts/shots/", "artifacts/shots/a.png", "repo:artifacts/shots/a.png"},
	} {
		if got := refOf(c.dir, c.path); got != c.want {
			t.Errorf("refOf(%q, %q) = %q, want %q", c.dir, c.path, got, c.want)
		}
	}
}

// What an agent hands back is recorded logical: a run file by its logical
// path, a repository file as it is; anything else is refused.
func TestAgentRef(t *testing.T) {
	for in, want := range map[string]string{
		"/apothecary/run/artifacts/x.md":        "artifacts/x.md",
		"/apothecary/run/inbox/ticket/spec.pdf": "inbox/ticket/spec.pdf",
		"artifacts/x.md":                        "artifacts/x.md",
		"./artifacts/x.md":                      "artifacts/x.md",
		"docs/x.md":                             "docs/x.md",
	} {
		got, err := agentRef(in)
		if err != nil || got != want {
			t.Errorf("agentRef(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"/etc/passwd", "/apothecary/run/../run.env", "/apothecary/run/journal/run.md",
		"/apothecary/run", "../run.env", "docs/../../x", ""} {
		if got, err := agentRef(in); err == nil {
			t.Errorf("agentRef(%q) = %q, want a refusal", in, got)
		}
	}
}

// A missing run file says where it was looked for; a repository file is
// named as it is.
func TestExpectedAt(t *testing.T) {
	if got := expectedAt("artifacts/plan.md"); got != "artifacts/plan.md (expected at /apothecary/run/artifacts/plan.md)" {
		t.Errorf("run file: %q", got)
	}
	if got := expectedAt("artifacts/shots/"); got != "artifacts/shots/ (expected at /apothecary/run/artifacts/shots)" {
		t.Errorf("run folder: %q", got)
	}
	for _, ref := range []string{"docs/plan.md", "repo:artifacts/plan.md"} {
		if got := expectedAt(ref); got != ref {
			t.Errorf("repository file %q: %q", ref, got)
		}
	}
}

// A body names a file the way the agent saw it, or by its ref.
func TestSpellings(t *testing.T) {
	if got := strings.Join(spellings("artifacts/shots/a.png"), " "); got != "/apothecary/run/artifacts/shots/a.png artifacts/shots/a.png" {
		t.Errorf("run file: %s", got)
	}
	if got := strings.Join(spellings("docs/a.png"), " "); got != "docs/a.png" {
		t.Errorf("repository file: %s", got)
	}
}

// The guard, run: a path whose folder a link carries out of the run
// directory is left alone, the rest acted on; the leaf link itself is
// removed, never followed.
func TestRunDirGuardRuns(t *testing.T) {
	if _, err := oexec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	tmp := t.TempDir()
	run, outside := filepath.Join(tmp, "run"), filepath.Join(tmp, "state")
	for _, d := range []string{filepath.Join(run, "artifacts"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(run, "artifacts", "plan.md"))
	write(filepath.Join(outside, "run.env"))
	write(filepath.Join(outside, "plan.md"))
	if err := os.Symlink(outside, filepath.Join(run, "artifacts", "up")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "run.env"), filepath.Join(run, "artifacts", "leak.md")); err != nil {
		t.Fatal(err)
	}
	paths := []string{
		rundir.Dir + "/artifacts/plan.md",    // removed
		rundir.Dir + "/artifacts/up/plan.md", // its folder leaves the run directory: kept
		rundir.Dir + "/artifacts/leak.md",    // the link removed, run.env kept
		rundir.Dir + "/artifacts/none/a.md",  // nothing there
	}
	script := strings.ReplaceAll(runDirGuard(`rm -f -- "$__p"`, paths), rundir.Dir, run)
	out, err := oexec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for p, want := range map[string]bool{
		filepath.Join(run, "artifacts", "plan.md"): false,
		filepath.Join(outside, "plan.md"):          true,
		filepath.Join(run, "artifacts", "leak.md"): false,
		filepath.Join(outside, "run.env"):          true,
	} {
		if _, err := os.Lstat(p); (err == nil) != want {
			t.Errorf("%s there = %v, want %v", p, err == nil, want)
		}
	}
	if !strings.Contains(string(out), "skipped") || !strings.Contains(string(out), "up/plan.md") {
		t.Errorf("the skip is not said: %s", out)
	}
}

// The guard judges a folder before anything is made in it: a delivery into
// a planted inbox/ link makes no folder where the link points, and one
// into folders not made yet makes them, inside the run directory.
func TestRunDirGuardMakesNoFolderOutside(t *testing.T) {
	if _, err := oexec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	tmp := t.TempDir()
	run, checkout := filepath.Join(tmp, "run"), filepath.Join(tmp, "repo")
	for _, d := range []string{filepath.Join(run, "artifacts"), checkout} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(checkout, filepath.Join(run, "inbox")); err != nil {
		t.Fatal(err)
	}
	paths := []string{
		rundir.Dir + "/inbox/build#3/decision#1/shot.png",  // through the planted link
		rundir.Dir + "/artifacts/review/deep/verdict.yaml", // folders not made yet
	}
	script := strings.ReplaceAll(runDirGuard(`mkdir -p -- "$(dirname -- "$__p")" && rm -f -- "$__p"`, paths), rundir.Dir, run)
	out, err := oexec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if entries, _ := os.ReadDir(checkout); len(entries) != 0 {
		t.Errorf("folders were made through the planted link: %v", entries)
	}
	if !strings.Contains(string(out), "skipped") {
		t.Errorf("the skip is not said: %s", out)
	}
	if _, err := os.Stat(filepath.Join(run, "artifacts", "review", "deep")); err != nil {
		t.Errorf("the folders inside the run directory were not made: %v", err)
	}
}
