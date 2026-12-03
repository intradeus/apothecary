package envcheck

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/flow"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/project/resolution"
)

const fixtureProject = "p1"

// loopDoc is the configuration's flow; modelsDoc routes a second agent
// stage through a model the workspace agent does not offer.
const loopDoc = `name: loop
version: 5
parameters: { harness: fake, model: fake/model }
agents:
  - { name: builder, prompt: "You build." }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
`

const modelsDoc = `name: models
version: 5
parameters: { harness: fake, model: acme/alpha-1 }
agents:
  - { name: builder, prompt: "You build." }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
  - { id: review, type: agent, harness: $harness, agent: builder, model: acme/alpha-3 }
`

func mustParse(t *testing.T, doc string) *flow.Flow {
	t.Helper()
	f, err := flow.Parse("test.yaml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// flows serves one configuration's flow to the registry, and records the
// configuration asked for; err set is a workshop where none resolves.
type flows struct {
	f     *flow.Flow
	name  string
	err   error
	asked string
}

func (s *flows) ConfiguredFlow(_ context.Context, _, configurationID string) (*flow.Flow, string, error) {
	s.asked = configurationID
	if s.err != nil {
		return nil, "", s.err
	}
	return s.f, s.name, nil
}

// fixture is a project resolution over a fake provisioner, and a registry
// over it.
type fixture struct {
	envp   *fake.EnvProvisioner
	runner *fake.AgentRunner
	res    *resolution.Resolution
	reg    *Registry
	flows  *flows
}

func newFixture(t *testing.T) *fixture {
	h := &fixture{envp: fake.NewEnvProvisioner(), runner: &fake.AgentRunner{}}
	h.res = &resolution.Resolution{
		ProjectID:    fixtureProject,
		ProjectName:  "test",
		RepoRef:      repoport.RepoRef{URL: "https://gitlab.local/g/p.git", DefaultBranch: "main", Locator: "1"},
		AgentsMDPath: "AGENTS.md",
		Commands:     map[string]string{"verify": "make lint && make test"},
		ProviderEnv:  map[string]string{"ANTHROPIC_API_KEY": "sk-test"},
		HarnessKind:  "fake",
		Envp:         h.envp,
		Runner:       h.runner,
	}
	h.flows = &flows{f: mustParse(t, loopDoc), name: "nightly"}
	h.reg = NewRegistry(resolution.StaticResolver{R: h.res}, h.flows, "")
	return h
}

// listingRunner is a runner whose workspace agent lists its models.
type listingRunner struct {
	*fake.AgentRunner
	models []string
}

func (r *listingRunner) AgentModels(context.Context, envport.EnvID) ([]string, error) {
	return r.models, nil
}

// firewallAwareExec scripts a compliant workspace: the egress-deny probe
// (example.com) fails because the gateway blocks it, everything else succeeds.
func firewallAwareExec(failDomains ...string) func(*fake.Env, envport.Command) (envport.ExecResult, error) {
	return func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		if strings.Contains(cmd.Script, "example.com") {
			return envport.ExecResult{ExitCode: 1, Output: "blocked"}, nil
		}
		for _, d := range failDomains {
			if strings.Contains(cmd.Script, d) {
				return envport.ExecResult{ExitCode: 6, Output: "could not resolve host"}, nil
			}
		}
		return envport.ExecResult{ExitCode: 0}, nil
	}
}

func TestRunDerivedCatalog(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	h.res.EgressDomains = []string{"gitlab.local", "openrouter.ai", "*.docker.io"}
	h.res.HarnessBinary = "opencode"

	var steps []CheckStep
	failed := Run(context.Background(), h.res, "envck-test",
		Options{EngineURL: "http://127.0.0.1:9"},
		func(s CheckStep) { steps = append(steps, s) })
	if failed != 0 {
		t.Fatalf("failed = %d, steps = %+v", failed, steps)
	}
	byID := map[string]CheckStep{}
	for _, s := range steps {
		byID[s.ID] = s
	}
	// The catalog is DERIVED: one egress step per resolved domain, the
	// harness binary step, and destroy at the end.
	for _, want := range []string{"provision", "bootstrap",
		"egress_deny", "egress:gitlab.local",
		"egress:openrouter.ai", "harness_binary", "shim", "tunnel",
		"rw_absolute", "rw_relative", "rw_rundir", "checkout_clean", "destroy"} {
		if s, ok := byID[want]; !ok || s.Status != "pass" {
			t.Errorf("step %s = %+v", want, s)
		}
	}
	// A wildcard pattern is not a host: skipped, never curl'ed as a URL.
	if s := byID["egress:*.docker.io"]; s.Status != "skip" {
		t.Errorf("wildcard step = %+v, want skip", s)
	}
	if len(h.envp.Destroyed) != 1 {
		t.Errorf("workspace not destroyed: %v", h.envp.Destroyed)
	}
}

// In deny mode (allow-all + denylist) a generic host is expected reachable, so
// the egress_deny negative is skipped honestly rather than failing.
func TestRunDenyModeSkipsEgressDeny(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	h.res.EgressMode = "deny"
	h.res.EgressDomains = []string{"gitlab.local"}
	h.res.HarnessBinary = "opencode"

	var steps []CheckStep
	failed := Run(context.Background(), h.res, "envck-deny",
		Options{EngineURL: "http://127.0.0.1:9"},
		func(s CheckStep) { steps = append(steps, s) })
	if failed != 0 {
		t.Fatalf("failed = %d, steps = %+v", failed, steps)
	}
	byID := map[string]CheckStep{}
	for _, s := range steps {
		byID[s.ID] = s
	}
	if byID["egress_deny"].Status != "skip" {
		t.Errorf("egress_deny = %+v, want skip in deny mode", byID["egress_deny"])
	}
	if byID["egress:gitlab.local"].Status != "pass" {
		t.Errorf("egress:gitlab.local = %+v, want pass", byID["egress:gitlab.local"])
	}
}

func TestRunNamesInducedFailure(t *testing.T) {
	h := newFixture(t)
	// doesnotexist.invalid is in the allowlist but unreachable — the check
	// must fail on exactly that named step.
	h.envp.ExecFunc = firewallAwareExec("doesnotexist.invalid")
	h.res.EgressDomains = []string{"gitlab.local", "doesnotexist.invalid"}

	var steps []CheckStep
	failed := Run(context.Background(), h.res, "envck-bad",
		Options{}, func(s CheckStep) { steps = append(steps, s) })
	if failed != 1 {
		t.Fatalf("failed = %d", failed)
	}
	found := false
	for _, s := range steps {
		if s.ID == "egress:doesnotexist.invalid" && s.Status == "fail" && strings.Contains(s.Detail, "could not resolve") {
			found = true
		}
	}
	if !found {
		t.Errorf("no named failing step: %+v", steps)
	}
}

func TestRegistry(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	id, err := h.reg.Start(context.Background(), fixtureProject, "", false)
	if err != nil {
		t.Fatal(err)
	}
	deadline := 200
	for ; deadline > 0; deadline-- {
		snap, ok := h.reg.Get(id)
		if !ok {
			t.Fatal("check vanished")
		}
		if snap.Status != "running" {
			if snap.Status != "pass" {
				t.Fatalf("status = %s, steps = %+v", snap.Status, snap.Steps)
			}
			return
		}
		<-time.After(10 * time.Millisecond)
	}
	t.Fatal("envcheck never finished")
}

func waitCheck(t *testing.T, h *fixture, id string, done func(CheckRun) bool) CheckRun {
	t.Helper()
	for i := 0; i < 500; i++ {
		snap, ok := h.reg.Get(id)
		if !ok {
			t.Fatal("check vanished")
		}
		if done(snap) {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	snap, _ := h.reg.Get(id)
	t.Fatalf("check %s never got there: %+v", id, snap)
	return CheckRun{}
}

func hasStep(r CheckRun, id string) bool {
	for _, s := range r.Steps {
		if s.ID == id {
			return true
		}
	}
	return false
}

// Starting a check while one runs supersedes it — no waiting it out — and the
// superseded check still destroys its workspace.
func TestNewCheckSupersedesTheRunningOne(t *testing.T) {
	h := newFixture(t)
	inner := firewallAwareExec()
	release := make(chan struct{})
	var once sync.Once
	h.envp.ExecFunc = func(env *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		blocked := false
		once.Do(func() { blocked = true })
		if blocked {
			<-release // the first check's bootstrap hangs (a setup that never exits)
		}
		return inner(env, cmd)
	}
	first, err := h.reg.Start(context.Background(), fixtureProject, "", false)
	if err != nil {
		t.Fatal(err)
	}
	waitCheck(t, h, first, func(r CheckRun) bool { return hasStep(r, "provision") })

	second, err := h.reg.Start(context.Background(), fixtureProject, "", false)
	if err != nil {
		t.Fatalf("a second check was refused: %v", err)
	}
	if snap, _ := h.reg.Get(first); snap.Status != "cancelled" || snap.FinishedAt == nil {
		t.Fatalf("superseded check = %+v", snap)
	}
	if latest, ok := h.reg.Latest(fixtureProject); !ok || latest.ID != second {
		t.Errorf("latest = %+v, want the new check", latest)
	}
	close(release)
	got := waitCheck(t, h, second, func(r CheckRun) bool { return r.Status != "running" && !r.TearingDown })
	if got.Status != "pass" || !hasStep(got, "destroy") {
		t.Fatalf("new check = %+v", got)
	}
	old := waitCheck(t, h, first, func(r CheckRun) bool { return hasStep(r, "destroy") })
	if old.Status != "cancelled" {
		t.Errorf("superseded check ended %s", old.Status)
	}
	// It stopped at its next step instead of failing every remaining probe.
	for _, s := range old.Steps {
		if strings.HasPrefix(s.ID, "egress:") {
			t.Errorf("superseded check kept probing: %+v", s)
		}
	}
}

func TestCancel(t *testing.T) {
	h := newFixture(t)
	release := make(chan struct{})
	defer close(release)
	h.envp.ExecFunc = func(env *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		<-release
		return envport.ExecResult{}, nil
	}
	id, _ := h.reg.Start(context.Background(), fixtureProject, "", false)
	waitCheck(t, h, id, func(r CheckRun) bool { return hasStep(r, "provision") })
	if !h.reg.Cancel(id) {
		t.Fatal("cancel refused")
	}
	if snap, _ := h.reg.Get(id); snap.Status != "cancelled" {
		t.Fatalf("status = %s", snap.Status)
	}
	if h.reg.Cancel("nope") {
		t.Error("cancelled a check that does not exist")
	}
}

// A provision that fails (or is cancelled mid-build) may leave half a
// workspace under its name: the check removes it by that name.
func TestCleansUpAFailedProvision(t *testing.T) {
	h := newFixture(t)
	h.envp.ProvisionErrs = []error{errors.New("build cancelled")}
	var steps []CheckStep
	failed := Run(context.Background(), h.res, "envck-pf", Options{},
		func(s CheckStep) { steps = append(steps, s) })
	if failed == 0 || len(h.envp.Destroyed) != 1 || !strings.HasPrefix(string(h.envp.Destroyed[0]), "apo-") {
		t.Fatalf("failed=%d destroyed=%v steps=%+v", failed, h.envp.Destroyed, steps)
	}
	if last := steps[len(steps)-1]; last.ID != "destroy" || last.Status != "pass" {
		t.Errorf("last step = %+v", last)
	}
}

func TestAgentModelsStep(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	h.res.Runner = &listingRunner{AgentRunner: h.runner, models: []string{"acme/alpha-3"}}
	var step CheckStep
	Run(context.Background(), h.res, "envck-m",
		Options{Stages: mustParse(t, modelsDoc).Stages},
		func(s CheckStep) {
			if s.ID == "agent_models" {
				step = s
			}
		})
	if step.Status != "fail" || !strings.Contains(step.Detail, "acme/alpha-1") || strings.Contains(step.Detail, `"review"`) {
		t.Fatalf("agent_models = %+v", step)
	}
}

// urlEnvp adds EngineURLProvider to the fake; rwFail makes a path's read-back
// mismatch, to drive the rw round-trip failure.
type urlEnvp struct {
	*fake.EnvProvisioner
	url    string
	rwFail string
}

func (e *urlEnvp) EngineURL(envport.EnvID) string { return e.url }
func (e *urlEnvp) ReadFile(ctx context.Context, id envport.EnvID, path string) ([]byte, error) {
	if e.rwFail != "" && strings.HasSuffix(path, e.rwFail) {
		return []byte("corrupted"), nil
	}
	return e.EnvProvisioner.ReadFile(ctx, id, path)
}

// Keep leaves the workspace for inspection (destroy is skipped, not run), the
// EngineURL comes from the provisioner, and the engine-reachability step names
// that URL.
func TestRunKeepAndEngineURLProvider(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	urlp := &urlEnvp{EnvProvisioner: h.envp, url: "http://engine.svc:8080"}
	h.res.Envp = urlp
	h.res.EgressDomains = []string{"gitlab.local"}
	h.res.HarnessBinary = "opencode"

	var steps []CheckStep
	failed := Run(context.Background(), h.res, "envck-keep", Options{Keep: true, EngineURL: "http://ignored"},
		func(s CheckStep) { steps = append(steps, s) })
	if failed != 0 {
		t.Fatalf("failed = %d: %+v", failed, steps)
	}
	byID := map[string]CheckStep{}
	for _, s := range steps {
		byID[s.ID] = s
	}
	if byID["destroy"].Status != "skip" || !strings.Contains(byID["destroy"].Detail, "kept") {
		t.Errorf("destroy = %+v, want skip", byID["destroy"])
	}
	if len(h.envp.Destroyed) != 0 {
		t.Errorf("Keep must not destroy: %v", h.envp.Destroyed)
	}
	if !strings.Contains(byID["tunnel"].Detail, "http://engine.svc:8080") {
		t.Errorf("tunnel = %+v, want the provider's URL", byID["tunnel"])
	}
}

// Multiple harness binaries each get their own named step; the extra repos are
// cloned too.
func TestRunMultipleBinariesAndExtras(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	h.res.HarnessBinaries = []string{"opencode", "codex"}
	h.res.ExtraRepos = []resolution.ExtraRepo{{Name: "api", URL: "https://gitlab.local/g/api.git", DefaultBranch: "main"}}

	var steps []CheckStep
	failed := Run(context.Background(), h.res, "envck-multi", Options{},
		func(s CheckStep) { steps = append(steps, s) })
	if failed != 0 {
		t.Fatalf("failed = %d: %+v", failed, steps)
	}
	byID := map[string]CheckStep{}
	for _, s := range steps {
		byID[s.ID] = s
	}
	if byID["harness_binary:opencode"].Status != "pass" || byID["harness_binary:codex"].Status != "pass" {
		t.Errorf("per-binary steps missing: %+v", steps)
	}
	// The extra repo was cloned during bootstrap.
	var clonedAPI bool
	for _, c := range h.envp.Execs() {
		if strings.Contains(c.Cmd.Script, "api.git") {
			clonedAPI = true
		}
	}
	if !clonedAPI {
		t.Error("the extra repo was not cloned")
	}
}

// No harness binary declared: the harness_binary step is skipped honestly.
func TestRunNoHarnessBinary(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	var skipped bool
	Run(context.Background(), h.res, "envck-nob", Options{}, func(s CheckStep) {
		if s.ID == "harness_binary" && s.Status == "skip" {
			skipped = true
		}
	})
	if !skipped {
		t.Error("no binary must skip the harness_binary step")
	}
}

// A workspace that reads back different bytes than it wrote fails the
// round-trip check.
func TestRunRoundTripMismatchFails(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	h.res.Envp = &urlEnvp{EnvProvisioner: h.envp, url: "http://e", rwFail: "roundtrip.bin"}
	var step CheckStep
	failed := Run(context.Background(), h.res, "envck-rw", Options{}, func(s CheckStep) {
		if s.ID == "rw_absolute" {
			step = s
		}
	})
	if failed == 0 || step.Status != "fail" || !strings.Contains(step.Detail, "content mismatch") {
		t.Fatalf("rw_absolute = %+v (failed=%d)", step, failed)
	}
}

func TestRegistryLatestAndGetMisses(t *testing.T) {
	h := newFixture(t)
	if _, ok := h.reg.Get("nope"); ok {
		t.Error("Get of an unknown id must miss")
	}
	if _, ok := h.reg.Latest("no-project"); ok {
		t.Error("Latest for a project with no checks must miss")
	}
	h.envp.ExecFunc = firewallAwareExec()
	id, err := h.reg.Start(context.Background(), fixtureProject, "", false)
	if err != nil {
		t.Fatal(err)
	}
	got := waitCheck(t, h, id, func(r CheckRun) bool { return r.Status != "running" && !r.TearingDown })
	if got.Status != "pass" {
		t.Fatalf("status = %s", got.Status)
	}
	latest, ok := h.reg.Latest(fixtureProject)
	if !ok || latest.ID != id {
		t.Errorf("Latest = %+v", latest)
	}
}

func stepOf(r CheckRun, id string) CheckStep {
	for _, s := range r.Steps {
		if s.ID == id {
			return s
		}
	}
	return CheckStep{}
}

// The check probes the configuration it is asked for and names it; its
// model and harness steps run on that flow's stages.
func TestRegistryChecksTheNamedConfiguration(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	id, err := h.reg.Start(context.Background(), fixtureProject, "cfg1", false)
	if err != nil {
		t.Fatal(err)
	}
	got := waitCheck(t, h, id, func(r CheckRun) bool { return r.Status != "running" && !r.TearingDown })
	if h.flows.asked != "cfg1" || got.Configuration != "nightly" {
		t.Errorf("asked %q, configuration %q", h.flows.asked, got.Configuration)
	}
	if s := stepOf(got, "configuration"); s.Status != "pass" || s.Detail != "nightly" {
		t.Errorf("configuration step = %+v", s)
	}
	if s := stepOf(got, "harness_auth"); s.Status == "skip" {
		t.Errorf("harness_auth skipped with a configuration: %+v", s)
	}
}

// A workshop with no configuration to check still probes its environment,
// and says the model and harness steps were skipped and why — not a pass
// that hides it.
func TestRegistryWithoutAConfigurationSaysWhatItSkipped(t *testing.T) {
	h := newFixture(t)
	h.flows.err = errors.New("no default configuration set in the workshop")
	h.envp.ExecFunc = firewallAwareExec()
	id, err := h.reg.Start(context.Background(), fixtureProject, "", false)
	if err != nil {
		t.Fatal(err)
	}
	got := waitCheck(t, h, id, func(r CheckRun) bool { return r.Status != "running" && !r.TearingDown })
	if got.Configuration != "" {
		t.Errorf("configuration = %q", got.Configuration)
	}
	if s := stepOf(got, "configuration"); s.Status != "skip" || !strings.Contains(s.Detail, "no default configuration") || !strings.Contains(s.Detail, "skipped") {
		t.Errorf("configuration step = %+v", s)
	}
	for _, id := range []string{"agent_models", "harness_auth"} {
		if s := stepOf(got, id); s.Status != "skip" || !strings.Contains(s.Detail, "no default configuration") {
			t.Errorf("%s = %+v", id, s)
		}
	}
	if !hasStep(got, "provision") {
		t.Errorf("the environment was not probed: %+v", got.Steps)
	}
}

// A project the resolver cannot resolve fails Start.
func TestRegistryStartUnresolvable(t *testing.T) {
	reg := NewRegistry(resolution.StaticResolver{}, &flows{f: mustParse(t, loopDoc), name: "nightly"}, "")
	if _, err := reg.Start(context.Background(), "nope", "", false); err == nil {
		t.Fatal("Start of an unresolvable project must fail")
	}
}

// The runtime the project was given is the one the check provisions under;
// one that cannot be honoured fails the check before anything is built.
func TestRunChecksTheSandboxRuntime(t *testing.T) {
	h := newFixture(t)
	h.envp.ExecFunc = firewallAwareExec()
	h.res.WorkspaceRuntime = envport.RuntimeSysbox
	h.res.WorkspaceDefinition = envport.DefinitionCustom
	h.res.WorkspaceCustom = envport.CustomWorkspace{OnSandboxStart: "true"}
	var steps []CheckStep
	Run(context.Background(), h.res, "envck-rt", Options{EngineURL: "http://127.0.0.1:9", Keep: true},
		func(s CheckStep) { steps = append(steps, s) })
	if len(steps) == 0 || steps[0].ID != "runtime" || steps[0].Status != "pass" || steps[0].Detail != "sysbox" {
		t.Fatalf("first step = %+v", steps)
	}
	var env envport.EnvID
	for _, s := range steps {
		if s.ID == "provision" {
			env = envport.EnvID(s.Detail)
		}
	}
	if e := h.envp.Env(env); e == nil || e.Spec.Runtime != envport.RuntimeSysbox ||
		e.Spec.Definition != envport.DefinitionCustom || e.Spec.Custom.OnSandboxStart != "true" {
		t.Errorf("provisioned %q under %+v", env, e)
	}

	h = newFixture(t)
	h.res.WorkspaceRuntimeErr = errors.New("sandbox runtime privileged is not approved")
	steps = nil
	failed := Run(context.Background(), h.res, "envck-rt2", Options{EngineURL: "http://127.0.0.1:9"},
		func(s CheckStep) { steps = append(steps, s) })
	if failed != 1 || len(steps) != 1 || steps[0].Status != "fail" || !strings.Contains(steps[0].Detail, "not approved") {
		t.Errorf("failed = %d, steps = %+v", failed, steps)
	}
}
