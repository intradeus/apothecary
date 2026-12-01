package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/adapters/egressgw/policyfile"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
)

// sameTrees answers the clean check: the checkout's tree is the default
// branch's.
var sameTrees = rule{match: "rev-parse HEAD HEAD^{tree}", resp: response{stdout: "c1\nt1\nt1\n"}}

// With a gateway: the run is routed and its policy installed, the run's
// project is recorded before the build (a blocked build must be unblockable),
// the build runs with the egress window open, and, the run being clean, the
// build cache is used and refilled inside its write window.
func TestProvisionThroughTheGateway(t *testing.T) {
	a, r := armedAdapter(t, rule{match: "--format {{.Config.Image}}", resp: response{stdout: "img:built\n"}}, sameTrees)
	a.host.(*testHost).fresh = true
	g := withGateway(t, a)
	os.Remove(filepath.Join(a.folderFor("w"), "gwip")) // recorded by the provision, not the fixture
	os.Remove(filepath.Join(a.folderFor("w"), "gwproject"))

	var projectAtBuild string
	var windowsAtBuild, writesAtBuild []string
	r.mu.Lock()
	r.rules = append([]rule{{match: "up --workspace-folder", fn: func([]string, []byte) *response {
		projectAtBuild = a.projectFor("w")
		g.mu.Lock()
		windowsAtBuild = append([]string(nil), g.windows...)
		writesAtBuild = append([]string(nil), g.writes...)
		g.mu.Unlock()
		return nil
	}, resp: response{stdout: "#7 CACHED\n#9 CACHED\n" + `{"outcome":"success","containerId":"cid1","remoteUser":"vscode","remoteWorkspaceFolder":"/workspaces/w"}` + "\n"}}}, r.rules...)
	r.mu.Unlock()

	spec := envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git", Project: "P1", ProjectName: "Proj",
		EgressDomains: []string{"github.com"}, DefaultBranch: "main"}
	if _, err := a.Provision(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	// The clean check compares the checkout with the default branch, inside
	// the sandbox.
	check := r.lines()[r.index("rev-parse HEAD HEAD^{tree}")]
	if !strings.Contains(check, "refs/remotes/origin/main^{tree}") {
		t.Errorf("clean check = %q", check)
	}
	// The build runs with the write window open; it closes once the cache
	// is pushed, before the workspace is handed over.
	if len(writesAtBuild) != 1 || writesAtBuild[0] != "open w" {
		t.Errorf("write windows during the build = %v, want it open", writesAtBuild)
	}
	if len(g.writes) != 2 || g.writes[1] != "close w" {
		t.Errorf("write windows = %v, want closed once provisioning ended", g.writes)
	}
	log, _ := os.ReadFile(filepath.Join(a.folderFor("w"), "exec.log"))
	if !strings.Contains(string(log), "caches: this run may save the project's caches while it provisions") {
		t.Errorf("the log does not say the run saves the cache:\n%s", log)
	}
	if !strings.Contains(string(log), "build cache: 2 build steps reused") {
		t.Errorf("the log does not say what the cache saved:\n%s", log)
	}
	if projectAtBuild != "P1" {
		t.Errorf("project marker during the build = %q", projectAtBuild)
	}
	// The build runs with the run's egress open, and provisioning closes it.
	if len(windowsAtBuild) != 1 || windowsAtBuild[0] != "open w" {
		t.Errorf("egress windows during the build = %v, want it open", windowsAtBuild)
	}
	if len(g.windows) != 2 || g.windows[1] != "close w" {
		t.Errorf("egress windows = %v, want closed once provisioning ended", g.windows)
	}
	if a.gatewayIPFor("w") != "10.77.0.2" {
		t.Errorf("gateway marker = %q", a.gatewayIPFor("w"))
	}
	if g.policy.Mode != policyfile.ModeAllow || g.policy.Domains[0] != "github.com" {
		t.Errorf("policy = %+v", g.policy)
	}
	if len(g.routes) != 1 || g.routes[0] != "+w" {
		t.Errorf("run routes = %v, want the run registered", g.routes)
	}
	up := r.lines()[r.index("up --workspace-folder")]
	cache := egressgw.BuildCacheRef("10.77.0.2", "P1")
	image := egressgw.BuildCacheImageRef("10.77.0.2", "P1")
	for _, want := range []string{"--cache-from type=registry,ref=" + image, "--cache-from type=registry,ref=" + cache,
		"--cache-to type=registry,ref=" + cache + ",mode=max,ignore-error=true",
		// The container runs the built image, which carries the cache.
		"--update-remote-user-uid-default off"} {
		if !strings.Contains(up, want) {
			t.Errorf("up missing %q:\n%s", want, up)
		}
	}
	tag, push := r.index("tag img:built "+image), r.index("push "+image)
	if tag < 0 || push < tag {
		t.Errorf("cache push: tag at %d, push at %d", tag, push)
	}
}

func TestProvisionGatewayFailures(t *testing.T) {
	ctx := context.Background()
	spec := envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git", Project: "P1"}
	t.Run("no gateway, no build", func(t *testing.T) {
		a, r := armedAdapter(t)
		g := withGateway(t, a)
		g.ensureErr = errors.New("gateway image failed")
		if _, err := a.Provision(ctx, spec); err == nil || !strings.Contains(err.Error(), "gateway image failed") {
			t.Fatalf("err = %v", err)
		}
		if r.saw("up --workspace-folder") {
			t.Error("a workspace built outside the firewall")
		}
	})
	t.Run("a failed provision closes its egress window too", func(t *testing.T) {
		a, _ := armedAdapter(t, fail("up --workspace-folder", 1, "build broke"))
		g := withGateway(t, a)
		if _, err := a.Provision(ctx, spec); err == nil {
			t.Fatal("a failed build provisioned")
		}
		if len(g.windows) != 2 || g.windows[0] != "open w" || g.windows[1] != "close w" {
			t.Errorf("egress windows = %v, want opened then closed", g.windows)
		}
	})
	t.Run("a window the gateway refuses leaves the policy in force", func(t *testing.T) {
		a, _ := armedAdapter(t, fail("up --workspace-folder", 1, "stop after the window"))
		g := withGateway(t, a)
		g.windowErr = true
		_, err := a.Provision(ctx, spec)
		if err == nil || !strings.Contains(err.Error(), "stop after the window") {
			t.Fatalf("err = %v, want provisioning to go on past a refused window", err)
		}
		log, _ := os.ReadFile(filepath.Join(a.folderFor("w"), "exec.log"))
		if !strings.Contains(string(log), "=== provisioning failed after ") || !strings.Contains(string(log), "stop after the window") {
			t.Errorf("provision log does not end on the failure:\n%s", log)
		}
		if !strings.Contains(string(log), "egress stays on the project policy while provisioning") {
			t.Errorf("provision log does not say the window stayed shut:\n%s", log)
		}
	})
}

// The cache is best-effort at every step: it costs a slower next build and
// never the provision, and it says so in the log.
func TestPushBuildCacheIsBestEffort(t *testing.T) {
	ctx := context.Background()
	const ip, proj = "10.0.0.2", "P1"
	image := egressgw.BuildCacheImageRef(ip, proj)
	cases := []struct {
		name   string
		rules  []rule
		log    string
		noPush bool
	}{
		{"inspect exit", []rule{fail("--format {{.Config.Image}}", 1, "")}, "could not resolve the built image", true},
		{"inspect spawn", []rule{spawnFail("--format {{.Config.Image}}")}, "could not resolve the built image", true},
		{"no image name", []rule{{match: "--format {{.Config.Image}}", resp: response{stdout: "  \n"}}}, "could not resolve the built image", true},
		{"a UID image", []rule{{match: "--format {{.Config.Image}}", resp: response{stdout: "vsc-w-0a1b-uid\n"}}},
			"not saved (the devcontainer sets updateRemoteUserUID", true},
		{"tag exit", []rule{{match: "--format {{.Config.Image}}", resp: response{stdout: "img\n"}}, fail("tag img", 1, "")}, "could not tag img", true},
		{"tag spawn", []rule{{match: "--format {{.Config.Image}}", resp: response{stdout: "img\n"}}, spawnFail("tag img")}, "could not tag img", true},
		{"push exit", []rule{{match: "--format {{.Config.Image}}", resp: response{stdout: "img\n"}}, fail("push "+image, 1, "connection reset")}, "push failed (connection reset)", false},
		{"push spawn", []rule{{match: "--format {{.Config.Image}}", resp: response{stdout: "img\n"}}, spawnFail("push " + image)}, "push failed", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &ruleRunner{rules: c.rules}
			a := newTestAdapter(t, r)
			var log strings.Builder
			devDef(a).pushBuildCache(ctx, envOf(a, "w"), ip, proj, "cid", &log)
			if !strings.Contains(log.String(), c.log) {
				t.Errorf("log = %q, want %q", log.String(), c.log)
			}
			if c.noPush && r.saw("push ") {
				t.Error("pushed after a failed step")
			}
		})
	}
	// Nothing to push to, or nothing to push: no calls at all.
	r := &ruleRunner{}
	a := newTestAdapter(t, r)
	for _, args := range [][3]string{{"", proj, "c"}, {ip, "", "c"}, {ip, proj, ""}} {
		devDef(a).pushBuildCache(ctx, envOf(a, "w"), args[0], args[1], args[2], nil)
	}
	if len(r.snapshot()) != 0 {
		t.Errorf("calls = %v", r.lines())
	}
	// A nil log is fine on the failure path too.
	r = &ruleRunner{rules: []rule{fail("inspect", 1, "")}}
	na := newTestAdapter(t, r)
	devDef(na).pushBuildCache(ctx, envOf(na, "w"), ip, proj, "c", nil)
}

func TestEgressReadsAreScopedToTheRun(t *testing.T) {
	ctx := context.Background()
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	last := time.Now().UTC().Truncate(time.Second)
	g.denials = []policyfile.Denial{{Run: "w", Host: "evil.io", Count: 2, Last: last}, {Run: "other", Host: "theirs.io"}}
	g.audit = []policyfile.AuditRecord{
		{Run: "w", Host: "a.io", DstIP: "1.1.1.1", Port: 443, Proto: "tls", Verdict: "allow", Count: 3, BytesOut: 10, BytesIn: 20, First: last, Last: last},
		{Run: "other", Host: "theirs.io"},
	}
	d := a.EgressDenials(ctx, "w")
	if len(d) != 1 || d[0] != (egressport.EgressDenial{Host: "evil.io", Count: 2, Last: last}) {
		t.Errorf("denials = %+v", d)
	}
	rows := a.EgressAudit(ctx, "w")
	if len(rows) != 1 || rows[0].Host != "a.io" || rows[0].DstIP != "1.1.1.1" || rows[0].Proto != "tls" || rows[0].Verdict != "allow" ||
		rows[0].Count != 3 || rows[0].BytesOut != 10 || rows[0].BytesIn != 20 || !rows[0].First.Equal(last) {
		t.Errorf("audit = %+v (one run must never see another's trail)", rows)
	}
}

func TestEgressRulesEditTheProjectPolicy(t *testing.T) {
	ctx := context.Background()
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	g.policy = policyfile.File{Domains: []string{"github.com"}}
	if err := a.AllowEgress(ctx, "w", "pypi.org"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetEgressRule(ctx, "w", "github.com", false); err != nil {
		t.Fatal(err)
	}
	p, err := a.EgressPolicy(ctx, "w")
	if err != nil || p.Mode != "allow" || len(p.Domains) != 1 || p.Domains[0] != "pypi.org" || p.BlockedDomains[0] != "github.com" {
		t.Errorf("policy = %+v, %v", p, err)
	}
	g.mu.Lock()
	g.srv.Close()
	g.mu.Unlock()
	if _, err := a.EgressPolicy(ctx, "w"); err == nil {
		t.Error("an unreachable gateway read as a policy")
	}
}

func TestEgressWithoutAGateway(t *testing.T) {
	ctx := context.Background()
	a := newTestAdapter(t, &ruleRunner{})
	if a.EgressDenials(ctx, "w") != nil || a.EgressAudit(ctx, "w") != nil {
		t.Error("reads must be empty with the firewall off")
	}
	for name, err := range map[string]error{
		"allow":  a.AllowEgress(ctx, "w", "x.io"),
		"rule":   a.SetEgressRule(ctx, "w", "x.io", true),
		"policy": func() error { _, err := a.EgressPolicy(ctx, "w"); return err }(),
	} {
		if err == nil || !strings.Contains(err.Error(), "egress gateway is off") {
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestBuildCacheFacts(t *testing.T) {
	ctx := context.Background()
	off := newTestAdapter(t, &ruleRunner{})
	if info, err := off.BuildCache(ctx, "P1"); err != nil || info.Available {
		t.Errorf("no gateway = %+v, %v", info, err)
	}
	if err := off.ClearBuildCache(ctx, "P1"); err == nil {
		t.Error("cleared a cache nobody holds")
	}
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	g.bytes = 2048
	if info, err := a.BuildCache(ctx, ""); err != nil || info.Available {
		t.Errorf("no project = %+v, %v", info, err)
	}
	if info, err := a.BuildCache(ctx, "P1"); err != nil || !info.Available || info.Bytes != 2048 {
		t.Errorf("cache = %+v, %v", info, err)
	}
	if err := a.ClearBuildCache(ctx, ""); err == nil {
		t.Error("cleared with no project")
	}
	if err := a.ClearBuildCache(ctx, "P1"); err != nil || g.cleared != 1 {
		t.Errorf("clear = %v, cleared=%d", err, g.cleared)
	}
	// A project that never ran has no gateway yet: nothing cached, no error.
	g.up = false
	if info, err := a.BuildCache(ctx, "P1"); err != nil || info.Available {
		t.Errorf("gateway down = %+v, %v", info, err)
	}
}

func TestDestroyDropsTheRunsEgress(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	if err := a.Destroy(context.Background(), "w"); err != nil {
		t.Fatal(err)
	}
	if len(g.routes) != 1 || g.routes[0] != "-w" || len(g.detached) != 1 {
		t.Errorf("routes = %v, detached = %v", g.routes, g.detached)
	}
	mustNotExist(t, a.folderFor("w"))
}

// A gateway that will not let the run's peer go fails the destroy, keeps the
// run's link (its tunnel address stays reserved) and keeps the run folder, so
// the retry finds the project marker again.
func TestDestroyFailsWhileTheGatewayKeepsThePeer(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	g.detachDown = true
	if err := a.Destroy(context.Background(), "w"); err == nil || !strings.Contains(err.Error(), "detach refused") {
		t.Fatalf("err = %v", err)
	}
	if len(g.detached) != 0 {
		t.Errorf("link deleted while the gateway still holds the peer: %v", g.detached)
	}
	mustExist(t, a.folderFor("w"))
	g.detachDown = false
	if err := a.Destroy(context.Background(), "w"); err != nil {
		t.Fatal(err)
	}
	if len(g.detached) != 1 {
		t.Errorf("detached = %v", g.detached)
	}
	mustNotExist(t, a.folderFor("w"))
}

// A run folder without its project marker still detaches from the gateway:
// the run's link names the project.
func TestDestroyWithoutTheMarkerAsksTheLink(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	g := withGateway(t, a)
	os.Remove(filepath.Join(a.folderFor("w"), "gwproject"))
	g.runProject = "P1"
	if err := a.Destroy(context.Background(), "w"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.routes, []string{"-w"}) || len(g.detached) != 1 {
		t.Errorf("routes = %v, detached = %v", g.routes, g.detached)
	}
}

func TestPruneEgressKeepsTheLive(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	ctx := context.Background()
	live := func(context.Context) (map[envport.EnvID]bool, error) { return map[envport.EnvID]bool{"w": true}, nil }
	if p, err := a.PruneEgress(ctx, "P1", live); err != nil || p != nil {
		t.Errorf("no gateway = %v %v", p, err)
	}
	g := withGateway(t, a)
	g.table = policyfile.Routes{RunSubnets: map[string]string{"w": "10.90.0.2/32", "old": "10.90.0.3/32"}}
	if p, err := a.PruneEgress(ctx, "", live); err != nil || p != nil {
		t.Errorf("no project = %v %v", p, err)
	}
	p, err := a.PruneEgress(ctx, "P1", live)
	if err != nil || !slices.Equal(p, []envport.EnvID{"old"}) || !slices.Equal(g.routes, []string{"-old"}) {
		t.Errorf("pruned %v %v, routes %v", p, err, g.routes)
	}
	boom := errors.New("boom")
	if _, err := a.PruneEgress(ctx, "P1", func(context.Context) (map[envport.EnvID]bool, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Errorf("live failure = %v", err)
	}
}

// A rebuild keeps the checkout: agent commits live there and nothing else has
// them yet. Compose takes the sandbox-reset road, and the promise holds on it
// too.
func TestComposeRebuildKeepsTheCheckout(t *testing.T) {
	a, _ := armedAdapter(t, rule{match: "read-configuration", resp: response{stdout: `{"configuration":{"dockerComposeFile":"c.yml"}}` + "\n"}})
	src := a.srcDir("w")
	if err := os.MkdirAll(filepath.Join(src, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit := filepath.Join(src, "agent-work.txt")
	if err := os.WriteFile(commit, []byte("unpushed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.Rebuild(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"}); err != nil {
		t.Fatal(err)
	}
	mustExist(t, commit)
	if h := hostOf(t, a); len(h.destroys) != 0 {
		t.Errorf("a rebuild destroyed the sandbox (and the checkout with it): %v", h.destroys)
	}
}

// Compose: once prepared, the sandbox is emptied, then the workspace
// provisioned into it — never with the single-container flag.
func TestRebuildComposeResetsThenProvisions(t *testing.T) {
	compose := rule{match: "read-configuration", resp: response{stdout: `{"mergedConfiguration":{"dockerComposeFile":"c.yml"}}` + "\n"}}
	a, r := armedAdapter(t, compose)
	h := hostOf(t, a)
	resetsAtBuild := -1
	r.mu.Lock()
	r.rules = append([]rule{{match: "up --workspace-folder", fn: func([]string, []byte) *response {
		resetsAtBuild = len(h.resets)
		return nil
	}, resp: response{stdout: "#7 CACHED\n#9 CACHED\n" + `{"outcome":"success","containerId":"cid1","remoteUser":"vscode","remoteWorkspaceFolder":"/workspaces/w"}` + "\n"}}}, r.rules...)
	r.mu.Unlock()
	if err := a.Rebuild(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"}); err != nil {
		t.Fatal(err)
	}
	if len(h.resets) != 1 || h.resets[0] != "w" || resetsAtBuild != 1 {
		t.Errorf("resets = %v (%d at the build), want the sandbox reset before the build", h.resets, resetsAtBuild)
	}
	// After prepare: on Kubernetes that is what replaces a pod refusing exec,
	// which the reset (an exec) would otherwise fail on.
	if !slices.Equal(h.steps, []string{"prepare w", "reset w"}) {
		t.Errorf("steps = %v, want the reset after prepare", h.steps)
	}
	if r.saw("--remove-existing-container") {
		t.Error("a compose rebuild used the single-container flag")
	}
}

// Non-compose: the container is recreated in place; the sandbox is not reset.
func TestRebuildNonComposeKeepsTheSandbox(t *testing.T) {
	a, r := armedAdapter(t)
	if err := a.Rebuild(context.Background(), envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git"}); err != nil {
		t.Fatal(err)
	}
	if h := hostOf(t, a); len(h.resets) != 0 {
		t.Errorf("a single-container rebuild reset the sandbox: %v", h.resets)
	}
	if !r.saw("--remove-existing-container") {
		t.Error("a single-container rebuild must recreate the container")
	}
}

func TestRebuildTeardownFailureStopsIt(t *testing.T) {
	a, r := armedAdapter(t,
		rule{match: "read-configuration", resp: response{stdout: `{"configuration":{"dockerComposeFile":"c.yml"}}` + "\n"}})
	hostOf(t, a).resetErr = errors.New("daemon down")
	err := a.Rebuild(context.Background(), envport.EnvSpec{Name: "w"})
	if err == nil || !strings.Contains(err.Error(), "rebuild w: teardown") || !strings.Contains(err.Error(), "daemon down") {
		t.Fatalf("err = %v", err)
	}
	if r.saw("up --workspace-folder") {
		t.Error("rebuilt over a sandbox that would not go")
	}
}

func TestRebuildFallsBackToTheRunName(t *testing.T) {
	a := newTestAdapter(t, &ruleRunner{})
	err := a.Rebuild(context.Background(), envport.EnvSpec{RunID: "01ABCDEFGH"})
	if err == nil || !strings.Contains(err.Error(), ".devcontainer/devcontainer.json") {
		t.Fatalf("err = %v, want the missing definition", err)
	}
	mustExist(t, a.folderFor(WorkspaceName("01ABCDEFGH")))
}
