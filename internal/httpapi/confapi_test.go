package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/engine"
	"apothecary/internal/flow/actionspec"
	"apothecary/internal/platform/secrets"
	"apothecary/internal/project/channels"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/integrations"
	"apothecary/internal/project/kinds"
	"apothecary/internal/project/tickets"
	"apothecary/internal/run/event"
)

// v1FlowDoc is this suite's user-created flow (the product ships none):
// gated build ending in an MR — enough to drive both human gates.
const v1FlowDoc = `name: v1
version: 5
parameters: { harness: fake, model: fake/model }
agents:
  - name: planner
    prompt: plan the work
    outputs:
      - { name: plan, type: file }
  - name: builder
    prompt: build the thing
    inputs:
      - { name: plan, type: file, optional: true }
main:
  - { id: plan,       type: agent, harness: $harness, model: $model, agent: planner, output: { plan: { to: artifacts/plan.md, type: file } } }
  - { id: plan_gate,  type: human_gate, question: "Approve the plan?", input: { doc: { from: artifacts/plan.md, type: file } },
      on_reject: { to: plan, max: 3 } }
  - { id: build,      type: agent, harness: $harness, model: $model, agent: builder, input: { plan: { from: artifacts/plan.md, type: file } } }
  - { id: test,       type: command, run_ref: verify, on_fail: { to: build, max: 5 } }
  - { id: mr,         type: action, action: create_mr, input: { body: { from: artifacts/plan.md, type: file } } }
  - { id: final_gate, type: human_gate, question: "Merge when ready.", input: { mr: { from: run.mr.url, type: link } } }
`

// confEnv is the full config-plane stack over Mem + fake kinds: the same
// wiring serve uses, minus Postgres.
type confEnv struct {
	*env
	conf     *confstore.Service
	resolver *integrations.Resolver
}

func newConfEnv(t *testing.T) *confEnv {
	t.Helper()
	return newConfEnvWith(t, nil)
}

// newConfEnvWith is newConfEnv with the engine's Deps adjusted by opt.
func newConfEnvWith(t *testing.T, opt func(*engine.Deps)) *confEnv {
	t.Helper()
	key, err := secrets.ParseKey(secrets.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	reg := kinds.NewRegistry()
	kinds.RegisterFakes(reg)
	conf := confstore.New(confstore.NewMem(), key)
	conf.KindValid = reg.Valid
	// The instance's provisioner, as the daemon ensures it at boot.
	if _, err := conf.EnsureProvisioner(t.Context(), "fake", "workspaces"); err != nil {
		t.Fatal(err)
	}
	resolver := integrations.New(conf, reg, "", 8080, "")
	t.Cleanup(resolver.Close)

	store := event.NewMemStore()
	chreg := channels.NewRegistry()
	e, srv := wire(t, engine.Deps{
		Store: store, Resolver: resolver, Flows: conf.FlowSource(), Configurations: engineConfs{conf: conf},
		Settings: engine.StaticSettings{L: engine.Limits{MaxConcurrentRuns: 3, MaxEnvironments: 6}},
	}, opt, chreg, "")
	srv.Conf = conf
	srv.Kinds = reg
	srv.Ops = resolver
	// The ticket reads and writes as cmd/apothecaryd wires them.
	resolver.Live = tickets.NewLive(conf, resolver)
	srv.Sources, srv.Live, srv.Trackers = resolver, resolver.Live, resolver
	x := &env{e: e, store: store, srv: srv, reg: chreg}
	x.signIn(t)
	x.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(x.ts.Close)
	return &confEnv{env: x, conf: conf, resolver: resolver}
}

// waitPingType polls the inbox for a pending ping of the given type, skipping
// any ids already handled.
func (x *confEnv) waitPingType(t *testing.T, ptype string, except ...string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, data := x.do(t, "GET", "/api/pings?status=pending", nil, nil)
		var pings []struct {
			PingID string `json:"ping_id"`
			Type   string `json:"type"`
		}
		_ = json.Unmarshal(data, &pings)
		for _, p := range pings {
			if p.Type == ptype && !slices.Contains(except, p.PingID) {
				return p.PingID
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no pending %s ping appeared", ptype)
	return ""
}

// wizard drives the whole UI configuration path over HTTP and returns the
// project id: integrations -> repo pick -> project.
func (x *confEnv) wizard(t *testing.T) string {
	t.Helper()
	mk := func(port, name string, secretVals map[string]string) string {
		resp, data := x.do(t, "POST", "/api/integrations", map[string]any{
			"port": port, "kind": "fake", "name": name, "secrets": secretVals,
		}, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s integration = %d: %s", port, resp.StatusCode, data)
		}
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(data, &out)
		return out.ID
	}
	repoAccountID := mk("repository", "f", map[string]string{"token": "glpat-PLANTED-repo-token"})
	// Model auth is a provider credential the harness references: the second
	// planted secret is one, created through its own API, exercising the
	// real credential path (and its listing, which must never echo it).
	resp, data := x.do(t, "POST", "/api/credentials", map[string]any{"provider": "openrouter", "key": "sk-PLANTED-provider-key"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create credential = %d: %s", resp.StatusCode, data)
	}
	harnessID := mk("harness", "h", nil)

	// Repo picker.
	resp, data = x.do(t, "GET", "/api/integrations/"+repoAccountID+"/repos", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("repos = %d: %s", resp.StatusCode, data)
	}
	var repos []kinds.RepoInfo
	_ = json.Unmarshal(data, &repos)
	if len(repos) == 0 {
		t.Fatal("no repos to pick")
	}

	resp, data = x.do(t, "POST", "/api/projects", map[string]any{
		"name": "web", "repo_account_id": repoAccountID,
		"harness_ids": []string{harnessID},
		"repo": map[string]string{
			"url": repos[0].URL, "locator": repos[0].Locator, "default_branch": repos[0].DefaultBranch,
		},
		"commands":  map[string]string{"verify": "true"},
		"workspace": map[string]any{"template": "dev"},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project = %d: %s", resp.StatusCode, data)
	}
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &p)

	// The owner's flow, a configuration of it, and that configuration as
	// the workshop's tickets' default. No agents to seed: since v3 they
	// live in the flow itself (FLOWLANG §1).
	if _, err := x.conf.SaveFlow(t.Context(), testUser, "v1", v1FlowDoc, nil); err != nil {
		t.Fatal(err)
	}
	c := decode[confstore.ConfigurationView](t, x.expect(t, "configuration", nil, "POST", "/api/projects/"+p.ID+"/configurations",
		ConfigurationRequest{Name: "v1", FlowName: "v1"}, http.StatusCreated))
	x.expect(t, "default", nil, "PUT", "/api/projects/"+p.ID+"/configuration-defaults",
		ConfigurationDefaultRequest{Kind: "ticket", ConfigurationID: c.ID}, http.StatusOK)
	return p.ID
}

func TestConfigPlaneCRUDAndMasking(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)

	// GET /api/kinds serves descriptors for the generic forms.
	resp, data := x.do(t, "GET", "/api/kinds", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"port":"repository"`) {
		t.Fatalf("kinds = %d: %s", resp.StatusCode, data)
	}

	// Masking: list + get show masks, never values.
	resp, data = x.do(t, "GET", "/api/integrations", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if strings.Contains(string(data), "PLANTED") {
		t.Fatalf("integration list leaks secrets: %s", data)
	}
	if !strings.Contains(string(data), "••••") {
		t.Fatalf("no mask in list: %s", data)
	}

	// Update with absent secret keeps it (§3): rename only, then verify the
	// stored secret still decrypts.
	var list []integrationJSON
	_ = json.Unmarshal(data, &list)
	var repoAccountID string
	for _, in := range list {
		if in.Port == "repository" {
			repoAccountID = in.ID
		}
	}
	resp, data = x.do(t, "PUT", "/api/integrations/"+repoAccountID, map[string]any{"name": "renamed"}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("update = %d: %s", resp.StatusCode, data)
	}
	in, err := x.conf.GetIntegration(t.Context(), repoAccountID)
	if err != nil || in.Secrets["token"] != "glpat-PLANTED-repo-token" {
		t.Fatalf("secret lost on update: %v %v", in.Secrets, err)
	}

	// Preflight passes against the fake repository host.
	resp, data = x.do(t, "POST", "/api/projects/"+projectID+"/preflight", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"ok":true`) {
		t.Fatalf("preflight = %d: %s", resp.StatusCode, data)
	}

	// Settings roundtrip + validation.
	resp, _ = x.do(t, "PUT", "/api/settings", map[string]any{
		"destroy_completed_after": "24h", "destroy_abandoned": "never",
	}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("settings put = %d", resp.StatusCode)
	}
	resp, data = x.do(t, "GET", "/api/settings", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"destroy_completed_after":"24h"`) {
		t.Fatalf("settings get = %d: %s", resp.StatusCode, data)
	}
	// The capacity caps are the deployment's, not a setting.
	resp, data = x.do(t, "GET", "/api/limits", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"max_concurrent_runs"`) {
		t.Fatalf("limits get = %d: %s", resp.StatusCode, data)
	}
	resp, _ = x.do(t, "PUT", "/api/settings", map[string]any{
		"destroy_completed_after": "24h", "destroy_abandoned": "sometimes",
	}, nil)
	if resp.StatusCode != 400 {
		t.Fatalf("invalid settings = %d, want 400", resp.StatusCode)
	}

	// Flow validate: line-precise errors verbatim.
	resp, data = x.do(t, "POST", "/api/flows/validate", map[string]string{
		"yaml": "name: bad\nversion: 5\nparameters: { harness: fake, model: nope }\nmain: []\n",
	}, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), "provider/model") {
		t.Fatalf("validate = %d: %s", resp.StatusCode, data)
	}

	// Flow versions accumulate content-addressed history in the owner's
	// library; the workshop reads the version through itself.
	v1row := decode[LibraryFlow](t, x.expect(t, "v1", nil, "GET", "/api/flows/v1", nil, 200))
	x.expect(t, "flow put", nil, "PUT", "/api/flows/v1", UpdateFlowRequest{YAML: v1row.YAML + "# tweak\n"}, 200)
	if versions := decode[[]confstore.FlowVersion](t, x.expect(t, "versions", nil, "GET", "/api/flows/v1/versions", nil, 200)); len(versions) != 2 {
		t.Fatalf("versions = %d, want 2", len(versions))
	}
	if wv := decode[[]confstore.FlowVersion](t, x.expect(t, "versions through the workshop", nil, "GET", "/api/projects/"+projectID+"/flows/v1/versions", nil, 200)); len(wv) != 2 {
		t.Fatalf("versions through the workshop = %d, want 2", len(wv))
	}
	resp, data = x.do(t, "GET", "/api/projects/"+projectID+"/flow-versions/"+v1row.Hash, nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), v1row.Hash) {
		t.Fatalf("flow-version = %d: %s", resp.StatusCode, data)
	}

	// Delete rules surface as 409s naming the referrer.
	resp, data = x.do(t, "DELETE", "/api/integrations/"+repoAccountID, nil, nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(data), "web") {
		t.Fatalf("referenced delete = %d: %s", resp.StatusCode, data)
	}
	// The workshop's configuration names v1: deleting it would leave it
	// running nothing.
	if data := x.expect(t, "a configured flow's delete", nil, "DELETE", "/api/flows/v1", nil, http.StatusConflict); !strings.Contains(string(data), "configuration") {
		t.Fatalf("configured delete = %s", data)
	}
}

// The M7 acceptance leak test: plant secret values, configure everything
// through the API, drive a full fake run, then grep every API response and
// every event payload for the planted values — none may appear.
func TestNoSecretLeaksAnywhere(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)

	runID := x.runOnProject(t, projectID, "Add search")

	// The seeded v1 flow parks at its two human gates — answer them over
	// the API like the CPUI would. Gates are one kind now, so they are told
	// apart by the ping already answered, not by type.
	var answered []string
	for range 2 {
		p := x.waitPingType(t, engine.PingGate, answered...)
		answered = append(answered, p)
		resp, data := x.do(t, "POST", "/api/pings/"+p+"/answer", map[string]string{"answer": "approve"}, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("answer %s = %d: %s", p, resp.StatusCode, data)
		}
	}
	x.e.Wait(runID)

	planted := []string{"glpat-PLANTED-repo-token", "sk-PLANTED-provider-key"}
	scan := func(where string, blob []byte) {
		for _, s := range planted {
			if strings.Contains(string(blob), s) {
				t.Errorf("SECRET LEAK in %s: %q visible", where, s)
			}
		}
	}

	// Every read endpoint.
	for _, path := range []string{
		"/api/kinds", "/api/integrations", "/api/credentials", "/api/providers", "/api/projects", "/api/projects/" + projectID,
		"/api/flows", "/api/projects/" + projectID + "/flows/v1", "/api/settings", "/api/runs",
		"/api/runs/" + runID, "/api/pings?status=pending",
	} {
		resp, data := x.do(t, "GET", path, nil, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
		scan("GET "+path, data)
	}

	// Every event payload of the completed run.
	evs, err := x.store.Events(t.Context(), runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 {
		t.Fatal("no events recorded")
	}
	for _, ev := range evs {
		blob, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		scan(fmt.Sprintf("event %s seq %d", ev.Type, ev.Seq), blob)
	}
}

// TestBuiltinDefaultsAPI covers the compiled-in flows under the library:
// served when unshadowed, shadowed by a save, put back by deleting it,
// undeletable themselves — in the library and through a workshop alike.
func TestBuiltinDefaultsAPI(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)
	workshop := "/api/projects/" + projectID + "/flows"

	// Unsaved: the built-in serves with the flag, in the library and as the
	// workshop runs it.
	for _, path := range []string{"/api/flows/builder", workshop + "/builder"} {
		if data := x.expect(t, "a built-in", nil, "GET", path, nil, 200); !strings.Contains(string(data), `"builtin":true`) {
			t.Fatalf("%s = %s", path, data)
		}
	}
	if data := x.expect(t, "the workshop's flows", nil, "GET", workshop, nil, 200); !strings.Contains(string(data), `"name":"builder"`) {
		t.Fatalf("workshop list = %s", data)
	}
	if data := x.expect(t, "templates", nil, "GET", "/api/flow-templates", nil, 200); !strings.Contains(string(data), `"builtin":true`) {
		t.Fatalf("templates = %s", data)
	}

	// Saving under the built-in's name saves the person's own over it.
	override := "name: builder\nversion: 5\nparameters: { harness: fake, model: fake/model }\nmain:\n  - { id: s, type: command, run: \"true\" }\n"
	x.expect(t, "shadow put", nil, "PUT", "/api/flows/builder", UpdateFlowRequest{YAML: override}, 200)
	for _, path := range []string{"/api/flows/builder", workshop + "/builder"} {
		if data := x.expect(t, "shadowed", nil, "GET", path, nil, 200); !strings.Contains(string(data), `"shadows_builtin":true`) || strings.Contains(string(data), `"builtin":true`) {
			t.Fatalf("shadowed %s = %s", path, data)
		}
	}

	// Deleting it puts the built-in back; deleting again is a clear
	// refusal, not a silent 404.
	x.expect(t, "override delete", nil, "DELETE", "/api/flows/builder", nil, 200)
	if data := x.expect(t, "post-reset", nil, "GET", workshop+"/builder", nil, 200); !strings.Contains(string(data), `"builtin":true`) {
		t.Fatalf("post-reset get = %s", data)
	}
	if data := x.expect(t, "builtin delete", nil, "DELETE", "/api/flows/builder", nil, http.StatusConflict); !strings.Contains(string(data), "built-in") {
		t.Fatalf("builtin delete = %s", data)
	}
}

// A workshop's configurations: created, read and replaced through the API
// under the save check (a bad value is refused naming the parameter), the
// defaults a start naming none runs, and a configuration of another
// workshop is not found anywhere a route names one.
func TestConfigurationAPI(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)
	base := "/api/projects/" + projectID
	// A second workshop of the same owner, on the same integrations.
	var pj map[string]any
	_ = json.Unmarshal(x.expect(t, "project", nil, "GET", base, nil, 200), &pj)
	pj["name"] = "other"
	other := decode[confstore.Project](t, x.expect(t, "second project", nil, "POST", "/api/projects", pj, http.StatusCreated)).ID

	all := decode[[]confstore.ConfigurationView](t, x.expect(t, "list", nil, "GET", base+"/configurations", nil, 200))
	if len(all) != 1 || all[0].Name != "v1" || all[0].OperatesOn != "ticket" || all[0].Problem != "" {
		t.Fatalf("configurations = %+v", all)
	}
	v1 := all[0]

	c := decode[confstore.ConfigurationView](t, x.expect(t, "create", nil, "POST", base+"/configurations", ConfigurationRequest{
		Name: "careful", Description: "plans first", FlowName: "builder",
		Params: builderParams("plan_gate", "false", "conflicts_start", "manual"),
	}, http.StatusCreated))
	if c.ID == "" || c.ProjectID != projectID || !c.FlowBuiltin || c.OperatesOn != "ticket" || c.Params["conflicts_start"] != "manual" {
		t.Fatalf("created = %+v", c)
	}
	// Refusals name the parameter, the flow, the name in use.
	for _, bad := range []struct {
		body ConfigurationRequest
		code int
		want string
	}{
		{ConfigurationRequest{Name: "x", FlowName: "builder", Params: builderParams("nope", "x")}, 400, "nope"},
		{ConfigurationRequest{Name: "x", FlowName: "builder", Params: builderParams("plan_gate", "maybe")}, 400, "plan_gate"},
		{ConfigurationRequest{Name: "x", FlowName: "builder"}, 400, "has no value"},
		{ConfigurationRequest{Name: "x", FlowName: "no-such-flow"}, 400, "no-such-flow"},
		{ConfigurationRequest{Name: "careful", FlowName: "builder", Params: builderParams()}, 409, "careful"},
	} {
		if res, data := x.do(t, "POST", base+"/configurations", bad.body, nil); res.StatusCode != bad.code || !strings.Contains(string(data), bad.want) {
			t.Errorf("create %+v = %d %s", bad.body, res.StatusCode, data)
		}
	}
	got := decode[confstore.ConfigurationView](t, x.expect(t, "get", nil, "GET", base+"/configurations/"+c.ID, nil, 200))
	if got.Name != "careful" || got.Description != "plans first" {
		t.Errorf("get = %+v", got)
	}
	upd := decode[confstore.ConfigurationView](t, x.expect(t, "update", nil, "PUT", base+"/configurations/"+c.ID, ConfigurationRequest{
		Name: "careful", FlowName: "builder", Params: builderParams("plan_gate", "true"),
	}, 200))
	if upd.Params["plan_gate"] != "true" || upd.Params["conflicts_start"] != "" || upd.Description != "" {
		t.Errorf("updated = %+v", upd)
	}
	x.expect(t, "update refused", nil, "PUT", base+"/configurations/"+c.ID, ConfigurationRequest{Name: "careful", FlowName: "builder", Params: builderParams("timeout", "soon")}, 400)

	// Another workshop's configuration is not found under this one, on
	// every route that names one.
	o := "/api/projects/" + other
	x.expect(t, "get elsewhere", nil, "GET", o+"/configurations/"+c.ID, nil, 404)
	x.expect(t, "update elsewhere", nil, "PUT", o+"/configurations/"+c.ID, ConfigurationRequest{Name: "careful", FlowName: "builder"}, 404)
	x.expect(t, "delete elsewhere", nil, "DELETE", o+"/configurations/"+c.ID, nil, 404)
	x.expect(t, "default elsewhere", nil, "PUT", o+"/configuration-defaults", ConfigurationDefaultRequest{Kind: "ticket", ConfigurationID: c.ID}, 404)
	x.expect(t, "preflight elsewhere", nil, "POST", o+"/preflight?configuration="+c.ID, nil, 404)
	x.expect(t, "envcheck elsewhere", nil, "POST", o+"/envcheck", EnvCheckRequest{Configuration: c.ID}, 404)
	x.expect(t, "automation elsewhere", nil, "POST", o+"/automations", AutomationRequest{Name: "a", Kind: "tracker_query", ConfigurationID: c.ID}, 404)
	key := x.newTicketOn(t, other, "elsewhere", "")
	x.expect(t, "start elsewhere", nil, "POST", ticketPath(other, key)+"/runs", StartRunRequest{Configuration: c.ID}, 404)
	// The other workshop sets no default: a bare start says so.
	if res, data := x.do(t, "POST", ticketPath(other, key)+"/runs", nil, nil); res.StatusCode != 400 || !strings.Contains(string(data), "no default configuration") {
		t.Errorf("start with no default = %d %s", res.StatusCode, data)
	}

	// Defaults: one per kind and type, only on a kind the flow starts on.
	x.expect(t, "default of fix", nil, "PUT", base+"/configuration-defaults", ConfigurationDefaultRequest{Kind: "ticket", Type: "fix", ConfigurationID: c.ID}, 200)
	defs := decode[[]confstore.ConfigurationDefaultView](t, x.expect(t, "defaults", nil, "GET", base+"/configuration-defaults", nil, 200))
	if len(defs) != 2 || defs[0].ConfigurationID != v1.ID || defs[1].Type != "fix" || defs[1].ConfigurationName != "careful" {
		t.Errorf("defaults = %+v", defs)
	}
	x.expect(t, "default on nothing", nil, "PUT", base+"/configuration-defaults", ConfigurationDefaultRequest{Kind: "nothing", ConfigurationID: c.ID}, 400)
	x.expect(t, "drop default", nil, "DELETE", base+"/configuration-defaults?kind=ticket&type=fix", nil, http.StatusNoContent)
	x.expect(t, "drop it again", nil, "DELETE", base+"/configuration-defaults?kind=ticket&type=fix", nil, http.StatusNotFound)

	// Starts: a configuration and a flow both are refused; an unknown
	// field is refused rather than ignored.
	key = x.newTicketOn(t, projectID, "here", "")
	x.expect(t, "both", nil, "POST", ticketPath(projectID, key)+"/runs", StartRunRequest{Configuration: c.ID, Flow: "builder"}, 400)
	x.expect(t, "unknown field", nil, "POST", ticketPath(projectID, key)+"/runs", map[string]any{"configuration": c.ID, "flow_params": map[string]string{}}, 400)
	// A body is one JSON value: a second one, or garbage after it, is
	// refused rather than read as an empty start on the default.
	runs := func() int {
		return len(decode[[]map[string]any](t, x.expect(t, "runs", nil, "GET", "/api/runs?project="+projectID, nil, 200)))
	}
	before := runs()
	for _, body := range []string{`{}{"configuration":42}`, `{} x`, `{"configuration":"` + c.ID + `"}{}`} {
		if res, data := x.bare(t, "POST", ticketPath(projectID, key)+"/runs", body, bearer(x.token)); res.StatusCode != http.StatusBadRequest {
			t.Errorf("start with %s = %d %s", body, res.StatusCode, data)
		}
	}
	if n := runs(); n != before {
		t.Errorf("runs after malformed starts = %d, want %d", n, before)
	}

	// Automations run a configuration; enabling one needs it. One naming
	// it holds its delete.
	x.expect(t, "automation without", nil, "POST", base+"/automations", AutomationRequest{Name: "a", Kind: "tracker_query", Query: "q"}, 400)
	a := decode[confstore.Automation](t, x.expect(t, "automation", nil, "POST", base+"/automations",
		AutomationRequest{Name: "a", Kind: "tracker_query", Query: "q", ConfigurationID: c.ID}, http.StatusCreated))
	if a.ConfigurationID != c.ID || !a.Enabled {
		t.Errorf("automation = %+v", a)
	}
	if res, data := x.do(t, "DELETE", base+"/configurations/"+c.ID, nil, nil); res.StatusCode != http.StatusConflict || !strings.Contains(string(data), "automation") {
		t.Errorf("delete while an automation runs it = %d %s", res.StatusCode, data)
	}
	x.expect(t, "automation off", nil, "DELETE", base+"/automations/"+a.ID, nil, http.StatusNoContent)
	x.expect(t, "delete", nil, "DELETE", base+"/configurations/"+c.ID, nil, http.StatusNoContent)
	x.expect(t, "gone", nil, "GET", base+"/configurations/"+c.ID, nil, http.StatusNotFound)

	// The sheet's reads: the workshop's harnesses and their models, the
	// owner's skillsets.
	hs := decode[[]ProjectHarness](t, x.expect(t, "harnesses", nil, "GET", base+"/harnesses", nil, 200))
	if len(hs) != 1 || hs[0].Kind != "fake" || hs[0].Name == "" {
		t.Fatalf("harnesses = %+v", hs)
	}
	x.expect(t, "models", nil, "GET", base+"/harnesses/"+hs[0].ID+"/models", nil, 200)
	x.expect(t, "models of another", nil, "GET", base+"/harnesses/nope/models", nil, 404)
	x.expect(t, "skillsets", nil, "GET", base+"/skillsets", nil, 200)
}

// The preflight checks each configuration a default names, or the one the
// query names; with no default it says the flow step was skipped.
func TestPreflightPerConfiguration(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)
	base := "/api/projects/" + projectID
	pf := decode[PreflightResult](t, x.expect(t, "preflight", nil, "POST", base+"/preflight", nil, 200))
	named := false
	for _, st := range pf.Steps {
		named = named || (st.ID == "flow" && st.Configuration == "v1")
	}
	if !pf.OK || !named {
		t.Errorf("preflight = %+v", pf)
	}
	c := decode[confstore.ConfigurationView](t, x.expect(t, "create", nil, "POST", base+"/configurations",
		ConfigurationRequest{Name: "b", FlowName: "builder", Params: builderParams()}, http.StatusCreated))
	pf = decode[PreflightResult](t, x.expect(t, "preflight of one", nil, "POST", base+"/preflight?configuration="+c.ID, nil, 200))
	for _, st := range pf.Steps {
		if st.Configuration != "" && st.Configuration != "b" {
			t.Errorf("preflight of b checked %q", st.Configuration)
		}
	}
	x.expect(t, "drop default", nil, "DELETE", base+"/configuration-defaults?kind=ticket", nil, http.StatusNoContent)
	pf = decode[PreflightResult](t, x.expect(t, "preflight with none", nil, "POST", base+"/preflight", nil, 200))
	last := pf.Steps[len(pf.Steps)-1]
	if pf.OK || last.ID != "flow" || !last.Skipped {
		t.Errorf("preflight with no default = %+v", pf)
	}
}

// Every flow response — a created one, a listing's rows and templates —
// carries what its runs are started on and the document's parameters and
// phases, so the workshop can offer what to bind and where to start it
// without parsing YAML.
func TestFlowResponsesDescribeParametersAndPhases(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)
	base := "/api/projects/" + projectID
	doc := "name: knobs\nversion: 5\nparameters: { harness: fake, model: a/b, mode: { type: string, default: confirm, enum: [auto, confirm, manual] } }\nagents: []\n" +
		"main:\n  - { id: s, type: command, run: x, on_success: done }\n" +
		"watchers:\n  - id: conflicts\n    on: { signal: mr_conflicts, start: $mode }\n    stages:\n      - { id: sync, type: action, action: sync_target }\n"
	type described struct {
		Name       string `json:"name"`
		Builtin    bool   `json:"builtin"`
		Parameters []struct {
			Name string `json:"name"`
		} `json:"parameters"`
		OperatesOn string `json:"operates_on"`
		Phases     []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Signal string `json:"signal"`
			Start  string `json:"start"`
		} `json:"phases"`
	}
	var saved struct {
		Flow described `json:"flow"`
	}
	resp, data := x.do(t, "POST", "/api/flows", map[string]any{"name": "knobs", "yaml": doc}, nil)
	fr := &saved.Flow
	// Parameters come in document order, the omitted engine-known names
	// synthesized after the declared ones.
	if err := json.Unmarshal(data, &saved); err != nil || resp.StatusCode != http.StatusCreated || len(fr.Parameters) != 7 || fr.Parameters[2].Name != "mode" ||
		fr.OperatesOn != "ticket" || len(fr.Phases) != 2 || fr.Phases[0].Kind != "main" || fr.Phases[1].Kind != "watcher" ||
		fr.Phases[1].Signal != "mr_conflicts" || fr.Phases[1].Start != "confirm" {
		t.Fatalf("create = %d %v: %s", resp.StatusCode, err, data)
	}
	var list []described
	resp, data = x.do(t, "GET", base+"/flows", nil, nil)
	if err := json.Unmarshal(data, &list); err != nil || resp.StatusCode != 200 {
		t.Fatalf("list = %d %v: %s", resp.StatusCode, err, data)
	}
	seen := map[string]bool{}
	for _, f := range list {
		seen[f.Name] = true
		switch f.Name {
		case "knobs":
			if f.Builtin || len(f.Parameters) != 7 || len(f.Phases) != 2 {
				t.Errorf("knobs in listing = %+v", f)
			}
		case "builder":
			if !f.Builtin || len(f.Parameters) < 7 || len(f.Phases) < 2 || f.Phases[0].ID != "main" {
				t.Errorf("builder template in listing = %+v", f)
			}
		case "reviewer":
			if !f.Builtin || f.OperatesOn != "merge_request" {
				t.Errorf("reviewer template in listing = %+v", f)
			}
		}
	}
	if !seen["knobs"] || !seen["builder"] || !seen["reviewer"] {
		t.Errorf("listing = %+v", list)
	}
}

// TestFlowValidateReportsErrorsHonestly: since v3 a flow carries its agents,
// so a binding that violates a contract is a parse ERROR — ok:false with the
// reason in `errors`. Advisory findings stay in `warnings` with ok:true.
// (PLAN5 M24: this endpoint used to report contract errors as warnings with
// ok:true, which read to the editor as advice rather than breakage.)
func TestFlowValidateReportsErrorsHonestly(t *testing.T) {
	x := newConfEnv(t)

	const agents = `agents:
  - name: builder
    prompt: build it
    inputs:
      - { name: plan, type: file }
  - name: plain
    prompt: plain
`
	post := func(yaml string) (int, struct {
		OK       bool     `json:"ok"`
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
	}) {
		var vr struct {
			OK       bool     `json:"ok"`
			Errors   []string `json:"errors"`
			Warnings []string `json:"warnings"`
		}
		resp, data := x.do(t, "POST", "/api/flows/validate", map[string]string{"yaml": yaml}, nil)
		_ = json.Unmarshal(data, &vr)
		return resp.StatusCode, vr
	}

	// Binding an input the agent does not declare: refused, not advised.
	code, vr := post("name: w\nversion: 5\nparameters: { harness: fake, model: a/b }\n" + agents +
		"main:\n  - { id: b, type: agent, harness: $harness, model: $model, agent: builder, input: { ghost: { from: repo:x.md, type: file } }, on_success: done }\n")
	if code != 200 || vr.OK {
		t.Fatalf("validate = %d ok=%v, want ok:false", code, vr.OK)
	}
	if !strings.Contains(strings.Join(vr.Errors, " "), "is not an input of agent") {
		t.Errorf("errors = %v, want an undeclared-input error", vr.Errors)
	}

	// on_reject on an agent that declares no verdict can never fire: also an
	// error now that the contract is in the document.
	code, vr = post("name: r\nversion: 5\nparameters: { harness: fake, model: a/b }\n" + agents +
		"main:\n  - { id: b, type: agent, harness: $harness, model: $model, agent: builder, input: { plan: { from: repo:docs/plan.md, type: file } }, on_success: j }\n" +
		"  - { id: j, type: agent, harness: $harness, model: $model, agent: plain, on_success: done, on_reject: { to: b, max: 1 } }\n")
	if code != 200 || vr.OK {
		t.Fatalf("validate = %d ok=%v, want ok:false", code, vr.OK)
	}
	if !strings.Contains(strings.Join(vr.Errors, " "), "on_reject can never fire") {
		t.Errorf("errors = %v, want a dead-on_reject error", vr.Errors)
	}

	// Reading a path nothing in the flow writes is refused too: a file of
	// the repository says so with repo:.
	code, vr = post("name: n\nversion: 5\nparameters: { harness: fake, model: a/b }\n" + agents +
		"main:\n  - { id: b, type: agent, harness: $harness, model: $model, agent: builder, input: { plan: { from: artifacts/nobody.md, type: file } }, on_success: done }\n")
	if code != 200 || vr.OK {
		t.Fatalf("validate = %d ok=%v, want ok:false", code, vr.OK)
	}
	if !strings.Contains(strings.Join(vr.Errors, " "), "nothing in this flow writes") {
		t.Errorf("errors = %v, want an unwritten-path error", vr.Errors)
	}

	// A legal-but-suspicious document still validates, with the finding as a
	// warning: the gate shows a merge request no route opens.
	code, vr = post("name: ok\nversion: 5\nparameters: { harness: fake, model: a/b }\n" + agents +
		"main:\n  - { id: b, type: agent, harness: $harness, model: $model, agent: plain }\n" +
		"  - { id: g, type: human_gate, question: \"Merge?\", input: { mr: { from: run.mr.url, type: link } }, on_success: done }\n")
	if code != 200 || !vr.OK {
		t.Fatalf("validate = %d ok=%v errors=%v, want ok:true", code, vr.OK, vr.Errors)
	}
	if !strings.Contains(strings.Join(vr.Warnings, " "), "a merge request is not opened on every path") {
		t.Errorf("warnings = %v, want an unopened-merge-request warning", vr.Warnings)
	}
}

// TestActionRegistryRoute: the flow editor's action picker is served from the
// compiled-in registry, with the signature it renders binding rows from.
func TestActionRegistryRoute(t *testing.T) {
	x := newConfEnv(t)
	resp, data := x.do(t, "GET", "/api/actions", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("actions = %d: %s", resp.StatusCode, data)
	}
	var acts []actionspec.Action
	if err := json.Unmarshal(data, &acts); err != nil {
		t.Fatal(err)
	}
	var mr *actionspec.Action
	for i := range acts {
		if acts[i].Slug == actionspec.CreateMR {
			mr = &acts[i]
		}
	}
	if mr == nil {
		t.Fatalf("no %s in %+v", actionspec.CreateMR, acts)
	}
	if mr.Title == "" || mr.Requires != actionspec.RequiresRepository || len(mr.Inputs) != 2 ||
		mr.Inputs[0].Name != "body" || !mr.Inputs[0].Required ||
		mr.Inputs[1].Name != "attachments" || mr.Inputs[1].Type != "files" || mr.Inputs[1].Required {
		t.Errorf("create_mr = %+v", mr)
	}
	if mr.Inputs[0].Type != "file" || mr.Inputs[0].DefaultPath == "" {
		t.Errorf("create_mr body = %+v, want a typed file port with a path to prefill", mr.Inputs[0])
	}
	if len(mr.Outputs) != 0 {
		t.Errorf("create_mr outputs = %+v, want none: its link is run.mr.url", mr.Outputs)
	}
}

// Validation carries the document's parameters and phases with the defaults
// applied, and validates a workshop's bound values when given.
func TestValidateFlowReportsParametersAndPhases(t *testing.T) {
	x := newConfEnv(t)
	doc := "name: p\nversion: 5\nparameters:\n  harness: fake\n  model: a/b\n  mode: { type: string, default: confirm, enum: [auto, confirm, manual] }\n  turns: { type: int, default: 3 }\n" +
		"agents:\n  - { name: b, prompt: build, outputs: [ { name: mr, type: file } ] }\n" +
		"main:\n  - { id: build, type: agent, harness: $harness, model: $model, agent: b, max_turns: $turns, output: { mr: { to: artifacts/mr.md, type: file } } }\n  - { id: mr, type: action, action: create_mr, input: { body: { from: artifacts/mr.md, type: file } } }\n" +
		"watchers:\n  - id: conflicts\n    on: { signal: mr_conflicts, start: $mode }\n    stages:\n      - { id: sync, type: action, action: sync_target }\n" +
		"outcomes:\n  - { id: shipped, on: mr_merged, then: done }\n"
	var vr struct {
		OK         bool     `json:"ok"`
		Errors     []string `json:"errors"`
		Parameters []struct {
			Name  string `json:"name"`
			Type  string `json:"type"`
			Known bool   `json:"known"`
		} `json:"parameters"`
		Refs []struct {
			Param, Stage, Field string
		} `json:"refs"`
		Phases []struct {
			ID      string `json:"id"`
			Kind    string `json:"kind"`
			Signal  string `json:"signal"`
			Start   string `json:"start"`
			Max     int    `json:"max"`
			Then    string `json:"then"`
			Subject bool   `json:"subject"`
			Stages  int    `json:"stages"`
		} `json:"phases"`
	}
	resp, data := x.do(t, "POST", "/api/flows/validate", map[string]any{"yaml": doc}, nil)
	if err := json.Unmarshal(data, &vr); err != nil || resp.StatusCode != 200 || !vr.OK {
		t.Fatalf("validate = %d %v ok=%v errors=%v", resp.StatusCode, err, vr.OK, vr.Errors)
	}
	if len(vr.Parameters) != 8 || vr.Parameters[0].Name != "harness" || !vr.Parameters[0].Known || vr.Parameters[2].Name != "mode" || vr.Parameters[3].Type != "int" {
		t.Errorf("parameters = %+v", vr.Parameters)
	}
	if len(vr.Refs) != 4 || len(vr.Phases) != 3 || vr.Phases[0].Kind != "main" || vr.Phases[0].Signal != "" || vr.Phases[0].Start != "manual" || vr.Phases[0].Max != -1 || vr.Phases[0].Stages != 2 ||
		vr.Phases[1].Start != "confirm" || !vr.Phases[1].Subject || vr.Phases[1].Max != -1 ||
		vr.Phases[2].Kind != "outcome" || vr.Phases[2].Then != "done" || vr.Phases[2].Stages != 0 || vr.Phases[2].Start != "auto" || vr.Phases[2].Subject {
		t.Errorf("refs = %+v phases = %+v", vr.Refs, vr.Phases)
	}
	// Bound values: a legal one changes the summary, an illegal one is an error.
	resp, data = x.do(t, "POST", "/api/flows/validate", map[string]any{"yaml": doc, "params": map[string]string{"mode": "manual"}}, nil)
	_ = json.Unmarshal(data, &vr)
	if resp.StatusCode != 200 || !vr.OK || vr.Phases[1].Start != "manual" {
		t.Errorf("bound validate = %d ok=%v phases=%+v", resp.StatusCode, vr.OK, vr.Phases)
	}
	resp, data = x.do(t, "POST", "/api/flows/validate", map[string]any{"yaml": doc, "params": map[string]string{"turns": "0"}}, nil)
	_ = json.Unmarshal(data, &vr)
	if resp.StatusCode != 200 || vr.OK || !strings.Contains(strings.Join(vr.Errors, " "), "max_turns must be > 0") {
		t.Errorf("bad binding validate = %d ok=%v errors=%v", resp.StatusCode, vr.OK, vr.Errors)
	}
}
