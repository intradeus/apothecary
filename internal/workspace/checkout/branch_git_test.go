package checkout

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepo drives real git in a temp dir, with no system config and a global
// config of the test's choosing — the image's or the user's, which the
// checkout's own config must outweigh.
type gitRepo struct {
	t      *testing.T
	dir    string
	remote string
	env    []string
}

func newGitRepo(t *testing.T, global string) *gitRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gc := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(gc, []byte("[user]\n\tname = t\n\temail = t@t\n[init]\n\tdefaultBranch = main\n"+global), 0o644); err != nil {
		t.Fatal(err)
	}
	g := &gitRepo{t: t, dir: dir, remote: filepath.Join(dir, "remote.git"),
		env: append(os.Environ(), "HOME="+dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+gc)}
	seed := filepath.Join(dir, "seed")
	g.must(dir, "git", "init", "-q", "--bare", g.remote)
	g.must(dir, "git", "init", "-q", seed)
	g.must(seed, "git", "commit", "-q", "--allow-empty", "-m", "base")
	// main, and a merge request's head the host keeps under its own ref.
	g.must(seed, "git", "push", "-q", g.remote, "HEAD:refs/heads/main", "HEAD:refs/pull/4/head")
	g.must(dir, "git", "clone", "-q", g.remote, "clone")
	return g
}

func (g *gitRepo) run(wd string, args ...string) (string, error) {
	c := exec.Command(args[0], args[1:]...)
	c.Dir, c.Env = filepath.Join(g.dir, wd), g.env
	if wd == "" || filepath.IsAbs(wd) {
		c.Dir = wd
	}
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (g *gitRepo) must(wd string, args ...string) string {
	g.t.Helper()
	out, err := g.run(wd, args...)
	if err != nil {
		g.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func (g *gitRepo) remoteRef(ref string) string {
	out, _ := g.run(g.dir, "git", "--git-dir", g.remote, "rev-parse", "--verify", "-q", ref)
	return out
}

// upstream is the branch's configured upstream, which git names even
// before the remote holds it (`@{u}` does not resolve until then).
func (g *gitRepo) upstream(branch string) string {
	return g.must("clone", "git", "for-each-ref", "--format=%(upstream:short)", "refs/heads/"+branch)
}

// branchStep runs what a run's checkout runs: the branch step, then the
// push pin bootstrap's git-config step adds.
func (g *gitRepo) branchStep(branch, source, fetch string) {
	g.t.Helper()
	g.must("clone", "bash", "-c", BranchScript(branch, source, fetch)+" && "+PushConfig)
}

func TestBranchTracksItselfNeverItsSource(t *testing.T) {
	g := newGitRepo(t, "")
	main := g.remoteRef("refs/heads/main")
	g.branchStep("feat/x", "main", "")
	if got := g.upstream("feat/x"); got != "origin/feat/x" {
		t.Errorf("upstream = %q, want origin/feat/x", got)
	}
	if st := g.must("clone", "git", "status", "-sb"); strings.Contains(st, "main") {
		t.Errorf("status names the source: %q", st)
	}
	// Before the first push a pull fails; it never reaches for main.
	if out, err := g.run("clone", "git", "pull"); err == nil {
		t.Errorf("pull before the first push succeeded: %s", out)
	}
	g.must("clone", "git", "commit", "-q", "--allow-empty", "-m", "work")
	g.must("clone", "git", "push", "-q")
	if got, want := g.remoteRef("refs/heads/feat/x"), g.must("clone", "git", "rev-parse", "HEAD"); got != want {
		t.Errorf("remote feat/x = %q, want the pushed %q", got, want)
	}
	if got := g.remoteRef("refs/heads/main"); got != main {
		t.Errorf("a plain push moved main: %q -> %q", main, got)
	}
	g.must("clone", "git", "pull", "-q")

	// push.default=upstream on the command line: the upstream is the
	// branch's own, so even that push lands on it.
	g.must("clone", "git", "commit", "-q", "--allow-empty", "-m", "more")
	g.must("clone", "git", "-c", "push.default=upstream", "push", "-q")
	if got, want := g.remoteRef("refs/heads/feat/x"), g.must("clone", "git", "rev-parse", "HEAD"); got != want || g.remoteRef("refs/heads/main") != main {
		t.Errorf("push.default=upstream: feat/x = %q (want %q), main moved = %v", got, want, g.remoteRef("refs/heads/main") != main)
	}
}

// A global push.default=matching (an image's, a user's) would push every
// branch that has a namesake on the remote — a local main ahead of
// origin's included. The checkout's own push.default=simple outweighs it.
func TestCheckoutPushConfigOutweighsGlobal(t *testing.T) {
	g := newGitRepo(t, "[push]\n\tdefault = matching\n")
	main := g.remoteRef("refs/heads/main")
	g.must("clone", "git", "commit", "-q", "--allow-empty", "-m", "local main")
	g.branchStep("feat/x", "main", "")
	g.must("clone", "git", "push", "-q")
	if g.remoteRef("refs/heads/feat/x") == "" {
		t.Error("the branch was not pushed")
	}
	if got := g.remoteRef("refs/heads/main"); got != main {
		t.Errorf("the global matching pushed main: %q -> %q", main, got)
	}
}

// A merge request's fetched head gets no upstream from the branch step.
func TestFetchedHeadHasNoUpstream(t *testing.T) {
	g := newGitRepo(t, "")
	g.branchStep("mr-4", "main", "refs/pull/4/head")
	if got := g.upstream("mr-4"); got != "" {
		t.Errorf("upstream = %q, want none", got)
	}
}

// A branch made by hand in the workspace pushes to its own name on its
// first plain push, and tracks it from then on.
func TestHandMadeBranchPushesToItsOwnName(t *testing.T) {
	g := newGitRepo(t, "")
	main := g.remoteRef("refs/heads/main")
	g.branchStep("feat/x", "main", "")
	g.must("clone", "git", "switch", "-q", "-c", "try-x")
	g.must("clone", "git", "commit", "-q", "--allow-empty", "-m", "try")
	g.must("clone", "git", "push", "-q")
	if got, want := g.remoteRef("refs/heads/try-x"), g.must("clone", "git", "rev-parse", "HEAD"); got != want {
		t.Errorf("remote try-x = %q, want the pushed %q", got, want)
	}
	if got := g.upstream("try-x"); got != "origin/try-x" {
		t.Errorf("upstream = %q, want origin/try-x", got)
	}
	if got := g.remoteRef("refs/heads/main"); got != main {
		t.Errorf("main moved: %q -> %q", main, got)
	}
}

// A checkout made before the branch tracked itself (switch -c off
// origin/<source>, so it tracks the source) is corrected at its next
// branch step: every provision, wake and rebuild runs one.
func TestBranchStepCorrectsAnOldUpstream(t *testing.T) {
	g := newGitRepo(t, "")
	g.must("clone", "git", "switch", "-q", "-c", "feat/x", "origin/main")
	if got := g.upstream("feat/x"); got != "origin/main" {
		t.Fatalf("setup: upstream = %q, want the old origin/main", got)
	}
	g.must("clone", "git", "switch", "-q", "main")
	g.branchStep("feat/x", "main", "")
	if got := g.must("clone", "git", "branch", "--show-current"); got != "feat/x" {
		t.Errorf("branch = %q", got)
	}
	if got := g.upstream("feat/x"); got != "origin/feat/x" {
		t.Errorf("upstream = %q, want origin/feat/x", got)
	}
}

// A branch the remote already holds (a rerun of a pushed branch) is
// re-entered from it, and keeps the upstream git gave it.
func TestBranchStepReentersARemoteBranch(t *testing.T) {
	g := newGitRepo(t, "")
	g.must("clone", "git", "push", "-q", "origin", "HEAD:refs/heads/feat/z")
	g.must("clone", "git", "fetch", "-q")
	g.branchStep("feat/z", "main", "")
	if got := g.upstream("feat/z"); got != "origin/feat/z" {
		t.Errorf("upstream = %q", got)
	}
	g.must("clone", "git", "pull", "-q")
}
