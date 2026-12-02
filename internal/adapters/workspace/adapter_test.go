package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/adapters/egressgw/policyfile"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/rundir"
)

// The adapter's host-blind paths — what it does around and inside the
// workspace whichever host the sandbox runs on — driven through testHost.

func TestNewFillsDefaults(t *testing.T) {
	a := New(Config{})
	c := a.cfg
	if c.DevcontainerBin != "devcontainer" || c.DockerBin != "docker" || c.ProvisionTimeout != 15*time.Minute || c.EnginePort != 8080 {
		t.Errorf("defaults = %+v", c)
	}
	// No cluster configured: no host and no gateway (only tests build one).
	if a.host != nil || a.gw != nil {
		t.Errorf("host = %T, gw = %v", a.host, a.gw)
	}
	kept := New(Config{DevcontainerBin: "dc", DockerBin: "dk", ProvisionTimeout: time.Second, EnginePort: 9})
	if kept.cfg.DevcontainerBin != "dc" || kept.cfg.DockerBin != "dk" || kept.cfg.ProvisionTimeout != time.Second || kept.cfg.EnginePort != 9 {
		t.Errorf("configured values overwritten: %+v", kept.cfg)
	}
}

// cliRunner's contract: a nonzero exit is a result, and only a process that
// never ran is an error. sh stands in for the CLIs.
func TestCliRunnerContract(t *testing.T) {
	r := &cliRunner{}
	ctx := context.Background()
	var tee bytes.Buffer
	out, errb, code, err := r.Run(ctx, "sh", []string{"-c", `cat; echo "$GIT_TERMINAL_PROMPT$APO_X"; echo oops >&2; exit 3`}, []byte("in\n"), &tee, "APO_X=y")
	if err != nil || code != 3 || string(out) != "in\n0y\n" || string(errb) != "oops\n" {
		t.Errorf("run = %q %q %d %v", out, errb, code, err)
	}
	if !strings.Contains(tee.String(), "oops") {
		t.Errorf("tee = %q", tee.String())
	}
	if _, _, code, err := r.Run(ctx, "sh", []string{"-c", "true"}, nil, nil); err != nil || code != 0 {
		t.Errorf("clean = %d, %v", code, err)
	}
	if _, _, _, err := r.Run(ctx, filepath.Join(t.TempDir(), "absent"), nil, nil, nil); err == nil {
		t.Error("a process that never ran must be an error")
	}
}

func TestRunGivesUpWithItsContext(t *testing.T) {
	boom := errors.New("spawn failed")
	t.Run("already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r := &ruleRunner{rules: []rule{{match: "x", resp: response{err: boom}, fn: func([]string, []byte) *response {
			cancel()
			return nil
		}}}}
		a := newTestAdapter(t, r)
		if _, _, _, err := a.run(ctx, "x", nil, nil, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		if n := len(r.snapshot()); n != 1 {
			t.Errorf("retried %d times after cancel", n)
		}
	})
	t.Run("cancelled during the backoff", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := &ruleRunner{rules: []rule{{match: "x", resp: response{err: boom}, fn: func([]string, []byte) *response {
			time.AfterFunc(20*time.Millisecond, cancel)
			return nil
		}}}}
		a := newTestAdapter(t, r)
		a.retryDelay = time.Hour
		if _, _, _, err := a.run(ctx, "x", nil, nil, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a binary that is not installed gets no second try", func(t *testing.T) {
		missing := fmt.Errorf("x: %w", exec.ErrNotFound)
		r := &ruleRunner{rules: []rule{{match: "x", resp: response{err: missing}}}}
		a := newTestAdapter(t, r)
		a.retryDelay = time.Hour
		_, _, _, err := a.run(context.Background(), "x", []string{"one"}, nil, nil)
		if !errors.Is(err, exec.ErrNotFound) || !strings.Contains(err.Error(), "x one:") {
			t.Errorf("err = %v", err)
		}
		if n := len(r.snapshot()); n != 1 {
			t.Errorf("attempts = %d", n)
		}
	})
	t.Run("three strikes name the command", func(t *testing.T) {
		r := &ruleRunner{rules: []rule{{match: "x", resp: response{err: boom}}}}
		a := newTestAdapter(t, r)
		_, _, _, err := a.run(context.Background(), "x", []string{"one", "two", "three"}, nil, nil)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "x one two:") {
			t.Errorf("err = %v", err)
		}
		if n := len(r.snapshot()); n != 3 {
			t.Errorf("attempts = %d", n)
		}
	})
}

func TestFolderWithoutRunsDirIsTheTempDir(t *testing.T) {
	a := New(Config{})
	if got, want := a.folderFor("w"), filepath.Join(os.TempDir(), "apothecary-devcontainer", "w"); got != want {
		t.Errorf("folder = %q", got)
	}
}

// Each stage of a provision that fails stops it there, says so, and hands
// back the name of what it may have left.
func TestProvisionFailuresStopAtTheirStage(t *testing.T) {
	cases := []struct {
		name    string
		rules   []rule
		arm     func(h *testHost)
		want    string
		stopped string // a later call that must not happen
	}{
		{name: "up spawn", rules: []rule{spawnFail("up --workspace-folder")}, want: "spawn failed", stopped: "exec -u root"},
		{name: "owner lookup exit", rules: []rule{fail("ps -aq --filter id=", 1, "denied")}, want: "look up container cid1: exit 1: denied", stopped: "exec -u root"},
		{name: "owner lookup spawn", rules: []rule{spawnFail("ps -aq --filter id=")}, want: "spawn failed", stopped: "exec -u root"},
		{name: "root init exit", rules: []rule{fail("exec -u root", 2, "read-only fs")}, want: "workspace init: exit 2: read-only fs", stopped: "run-user-commands"},
		{name: "root init spawn", rules: []rule{spawnFail("exec -u root")}, want: "spawn failed", stopped: "run-user-commands"},
		{name: "hooks exit", rules: []rule{fail("run-user-commands", 1, "npm ERR!")}, want: "devcontainer lifecycle hooks w: exit 1", stopped: "ps -q --filter label=apothecary.env"},
		{name: "bridge", arm: func(h *testHost) { h.bridgeErr = errors.New("address in use") }, want: "address in use", stopped: "ps -q --filter label=apothecary.env"},
		{name: "no container", rules: []rule{{match: "ps -q --filter label=apothecary.env", resp: response{stdout: "\n"}}}, want: "no running container", stopped: "portscan"},
		{name: "container query spawn", rules: []rule{spawnFail("ps -q --filter label=apothecary.env")}, want: "spawn failed", stopped: "portscan"},
		{name: "relay", arm: func(h *testHost) { h.relayErr = errors.New("relay busy") }, want: "relay busy", stopped: "/dev/tcp/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, r := armedAdapter(t, c.rules...)
			if c.arm != nil {
				c.arm(hostOf(t, a))
			}
			id, err := a.Provision(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to contain %q", err, c.want)
			}
			if id != "w" {
				t.Errorf("failed provision returned %q, want the workspace name", id)
			}
			if r.saw(c.stopped) {
				t.Errorf("provision went on to %q:\n%s", c.stopped, strings.Join(r.lines(), "\n"))
			}
		})
	}
}

// A workspace that never answers fails at the deadline; it does not hang the
// run or report ready.
func TestProvisionWaitReadyDeadline(t *testing.T) {
	a, r := armedAdapter(t, fail("/dev/tcp/", 1, ""))
	a.cfg.ProvisionTimeout = 150 * time.Millisecond
	_, err := a.Provision(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"})
	if err == nil || !strings.Contains(err.Error(), "exec/relay not ready before deadline") {
		t.Fatalf("err = %v", err)
	}
	if r.saw("rename") {
		t.Error("a workspace that never answered got its final name")
	}
}

func TestPolicyFor(t *testing.T) {
	allow := policyFor(envport.EnvSpec{EgressDomains: []string{"a.io"}, EgressDenylist: []string{"never"}, EgressBlocked: []string{"b.io"},
		EgressAllowedCIDRs: []string{"1.2.3.0/24"}, EgressAllowedPorts: []int{5432}, EgressAllowedEndpoints: []string{"10.0.0.5:11434"}})
	if allow.Mode != policyfile.ModeAllow || allow.Domains[0] != "a.io" || allow.BlockedDomains[0] != "b.io" ||
		allow.AllowedCIDRs[0] != "1.2.3.0/24" || allow.AllowedPorts[0] != 5432 || allow.AllowedEndpoints[0] != "10.0.0.5:11434" {
		t.Errorf("allow = %+v", allow)
	}
	deny := policyFor(envport.EnvSpec{EgressMode: "deny", EgressDomains: []string{"never"}, EgressDenylist: []string{"evil.io"}, EgressBlocked: []string{"b.io"},
		EgressAllowedCIDRs: []string{"1.2.3.0/24"}})
	if deny.Mode != policyfile.ModeDeny || deny.Domains[0] != "evil.io" || deny.BlockedDomains[0] != "b.io" || deny.AllowedCIDRs != nil {
		t.Errorf("deny = %+v", deny)
	}
	// Anything unrecognised is the secure posture.
	if got := policyFor(envport.EnvSpec{EgressMode: "open"}); got.Mode != policyfile.ModeAllow {
		t.Errorf("unknown mode = %+v", got)
	}
}

func TestGatewayMarkers(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	if a.projectFor("w") != "" || a.gatewayIPFor("w") != "" {
		t.Error("markers read from nothing")
	}
	a.recordGateway("w", "P1", "10.0.0.2")
	if a.projectFor("w") != "P1" || a.gatewayIPFor("w") != "10.0.0.2" {
		t.Errorf("markers = %q, %q", a.projectFor("w"), a.gatewayIPFor("w"))
	}
	// A run re-provisioned without a gateway must not keep pointing at one.
	a.recordGateway("w", "P1", "")
	if a.gatewayIPFor("w") != "" || a.projectFor("w") != "P1" {
		t.Errorf("after off = %q, %q", a.projectFor("w"), a.gatewayIPFor("w"))
	}
}

func TestRootInitDefaultsToRoot(t *testing.T) {
	r := &ruleRunner{}
	a := newTestAdapter(t, r)
	if err := a.rootInit(context.Background(), "w", Workspace{ContainerID: "c", WorkspaceFolder: "/workspaces/it's"}, nil); err != nil {
		t.Fatal(err)
	}
	script := r.snapshot()[0].args[len(r.snapshot()[0].args)-1]
	if !strings.Contains(script, "chown 'root' /apothecary") {
		t.Errorf("script = %s", script)
	}
	if !strings.Contains(script, `ln -sfn '/workspaces/it'\''s' "$H/repo"`) {
		t.Errorf("a repo-derived folder must stay quoted: %s", script)
	}
	// root already owns the engine's checkout and may write the shim dir:
	// nothing to hand over.
	if strings.Contains(script, "chown -R") || strings.Contains(script, "chgrp") {
		t.Errorf("no ownership change for root: %s", script)
	}
}

// A non-root remote user gets the checkout (the engine cloned it as root),
// quoted like the folder, before anything else refers to it.
func TestRootInitOwnsTheCheckoutForANonRootUser(t *testing.T) {
	r := &ruleRunner{}
	a := newTestAdapter(t, r)
	if err := a.rootInit(context.Background(), "w", Workspace{ContainerID: "c", RemoteUser: "dev", WorkspaceFolder: "/workspaces/it's"}, nil); err != nil {
		t.Fatal(err)
	}
	script := r.snapshot()[0].args[len(r.snapshot()[0].args)-1]
	own := `chown -R -h 'dev': '/workspaces/it'\''s'`
	if !strings.Contains(script, own) {
		t.Errorf("script = %s", script)
	}
	if strings.Index(script, own) > strings.Index(script, `"$H/repo"`) {
		t.Errorf("ownership must precede the repo link: %s", script)
	}
	// The sidecar (run as this user) creates its sockets in the shim dir:
	// the user's group may write it, the owner stays, nothing recursive.
	for _, want := range []string{`chgrp "$(id -g 'dev')" /opt/apothecary` + "\n", "chmod g+w /opt/apothecary\n"} {
		if !strings.Contains(script, want) {
			t.Errorf("shim dir not writable for the user (%q): %s", want, script)
		}
	}
	if strings.Contains(script, "chown 'dev' /opt/apothecary") || strings.Contains(script, "-R /opt/apothecary") {
		t.Errorf("the shim dir keeps its owner, non-recursively: %s", script)
	}
	// What the run's volume kept is this user's, whoever had it before; the
	// walk follows no link.
	if !strings.Contains(script, "chown -R -h 'dev': /apothecary/run/. /apothecary/repos/.\n") {
		t.Errorf("the kept trees are not handed to the user: %s", script)
	}
}

// Without a workspace folder there is no checkout to hand over, but the
// sidecar still needs the shim dir.
func TestRootInitShimDirWithoutAFolder(t *testing.T) {
	r := &ruleRunner{}
	a := newTestAdapter(t, r)
	if err := a.rootInit(context.Background(), "w", Workspace{ContainerID: "c", RemoteUser: "node"}, nil); err != nil {
		t.Fatal(err)
	}
	script := r.snapshot()[0].args[len(r.snapshot()[0].args)-1]
	if !strings.Contains(script, `chgrp "$(id -g 'node')" /opt/apothecary`) || strings.Contains(script, "chown -R -h 'node': '") {
		t.Errorf("script = %s", script)
	}
}

func TestRenameIsBestEffort(t *testing.T) {
	r := &ruleRunner{rules: []rule{fail("rename", 1, "name in use")}}
	a := newTestAdapter(t, r)
	devDef(a).renameContainer(context.Background(), envOf(a, "w"), "")
	if len(r.snapshot()) != 0 {
		t.Error("renamed nothing")
	}
	devDef(a).renameContainer(context.Background(), envOf(a, "w"), "cid") // must not panic or fail the provision
	if !r.saw("rename cid w") {
		t.Errorf("calls = %v", r.lines())
	}
	// A rejected rename does not fail a provision.
	a2, r2 := armedAdapter(t, fail("rename", 1, "already named"))
	if _, err := a2.Provision(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"}); err != nil {
		t.Errorf("provision = %v", err)
	}
	if !r2.saw("rename cid1 w") {
		t.Error("rename never tried")
	}
}

type otherDef struct{ devcontainerDef }

func (otherDef) Name() string { return "other" }

// An env keeps the definition that built it, across a restart.
func TestDefForReadsTheRecord(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	a.defs = append(a.defs, otherDef{})
	os.MkdirAll(a.folderFor("w"), 0o755)
	os.WriteFile(filepath.Join(a.folderFor("w"), definitionFile), []byte("other\n"), 0o644)
	if got := a.defFor("w").Name(); got != "other" {
		t.Errorf("defFor = %q", got)
	}
	// An unknown record falls back to the first definition.
	os.MkdirAll(a.folderFor("x"), 0o755)
	os.WriteFile(filepath.Join(a.folderFor("x"), definitionFile), []byte("gone\n"), 0o644)
	if got := a.defFor("x").Name(); got != "devcontainer" {
		t.Errorf("unknown record = %q", got)
	}
	// Remembered: the file is not consulted again.
	os.Remove(filepath.Join(a.folderFor("w"), definitionFile))
	if got := a.defFor("w").Name(); got != "other" {
		t.Errorf("remembered = %q", got)
	}
}

func TestExecFailures(t *testing.T) {
	t.Run("spawn failure", func(t *testing.T) {
		a := newTestAdapter(t, &ruleRunner{rules: []rule{spawnFail("exec --id-label")}})
		if _, err := a.Exec(context.Background(), "w", envport.Command{Script: "true"}); err == nil || !strings.Contains(err.Error(), "spawn failed") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("timeout reads as the context's error", func(t *testing.T) {
		r := &ruleRunner{rules: []rule{{match: "exec --id-label", resp: response{err: errors.New("killed")}, fn: func([]string, []byte) *response {
			time.Sleep(30 * time.Millisecond) // the command outlives its timeout
			return nil
		}}}}
		a := newTestAdapter(t, r)
		a.retryDelay = time.Hour
		_, err := a.Exec(context.Background(), "w", envport.Command{Script: "true", Timeout: 5 * time.Millisecond})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("dir is entered or the script exits", func(t *testing.T) {
		r := &ruleRunner{}
		a := newTestAdapter(t, r)
		if _, err := a.Exec(context.Background(), "w", envport.Command{Script: "make", Dir: "repo/sub"}); err != nil {
			t.Fatal(err)
		}
		stdin := string(r.snapshot()[0].stdin)
		if !strings.Contains(stdin, `cd "$HOME/repo/sub" || exit 90`) || !strings.HasPrefix(stdin, shimPathPrelude) {
			t.Errorf("script = %q", stdin)
		}
	})
}

// A read the workspace failed to answer is tried again; an answer about
// the file (not there, escaping the checkout) is not. The waits are the
// package's own (zero under test, fixtures_test.go).
func TestReadsRetryWhenTheWorkspaceDoesNotAnswer(t *testing.T) {
	ctx := context.Background()
	payload := answered(base64.StdEncoding.EncodeToString([]byte("body")) + "\n")
	t.Run("a blip, then the file", func(t *testing.T) {
		r := &scriptRunner{responses: []response{
			{code: 1, stderr: "error: stream reset"}, // kubectl, no exit code of the command
			{stdout: "Ym9k\n"},                       // cut mid-file, on a quantum: it decodes, to "bod"
			{stdout: payload},
		}}
		a := newTestAdapter(t, r)
		if data, err := a.ReadFile(ctx, "w", "artifacts/mr.md"); err != nil || string(data) != "body" {
			t.Fatalf("data=%q err=%v", data, err)
		}
		if len(r.calls) != 3 {
			t.Errorf("tries = %d, want 3", len(r.calls))
		}
	})
	t.Run("a listing too", func(t *testing.T) {
		r := &scriptRunner{responses: []response{
			{code: 1},
			{stdout: "3 ./a.png\n"}, // cut before the second file
			{stdout: answered("3 ./a.png\n4 ./b.png\n")},
		}}
		a := newTestAdapter(t, r)
		if files, err := a.ListFiles(ctx, "w", "shots"); err != nil || len(files) != 2 {
			t.Fatalf("files=%v err=%v", files, err)
		}
	})
	t.Run("it never answers", func(t *testing.T) {
		r := &ruleRunner{rules: []rule{{match: "bash", resp: response{code: 1, stderr: "error: stream reset"}}}}
		a := newTestAdapter(t, r)
		if _, err := a.ReadFile(ctx, "w", "f"); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("err = %v", err)
		}
		if n := reads(r); n != 1+len(readRetryDelays) {
			t.Errorf("tries = %d, want %d", n, 1+len(readRetryDelays))
		}
	})
	// An exec that never ran is runWith's to try again, not the read's too.
	t.Run("the exec fails", func(t *testing.T) {
		r := &ruleRunner{rules: []rule{{match: "bash", resp: response{err: errors.New("x")}}}}
		a := newTestAdapter(t, r)
		_, err := a.ReadFile(ctx, "w", "f")
		var ef execFailed
		if err == nil || errors.As(err, &ef) {
			t.Fatalf("err = %v", err)
		}
		if n := reads(r); n != 3 {
			t.Errorf("tries = %d, want runWith's 3", n)
		}
	})
	for name, resp := range map[string]response{"not there": {code: 44}, "escape": {code: escapeExit}} {
		t.Run(name+" is an answer", func(t *testing.T) {
			r := &ruleRunner{rules: []rule{{match: "bash", resp: resp}}}
			a := newTestAdapter(t, r)
			_, err := a.ReadFile(ctx, "w", "f")
			if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, envport.ErrOutsideCheckout) {
				t.Errorf("err = %v", err)
			}
			if n := reads(r); n != 1 {
				t.Errorf("tries = %d, want 1", n)
			}
		})
	}
	t.Run("a cancelled context stops trying", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		r := &ruleRunner{rules: []rule{{match: "bash", resp: response{err: errors.New("x")}}}}
		a := newTestAdapter(t, r)
		if _, err := a.ReadFile(cctx, "w", "f"); err == nil {
			t.Fatal("no error")
		}
		if n := reads(r); n != 1 {
			t.Errorf("tries = %d, want 1", n)
		}
	})
}

// reads counts the file reads r was asked to run, beside the adapter's own
// probes.
func reads(r *ruleRunner) int {
	n := 0
	for _, c := range r.snapshot() {
		if strings.Contains(string(c.stdin), "base64 <") {
			n++
		}
	}
	return n
}

func TestFileOpsFailures(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		call func(a *Adapter) error
		resp response
		want string
	}{
		{"read spawn", func(a *Adapter) error { _, err := a.ReadFile(ctx, "w", "f"); return err }, response{err: errors.New("x")}, "x"},
		{"read escape", func(a *Adapter) error { _, err := a.ReadFile(ctx, "w", "f"); return err }, response{code: escapeExit}, "symlink escape"},
		{"read other", func(a *Adapter) error { _, err := a.ReadFile(ctx, "w", "f"); return err }, response{code: 2, stderr: "denied"}, "read f: exit 2: denied"},
		{"read garbage", func(a *Adapter) error { _, err := a.ReadFile(ctx, "w", "f"); return err }, response{stdout: answered("%%%")}, "decode"},
		{"read cut", func(a *Adapter) error { _, err := a.ReadFile(ctx, "w", "f"); return err }, response{stdout: "Ym9k\n"}, "read f: the workspace's answer was cut short after 5 bytes"},
		{"list spawn", func(a *Adapter) error { _, err := a.ListFiles(ctx, "w", "d"); return err }, response{err: errors.New("x")}, "x"},
		{"list escape", func(a *Adapter) error { _, err := a.ListFiles(ctx, "w", "d"); return err }, response{code: escapeExit}, "symlink escape"},
		{"list other", func(a *Adapter) error { _, err := a.ListFiles(ctx, "w", "d"); return err }, response{code: 2, stderr: "denied"}, "list d: exit 2: denied"},
		{"list cut", func(a *Adapter) error { _, err := a.ListFiles(ctx, "w", "d"); return err }, response{stdout: "3 ./a.png\n"}, "list d: the workspace's answer was cut short after 10 bytes"},
		{"write spawn", func(a *Adapter) error { return a.WriteFile(ctx, "w", "f", nil, 0o644) }, response{err: errors.New("x")}, "x"},
		{"write escape", func(a *Adapter) error { return a.WriteFile(ctx, "w", "f", nil, 0o644) }, response{code: escapeExit}, "symlink escape"},
		{"write other", func(a *Adapter) error { return a.WriteFile(ctx, "w", "f", nil, 0o644) }, response{code: 1, stderr: "full"}, "write f: exit 1: full"},
		{"tree spawn", func(a *Adapter) error {
			return a.WriteTree(ctx, "w", "/x", []envport.TreeFile{{Path: "a", Data: []byte("1")}})
		}, response{err: errors.New("x")}, "x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newTestAdapter(t, &ruleRunner{rules: []rule{{match: "bash", resp: c.resp}}})
			if err := c.call(a); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// An escape is refused by the guard script that ships with the call, and an
// absolute engine path carries none.
func TestContainmentGuardIsInTheScript(t *testing.T) {
	r := &ruleRunner{rules: []rule{{match: "bash", resp: response{stdout: answered("eA==\n")}}}}
	a := newTestAdapter(t, r)
	ctx := context.Background()
	a.ReadFile(ctx, "w", "artifacts/plan.md")
	a.ReadFile(ctx, "w", "/apothecary/run.env")
	a.WriteFile(ctx, "w", "../evil", []byte("x"), 0o600)
	calls := r.snapshot()
	if !strings.Contains(string(calls[0].stdin), "readlink -f") {
		t.Errorf("relative read unguarded: %s", calls[0].stdin)
	}
	if strings.Contains(string(calls[1].stdin), "readlink -f") {
		t.Errorf("absolute read guarded: %s", calls[1].stdin)
	}
	if !strings.Contains(string(calls[2].stdin), "readlink -f") || !strings.Contains(string(calls[2].stdin), "chmod 600") {
		t.Errorf("write = %s", calls[2].stdin)
	}
}

// The guard, run: a path under the run directory is held inside it, a
// relative one inside the checkout, whatever links are in the way. The
// run directory stands in a temp folder (and is reached through a link, as
// in a custom workspace), the checkout at $HOME/repo.
func TestContainmentGuardHoldsEachRoot(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	tmp := t.TempDir()
	state, data := filepath.Join(tmp, "state"), filepath.Join(tmp, "rundir")
	home := filepath.Join(tmp, "home")
	for _, d := range []string{state, filepath.Join(data, "artifacts", "real"), filepath.Join(home, "repo", "docs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := filepath.Join(state, "run") // /apothecary/run -> rundir/
	must(t, os.Symlink(data, run))
	must(t, os.WriteFile(filepath.Join(state, "run.env"), []byte("TOKEN=x"), 0o600))
	must(t, os.WriteFile(filepath.Join(data, "artifacts", "plan.md"), []byte("p"), 0o644))
	must(t, os.Symlink(filepath.Join(state, "run.env"), filepath.Join(data, "artifacts", "leak.md")))
	must(t, os.Symlink(state, filepath.Join(data, "artifacts", "up")))
	must(t, os.Symlink(filepath.Join(data, "artifacts", "plan.md"), filepath.Join(data, "artifacts", "real", "alias.md")))
	must(t, os.WriteFile(filepath.Join(home, "repo", "docs", "a.md"), []byte("a"), 0o644))
	must(t, os.Symlink(filepath.Join(data, "artifacts", "plan.md"), filepath.Join(home, "repo", "docs", "out.md")))
	for path, want := range map[string]int{
		rundir.Dir + "/artifacts/plan.md":       0,
		rundir.Dir + "/artifacts/real/alias.md": 0,
		rundir.Dir + "/artifacts/new.md":        0,          // a write's leaf need not exist
		rundir.Dir + "/artifacts/a/b/new.md":    0,          // nor the folders above it
		rundir.Dir + "/inbox/x.png":             0,          // a folder not made yet
		rundir.Dir + "/artifacts/up/a/b/x":      escapeExit, // missing folders under a link out
		rundir.Dir + "/artifacts/leak.md":       escapeExit,
		rundir.Dir + "/artifacts/up/run.env":    escapeExit,
		rundir.Dir + "/../run.env":              escapeExit,
		"docs/a.md":                             0,
		"docs/new/deeper/a.md":                  0,
		"docs/out.md":                           escapeExit, // the checkout's root holds a relative path
	} {
		script := strings.ReplaceAll(containmentGuard(path), rundir.Dir, run) + "exit 0"
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		err := cmd.Run()
		code := 0
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != want {
			t.Errorf("%s: exit %d, want %d", path, code, want)
		}
	}
	if containmentGuard("/apothecary/run.env") != "" || containmentGuard("/apothecary/runner/x") != "" {
		t.Error("an engine path outside the run directory is guarded")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A refusal names the root that was escaped.
func TestEscapeNamesItsRoot(t *testing.T) {
	r := &ruleRunner{rules: []rule{{match: "bash", resp: response{code: escapeExit}}}}
	a := newTestAdapter(t, r)
	_, err := a.ReadFile(context.Background(), "w", rundir.Physical("artifacts/plan.md"))
	if !errors.Is(err, envport.ErrOutsideCheckout) || !strings.Contains(err.Error(), "outside the run directory /apothecary/run") {
		t.Errorf("run file: %v", err)
	}
	_, err = a.ReadFile(context.Background(), "w", "docs/a.md")
	if !errors.Is(err, envport.ErrOutsideCheckout) || !strings.Contains(err.Error(), "outside the repository checkout") {
		t.Errorf("checkout file: %v", err)
	}
}

func TestListFilesMissingDir(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{rules: []rule{{match: "bash", resp: response{code: 44}}}})
	if _, err := a.ListFiles(context.Background(), "w", "d/"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v", err)
	}
}

func TestLogsWithoutARunFolder(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	os.WriteFile(filepath.Join(a.cfg.RunsDir, "w"), nil, 0o644) // a file where the folder goes
	if f := a.openProvisionLog("w"); f != nil {
		t.Error("provision log opened under a file")
	}
	if f := a.openExecLog("w", envport.Command{}); f != nil {
		t.Error("exec log opened under a file")
	}
	// Taken by a directory: the folder exists, the log cannot.
	os.MkdirAll(filepath.Join(a.folderFor("x"), "exec.log"), 0o755)
	if f := a.openProvisionLog("x"); f != nil {
		t.Error("provision log opened over a directory")
	}
	if f := a.openExecLog("x", envport.Command{}); f != nil {
		t.Error("exec log opened over a directory")
	}
	if f := New(Config{}).openExecLog("w", envport.Command{}); f != nil {
		t.Error("exec log with no runs dir")
	}
}

func TestReadExecLog(t *testing.T) {
	ctx := context.Background()
	if _, err := New(Config{}).ReadExecLog(ctx, "w", -1, 10); err == nil || !strings.Contains(err.Error(), "runs dir is not configured") {
		t.Errorf("no runs dir = %v", err)
	}
	a := newTestAdapter(t, &ruleRunner{})
	if _, err := a.ReadExecLog(ctx, "w", -1, 10); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no log = %v", err)
	}
	os.MkdirAll(a.folderFor("w"), 0o755)
	os.WriteFile(filepath.Join(a.folderFor("w"), "exec.log"), []byte("0123456789"), 0o644)
	cases := map[int64]string{4: "6789", 10: "0123456789", 99: "0123456789", 0: "0123456789", -1: "0123456789"}
	for n, want := range cases {
		if got, err := a.ReadExecLog(ctx, "w", -1, n); err != nil || string(got.Data) != want || got.Size != 10 {
			t.Errorf("tail %d = %+v, %v", n, got, err)
		}
	}
	if got, err := a.ReadExecLog(ctx, "w", 7, 10); err != nil || string(got.Data) != "789" || got.Start != 7 {
		t.Errorf("from 7 = %+v, %v", got, err)
	}
	// A directory at the log's path is not a log.
	os.MkdirAll(filepath.Join(a.folderFor("d"), "exec.log"), 0o755)
	if _, err := a.ReadExecLog(ctx, "d", -1, 10); err == nil {
		t.Error("read a directory as a log")
	}
}

func TestEngineHostPort(t *testing.T) {
	cases := map[string][2]string{
		"http://10.0.0.1:9000":  {"10.0.0.1", "9000"},
		"http://engine.ns":      {"engine.ns", "80"},
		"https://engine.ns":     {"engine.ns", "443"},
		"http://[fd00::1]:8080": {"fd00::1", "8080"},
		"":                      {"127.0.0.1", "8080"},
		"http://bad host":       {"127.0.0.1", "8080"},
	}
	for in, want := range cases {
		if h, p := engineHostPort(in); h != want[0] || p != want[1] {
			t.Errorf("%q = %s, %s", in, h, p)
		}
	}
}

func TestOSFS(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	var f osFS
	sub := filepath.Join(dir, "a", "b")
	if err := f.MkdirAll(ctx, sub); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(sub, "f")
	if err := f.WriteFile(ctx, p, []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if b, err := f.ReadFile(ctx, p); err != nil || string(b) != "x" {
		t.Errorf("read = %q, %v", b, err)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v", info.Mode())
	}
	link := filepath.Join(dir, "link")
	os.Symlink(p, link)
	if !f.Exists(ctx, p) || f.Exists(ctx, p+"x") {
		t.Error("Exists is wrong")
	}
	if !f.IsRegular(ctx, p) || f.IsRegular(ctx, link) || f.IsRegular(ctx, sub) {
		t.Error("IsRegular must not follow a final symlink")
	}
	files, err := f.Walk(ctx, dir)
	if err != nil || len(files) != 1 || files[0] != p {
		t.Errorf("walk = %v, %v (a symlink is not a regular file)", files, err)
	}
	if files, err := f.Walk(ctx, filepath.Join(dir, "absent")); err != nil || files != nil {
		t.Errorf("missing dir = %v, %v", files, err)
	}
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	locked := filepath.Join(dir, "locked")
	os.Mkdir(locked, 0o000)
	defer os.Chmod(locked, 0o755)
	if _, err := f.Walk(ctx, dir); err == nil {
		t.Error("an unreadable directory reads as empty")
	}
}

func TestStatusInnerFailures(t *testing.T) {
	ctx := context.Background()
	a := newTestAdapter(t, &ruleRunner{rules: []rule{fail("ps -a --filter label=apothecary.env=w --format", 1, "daemon down")}})
	armSandbox(t, a, "w")
	if st, err := a.Status(ctx, "w"); err == nil || !strings.Contains(err.Error(), "daemon down") || st != "" {
		t.Errorf("exit = %q, %v (must stay unknown, not absent)", st, err)
	}
	a = newTestAdapter(t, &ruleRunner{rules: []rule{spawnFail("ps -a --filter label=apothecary.env=w --format")}})
	armSandbox(t, a, "w")
	if _, err := a.Status(ctx, "w"); err == nil {
		t.Error("spawn failure read as a state")
	}
}

// A destroy the host could not finish keeps the run folder (and the egress
// route), so it can be retried.
func TestDestroyFailureKeepsTheFolder(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	h := hostOf(t, a)
	h.destroyErr = errors.New("sandbox busy")
	os.MkdirAll(a.srcDir("w"), 0o755)
	if err := a.Destroy(context.Background(), "w"); !errors.Is(err, h.destroyErr) {
		t.Fatalf("err = %v", err)
	}
	mustExist(t, a.folderFor("w"))
	if len(g.detached) != 0 {
		t.Errorf("egress dropped for a run whose sandbox is still there: %v", g.detached)
	}
}

// foreignUp answers `devcontainer up` with a container the CLI did not create
// (cid0, as when the repository's initializeCommand started the service)
// unless --remove-existing-container is passed, or always when stubborn.
func foreignUp(stubborn bool) []rule {
	res := func(cid string) *response {
		return &response{stdout: `{"outcome":"success","containerId":"` + cid + `","remoteUser":"vscode","remoteWorkspaceFolder":"/workspaces/w"}` + "\n"}
	}
	return []rule{
		{match: "up --workspace-folder", fn: func(args []string, _ []byte) *response {
			if !stubborn && slices.Contains(args, "--remove-existing-container") {
				return res("cid1")
			}
			return res("cid0")
		}},
		{match: "ps -aq --filter id=cid0", resp: response{stdout: "\n"}}, // not ours
	}
}

func upCalls(r *ruleRunner) []string {
	var ups []string
	for _, l := range r.lines() {
		if strings.Contains(l, "up --workspace-folder") {
			ups = append(ups, l)
		}
	}
	return ups
}

// A compose project whose initializeCommand starts the devcontainer's own
// service hands the CLI a container it then reuses without our mounts and
// labels. One more `up` with --remove-existing-container replaces it, and
// the rest of the provision runs on the container the CLI created.
func TestProvisionReplacesAContainerTheCLIDidNotCreate(t *testing.T) {
	a, r := armedAdapter(t, foreignUp(false)...)
	if _, err := a.Provision(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"}); err != nil {
		t.Fatalf("provision: %v\n%s", err, strings.Join(r.lines(), "\n"))
	}
	ups := upCalls(r)
	if len(ups) != 2 || strings.Contains(ups[0], "--remove-existing-container") || !strings.Contains(ups[1], "--remove-existing-container") {
		t.Fatalf("ups = %q, want a plain one, then one replacing the container", ups)
	}
	if r.saw("exec -u root cid0") || !r.saw("exec -u root cid1") {
		t.Errorf("root init must run in the CLI's own container:\n%s", strings.Join(r.lines(), "\n"))
	}
	logged, _ := os.ReadFile(filepath.Join(a.folderFor("w"), "exec.log"))
	if !strings.Contains(string(logged), "reused a container it did not create") {
		t.Errorf("exec.log does not say why the container was replaced:\n%s", logged)
	}
}

// When even the replacing `up` hands back a foreign container, the provision
// fails with what happened, before anything runs in it.
func TestProvisionRefusesAContainerTheCLIDidNotCreate(t *testing.T) {
	a, r := armedAdapter(t, foreignUp(true)...)
	id, err := a.Provision(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"})
	if err == nil || !strings.Contains(err.Error(), "reused container cid0, which it did not create") || !strings.Contains(err.Error(), "initializeCommand") {
		t.Fatalf("err = %v", err)
	}
	if id != "w" {
		t.Errorf("id = %q, want the workspace name", id)
	}
	if n := len(upCalls(r)); n != 2 {
		t.Errorf("%d ups, want 2", n)
	}
	if r.saw("exec -u root") {
		t.Error("root init ran in a foreign container")
	}
}

// A recreate already passes --remove-existing-container: a foreign container
// after it is an error at once, not a second recreate.
func TestRecreateDoesNotRetryAForeignContainer(t *testing.T) {
	a, r := armedAdapter(t, foreignUp(true)...)
	_, err := a.provision(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"}, true, nil)
	if err == nil || !strings.Contains(err.Error(), "did not create") {
		t.Fatalf("err = %v", err)
	}
	if ups := upCalls(r); len(ups) != 1 || !strings.Contains(ups[0], "--remove-existing-container") {
		t.Errorf("ups = %q", ups)
	}
}

// homeReposScript, run: a real $HOME/repos is moved onto the volume — its
// hidden entries too — and becomes a link; a name both hold stops it, the
// home's copy left in place. Run again, it changes nothing.
func TestHomeReposMoveOntoTheVolume(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	me, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Skip("no id")
	}
	user := strings.TrimSpace(string(me))
	run := func(home, vol string) (string, error) {
		cmd := exec.Command("bash", "-c", "set -e\nH="+shell.Quote(home)+"\n"+homeReposScript(user, vol))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	tmp := t.TempDir()
	home, vol := filepath.Join(tmp, "home"), filepath.Join(tmp, "vol")
	must(t, os.MkdirAll(filepath.Join(home, "repos", "api", ".git"), 0o755))
	must(t, os.WriteFile(filepath.Join(home, "repos", "api", ".git", "unpushed"), []byte("work"), 0o644))
	must(t, os.MkdirAll(filepath.Join(home, "repos", ".cache"), 0o755))
	must(t, os.MkdirAll(filepath.Join(vol, "web"), 0o755))
	if out, err := run(home, vol); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(vol, "api", ".git", "unpushed")); err != nil || string(got) != "work" {
		t.Errorf("the home's checkout was not moved onto the volume: %q %v", got, err)
	}
	for _, p := range []string{filepath.Join(vol, ".cache"), filepath.Join(vol, "web"), filepath.Join(home, "repos", "api", ".git", "unpushed")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if target, err := os.Readlink(filepath.Join(home, "repos")); err != nil || target != vol {
		t.Errorf("$HOME/repos = %q %v, want a link onto the volume", target, err)
	}
	if out, err := run(home, vol); err != nil {
		t.Errorf("a second run: %v: %s", err, out)
	}

	// A name both hold: stop, move nothing of it.
	home2 := filepath.Join(tmp, "home2")
	must(t, os.MkdirAll(filepath.Join(home2, "repos", "web"), 0o755))
	must(t, os.WriteFile(filepath.Join(home2, "repos", "web", "mine"), []byte("x"), 0o644))
	out, err := run(home2, vol)
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 4 || !strings.Contains(out, "both exist") {
		t.Errorf("a clash = %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home2, "repos", "web", "mine")); err != nil {
		t.Errorf("a clash lost the home's copy: %v", err)
	}
}
