package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/adapters/kube"
	"apothecary/internal/ports/envport"
)

var testCustom = envport.CustomWorkspace{OnSandboxStart: "apt-get install -y jq", OnWorkspaceCreate: "npm ci"}

func TestCustomDefinitionBasics(t *testing.T) {
	d := customDef{doc: testCustom}
	ctx := context.Background()
	if d.Name() != "custom" || d.Needs() != (envport.RuntimeCapabilities{Contained: true}) || d.Detect(ctx, osFS{}, "/") {
		t.Errorf("name %q needs %+v", d.Name(), d.Needs())
	}
	e := devEnv(t, "/runs/w/src", &ruleRunner{})
	if id, err := d.ID(ctx, e); err != nil || id != "w" {
		t.Errorf("id = %q %v", id, err)
	}
	if d.RelayTarget(ctx, e, "w", 3000) != loopback || !d.SharesPodNetwork() || d.IsCompose(ctx, e) {
		t.Error("a custom workspace serves its own loopback, in the pod's network")
	}
	if o, r := d.SiblingPorts(ctx, e, "w", nil); o != nil || r != nil {
		t.Errorf("siblings = %v %v", o, r)
	}
	if f, err := d.ConfigFiles(ctx, osFS{}, "/"); f != nil || err != nil || d.DeclaredPorts(ctx, e) != nil ||
		d.EditorExtensions(ctx, e) != nil || d.SandboxDaemonUse(ctx, osFS{}, "/") != "" || d.Reset(ctx, e) != nil {
		t.Error("a custom workspace declares nothing of its own")
	}
	d.Finish(ctx, e, Workspace{}, upOptions{})
	if (devcontainerDef{}).SharesPodNetwork() {
		t.Error("a devcontainer has a network of its own")
	}
}

// With Docker off every process the engine starts drops NET_ADMIN; the user
// is reached through setpriv with its own environment; detached, setsid.
func TestCustomEnterArgs(t *testing.T) {
	off, on := customDef{}, customDef{docker: true}
	for _, c := range []struct {
		d            customDef
		root, detach bool
		want         string
	}{
		{off, true, false, "setpriv --bounding-set -net_admin --"},
		{on, true, false, ""},
		{off, false, false, "setpriv --bounding-set -net_admin --reuid=dev --regid=dev --init-groups --reset-env -- env"},
		{on, false, false, "setpriv --reuid=dev --regid=dev --init-groups --reset-env -- env"},
		{off, true, true, `sh -c exec setsid -f "$@" </dev/null >/dev/null 2>&1 sh setpriv --bounding-set -net_admin --`},
		{on, true, true, `sh -c exec setsid -f "$@" </dev/null >/dev/null 2>&1 sh`},
	} {
		if got := strings.Join(c.d.EnterArgs("w", c.root, c.detach), " "); got != c.want {
			t.Errorf("docker %v root %v detach %v = %q", c.d.docker, c.root, c.detach, got)
		}
	}
	bin, args := customDef{src: "/runs/w/src"}.ExecArgs("w", "A=1")
	if got := bin + " " + strings.Join(args, " "); got != "setpriv --bounding-set -net_admin --reuid=dev --regid=dev --init-groups --reset-env -- env --chdir=/runs/w/src A=1" {
		t.Errorf("exec = %q: the user's commands start in the checkout", got)
	}
}

func TestCustomUp(t *testing.T) {
	ctx := context.Background()
	r := &ruleRunner{}
	ws, err := customDef{}.Up(ctx, devEnv(t, "/runs/w/src", r), envport.EnvSpec{}, upOptions{})
	if err != nil || ws != (Workspace{ContainerID: "w", RemoteUser: "dev", WorkspaceFolder: "/runs/w/src"}) {
		t.Fatalf("ws = %+v %v", ws, err)
	}
	script := r.snapshot()[0].args[len(r.snapshot()[0].args)-1]
	if !strings.Contains(script, customReady) || strings.Contains(script, "find ") {
		t.Errorf("a first Up checks the image and clears nothing:\n%s", script)
	}
	// The run directory is linked into the state on every up.
	link := keptLink("/runs/w/rundir", "/runs/w/state/run") + keptLink("/runs/w/repos", "/runs/w/state/repos") +
		keptLink("/runs/w/caches", "/runs/w/state/caches")
	if !strings.Contains(script, link) {
		t.Errorf("no run directory link:\n%s", script)
	}
	// A rebuild starts the home and the run's state afresh, never the checkout.
	r = &ruleRunner{}
	var lines []string
	if _, err := (customDef{}).Up(ctx, devEnv(t, "/runs/w/src", r), envport.EnvSpec{}, upOptions{removeExisting: true,
		plog: func(f string, a ...any) { lines = append(lines, f) }}); err != nil {
		t.Fatal(err)
	}
	script = r.snapshot()[0].args[len(r.snapshot()[0].args)-1]
	for _, w := range []string{"find '/runs/w/home' -mindepth 1 -delete", "cp -a /etc/skel/. '/runs/w/home'/", "find '/runs/w/state' -mindepth 1 -delete"} {
		if !strings.Contains(script, w) {
			t.Errorf("rebuild script lacks %q:\n%s", w, script)
		}
	}
	if strings.Contains(script, "/runs/w/src") || len(lines) != 1 {
		t.Errorf("a rebuild touched the checkout, or said nothing: %v", lines)
	}
	// After the state's sweep, the link to the run directory is made again;
	// the run directory itself is never swept.
	if i, j := strings.Index(script, "find '/runs/w/state'"), strings.Index(script, link); j < i {
		t.Errorf("the link is not made after the sweep:\n%s", script)
	}
	if strings.Contains(script, "find '/runs/w/rundir'") || strings.Contains(script, "find '/runs/w/repos'") {
		t.Errorf("a rebuild swept the run directory:\n%s", script)
	}
	// An image that is not the sandbox's, a sandbox that cannot run it.
	if _, err := (customDef{}).Up(ctx, devEnv(t, "/runs/w/src", &ruleRunner{rules: []rule{fail("sh -c", 3, "no ready")}}), envport.EnvSpec{}, upOptions{}); err == nil || !strings.Contains(err.Error(), "no ready") {
		t.Errorf("err = %v", err)
	}
	if _, err := (customDef{}).Up(ctx, devEnv(t, "/runs/w/src", &ruleRunner{rules: []rule{spawnFail("sh -c")}}), envport.EnvSpec{}, upOptions{}); err == nil {
		t.Error("a sandbox that cannot exec was up")
	}
}

// The root script runs once per container, from /, with root's HOME; the user
// script once per run, in the checkout, as the user; both with the
// workspace's environment; each marks itself run.
func TestCustomScripts(t *testing.T) {
	ctx := context.Background()
	o := upOptions{env: []string{"NODE_ENV=dev"}, plog: func(string, ...any) {}}
	r := &ruleRunner{rules: []rule{fail("test -e", 1, "")}}
	if err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), o); err != nil {
		t.Fatal(err)
	}
	lines := r.lines()
	root, user := r.index("apt-get install -y jq"), r.index("npm ci")
	if root < 0 || user < 0 || root > user {
		t.Fatalf("calls = %v", lines)
	}
	if !strings.HasPrefix(lines[root], "setpriv --bounding-set -net_admin -- env NODE_ENV=dev HOME=/root bash -eo pipefail -c cd '/'\napt-get") {
		t.Errorf("root script = %q", lines[root])
	}
	if !strings.HasPrefix(lines[user], "setpriv --bounding-set -net_admin --reuid=dev --regid=dev --init-groups --reset-env -- env NODE_ENV=dev bash -eo pipefail -c cd '/runs/w/src'\nnpm ci") {
		t.Errorf("user script = %q", lines[user])
	}
	if !r.saw("touch "+customSetupDone) || !r.saw("touch "+customCreated) {
		t.Errorf("markers not set: %v", lines)
	}

	// No workspace variables: still env, so the first word is never a
	// variable taken for the command.
	r = &ruleRunner{rules: []rule{fail("test -e", 1, "")}}
	if err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), upOptions{}); err != nil {
		t.Fatal(err)
	}
	if l := r.lines()[r.index("apt-get")]; !strings.HasPrefix(l, "setpriv --bounding-set -net_admin -- env HOME=/root bash") {
		t.Errorf("root script with no variables = %q", l)
	}
	if l := r.lines()[r.index("npm ci")]; !strings.Contains(l, "--reset-env -- env bash -eo") {
		t.Errorf("user script with no variables = %q", l)
	}

	// Both marked: nothing runs.
	r = &ruleRunner{}
	if err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), o); err != nil || r.saw("bash") {
		t.Errorf("a marked script ran again: %v %v", err, r.lines())
	}
	// Empty scripts: marked, never run.
	r = &ruleRunner{rules: []rule{fail("test -e", 1, "")}}
	if err := (customDef{}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), upOptions{}); err != nil || r.saw("bash") || !r.saw("touch "+customCreated) {
		t.Errorf("empty scripts: %v %v", err, r.lines())
	}
	// A failing script fails the provision and stays unmarked.
	r = &ruleRunner{rules: []rule{fail("test -e", 1, ""), fail("apt-get", 100, "E: no such package")}}
	err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), o)
	if err == nil || !strings.Contains(err.Error(), "the root script (on_sandbox_start) failed: exit 100") || !strings.Contains(err.Error(), "no such package") {
		t.Errorf("err = %v", err)
	}
	if r.saw("touch "+customSetupDone) || r.saw("npm ci") {
		t.Errorf("went on past a failed root script: %v", r.lines())
	}
	// A marker that cannot be read is not set: the script runs.
	r = &ruleRunner{rules: []rule{spawnFail("test -e")}}
	if err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), o); err != nil || !r.saw("npm ci") {
		t.Errorf("an unreadable marker: %v %v", err, r.lines())
	}
	// A sandbox that cannot run the script, or mark it.
	r = &ruleRunner{rules: []rule{fail("test -e", 1, ""), spawnFail("bash -eo")}}
	if err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), o); err == nil {
		t.Error("a script that could not start passed")
	}
	r = &ruleRunner{rules: []rule{fail("test -e", 1, ""), fail("touch", 1, "")}}
	if err := (customDef{doc: testCustom}).RunUserCommands(ctx, devEnv(t, "/runs/w/src", r), o); err == nil || !strings.Contains(err.Error(), "could not mark") {
		t.Errorf("err = %v", err)
	}
}

// Running once the root script has run in this container; a new container
// reads stopped, so the engine provisions it again.
func TestCustomState(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		r    rule
		want envport.EnvStatus
	}{
		{rule{match: "test"}, envport.EnvRunning},
		{fail("test", 1, ""), envport.EnvStopped},
	} {
		st, err := customDef{}.State(ctx, devEnv(t, "/runs/w/src", &ruleRunner{rules: []rule{c.r}}))
		if err != nil || st != c.want {
			t.Errorf("state = %q %v, want %q", st, err, c.want)
		}
	}
	if _, err := (customDef{}).State(ctx, devEnv(t, "/runs/w/src", &ruleRunner{rules: []rule{spawnFail("test")}})); err == nil {
		t.Error("an unreachable sandbox had a state")
	}
}

// A run keeps its definition (and a custom one its document and Docker
// switch) until a rebuild; defFor finds it after an engine restart.
func TestCustomIsKept(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	if err := os.MkdirAll(a.folderFor("w"), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := envport.EnvSpec{Name: "w"}
	if got := a.keepDefinition("w", spec, false); got.Definition != "" {
		t.Errorf("a run never built kept %q", got.Definition)
	}
	a.recordDefinition("w", customDef{doc: testCustom, docker: true})
	now := envport.EnvSpec{Name: "w", Definition: envport.DefinitionCustom, Custom: envport.CustomWorkspace{OnSandboxStart: "new"}}
	if got := a.keepDefinition("w", now, false); got.Custom != testCustom || !got.Docker {
		t.Errorf("a wake ran %+v", got)
	}
	if got := a.keepDefinition("w", now, true); got.Custom.OnSandboxStart != "new" || got.Docker {
		t.Errorf("a rebuild ran %+v", got)
	}
	b := newTestAdapter(t, &ruleRunner{})
	b.cfg.RunsDir = a.cfg.RunsDir
	if d, ok := b.defFor("w").(customDef); !ok || d.doc != testCustom || !d.docker {
		t.Errorf("after a restart: %#v", b.defFor("w"))
	}
	// A devcontainer run stays one, whatever the workshop now says.
	a.recordDefinition("w", devDef(a))
	if got := a.keepDefinition("w", now, false); got.Definition != envport.DefinitionDevcontainer {
		t.Errorf("a devcontainer run became %q", got.Definition)
	}
	// A record that cannot be read is no record.
	a.recordDefinition("w", customDef{})
	if err := os.WriteFile(filepath.Join(a.folderFor("w"), customFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.recordedCustom("w"); ok {
		t.Error("read a broken record")
	}
}

// A custom provision end to end on the test host: no devcontainer CLI, no
// docker; the scripts run; the port scanner leaves out the relay's port.
func TestCustomProvision(t *testing.T) {
	r := &ruleRunner{rules: []rule{fail("test -e "+customSetupDone, 1, ""), fail("test -e "+customCreated, 1, "")}}
	a := newTestAdapter(t, r)
	armSandbox(t, a, "w")
	env, err := a.Provision(context.Background(), envport.EnvSpec{Name: "w", Definition: envport.DefinitionCustom, Custom: testCustom})
	if err != nil {
		t.Fatal(err)
	}
	if env != "w" || r.saw("devcontainer") || r.saw("docker ") {
		t.Errorf("env %q calls %v", env, r.lines())
	}
	for _, w := range []string{"apt-get install -y jq", "npm ci", "portscan --exclude 8080,8471,7070", "chown -R -h 'dev': "} {
		if !r.saw(w) {
			t.Errorf("no call with %q: %v", w, r.lines())
		}
	}
	if d, ok := a.defFor("w").(customDef); !ok || d.doc != testCustom {
		t.Errorf("recorded %#v", a.defFor("w"))
	}
	if hostOf(t, a).relays[0] != "w w" {
		t.Errorf("relays = %v", hostOf(t, a).relays)
	}
}

// The pod refuses a custom workspace under a runtime that does not contain
// the sandbox, and a rebuild replaces a custom pod on its claim.
func TestCustomPod(t *testing.T) {
	ctx := context.Background()
	k := &kubeFake{secrets: map[string]string{}}
	a := New(Config{RunsDir: testRunsDir, Kube: goldenKubeConfig(k, func(*KubeConfig) {})})
	spec := envport.EnvSpec{Definition: envport.DefinitionCustom}
	if _, err := a.host.(*k8sHost).podManifest(ctx, "apo-x", spec, egressgw.Attachment{}); err == nil || !strings.Contains(err.Error(), "choose kata, sysbox or userns") {
		t.Errorf("privileged: %v", err)
	}
	// The shape tells a custom pod from a devcontainer's, and Docker on from off.
	sys := goldenKubeConfig(k, func(c *KubeConfig) { c.Runtime = envport.RuntimeSysbox })
	h := New(Config{RunsDir: testRunsDir, Kube: sys}).host.(*k8sHost)
	shapes := map[string]bool{}
	for _, s := range []envport.EnvSpec{{}, spec, {Definition: envport.DefinitionCustom, Docker: true}} {
		p, err := h.podManifest(ctx, "apo-x", s, egressgw.Attachment{})
		if err != nil {
			t.Fatal(err)
		}
		shapes[p.Metadata.Annotations[shapeAnnotation]] = true
	}
	if len(shapes) != 3 {
		t.Errorf("shapes = %v", shapes)
	}
}

// A rebuild of a custom workspace on its claim replaces the pod (a fresh
// sandbox); on emptyDir it keeps it and says why.
func TestCustomRebuildReplacesThePod(t *testing.T) {
	for _, c := range []struct {
		storage  string
		replaced bool
		says     string
	}{
		{"pvc", true, "a custom workspace's rebuild starts a fresh sandbox"},
		{"emptydir", false, "so the rebuild runs the scripts again in this one"},
	} {
		t.Run(c.storage, func(t *testing.T) {
			k := &kubeFake{secrets: map[string]string{}}
			_, h := k8sWith(t, k, false)
			h.cfg.Storage = c.storage
			h.cfg.Runtime, h.rt = envport.RuntimeSysbox, sandboxRuntimes[envport.RuntimeSysbox]
			spec := envport.EnvSpec{Name: "w", Definition: envport.DefinitionCustom}
			live, err := h.podManifest(context.Background(), "w", spec, egressgw.Attachment{})
			if err != nil {
				t.Fatal(err)
			}
			live.Status = kube.PodStatus{Phase: "Running", Conditions: []kube.PodCondition{{Type: "Ready", Status: "True"}}}
			k.pod = mustJSON(t, live)
			var lines []string
			plog := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
			if _, err := h.ensurePod(context.Background(), "w", spec, true, egressgw.Attachment{}, plog); err != nil && !errors.Is(err, context.DeadlineExceeded) {
				t.Logf("ensurePod: %v", err)
			}
			replaced := slices.Contains(k.deleted, "pod/w")
			said := strings.Contains(strings.Join(lines, "\n"), c.says)
			if replaced != c.replaced || !said {
				t.Errorf("replaced %v, said %v", replaced, lines)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A custom workspace is dirty when the workshop now says another document,
// the other Docker switch or another definition; unreadable or unwired is
// clean.
func TestCustomConfigDirty(t *testing.T) {
	ctx := context.Background()
	a := newTestAdapter(t, &ruleRunner{})
	if err := os.MkdirAll(a.folderFor("w"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.recordDefinition("w", customDef{doc: testCustom})
	a.recordEnvSource("w", envSource{Project: "P1"})
	if d, err := a.ConfigDirty(ctx, "w"); d || err != nil {
		t.Errorf("unwired: %v %v", d, err)
	}
	now := struct {
		def    string
		doc    envport.CustomWorkspace
		docker bool
		err    error
	}{envport.DefinitionCustom, testCustom, false, nil}
	var asked string
	a.cfg.ProjectDefinition = func(_ context.Context, p string) (string, envport.CustomWorkspace, bool, error) {
		asked = p
		return now.def, now.doc, now.docker, now.err
	}
	check := func(what string, want bool) {
		t.Helper()
		if d, err := a.ConfigDirty(ctx, "w"); d != want || err != nil {
			t.Errorf("%s: dirty %v %v", what, d, err)
		}
	}
	check("the same", false)
	if asked != "P1" {
		t.Errorf("asked about %q", asked)
	}
	now.doc.OnWorkspaceCreate = "pnpm i"
	check("another user script", true)
	now.doc, now.docker = testCustom, true
	check("Docker turned on", true)
	now.docker, now.def = false, envport.DefinitionDevcontainer
	check("back to a devcontainer", true)
	now.err = errors.New("store down")
	check("unreadable", false)
}

// keptLink, run: a real directory where the link goes is merged into the
// kept folder and gives way to the link; run again, nothing changes.
func TestKeptLinkMergesARealDirectory(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	tmp := t.TempDir()
	folder, link := filepath.Join(tmp, "rundir"), filepath.Join(tmp, "state", "run")
	if err := os.MkdirAll(filepath.Join(link, "artifacts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(link, "artifacts", "plan.md"), []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out, err := exec.Command("sh", "-c", "set -e\n"+keptLink(folder, link)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if target, err := os.Readlink(link); err != nil || target != folder {
		t.Errorf("link = %q %v", target, err)
	}
	if got, err := os.ReadFile(filepath.Join(folder, "artifacts", "plan.md")); err != nil || string(got) != "p" {
		t.Errorf("the real directory's file was not kept: %q %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(folder, "run")); err == nil {
		t.Error("a link was made inside the kept folder")
	}
}
