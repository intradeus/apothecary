package engine

// What a start runs (CreateRunWith): a configuration, a flow by hand, or the
// workshop's default for what it is on — and what a rerun, a retry and the
// workshop's preflight make of them.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/flow"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// manualConfig is a second configuration of the knobs flow (paramFlowDoc).
var manualConfig = Configuration{ID: "cfg-manual", Name: "manual", FlowName: "knobs",
	Params: map[string]string{"mode": "manual", "gate": "false"}}

func configHarness(t *testing.T, flows ...*flow.Flow) *harness {
	t.Helper()
	h := newHarness(t, append([]*flow.Flow{mustFlow(t, paramFlowDoc)}, flows...)...)
	h.confs.set(manualConfig)
	h.settings.L.MaxEnvironments = Unlimited // every start keeps its workspace
	return h
}

// started is the view of the run a start made, once it has finished.
func started(t *testing.T, h *harness, flowName string, in runinput.Input) run.View {
	t.Helper()
	id, err := h.e.CreateRunWith(context.Background(), runinput.Ticket{Title: "T"}, flowName, testProject, in)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	return h.view(t, id)
}

func recorded(v run.View, id, name string, customized, rerun bool) bool {
	c := v.Configuration
	return c != nil && c.ID == id && c.Name == name && c.Customized == customized && c.Rerun == rerun
}

func TestStartTable(t *testing.T) {
	h := configHarness(t)
	ctx := context.Background()

	if v := started(t, h, "", runinput.Input{}); !recorded(v, harnessConfigID, "default", false, false) || v.Params["mode"] != "confirm" {
		t.Errorf("nothing named: configuration %+v, params %v", v.Configuration, v.Params)
	}
	if v := started(t, h, "", runinput.Input{Params: map[string]string{"mode": "auto"}}); !recorded(v, harnessConfigID, "default", true, false) || v.Params["mode"] != "auto" {
		t.Errorf("params only: configuration %+v, params %v", v.Configuration, v.Params)
	}
	if v := started(t, h, "", runinput.Input{Configuration: "cfg-manual"}); !recorded(v, "cfg-manual", "manual", false, false) ||
		v.Params["mode"] != "manual" || v.Params["gate"] != "false" {
		t.Errorf("configuration: configuration %+v, params %v", v.Configuration, v.Params)
	}
	if v := started(t, h, "", runinput.Input{Configuration: "cfg-manual", Params: map[string]string{"mode": "auto"}}); !recorded(v, "cfg-manual", "manual", true, false) ||
		v.Params["mode"] != "auto" || v.Params["gate"] != "false" {
		t.Errorf("configuration + params: configuration %+v, params %v", v.Configuration, v.Params)
	}
	for _, in := range []runinput.Input{{}, {Flow: "knobs"}} {
		name := "knobs"
		if in.Flow != "" {
			name = ""
		}
		if v := started(t, h, name, in); v.Configuration != nil || v.FlowName != "knobs" || v.Params["mode"] != "confirm" {
			t.Errorf("custom start: configuration %+v, params %v", v.Configuration, v.Params)
		}
	}
	// The configuration as it is now: its name at the start is recorded.
	renamed := manualConfig
	renamed.Name = "manual, renamed"
	h.confs.set(renamed)
	if v := started(t, h, "", runinput.Input{Configuration: "cfg-manual"}); !recorded(v, "cfg-manual", "manual, renamed", false, false) {
		t.Errorf("renamed: configuration %+v", v.Configuration)
	}

	n := len(runIDs(t, h))
	if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "knobs", testProject, runinput.Input{Configuration: "cfg-manual"}); !errors.Is(err, ErrConfigurationAndFlow) {
		t.Errorf("configuration and flow: err = %v", err)
	}
	if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "", testProject, runinput.Input{Configuration: "cfg-manual", Flow: "knobs"}); !errors.Is(err, ErrConfigurationAndFlow) {
		t.Errorf("configuration and in.Flow: err = %v", err)
	}
	if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "", testProject, runinput.Input{Configuration: "ghost"}); !errors.Is(err, ErrNoConfiguration) {
		t.Errorf("unknown configuration: err = %v", err)
	}
	if got := len(runIDs(t, h)); got != n {
		t.Errorf("a refused start reached the log: %d runs, want %d", got, n)
	}
}

func runIDs(t *testing.T, h *harness) []string {
	t.Helper()
	ids, err := h.store.RunIDs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// A start naming nothing gets the default for the kind and type of item it
// is on: a ticket's type's own, else its kind's for any type; a ticket with
// no change type is a feature. None set refuses the start naming both.
func TestDefaultConfigurationLookup(t *testing.T) {
	h := configHarness(t)
	ctx := context.Background()
	for _, id := range []string{"cfg-fix", "cfg-any", "cfg-feat"} {
		h.confs.set(Configuration{ID: id, Name: id, FlowName: "knobs"})
	}
	h.confs.defaults = map[string]string{"ticket/fix": "cfg-fix", "ticket/": "cfg-any"}
	start := func(tk runinput.Ticket, in runinput.Input) (run.View, error) {
		id, err := h.e.CreateRunWith(ctx, tk, "", testProject, in)
		if err != nil {
			return run.View{}, err
		}
		h.e.Wait(id)
		return h.view(t, id), nil
	}
	for _, c := range []struct {
		ticket runinput.Ticket
		want   string
	}{
		{runinput.Ticket{TicketID: "tk-fix", Title: "a fix", ChangeType: "fix"}, "cfg-fix"},
		{runinput.Ticket{TicketID: "tk-refactor", Title: "a refactor", ChangeType: "refactor"}, "cfg-any"},
		{runinput.Ticket{TicketID: "tk-none", Title: "no type"}, "cfg-any"},
	} {
		v, err := start(c.ticket, runinput.Input{})
		if err != nil || v.Configuration == nil || v.Configuration.ID != c.want {
			t.Errorf("%s: configuration %+v, err %v; want %s", c.ticket.Title, v.Configuration, err, c.want)
		}
	}
	h.confs.defaults["ticket/feat"] = "cfg-feat"
	if v, err := start(runinput.Ticket{TicketID: "tk-feat", Title: "no type"}, runinput.Input{}); err != nil || v.Configuration == nil || v.Configuration.ID != "cfg-feat" {
		t.Errorf("a ticket with no change type is a feature: %+v, %v", v.Configuration, err)
	}

	if _, err := start(runinput.Ticket{Title: "bare"}, runinput.Input{}); !errors.Is(err, ErrNoDefault) || !strings.Contains(err.Error(), "runs on nothing") {
		t.Errorf("nothing: err = %v", err)
	}
	mr := runinput.Input{MR: &runinput.MR{IID: 7}}
	if _, err := start(runinput.Ticket{Title: "mr"}, mr); !errors.Is(err, ErrNoDefault) || !strings.Contains(err.Error(), "merge requests") {
		t.Errorf("merge request: err = %v", err)
	}
	// A merge request's default is the merge request kind's; one whose flow
	// is gone is refused naming the configuration.
	h.confs.set(Configuration{ID: "cfg-mr", Name: "mr", FlowName: "reviews"})
	h.confs.defaults["merge_request/"] = "cfg-mr"
	if _, err := start(runinput.Ticket{Title: "mr"}, mr); err == nil || !strings.Contains(err.Error(), `configuration "mr": flow "reviews"`) {
		t.Errorf("merge request with a default: err = %v, want its configuration and flow named", err)
	}
	h.confs.defaults = map[string]string{}
	_, err := start(runinput.Ticket{TicketID: "tk-fix2", Title: "a fix", ChangeType: "fix"}, runinput.Input{})
	if !errors.Is(err, ErrNoDefault) || !strings.Contains(err.Error(), "tickets of type fix") {
		t.Errorf("none set: err = %v, want the kind and type named", err)
	}

	// No configurations at all: a start must name its flow.
	bare := newHarnessWith(t, func(_ *harness, d *Deps) { d.Configurations = nil }, mustFlow(t, loopFlowDoc))
	if _, err := bare.e.CreateRun(ctx, runinput.Ticket{Title: "T"}, "", testProject); !errors.Is(err, ErrNoDefault) {
		t.Errorf("no configurations: err = %v", err)
	}
}

// A rerun naming nothing runs as the original ran and records its
// configuration as a rerun of it; naming a configuration runs it as it is
// now; a custom rerun of the same flow keeps the record, customized, and of
// another flow records none.
func TestRerunTable(t *testing.T) {
	h := configHarness(t, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	orig := started(t, h, "", runinput.Input{Configuration: "cfg-manual"})
	rerun := func(in runinput.Input) run.View {
		t.Helper()
		id, err := h.e.Rerun(ctx, orig.RunID, in)
		if err != nil {
			t.Fatal(err)
		}
		h.e.Wait(id)
		return h.view(t, id)
	}
	changed := manualConfig
	changed.Params = map[string]string{"mode": "auto"}
	h.confs.set(changed)

	if v := rerun(runinput.Input{}); !recorded(v, "cfg-manual", "manual", false, true) || v.Params["mode"] != "manual" || v.Params["gate"] != "false" {
		t.Errorf("as it ran: configuration %+v, params %v", v.Configuration, v.Params)
	}
	if v := rerun(runinput.Input{Configuration: "cfg-manual"}); !recorded(v, "cfg-manual", "manual", false, false) || v.Params["mode"] != "auto" || v.Params["gate"] != "true" {
		t.Errorf("the configuration now: configuration %+v, params %v", v.Configuration, v.Params)
	}
	if v := rerun(runinput.Input{Params: map[string]string{"mode": "confirm"}}); !recorded(v, "cfg-manual", "manual", true, true) || v.Params["mode"] != "confirm" || v.Params["gate"] != "false" {
		t.Errorf("customized: configuration %+v, params %v", v.Configuration, v.Params)
	}
	if v := rerun(runinput.Input{Flow: "loop"}); v.Configuration != nil || v.FlowName != "loop" {
		t.Errorf("another flow: configuration %+v", v.Configuration)
	}
	if _, err := h.e.Rerun(ctx, orig.RunID, runinput.Input{Configuration: "cfg-manual", Flow: "knobs"}); !errors.Is(err, ErrConfigurationAndFlow) {
		t.Errorf("both: err = %v", err)
	}
	custom := started(t, h, "knobs", runinput.Input{})
	id, err := h.e.Rerun(ctx, custom.RunID, runinput.Input{})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	if v := h.view(t, id); v.Configuration != nil {
		t.Errorf("a custom run's rerun: configuration %+v", v.Configuration)
	}
}

const secretFlowDoc = `name: secretive
version: 5
parameters: { harness: fake, model: fake/model }
mcp_servers:
  - name: db
    command: [dbmcp, --ro]
    env: { DSN: "pg://u:${secrets.db_pass}@db/app" }
agents:
  - { name: querier, prompt: Query., mcp: [db] }
main:
  - { id: query, type: agent, harness: $harness, model: $model, agent: querier }
`

func withDBSecret(h *harness, d *Deps) {
	h.res.Secrets = map[string]string{"db_pass": "s3cret"}
	d.ProjectSecrets = secretMap{"db_pass": "s3cret"}
}

// A person runs a flow that reads the workshop's secrets by hand only when
// they hold the secrets permission, or a configuration of the workshop names
// it; automations (no starter) start configurations and are not asked.
func TestSecretsRule(t *testing.T) {
	h := newHarnessWith(t, withDBSecret, mustFlow(t, loopFlowDoc), mustFlow(t, secretFlowDoc))
	ctx := context.Background()
	start := func(in runinput.Input) (string, error) {
		id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "secretive", testProject, in)
		if err == nil {
			h.e.Wait(id)
		}
		return id, err
	}
	_, err := start(runinput.Input{Starter: "dev"})
	if !errors.Is(err, ErrSecretsNotAllowed) || !strings.Contains(err.Error(), `"db_pass"`) || !strings.Contains(err.Error(), "configuration") {
		t.Fatalf("by hand without the permission: err = %v", err)
	}
	if _, err := start(runinput.Input{Starter: "dev", MaySecrets: true}); err != nil {
		t.Errorf("with the permission: %v", err)
	}
	if _, err := start(runinput.Input{}); err != nil {
		t.Errorf("no starter: %v", err)
	}
	// A flow that reads none is anyone's to run.
	if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "loop", testProject, runinput.Input{Starter: "dev"}); err != nil {
		t.Errorf("a flow reading no secret: %v", err)
	}

	// Once a configuration names it, anyone may: its configuration, or by
	// hand.
	h.confs.set(Configuration{ID: "cfg-secret", Name: "secret", FlowName: "secretive"})
	if _, err := start(runinput.Input{Starter: "dev"}); err != nil {
		t.Errorf("configured, by hand: %v", err)
	}
	ran, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "", testProject, runinput.Input{Starter: "dev", Configuration: "cfg-secret"})
	if err != nil {
		t.Fatalf("configured, its configuration: %v", err)
	}
	h.e.Wait(ran)

	// A rerun keeps the rule: once no configuration names the flow, a person
	// without the permission cannot rerun it.
	delete(h.confs.byID, "cfg-secret")
	if _, err := h.e.Rerun(ctx, ran, runinput.Input{Starter: "dev"}); !errors.Is(err, ErrSecretsNotAllowed) {
		t.Errorf("rerun without the permission: err = %v", err)
	}
	if _, err := h.e.Rerun(ctx, ran, runinput.Input{Starter: "dev", MaySecrets: true}); err != nil {
		t.Errorf("rerun with the permission: %v", err)
	}
}

// A retry re-pins to the current document — unless it now reads a secret
// the pinned one did not, and the person retrying may not (nor does a
// configuration name the flow): then it keeps its pin.
func TestRetryKeepsThePinOnANewSecret(t *testing.T) {
	const plain = `name: secretive
version: 5
parameters: { harness: fake, model: fake/model }
main:
  - { id: query, type: agent, harness: $harness, model: $model, agent: builder, on_fail: { to: abort } }
`
	h := newHarnessWith(t, withDBSecret, mustFlow(t, loopFlowDoc), mustFlow(t, plain))
	ctx := context.Background()
	h.runner.RunFunc = func(context.Context, fake.RunCall) (agentport.AgentResult, error) {
		return agentport.AgentResult{}, errors.New("provider down")
	}
	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "secretive", testProject, runinput.Input{Starter: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	edited := mustFlow(t, secretFlowDoc)
	h.flows["secretive"] = edited

	retried := func(maySecrets bool) string {
		t.Helper()
		if err := h.e.RetryRun(ctx, id, maySecrets); err != nil {
			t.Fatal(err)
		}
		h.e.Wait(id)
		var last *event.RunRetried
		for _, ev := range h.events(t, id) {
			if rr, ok := ev.Payload.(*event.RunRetried); ok {
				last = rr
			}
		}
		if last == nil {
			t.Fatal("no run_retried")
		}
		return last.FlowHash
	}
	if got := retried(false); got != "" {
		t.Errorf("without the permission the retry re-pinned to %q; want the pin kept", got)
	}
	if got := retried(true); got != edited.Hash {
		t.Errorf("with the permission the retry pinned %q, want the current %q", got, edited.Hash)
	}
}

// The workshop's preflight checks its own steps once, then each
// configuration a default names (once each), or the one named, with a step
// per default it is (failed where its flow no longer starts on the kind);
// with no default it says the flow steps were skipped.
func TestPreflightPerConfiguration(t *testing.T) {
	h := configHarness(t, mustFlow(t, "name: rev\nversion: 5\noperates_on: merge_request\nparameters: { harness: fake, model: fake/model }\n"+
		"main:\n  - { id: look, type: command, run: \"true\", on_success: done }\n"))
	h.confs.set(Configuration{ID: "cfg-rev", Name: "review", FlowName: "rev"})
	ctx := context.Background()
	flowSteps := func(steps []PreflightStep) []string {
		var out []string
		for _, s := range steps {
			if s.ID == "flow" {
				out = append(out, s.Configuration)
			}
		}
		return out
	}

	h.confs.defaults = map[string]string{}
	steps := h.e.PreflightProject(ctx, testProject, "")
	last := steps[len(steps)-1]
	if last.ID != "flow" || !last.Skipped || last.OK || !strings.Contains(last.Error, "no default configuration") {
		t.Errorf("none set: last step = %+v", last)
	}
	if stepNamed(steps, "definition") == nil {
		t.Errorf("none set: the workshop's own steps still run: %+v", steps)
	}

	h.confs.defaults = map[string]string{"ticket/": harnessConfigID}
	steps = h.e.PreflightProject(ctx, testProject, "")
	if got := flowSteps(steps); len(got) != 1 || got[0] != "default" {
		t.Errorf("one: flow steps for %v", got)
	}
	for _, id := range []string{"parameters", "flow_refs"} {
		if s := stepNamed(steps, id); s == nil || !s.OK || s.Configuration != "default" {
			t.Errorf("one: %s = %+v", id, s)
		}
	}

	h.confs.defaults = map[string]string{"ticket/": harnessConfigID, "ticket/fix": "cfg-manual", "nothing/": harnessConfigID}
	steps = h.e.PreflightProject(ctx, testProject, "")
	if got := flowSteps(steps); len(got) != 2 || got[0] != "default" || got[1] != "manual" {
		t.Errorf("several: flow steps for %v, want default then manual, once each", got)
	}
	if strings.Count(stepIDs(steps), "definition") != 1 {
		t.Errorf("several: the workshop's own steps once: %s", stepIDs(steps))
	}
	if s := stepNamed(steps, "default:ticket/fix"); s == nil || !s.OK || s.Configuration != "manual" {
		t.Errorf("several: a default its flow fits = %+v", s)
	}

	// The fixes' default whose flow now starts on merge requests: a start
	// skips it for the any-ticket default; the check names it, failed.
	h.confs.defaults = map[string]string{"ticket/": harnessConfigID, "ticket/fix": "cfg-rev"}
	steps = h.e.PreflightProject(ctx, testProject, "")
	if got := flowSteps(steps); len(got) != 2 || got[0] != "default" || got[1] != "review" {
		t.Errorf("drifted: flow steps for %v, want default then review", got)
	}
	if s := stepNamed(steps, "default:ticket/fix"); s == nil || s.OK || s.Configuration != "review" ||
		!strings.Contains(s.Error, `the default for runs on tickets of type fix is skipped: its flow "rev" starts its runs on merge_request`) {
		t.Errorf("drifted: default step = %+v", s)
	}
	if s := stepNamed(steps, "default:ticket/"); s == nil || !s.OK || s.Configuration != "default" {
		t.Errorf("drifted: the any-ticket default = %+v", s)
	}

	if got := flowSteps(h.e.PreflightProject(ctx, testProject, "cfg-manual")); len(got) != 1 || got[0] != "manual" {
		t.Errorf("named: flow steps for %v", got)
	}
	steps = h.e.PreflightProject(ctx, testProject, "ghost")
	if s := stepNamed(steps, "flow"); s == nil || s.OK || !strings.Contains(s.Error, "no such configuration") {
		t.Errorf("unknown: flow step = %+v", s)
	}
}

func stepIDs(steps []PreflightStep) string {
	ids := make([]string, len(steps))
	for i, s := range steps {
		ids[i] = s.ID
	}
	return strings.Join(ids, ",")
}

// The environment check's flow: a configuration's, resolved with its
// values; "" the ticket default, else the first; none is ErrNoDefault.
func TestConfiguredFlow(t *testing.T) {
	h := configHarness(t)
	ctx := context.Background()
	fl, name, err := h.e.ConfiguredFlow(ctx, testProject, "cfg-manual")
	if err != nil || name != "manual" || fl.Param("mode") == nil {
		t.Fatalf("named: %v, %q, %v", fl, name, err)
	}
	if _, name, err := h.e.ConfiguredFlow(ctx, testProject, ""); err != nil || name != "default" {
		t.Errorf("default: %q, %v", name, err)
	}
	h.confs.defaults = map[string]string{"nothing/": "cfg-manual"}
	if _, name, err := h.e.ConfiguredFlow(ctx, testProject, ""); err != nil || name != "manual" {
		t.Errorf("first default: %q, %v", name, err)
	}
	h.confs.defaults = map[string]string{}
	if _, _, err := h.e.ConfiguredFlow(ctx, testProject, ""); !errors.Is(err, ErrNoDefault) {
		t.Errorf("none: err = %v", err)
	}
	if _, _, err := h.e.ConfiguredFlow(ctx, testProject, "ghost"); !errors.Is(err, ErrNoConfiguration) {
		t.Errorf("unknown: err = %v", err)
	}
}

// A start on a configuration that broke since its save names it: two
// configurations of one flow lose the workshop's command they both run.
func TestBrokenConfigurationIsNamedAtItsStart(t *testing.T) {
	h := configHarness(t)
	ctx := context.Background()
	delete(h.res.Commands, "verify")
	for _, c := range []struct {
		in   runinput.Input
		name string
	}{
		{runinput.Input{}, "default"},
		{runinput.Input{Configuration: "cfg-manual"}, "manual"},
		{runinput.Input{Configuration: "cfg-manual", Params: map[string]string{"mode": "auto"}}, "manual"},
	} {
		_, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "", testProject, c.in)
		want := `configuration "` + c.name + `": preflight: stage "test": run_ref "verify" not found`
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%+v: err = %v, want it to start %q", c.in, err, want)
			continue
		}
		if inner := errors.Unwrap(err); inner == nil || !strings.HasPrefix(inner.Error(), "preflight: ") {
			t.Errorf("%+v: the cause is not kept: %v", c.in, inner)
		}
	}
	// A custom start of the same flow names no configuration.
	if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "knobs", testProject, runinput.Input{}); err == nil ||
		!strings.HasPrefix(err.Error(), "preflight: ") {
		t.Errorf("custom start: err = %v", err)
	}
}
