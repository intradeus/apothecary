package confstore

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// flowDoc is a flow named name on the opencode harness the test workshops
// have, with body as everything after its parameters.
func flowDoc(name, params, body string) string {
	return fmt.Sprintf("name: %s\nversion: 5\nparameters: { %s }\n%s", name, params, body)
}

const (
	agentBody = "agents:\n  - { name: b, prompt: do b }\nmain:\n  - { id: build, type: agent, agent: b, harness: $harness, model: $model }\n"
	// Each names one thing the workshop's stored side must hold.
	runRefBody  = "main:\n  - { id: check, type: command, run_ref: test }\n"
	harnessBody = "agents:\n  - { name: b, prompt: do b }\nmain:\n  - { id: build, type: agent, agent: b, harness: codex, model: $model }\n"
	secretBody  = "mcp_servers:\n  - { name: m, command: [a], env: { A: '${secrets.token}' } }\nagents:\n  - { name: b, prompt: do b, mcp: [m] }\nmain:\n  - { id: build, type: agent, agent: b, harness: $harness, model: $model }\n"
	serviceBody = "main:\n  - { id: s, type: service, service: web }\n"
	onMRBody    = "operates_on: merge_request\n" + agentBody
)

// confWorkshop is a workshop of o1 with its flows saved: v1 (a ticket flow
// with every parameter defaulted), needs-model (no default for the model),
// and one flow for each stored-side reference. Skillsets "s-mine" is o1's,
// "s-theirs" o2's; any other id does not exist.
func confWorkshop(t *testing.T) (*Service, *Mem, Project) {
	t.Helper()
	svc, mem := newSvc(t)
	ctx := context.Background()
	p := seedOwnedProject(t, svc, "o1", "a")
	for name, doc := range map[string]string{
		"v1":          flowDoc("v1", "harness: opencode, model: fake/model", agentBody),
		"needs-model": flowDoc("needs-model", "harness: opencode", agentBody),
		"runs-tests":  flowDoc("runs-tests", "harness: opencode, model: fake/model", runRefBody),
		"on-codex":    flowDoc("on-codex", "harness: opencode, model: fake/model", harnessBody),
		"reads-token": flowDoc("reads-token", "harness: opencode, model: fake/model", secretBody),
		"uses-web":    flowDoc("uses-web", "harness: opencode, model: fake/model", serviceBody),
		"rev":         flowDoc("rev", "harness: opencode, model: fake/model", onMRBody),
	} {
		if _, err := svc.SaveFlow(ctx, "o1", name, doc, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	svc.Skillsets = func(_ context.Context, id string) (string, string, error) {
		switch id {
		case "s-mine":
			return "o1", "mine", nil
		case "s-theirs":
			return "o2", "theirs", nil
		}
		return "", "", notFound("skillset", id)
	}
	return svc, mem, p
}

// A configuration is saved only when what is stored says a start of it can
// run: the flow resolves in the owner's library and parses, its values
// parse, nothing is left unbound, the workshop holds what the flow names,
// and every skillset is the owner's.
func TestConfigurationSaveIsRefused(t *testing.T) {
	ctx := context.Background()
	svc, mem, p := confWorkshop(t)
	if err := mem.UpsertFlow(ctx, FlowRow{UserID: "o1", Name: "broken", YAML: "name: [", Hash: "h-broken"}); err != nil {
		t.Fatal(err)
	}
	// Someone else's flow is not in this workshop's reach.
	if _, err := svc.SaveFlow(ctx, "o2", "elsewhere", flowDoc("elsewhere", "harness: opencode, model: fake/model", agentBody), nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		c    Configuration
		want string
	}{
		{"no name", Configuration{Name: " ", FlowName: "v1"}, "needs a name"},
		{"a description of two lines", Configuration{Name: "c", Description: "one\ntwo", FlowName: "v1"}, "the description is one line"},
		{"no flow", Configuration{Name: "c"}, `configuration "c" needs a flow`},
		{"a missing flow", Configuration{Name: "c", FlowName: "no-such"}, `flow "no-such" not found`},
		{"another person's flow", Configuration{Name: "c", FlowName: "elsewhere"}, `flow "elsewhere" not found`},
		{"a flow that does not parse", Configuration{Name: "c", FlowName: "broken"}, `flow "broken" does not parse`},
		{"a bad value", Configuration{Name: "c", FlowName: "v1", Params: map[string]string{"model": "nope"}}, "provider/model"},
		{"an undeclared parameter", Configuration{Name: "c", FlowName: "v1", Params: map[string]string{"nope": "1"}}, `parameter "nope" is not declared by flow "v1"`},
		{"an unbound parameter", Configuration{Name: "c", FlowName: "needs-model"}, `"model" has no value (read by build)`},
		{"an unknown run_ref", Configuration{Name: "c", FlowName: "runs-tests"}, `run_ref "test" not found in project.commands`},
		{"an unknown harness kind", Configuration{Name: "c", FlowName: "on-codex"}, `pins harness "codex"`},
		{"an unknown secret", Configuration{Name: "c", FlowName: "reads-token"}, `reads project secret "token"`},
		{"an unknown service", Configuration{Name: "c", FlowName: "uses-web"}, `service "web" is not one of the project's services`},
		{"a skillset that is not the owner's", Configuration{Name: "c", FlowName: "v1", Skillsets: []string{"s-theirs"}}, "skillset theirs is not the workshop owner's"},
		{"a skillset that does not exist", Configuration{Name: "c", FlowName: "v1", Skillsets: []string{"s-gone"}}, "skillset s-gone does not exist"},
	} {
		c := tc.c
		c.ProjectID = p.ID
		_, err := svc.CreateConfiguration(ctx, c)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrInvalid with %q", tc.name, err, tc.want)
		}
	}
	if _, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: "gone", Name: "c", FlowName: "v1"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("no workshop = %v", err)
	}
	if got, err := svc.ListConfigurations(ctx, p.ID); err != nil || len(got) != 0 {
		t.Errorf("a refusal saved something: %+v, %v", got, err)
	}
}

// What the refusals ask for, given, makes the save go through.
func TestConfigurationSaveTakesWhatTheFlowNeeds(t *testing.T) {
	ctx := context.Background()
	svc, _, p := confWorkshop(t)
	p.Commands = map[string]string{"test": "make test"}
	p.Workspace.Services = []ServiceConfig{{Name: "web", Start: "run"}}
	if _, err := svc.UpdateProject(ctx, p.ID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetProjectSecret(ctx, p.ID, "token", "v"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Configuration{
		{Name: "model", FlowName: "needs-model", Params: map[string]string{"model": "fake/other"}},
		{Name: "tests", FlowName: "runs-tests"},
		{Name: "token", FlowName: "reads-token"},
		{Name: "web", FlowName: "uses-web"},
		{Name: "builtin", FlowName: "workspace-only"},
	} {
		c.ProjectID = p.ID
		if _, err := svc.CreateConfiguration(ctx, c); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}

	// A save is trimmed: blank values and repeated skillsets go.
	v, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: " fixes ", Description: " small ones ", FlowName: " v1 ",
		Params: map[string]string{" model ": " fake/other ", "harness": " "}, Skillsets: []string{"s-mine", " s-mine ", ""}})
	if err != nil {
		t.Fatal(err)
	}
	if v.ID == "" || v.Name != "fixes" || v.Description != "small ones" || v.FlowName != "v1" || v.CreatedAt.IsZero() ||
		!reflect.DeepEqual(v.Params, map[string]string{"model": "fake/other"}) || !slices.Equal(v.Skillsets, []string{"s-mine"}) {
		t.Errorf("saved = %+v", v)
	}
	if v.OperatesOn != "ticket" || v.FlowBuiltin || !slices.Equal(v.SkillsetNames, []string{"mine"}) || len(v.Secrets) != 0 || v.Problem != "" {
		t.Errorf("view = %+v", v)
	}
	if _, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "fixes", FlowName: "v1"}); !errors.Is(err, ErrConflict) {
		t.Errorf("a second of the name = %v, want ErrConflict", err)
	}
	token, err := svc.GetConfiguration(ctx, p.ID, configNamed(t, svc, p.ID, "token").ID)
	if err != nil || !slices.Equal(token.Secrets, []string{"token"}) {
		t.Errorf("the secrets its flow reads = %+v, %v", token, err)
	}
	if b := configNamed(t, svc, p.ID, "builtin"); !b.FlowBuiltin || b.OperatesOn != "nothing" {
		t.Errorf("on a built-in = %+v", b)
	}
	if ok, err := svc.FlowConfigured(ctx, p.ID, "reads-token"); err != nil || !ok {
		t.Errorf("configured = %v, %v", ok, err)
	}
	if ok, err := svc.FlowConfigured(ctx, p.ID, "on-codex"); err != nil || ok {
		t.Errorf("an unconfigured flow = %v, %v", ok, err)
	}
	if got, err := svc.FlowSecrets(ctx, p.ID, "reads-token"); err != nil || !slices.Equal(got, []string{"token"}) {
		t.Errorf("flow secrets = %v, %v", got, err)
	}
	if got, err := svc.FlowSecrets(ctx, p.ID, "no-such"); err != nil || got != nil {
		t.Errorf("a missing flow's secrets = %v, %v", got, err)
	}
}

// configNamed is the workshop's configuration of the name, as listed.
func configNamed(t *testing.T, svc *Service, projectID, name string) ConfigurationView {
	t.Helper()
	list, err := svc.ListConfigurations(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("no configuration %q in %+v", name, list)
	return ConfigurationView{}
}

// A configuration can break after its save — its flow edited, a skillset
// handed on — and nothing prevents that: its reads carry the problem.
func TestAConfigurationReadsWithItsProblem(t *testing.T) {
	ctx := context.Background()
	svc, _, p := confWorkshop(t)
	c, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "c", FlowName: "v1", Skillsets: []string{"s-mine"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveFlow(ctx, "o1", "v1", flowDoc("v1", "harness: opencode, model: fake/model", harnessBody), nil); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetConfiguration(ctx, p.ID, c.ID)
	if err != nil || !strings.Contains(got.Problem, `pins harness "codex"`) {
		t.Errorf("after the flow changed = %+v, %v", got, err)
	}
	if listed := configNamed(t, svc, p.ID, "c"); listed.Problem != got.Problem {
		t.Errorf("listed = %+v", listed)
	}
	// A start reads it as it is: the start checks what it resolves.
	if run, err := svc.RunConfiguration(ctx, p.ID, c.ID); err != nil || run.FlowName != "v1" || !slices.Equal(run.Skillsets, []string{"s-mine"}) {
		t.Errorf("run read = %+v, %v", run, err)
	}
	// The skillset is someone else's now: that is the problem a read names
	// first.
	svc.Skillsets = func(context.Context, string) (string, string, error) { return "o2", "mine", nil }
	if got, _ := svc.GetConfiguration(ctx, p.ID, c.ID); !strings.Contains(got.Problem, "not the workshop owner's") {
		t.Errorf("skillset handed on = %+v", got)
	}
}

// Ids are global; a configuration is reachable only through its workshop.
func TestAnotherWorkshopsConfigurationIsNotFound(t *testing.T) {
	ctx := context.Background()
	svc, _, p := confWorkshop(t)
	other := seedOwnedProject(t, svc, "o1", "a2")
	c, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "c", FlowName: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.GetConfiguration(ctx, other.ID, c.ID)
	wantErr(t, "get", err, ErrNotFound)
	_, err = svc.RunConfiguration(ctx, other.ID, c.ID)
	wantErr(t, "run", err, ErrNotFound)
	_, err = svc.UpdateConfiguration(ctx, other.ID, c.ID, Configuration{Name: "c", FlowName: "v1"})
	wantErr(t, "update", err, ErrNotFound)
	wantErr(t, "delete", svc.DeleteConfiguration(ctx, other.ID, c.ID), ErrNotFound)
	_, err = svc.SetConfigurationDefault(ctx, ConfigurationDefault{ProjectID: other.ID, Kind: "ticket", ConfigurationID: c.ID})
	wantErr(t, "default", err, ErrInvalid)
	if got, err := svc.GetConfiguration(ctx, p.ID, c.ID); err != nil || got.ProjectID != p.ID {
		t.Errorf("its own workshop = %+v, %v", got, err)
	}
	_, err = svc.GetConfiguration(ctx, p.ID, "no-such")
	wantErr(t, "missing", err, ErrNotFound)
	_, err = svc.GetConfiguration(ctx, "gone", c.ID)
	wantErr(t, "no workshop", err, ErrNotFound)
}

// An update replaces the configuration, keeping its workshop and creation,
// and is refused when it would leave an automation or a default naming it
// on a flow that no longer fits them.
func TestUpdateConfiguration(t *testing.T) {
	ctx := context.Background()
	svc, _, p := confWorkshop(t)
	c, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "c", FlowName: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	upd, err := svc.UpdateConfiguration(ctx, p.ID, c.ID, Configuration{ProjectID: "elsewhere", Name: "c2", FlowName: "needs-model",
		Params: map[string]string{"model": "fake/other"}})
	if err != nil {
		t.Fatal(err)
	}
	if upd.ID != c.ID || upd.ProjectID != p.ID || upd.Name != "c2" || !upd.CreatedAt.Equal(pgTime(c.CreatedAt)) || upd.UpdatedAt.Before(c.UpdatedAt) {
		t.Errorf("updated = %+v", upd)
	}
	_, err = svc.UpdateConfiguration(ctx, p.ID, c.ID, Configuration{Name: "c2", FlowName: "needs-model"})
	wantErr(t, "unbound", err, ErrInvalid)

	// A cron automation on nothing names a configuration of workspace-only:
	// a ticket flow would leave it with no ticket to run.
	ws, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "ws", FlowName: "workspace-only"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAutomation(ctx, Automation{ProjectID: p.ID, Name: "nightly", Kind: AutomationCron, Schedule: "0 9 * * *", ConfigurationID: ws.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.UpdateConfiguration(ctx, p.ID, ws.ID, Configuration{Name: "ws", FlowName: "v1"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `automation "nightly" names this configuration`) {
		t.Errorf("leaving an automation unfit = %v", err)
	}
	// The default for tickets cannot move onto a merge-request flow.
	if _, err := svc.SetConfigurationDefault(ctx, ConfigurationDefault{ProjectID: p.ID, Kind: "ticket", Type: "fix", ConfigurationID: c.ID}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.UpdateConfiguration(ctx, p.ID, c.ID, Configuration{Name: "c2", FlowName: "rev"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "is the default for tickets of type fix") {
		t.Errorf("leaving a default unfit = %v", err)
	}
	if got, _ := svc.GetConfiguration(ctx, p.ID, c.ID); got.FlowName != "needs-model" {
		t.Errorf("a refused update changed it: %+v", got)
	}
}

// Defaults: per kind, and per type of a kind that has types; each names a
// configuration whose flow starts on that kind.
func TestConfigurationDefaults(t *testing.T) {
	ctx := context.Background()
	svc, mem, p := confWorkshop(t)
	mk := func(name, flowName string) ConfigurationView {
		v, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: name, FlowName: flowName})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := svc.SaveFlow(ctx, "o1", "fixer", flowDoc("fixer", "harness: opencode, model: fake/model", agentBody), nil); err != nil {
		t.Fatal(err)
	}
	anyType := mk("any", "v1")
	fix := mk("fix", "fixer")
	mr := mk("mr", "rev")
	// One whose flow went after its save.
	if err := mem.UpsertConfiguration(ctx, Configuration{ID: "c-gone", ProjectID: p.ID, Name: "gone", FlowName: "no-such"}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		d    ConfigurationDefault
		want string
	}{
		{"a flow on another kind", ConfigurationDefault{Kind: "ticket", ConfigurationID: mr.ID}, `configuration "mr" cannot be the default for tickets: its flow "rev" starts its runs on merge_request`},
		{"an unknown kind", ConfigurationDefault{Kind: "issue", ConfigurationID: anyType.ID}, `kind "issue" is not one of`},
		{"a type the kind does not have", ConfigurationDefault{Kind: "ticket", Type: "epic", ConfigurationID: anyType.ID}, `type "epic" is not one of a ticket's`},
		{"a type on a kind with none", ConfigurationDefault{Kind: "merge_request", Type: "fix", ConfigurationID: mr.ID}, "has no types"},
		{"no such configuration", ConfigurationDefault{Kind: "ticket", ConfigurationID: "no-such"}, "not one of this workshop's"},
		{"a configuration whose flow is gone", ConfigurationDefault{Kind: "ticket", ConfigurationID: "c-gone"}, `its flow "no-such" starts its runs on nothing it can resolve (flow "no-such" not found`},
	} {
		d := tc.d
		d.ProjectID = p.ID
		_, err := svc.SetConfigurationDefault(ctx, d)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrInvalid with %q", tc.name, err, tc.want)
		}
	}
	if _, ok, err := svc.DefaultConfiguration(ctx, p.ID, "ticket", "fix"); err != nil || ok {
		t.Errorf("no default yet = %v, %v", ok, err)
	}

	for _, d := range []ConfigurationDefault{
		{ProjectID: p.ID, Kind: "ticket", ConfigurationID: anyType.ID},
		{ProjectID: p.ID, Kind: " ticket ", Type: " fix ", ConfigurationID: fix.ID},
		{ProjectID: p.ID, Kind: "merge_request", ConfigurationID: mr.ID},
	} {
		if _, err := svc.SetConfigurationDefault(ctx, d); err != nil {
			t.Fatalf("%+v: %v", d, err)
		}
	}
	lookup := func(kind, typ string) string {
		t.Helper()
		c, ok, err := svc.DefaultConfiguration(ctx, p.ID, kind, typ)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return ""
		}
		return c.Name
	}
	// The type's own default, else the kind's for any type.
	for _, tc := range []struct{ kind, typ, want string }{
		{"ticket", "fix", "fix"},
		{"ticket", "feat", "any"},
		{"ticket", "", "any"},
		{"merge_request", "", "mr"},
		{"nothing", "", ""},
	} {
		if got := lookup(tc.kind, tc.typ); got != tc.want {
			t.Errorf("default for %s/%q = %q, want %q", tc.kind, tc.typ, got, tc.want)
		}
	}
	list, err := svc.ListConfigurationDefaults(ctx, p.ID)
	if err != nil || len(list) != 3 || list[0].Kind != "merge_request" || list[1].Type != "" || list[2].Type != "fix" || list[2].ConfigurationName != "fix" || list[2].Problem != "" {
		t.Fatalf("defaults = %+v, %v", list, err)
	}

	// fixer is now a merge-request flow: the fix default no longer fits, a
	// start of a fix gets the kind's default, and the list says why.
	if _, err := svc.SaveFlow(ctx, "o1", "fixer", flowDoc("fixer", "harness: opencode, model: fake/model", onMRBody), nil); err != nil {
		t.Fatal(err)
	}
	if got := lookup("ticket", "fix"); got != "any" {
		t.Errorf("a default that stopped fitting = %q, want it skipped for the kind's", got)
	}
	list, _ = svc.ListConfigurationDefaults(ctx, p.ID)
	if !strings.Contains(list[2].Problem, `flow "fixer" starts its runs on merge_request, not on a ticket: this default is skipped`) {
		t.Errorf("the skipped default = %+v", list[2])
	}
	// A fix default whose flow is gone is not skipped for the kind's: the
	// start that uses it is refused naming it.
	gone := fix.Configuration
	gone.FlowName = "no-such"
	if err := mem.UpsertConfiguration(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if got := lookup("ticket", "fix"); got != "fix" {
		t.Errorf("a default whose flow is gone = %q, want it kept, not the kind's", got)
	}
	if err := mem.UpsertConfiguration(ctx, fix.Configuration); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveFlow(ctx, "o1", "fixer", flowDoc("fixer", "harness: opencode, model: fake/model", agentBody), nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteConfigurationDefault(ctx, p.ID, "ticket", ""); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "delete again", svc.DeleteConfigurationDefault(ctx, p.ID, "ticket", ""), ErrNotFound)
	if got := lookup("ticket", "feat"); got != "" {
		t.Errorf("no kind default = %q", got)
	}

	// Deleting a configuration takes its defaults.
	if err := svc.DeleteConfiguration(ctx, p.ID, fix.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.ListConfigurationDefaults(ctx, p.ID); len(list) != 1 || list[0].ConfigurationID != mr.ID {
		t.Errorf("defaults after the delete = %+v", list)
	}
	if got := lookup("ticket", "fix"); got != "" {
		t.Errorf("a deleted configuration's default = %q", got)
	}
}

// What a flow save answers with: the configurations of the saver's own
// workshops on that flow that the save left with a problem — not another
// person's, not another flow's, not the ones still fine.
func TestConfigurationProblems(t *testing.T) {
	ctx := context.Background()
	svc, _, a := confWorkshop(t)
	a2 := seedOwnedProject(t, svc, "o1", "a2")
	b := seedOwnedProject(t, svc, "o2", "b")
	shared := flowDoc("shared", "harness: opencode, model: fake/model", agentBody)
	for _, owner := range []string{"o1", "o2"} {
		if _, err := svc.SaveFlow(ctx, owner, "shared", shared, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []Configuration{
		{ProjectID: a.ID, Name: "bound", FlowName: "shared", Params: map[string]string{"model": "fake/other"}},
		{ProjectID: a2.ID, Name: "on-default", FlowName: "shared"},
		{ProjectID: a2.ID, Name: "other-flow", FlowName: "v1"},
		{ProjectID: b.ID, Name: "theirs", FlowName: "shared"},
	} {
		if _, err := svc.CreateConfiguration(ctx, c); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
	}
	if got, err := svc.ConfigurationProblems(ctx, "o1", "shared"); err != nil || len(got) != 0 {
		t.Errorf("nothing broken yet = %+v, %v", got, err)
	}
	// The model loses its default: only a configuration giving one holds.
	if _, err := svc.SaveFlow(ctx, "o1", "shared", flowDoc("shared", "harness: opencode", agentBody), nil); err != nil {
		t.Fatal(err)
	}
	got, err := svc.ConfigurationProblems(ctx, "o1", "shared")
	if err != nil || len(got) != 1 {
		t.Fatalf("problems = %+v, %v", got, err)
	}
	if g := got[0]; g.ProjectID != a2.ID || g.ProjectName != "a2" || g.Name != "on-default" || !strings.Contains(g.Problem, `"model" has no value`) {
		t.Errorf("problem = %+v", g)
	}
	if got, err := svc.ConfigurationProblems(ctx, "o2", "shared"); err != nil || len(got) != 0 {
		t.Errorf("o2's are on o2's flow = %+v, %v", got, err)
	}
}

func TestConfigurationStoreFailures(t *testing.T) {
	ctx := context.Background()
	svc, db := newBroken(t)
	p := seedProject(t, svc)
	c, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "c", FlowName: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetConfigurationDefault(ctx, ConfigurationDefault{ProjectID: p.ID, Kind: "ticket", ConfigurationID: c.ID}); err != nil {
		t.Fatal(err)
	}
	set := Configuration{Name: "c", FlowName: "v1"}
	def := ConfigurationDefault{ProjectID: p.ID, Kind: "ticket", Type: "fix", ConfigurationID: c.ID}
	for _, tc := range []struct {
		fail string
		call func() error
	}{
		{"GetProject", func() error { _, err := svc.ListConfigurations(ctx, p.ID); return err }},
		{"GetProject", func() error { _, err := svc.GetConfiguration(ctx, p.ID, c.ID); return err }},
		{"GetProject", func() error { _, err := svc.UpdateConfiguration(ctx, p.ID, c.ID, set); return err }},
		{"GetProject", func() error { _, err := svc.ListConfigurationDefaults(ctx, p.ID); return err }},
		{"GetProject", func() error { _, err := svc.SetConfigurationDefault(ctx, def); return err }},
		{"ListConfigurations", func() error { _, err := svc.ListConfigurations(ctx, p.ID); return err }},
		{"ListConfigurations", func() error { _, err := svc.FlowConfigured(ctx, p.ID, "v1"); return err }},
		{"ListConfigurations", func() error { _, err := svc.ConfigurationProblems(ctx, p.UserID, "v1"); return err }},
		{"ListProjects", func() error { _, err := svc.ConfigurationProblems(ctx, p.UserID, "v1"); return err }},
		{"GetConfiguration", func() error { _, err := svc.GetConfiguration(ctx, p.ID, c.ID); return err }},
		{"GetConfiguration", func() error { _, err := svc.ListConfigurationDefaults(ctx, p.ID); return err }},
		{"GetConfiguration", func() error { _, _, err := svc.DefaultConfiguration(ctx, p.ID, "ticket", ""); return err }},
		{"GetConfiguration", func() error { _, err := svc.SetConfigurationDefault(ctx, def); return err }},
		{"GetConfiguration", func() error { return svc.DeleteConfiguration(ctx, p.ID, c.ID) }},
		{"ListProjectSecrets", func() error { _, err := svc.GetConfiguration(ctx, p.ID, c.ID); return err }},
		{"ListProjectSecrets", func() error { _, err := svc.ConfigurationProblems(ctx, p.UserID, "v1"); return err }},
		{"ListProjectSecrets", func() error { _, err := svc.ListConfigurations(ctx, p.ID); return err }},
		{"ListProjectSecrets", func() error { _, err := svc.ListConfigurationDefaults(ctx, p.ID); return err }},
		{"ListProjectSecrets", func() error { _, err := svc.SetConfigurationDefault(ctx, def); return err }},
		{"GetIntegration", func() error { _, err := svc.GetConfiguration(ctx, p.ID, c.ID); return err }},
		{"GetFlow", func() error { _, err := svc.GetConfiguration(ctx, p.ID, c.ID); return err }},
		{"GetFlow", func() error { _, err := svc.FlowSecrets(ctx, p.ID, "v1"); return err }},
		{"UpsertConfiguration", func() error {
			_, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "d", FlowName: "v1"})
			return err
		}},
		{"UpsertConfiguration", func() error { _, err := svc.UpdateConfiguration(ctx, p.ID, c.ID, set); return err }},
		{"ListAutomations", func() error { _, err := svc.UpdateConfiguration(ctx, p.ID, c.ID, set); return err }},
		{"ListConfigurationDefaults", func() error { _, err := svc.UpdateConfiguration(ctx, p.ID, c.ID, set); return err }},
		{"ListConfigurationDefaults", func() error { _, err := svc.ListConfigurationDefaults(ctx, p.ID); return err }},
		{"ListConfigurationDefaults", func() error { _, _, err := svc.DefaultConfiguration(ctx, p.ID, "ticket", ""); return err }},
		{"PutConfigurationDefault", func() error { _, err := svc.SetConfigurationDefault(ctx, def); return err }},
	} {
		db.fail[tc.fail] = true
		err := tc.call()
		db.fail[tc.fail] = false
		if !errors.Is(err, errDB) {
			t.Errorf("%s: err = %v, want the store's failure", tc.fail, err)
		}
	}
	_, err = svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "d", FlowName: "v1", Skillsets: []string{"s"}})
	if err != nil {
		t.Fatalf("an unchecked skillset (no hook) = %v", err)
	}
	svc.Skillsets = func(context.Context, string) (string, string, error) { return "", "", errDB }
	_, err = svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "e", FlowName: "v1", Skillsets: []string{"s"}})
	wantErr(t, "skillset read", err, errDB)
}
