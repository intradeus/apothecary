package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	oexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/runinput"
	"apothecary/internal/workspace/rundir"
)

// localRun is the fake workspace with its files and the engine's own file
// scripts made real: a git checkout at <root>/home/repo and the run
// directory at <root>/run (rundir.Dir rewritten in paths and scripts). The
// scripts run for real are the engine's guarded removes, the run
// directory's folders, git's config, status, add and commit; any other
// (the clone, the branch, a secrets scrub) stays the fake's no-op.
type localRun struct {
	*fake.EnvProvisioner
	root string
}

func (l localRun) home() string   { return filepath.Join(l.root, "home") }
func (l localRun) repo() string   { return filepath.Join(l.home(), "repo") }
func (l localRun) runDir() string { return filepath.Join(l.root, "run") }

// real is where a port path is on this machine.
func (l localRun) real(p string) string {
	switch {
	case p == rundir.Dir || strings.HasPrefix(p, rundir.Dir+"/"):
		return l.runDir() + strings.TrimPrefix(p, rundir.Dir)
	case strings.HasPrefix(p, "/"):
		return filepath.Join(l.root, "abs", p)
	}
	return filepath.Join(l.repo(), p)
}

func (l localRun) ReadFile(_ context.Context, _ envport.EnvID, p string) ([]byte, error) {
	return os.ReadFile(l.real(p))
}

func (l localRun) WriteFile(_ context.Context, _ envport.EnvID, p string, data []byte, mode fs.FileMode) error {
	r := l.real(p)
	if err := os.MkdirAll(filepath.Dir(r), 0o755); err != nil {
		return err
	}
	_ = os.Remove(r)
	return os.WriteFile(r, data, mode)
}

func (l localRun) ListFiles(_ context.Context, _ envport.EnvID, dir string) ([]envport.FileEntry, error) {
	dir = strings.TrimSuffix(dir, "/")
	base := l.real(dir)
	if _, err := os.Stat(base); err != nil {
		return nil, err
	}
	var out []envport.FileEntry
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		out = append(out, envport.FileEntry{Path: dir + "/" + filepath.ToSlash(rel), Size: info.Size()})
		return nil
	})
	return out, err
}

func (l localRun) Exec(ctx context.Context, id envport.EnvID, cmd envport.Command) (envport.ExecResult, error) {
	real := strings.Contains(cmd.Script, `"$__p"`) || strings.HasPrefix(cmd.Script, "mkdir -p -- '"+rundir.Dir) ||
		strings.HasPrefix(cmd.Script, "git config user.") || strings.HasPrefix(cmd.Script, "git add -A") ||
		strings.HasPrefix(cmd.Script, "git status --porcelain")
	if !real {
		return l.EnvProvisioner.Exec(ctx, id, cmd)
	}
	c := oexec.CommandContext(ctx, "bash", "-c", strings.ReplaceAll(cmd.Script, rundir.Dir, l.runDir()))
	c.Dir = filepath.Join(l.home(), cmd.Dir)
	c.Env = []string{"HOME=" + l.home(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	out, err := c.CombinedOutput()
	if ee, ok := errors.AsType[*oexec.ExitError](err); ok {
		return envport.ExecResult{ExitCode: ee.ExitCode(), Output: string(out)}, nil
	}
	return envport.ExecResult{Output: string(out)}, err
}

// git runs git in the checkout.
func (l localRun) git(t *testing.T, args ...string) string {
	t.Helper()
	c := oexec.Command("git", append([]string{"-C", l.repo()}, args...)...)
	c.Env = []string{"HOME=" + l.home(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newLocalRun is a checkout whose repository tracks an artifacts/ folder,
// an .apothecary/ folder and an AGENTS.md of its own.
func newLocalRun(t *testing.T, h *harness) localRun {
	t.Helper()
	if _, err := oexec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	l := localRun{EnvProvisioner: h.envp, root: t.TempDir()}
	for p, body := range map[string]string{
		"artifacts/tracked.txt":   "the repository's own\n",
		".apothecary/config.yaml": "theirs: true\n",
		"AGENTS.md":               "# The repository's guide\n",
		"README.md":               "hello\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(l.repo(), p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.repo(), p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l.git(t, "init", "-q", "-b", "main")
	l.git(t, "config", "user.name", "t")
	l.git(t, "config", "user.email", "t@example.test")
	l.git(t, "add", "-A")
	l.git(t, "commit", "-q", "-m", "init")
	h.res.Envp = l
	return l
}

const trackedDoc = `name: tracked
version: 5
parameters: { harness: fake, model: fake/model }
agents:
  - name: builder
    prompt: build it
    inputs:
      - { name: failure, type: failure, optional: true }
    outputs:
      - { name: plan, type: file }
      - { name: message, type: commit_message }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder,
      input: { failure: { from: edge.failure, type: failure, optional: true } },
      output: { plan: { to: artifacts/plan.md, type: file }, message: { to: artifacts/commit.json, type: commit_message } },
      on_fail: { to: build, max: 1 } }
  - { id: commit, type: action, action: commit, input: { message: { from: artifacts/commit.json, type: commit_message } } }
`

// A repository with its own artifacts/, .apothecary/ and AGENTS.md: the
// agent adds a file in one and edits a tracked file in each, while the
// stage writes its output artifacts/plan.md. The commit holds exactly the
// agent's changes — never the output, which is in the run directory — the
// retry's clearing leaves the repository's files alone, and the checkout
// is clean afterwards, its exclude file and guide untouched.
func TestARepositoryKeepsItsOwnRunFolders(t *testing.T) {
	h := newHarness(t, mustFlow(t, trackedDoc))
	l := newLocalRun(t, h)
	exclude, _ := os.ReadFile(filepath.Join(l.repo(), ".git", "info", "exclude"))
	attempts := 0
	h.agentScript(map[string]func(fake.RunCall) (agentport.AgentResult, error){
		"builder": func(c fake.RunCall) (agentport.AgentResult, error) {
			attempts++
			ctx := context.Background()
			if attempts == 1 {
				// The agent's work, in the checkout's own folders.
				for p, body := range map[string]string{
					"artifacts/new.go":        "package x\n",
					"artifacts/tracked.txt":   "the repository's own, edited\n",
					".apothecary/config.yaml": "theirs: edited\n",
				} {
					if err := l.WriteFile(ctx, c.Env, p, []byte(body), 0o644); err != nil {
						return agentport.AgentResult{}, err
					}
				}
				// One output of two: the contract fails the attempt.
				return agentport.AgentResult{TurnsUsed: 1}, l.WriteFile(ctx, c.Env, wsPath("artifacts/plan.md"), []byte("# stale\n"), 0o644)
			}
			if _, err := os.Stat(l.real(wsPath("artifacts/plan.md"))); err == nil {
				t.Error("the retry found attempt 1's output: clearOutputs did not run")
			}
			for _, p := range []string{"artifacts/new.go", "artifacts/tracked.txt", ".apothecary/config.yaml"} {
				if _, err := os.Stat(filepath.Join(l.repo(), p)); err != nil {
					t.Errorf("clearing the outputs removed the repository's %s: %v", p, err)
				}
			}
			if err := l.WriteFile(ctx, c.Env, wsPath("artifacts/plan.md"), []byte("# plan\n"), 0o644); err != nil {
				return agentport.AgentResult{}, err
			}
			return agentport.AgentResult{TurnsUsed: 1}, l.WriteFile(ctx, c.Env, wsPath("artifacts/commit.json"), []byte(`{"subject": "feat: the work"}`), 0o644)
		},
	})
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "tracked", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if v := h.view(t, runID); v.State != run.Completed || attempts != 2 {
		t.Fatalf("state = %s after %d attempts: %v", v.State, attempts, eventTypes(h.events(t, runID)))
	}
	changed := strings.Fields(l.git(t, "show", "--name-only", "--format=", "HEAD"))
	slices.Sort(changed)
	if want := []string{".apothecary/config.yaml", "artifacts/new.go", "artifacts/tracked.txt"}; !slices.Equal(changed, want) {
		t.Errorf("the commit holds %v, want exactly the agent's changes %v", changed, want)
	}
	if subject := strings.TrimSpace(l.git(t, "log", "-1", "--format=%s")); subject != "feat: the work" {
		t.Errorf("commit subject = %q", subject)
	}
	if st := l.git(t, "status", "--porcelain", "--ignored"); st != "" {
		t.Errorf("the checkout is not clean after the commit:\n%s", st)
	}
	if got, _ := os.ReadFile(filepath.Join(l.repo(), ".git", "info", "exclude")); string(got) != string(exclude) {
		t.Errorf(".git/info/exclude changed:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(l.repo(), "AGENTS.md")); string(got) != "# The repository's guide\n" {
		t.Errorf("AGENTS.md = %q", got)
	}
	if fi, err := os.Lstat(filepath.Join(l.repo(), "AGENTS.md")); err != nil || fi.Mode()&fs.ModeSymlink != 0 {
		t.Errorf("AGENTS.md is no longer the repository's file: %v, %v", fi, err)
	}
	if got, err := os.ReadFile(l.real(wsPath("artifacts/plan.md"))); err != nil || string(got) != "# plan\n" {
		t.Errorf("the output in the run directory = %q, %v", got, err)
	}
	for _, f := range rundir.Folders {
		if _, err := os.Stat(filepath.Join(l.runDir(), f)); err != nil {
			t.Errorf("bootstrap did not make the run directory's %s/: %v", f, err)
		}
	}
}

// A stage that still writes a relative artifacts/x writes into the
// checkout: its output is missing, the error says where it was looked for,
// and the commit that takes the stray folder says so on the record.
func TestAStrayRelativeOutputIsNamed(t *testing.T) {
	h := newHarness(t, mustFlow(t, trackedDoc))
	l := newLocalRun(t, h)
	l.git(t, "rm", "-q", "-r", "artifacts")
	l.git(t, "commit", "-q", "-m", "no artifacts of its own")
	h.agentScript(map[string]func(fake.RunCall) (agentport.AgentResult, error){
		"builder": func(c fake.RunCall) (agentport.AgentResult, error) {
			ctx := context.Background()
			// The plan where the checkout has it; the message where it goes.
			if err := l.WriteFile(ctx, c.Env, "artifacts/plan.md", []byte("# lost\n"), 0o644); err != nil {
				return agentport.AgentResult{}, err
			}
			if err := l.WriteFile(ctx, c.Env, wsPath("artifacts/plan.md"), []byte("# plan\n"), 0o644); err != nil {
				return agentport.AgentResult{}, err
			}
			return agentport.AgentResult{TurnsUsed: 1}, l.WriteFile(ctx, c.Env, wsPath("artifacts/commit.json"), []byte(`{"subject": "feat: x"}`), 0o644)
		},
	})
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "tracked", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	found := false
	for _, ev := range h.events(t, runID) {
		if s := fmt.Sprintf("%+v", ev.Payload); strings.Contains(s, "this commit takes artifacts/, new at the top of the checkout") {
			found = true
		}
	}
	if !found {
		t.Errorf("no note on the record names the stray artifacts/: %v", eventTypes(h.events(t, runID)))
	}
}
