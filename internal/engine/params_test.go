package engine

// Parameters (FLOWLANG §1) are resolved once, at run creation: the flow's
// defaults, then the configuration's values, then this start's own — and
// recorded on run_created.

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"

	"apothecary/internal/run/runinput"
)

// staticConfigurations is a workshop's configurations by id and its
// defaults by "kind/type" ("ticket/" = tickets of any type): the storage
// plane's Configurations, for every project.
type staticConfigurations struct {
	byID     map[string]Configuration
	defaults map[string]string
}

// harnessConfigID is the configuration the scenario harness sets as the
// default for tickets and runs on nothing: its first flow, as is.
const harnessConfigID = "cfg-default"

func newConfigurations(flowName string) *staticConfigurations {
	return &staticConfigurations{
		byID:     map[string]Configuration{harnessConfigID: {ID: harnessConfigID, Name: "default", FlowName: flowName}},
		defaults: map[string]string{"ticket/": harnessConfigID, "nothing/": harnessConfigID},
	}
}

// set puts c in place.
func (s *staticConfigurations) set(c Configuration) { s.byID[c.ID] = c }

// params sets the default configuration's values.
func (s *staticConfigurations) params(p map[string]string) {
	c := s.byID[harnessConfigID]
	c.Params = maps.Clone(p)
	s.byID[harnessConfigID] = c
}

func (s *staticConfigurations) Configuration(_ context.Context, _, id string) (Configuration, error) {
	c, ok := s.byID[id]
	if !ok {
		return Configuration{}, fmt.Errorf("configuration %s: %w", id, ErrNoConfiguration)
	}
	return c, nil
}

func (s *staticConfigurations) DefaultConfiguration(_ context.Context, _, kind, typ string) (Configuration, bool, error) {
	id, ok := s.defaults[kind+"/"+typ]
	if !ok {
		id, ok = s.defaults[kind+"/"]
	}
	if !ok {
		return Configuration{}, false, nil
	}
	return s.byID[id], true, nil
}

func (s *staticConfigurations) FlowConfigured(_ context.Context, _, flowName string) (bool, error) {
	for _, c := range s.byID {
		if c.FlowName == flowName {
			return true, nil
		}
	}
	return false, nil
}

func (s *staticConfigurations) Defaults(context.Context, string) ([]ConfigurationDefault, error) {
	var out []ConfigurationDefault
	for key, id := range s.defaults {
		kind, typ, _ := strings.Cut(key, "/")
		out = append(out, ConfigurationDefault{Kind: kind, Type: typ, Configuration: s.byID[id]})
	}
	return out, nil
}

const paramFlowDoc = `name: knobs
version: 5
parameters:
  harness: fake
  model: fake/model
  verify: { type: string, default: verify }
  gate: { type: bool, default: true }
  mode: { type: string, default: confirm, enum: [auto, confirm, manual] }
main:
  - { id: test, type: command, run_ref: $verify, on_success: done }
`

func TestParamsResolvedAtCreation(t *testing.T) {
	h := newHarness(t, mustFlow(t, paramFlowDoc))
	h.confs.params(map[string]string{"verify": "check", "gate": "false"})
	h.res.Commands["check"] = "true"
	ctx := context.Background()

	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "knobs"}, "", testProject,
		runinput.Input{Configuration: harnessConfigID, Params: map[string]string{"mode": "manual"}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v := h.view(t, id)
	want := map[string]string{"harness": "fake", "model": "fake/model", "verify": "check", "gate": "false", "mode": "manual",
		"timeout": "30m", "max_turns": "50", "max_cost_usd": "10", "max_total_turns": "300"}
	if len(v.Params) != len(want) {
		t.Errorf("params = %v, want %v", v.Params, want)
	}
	for k, val := range want {
		if v.Params[k] != val {
			t.Errorf("params[%s] = %q, want %q", k, v.Params[k], val)
		}
	}
	if v.StartedBy != "human" {
		t.Errorf("started_by %q", v.StartedBy)
	}
	if v.State != "completed" {
		t.Errorf("state = %s", v.State)
	}
	if c := v.Configuration; c == nil || c.ID != harnessConfigID || c.Name != "default" || !c.Customized || c.Rerun {
		t.Errorf("configuration = %+v, want the default, customized", c)
	}

	// A custom start is the flow's defaults under the request's own: the
	// configuration's values are not its, and none is recorded.
	custom, err := h.e.CreateRun(ctx, runinput.Ticket{Title: "custom"}, "knobs", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(custom)
	if v := h.view(t, custom); v.Params["verify"] != "verify" || v.Params["gate"] != "true" || v.Configuration != nil {
		t.Errorf("custom start params %v, configuration %+v", v.Params, v.Configuration)
	}
}

// A configured value for a parameter the flow no longer declares is dropped
// (a stale configuration must not block runs); a start's own for one, or a
// value outside a parameter's enum, refuses the run.
func TestParamsConfigurationAndOverrideRules(t *testing.T) {
	h := newHarness(t, mustFlow(t, paramFlowDoc))
	h.confs.params(map[string]string{"gone": "x", "mode": "auto"})
	ctx := context.Background()

	id, err := h.e.CreateRun(ctx, runinput.Ticket{Title: "stale"}, "", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v := h.view(t, id)
	if _, ok := v.Params["gone"]; ok || v.Params["mode"] != "auto" {
		t.Errorf("a stale value should be dropped, the rest kept: %v", v.Params)
	}
	if c := v.Configuration; c == nil || c.ID != harnessConfigID || c.Customized {
		t.Errorf("configuration = %+v, want the default as it is", c)
	}
	for _, tc := range []struct {
		params map[string]string
		substr string
	}{
		{map[string]string{"nope": "1"}, `parameter "nope" is not declared`},
		{map[string]string{"mode": "later"}, "takes one of auto | confirm | manual"},
		{map[string]string{"gate": "maybe"}, "takes true or false"},
	} {
		for _, in := range []runinput.Input{{Flow: "knobs", Params: tc.params}, {Configuration: harnessConfigID, Params: tc.params}} {
			if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "bad"}, "", testProject, in); err == nil || !strings.Contains(err.Error(), tc.substr) {
				t.Errorf("params %v (configuration %q): err = %v, want %q", tc.params, in.Configuration, err, tc.substr)
			}
		}
	}
}

// A configured value goes through preflight like a literal: a run_ref the
// project has no command for refuses the run.
func TestConfiguredRunRefIsPreflighted(t *testing.T) {
	h := newHarness(t, mustFlow(t, paramFlowDoc))
	h.confs.params(map[string]string{"verify": "missing"})
	_, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "x"}, "", testProject)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("err = %v, want a preflight refusal naming the configured run_ref", err)
	}
}

// A rerun runs with the original's parameter values, unless the request
// says otherwise.
func TestRerunCarriesParams(t *testing.T) {
	h := newHarness(t, mustFlow(t, paramFlowDoc))
	ctx := context.Background()
	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "carry"}, "knobs", testProject, runinput.Input{Params: map[string]string{"mode": "manual"}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	again, err := h.e.Rerun(ctx, id, runinput.Input{})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(again)
	if v := h.view(t, again); v.Params["mode"] != "manual" {
		t.Errorf("rerun params %v", v.Params)
	}
	steered, err := h.e.Rerun(ctx, id, runinput.Input{Params: map[string]string{"mode": "auto"}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(steered)
	if v := h.view(t, steered); v.Params["mode"] != "auto" {
		t.Errorf("steered rerun params %v", v.Params)
	}
}

const boundAgentDoc = `name: bound
version: 5
parameters:
  harness: fake
  model: fake/model
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
`

// A configured harness lands on every agent stage the way the flow's own
// would, so preflight holds it to the project's harness set — at run
// creation and in the project's preflight alike.
func TestConfiguredHarnessOutsideTheSetIsRefused(t *testing.T) {
	h := newHarness(t, mustFlow(t, boundAgentDoc))
	h.confs.params(map[string]string{"harness": "codex"})
	ctx := context.Background()
	_, err := h.e.CreateRun(ctx, runinput.Ticket{Title: "x"}, "", testProject)
	if err == nil || !strings.Contains(err.Error(), `"codex"`) || !strings.Contains(err.Error(), "harness set") {
		t.Fatalf("err = %v, want a preflight refusal naming the configured harness", err)
	}
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "flow_refs"); s == nil || s.OK || !strings.Contains(s.Error, `"codex"`) {
		t.Errorf("flow_refs step = %+v", s)
	}
	h.confs.params(map[string]string{"harness": "fake"})
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "flow_refs"); s == nil || !s.OK {
		t.Errorf("flow_refs with the set's own kind = %+v", s)
	}
}

// A configured model is checked against what its harness lists, like a
// stage's own pin: before any workspace exists, and in the project's
// preflight.
func TestConfiguredModelIsCheckedAgainstTheHarnessList(t *testing.T) {
	h := newHarness(t, mustFlow(t, boundAgentDoc))
	h.res.Models = func(context.Context, string) ([]string, error) { return []string{"fake/model"}, nil }
	ctx := context.Background()
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "models"); s == nil || !s.OK {
		t.Fatalf("the flow's own model refused: %+v", s)
	}
	h.confs.params(map[string]string{"model": "fake/other"})
	_, err := h.e.CreateRun(ctx, runinput.Ticket{Title: "x"}, "", testProject)
	if err == nil || !strings.Contains(err.Error(), "preflight") || !strings.Contains(err.Error(), "fake/other") {
		t.Fatalf("err = %v, want a preflight refusal naming the configured model", err)
	}
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "models"); s == nil || s.OK || !strings.Contains(s.Error, "fake/other") {
		t.Errorf("models step = %+v", s)
	}
}
