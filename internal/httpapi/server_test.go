package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/auth/authtest"
	"apothecary/internal/account/authz"
	"apothecary/internal/adapters/fake"
	"apothecary/internal/engine"
	"apothecary/internal/engine/ask"
	"apothecary/internal/engine/authsink"
	"apothecary/internal/engine/browsermcp"
	"apothecary/internal/engine/egress"
	"apothecary/internal/engine/mrs"
	"apothecary/internal/flow"
	"apothecary/internal/notices"
	"apothecary/internal/platform/secrets"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/notifyport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/project/channels"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/confstore/conftest"
	"apothecary/internal/project/resolution"
	"apothecary/internal/project/tickets"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/workspace/envcheck"
	"apothecary/internal/workspace/envstate"
	"apothecary/internal/workspace/resources"
	"apothecary/internal/workspace/runports"
	"apothecary/internal/workspace/services"
	"apothecary/internal/workspace/wsinfo"
)

const loopFlowDoc = `name: loop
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
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
  - { id: test,  type: command, run_ref: verify, on_fail: { to: build, max: 5 } }
`

// testProject is the id served by the test resolver (DESIGN2 §6.1).
const testProject = "prj-test"

// testUser owns everything the suite seeds; every request is made as them
// (a personal token, set by signIn and sent by do).
const testUser = "usr-test"

type env struct {
	e        *engine.Engine
	store    *event.MemStore
	envp     *fake.EnvProvisioner
	runner   *fake.AgentRunner
	repoHost *fake.RepoHost
	reg      *channels.Registry
	fakeCh   *fake.Channel
	res      *resolution.Resolution
	settings *varSettings
	srv      *Server
	ts       *httptest.Server
	// token is testUser's personal API token; users is the account store,
	// for tests that make a second account.
	token string
	users *auth.Mem
	// defaultFlow is what a ticket start naming nothing runs while the
	// workshop sets no default configuration ("" = none: ErrNoDefault).
	defaultFlow string
}

// engineConfs is the config store's configurations as the engine reads
// them, as cmd/apothecaryd adapts them; fallback, when set, is the ticket
// default of a workshop that sets none (the harnesses' flows are not in
// the store, so it cannot name them).
type engineConfs struct {
	conf     *confstore.Service
	fallback func() string
}

func toEngineConf(c confstore.Configuration) engine.Configuration {
	return engine.Configuration{ID: c.ID, Name: c.Name, FlowName: c.FlowName, Params: c.Params, Skillsets: c.Skillsets}
}

func (a engineConfs) Configuration(ctx context.Context, projectID, id string) (engine.Configuration, error) {
	c, err := a.conf.RunConfiguration(ctx, projectID, id)
	if errors.Is(err, confstore.ErrNotFound) {
		return engine.Configuration{}, fmt.Errorf("configuration %s: %w", id, engine.ErrNoConfiguration)
	}
	return toEngineConf(c), err
}

func (a engineConfs) DefaultConfiguration(ctx context.Context, projectID, kind, typ string) (engine.Configuration, bool, error) {
	c, ok, err := a.conf.DefaultConfiguration(ctx, projectID, kind, typ)
	if err != nil || ok {
		return toEngineConf(c), ok, err
	}
	if a.fallback != nil && kind == "ticket" {
		if name := a.fallback(); name != "" {
			return engine.Configuration{ID: "cfg-default", Name: "default", FlowName: name}, true, nil
		}
	}
	return engine.Configuration{}, false, nil
}

func (a engineConfs) FlowConfigured(ctx context.Context, projectID, flowName string) (bool, error) {
	return a.conf.FlowConfigured(ctx, projectID, flowName)
}

func (a engineConfs) Defaults(ctx context.Context, projectID string) ([]engine.ConfigurationDefault, error) {
	defs, err := a.conf.ListConfigurationDefaults(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var out []engine.ConfigurationDefault
	for _, d := range defs {
		c, err := a.conf.RunConfiguration(ctx, projectID, d.ConfigurationID)
		if err != nil {
			return nil, err
		}
		out = append(out, engine.ConfigurationDefault{Kind: d.Kind, Type: d.Type, Configuration: toEngineConf(c)})
	}
	if len(out) == 0 && a.fallback != nil {
		if name := a.fallback(); name != "" {
			out = append(out, engine.ConfigurationDefault{Kind: "ticket", Configuration: engine.Configuration{ID: "cfg-default", Name: "default", FlowName: name}})
		}
	}
	return out, nil
}

// signIn wires accounts onto the server: the test user (an admin) with a
// personal token every request carries. Called before the httptest server
// starts, by both harnesses.
func (x *env) signIn(t *testing.T) {
	t.Helper()
	x.users = auth.NewMem()
	svc := authtest.New(x.users)
	now := time.Now().UTC()
	if err := x.users.CreateUser(context.Background(), auth.User{
		ID: testUser, Handle: "tester", Email: "tester@example.test", Name: "Tester", Role: auth.RoleAdmin,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	secret, _, err := svc.NewToken(context.Background(), testUser, "tests", nil, auth.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	svc.CheckGrant = authz.ValidateGrant
	x.srv.Auth = svc
	az, err := authz.New(x.srv.Conf)
	if err != nil {
		t.Fatal(err)
	}
	x.srv.Authz = az
	x.token = secret
}

// authed stamps the test user's token on a request (unless it already
// carries an Authorization header — the shim's run token).
func (x *env) authed(req *http.Request) *http.Request {
	if req.Header.Get("Authorization") == "" && x.token != "" {
		req.Header.Set("Authorization", "Bearer "+x.token)
	}
	return req
}

// varSettings is a mutable engine.SettingsSource for tests.
type varSettings struct{ L engine.Limits }

func (v *varSettings) Limits(context.Context) (engine.Limits, error) { return v.L, nil }

func newEnv(t *testing.T, cfg engine.Config, docs ...string) *env {
	t.Helper()
	return newEnvWith(t, cfg, nil, docs...)
}

// newEnvWith is newEnv with the engine's Deps adjusted by opt.
func newEnvWith(t *testing.T, cfg engine.Config, opt func(*engine.Deps), docs ...string) *env {
	t.Helper()
	x := &env{
		store:       event.NewMemStore(),
		envp:        fake.NewEnvProvisioner(),
		runner:      &fake.AgentRunner{},
		repoHost:    &fake.RepoHost{},
		reg:         channels.NewRegistry(),
		fakeCh:      &fake.Channel{},
		defaultFlow: "loop",
	}
	x.reg.Register("test", func(map[string]any) (notifyport.NotificationChannel, error) {
		return x.fakeCh, nil
	})
	flows := flow.MapSource{}
	if len(docs) == 0 {
		docs = []string{loopFlowDoc}
	}
	for _, d := range docs {
		f, err := flow.Parse("t.yaml", []byte(d))
		if err != nil {
			t.Fatal(err)
		}
		flows[f.Name] = f
	}
	x.res = &resolution.Resolution{
		ProjectID:    testProject,
		ProjectName:  "test",
		UserID:       testUser,
		RepoRef:      repoport.RepoRef{URL: "https://gitlab.local/g/p.git", DefaultBranch: "main", Locator: "1"},
		AgentsMDPath: "AGENTS.md",
		Commands:     map[string]string{"verify": "make lint && make test"},
		HarnessKind:  "fake",
		Envp:         x.envp,
		Runner:       x.runner,
		RepoHost:     x.repoHost,
	}
	x.settings = &varSettings{L: engine.Limits{MaxConcurrentRuns: 3, MaxEnvironments: 6}}
	if cfg.MRPollInterval == 0 {
		cfg.MRPollInterval = 5 * time.Millisecond
	}
	// The config store, seeded with the test project the static resolver
	// already serves: the ticket routes and the configurations read it.
	key, err := secrets.ParseKey(secrets.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	conf := confstore.New(confstore.NewMem(), key)
	x.e, x.srv = wire(t, engine.Deps{
		Config: cfg, Store: x.store, Resolver: resolution.StaticResolver{R: x.res}, Flows: flows,
		Settings: x.settings, Channels: []notifyport.NotificationChannel{x.reg},
		Configurations: engineConfs{conf: conf, fallback: func() string { return x.defaultFlow }},
	}, opt, x.reg, cfg.RunsDir)
	x.srv.Conf = conf
	// The workshop's stored side, as the static resolution has it: a
	// configuration's save check reads it (harnesses, commands).
	harness, err := conf.CreateIntegration(t.Context(), confstore.Integration{UserID: testUser, Port: confstore.PortHarness, Kind: "fake", Name: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	conftest.SeedProject(t, x.srv.Conf, confstore.Project{ID: testProject, UserID: testUser, Name: "test",
		HarnessIDs: []string{harness.ID}, Commands: x.res.Commands})
	x.srv.Live = tickets.NewLive(x.srv.Conf, nil)
	x.srv.Notices = &notices.Service{Store: notices.NewMemStore()}
	x.signIn(t)
	x.ts = httptest.NewServer(x.srv.Handler())
	t.Cleanup(x.ts.Close)
	return x
}

// wire builds the engine over d and the server over it, with the services
// the daemon shares between them built first, as cmd/apothecaryd does. opt
// adjusts d before the engine is built; the server takes what it shares
// (env state, login sink, browser) from d as opt left it.
func wire(t *testing.T, d engine.Deps, opt func(*engine.Deps), reg *channels.Registry, runsDir string) (*engine.Engine, *Server) {
	t.Helper()
	runs := &run.Reader{Store: d.Store}
	portsSvc := runports.New(runs, d.Resolver, nil, runports.Config{}, nil)
	browserSvc := browsermcp.New(runs, d.Resolver, nil)
	d.RunPorts = portsSvc
	d.EnvState = envstate.New(runs, d.Resolver, nil, nil)
	d.AuthSink = authsink.New(runs, d.Resolver, nil, nil)
	d.Teardown = []engine.EnvTeardown{portsSvc, browserSvc}
	if opt != nil {
		opt(&d)
	}
	browserSvc.Browser = d.Browser
	e := engine.New(d)
	t.Cleanup(e.Shutdown)
	srv := New(e, d.Store, reg, runsDir)
	srv.Pings = EventPingStore{Store: d.Store}
	srv.MRs = mrs.New(d.Resolver, runs)
	srv.Resources = resources.New(runs, d.Resolver, nil, nil)
	srv.EnvState = d.EnvState
	srv.Workspaces = wsinfo.New(runs, d.Resolver, d.EnvState)
	srv.EnvCheck = envcheck.NewRegistry(d.Resolver, e, d.Config.EngineURL)
	srv.Egress = egress.New(runs, d.Resolver, nil)
	srv.Ask = ask.New(runs, d.Resolver, e, ask.NewMemStore())
	srv.AuthSink = d.AuthSink
	srv.Ports = portsSvc
	srv.Browser = browserSvc
	srv.Services = services.New(runs, d.Resolver, e, portsSvc, nil)
	return e, srv
}

func TestExposePortEndpoint(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runID := x.createTicket(t, "T")

	// Bad port: 400 before touching the engine.
	res, _ := x.do(t, "POST", "/api/runs/"+runID+"/expose-port", map[string]any{"port": 0}, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad port status = %d", res.StatusCode)
	}
	// No relay configured on the fixture engine: honest 503.
	res, _ = x.do(t, "POST", "/api/runs/"+runID+"/expose-port", map[string]any{"port": 3000}, nil)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("relay-off status = %d", res.StatusCode)
	}
	// Ports listing always answers (empty without a relay).
	res, body := x.do(t, "GET", "/api/runs/"+runID+"/ports", nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ports":[]`) {
		t.Errorf("ports = %d %s", res.StatusCode, body)
	}
}

// seedIntegration puts an integration row of the test user's in the config
// store, for routes addressed by integration id.
func (x *env) seedIntegration(t *testing.T, id, port string) {
	t.Helper()
	if err := x.srv.Conf.DB().UpsertIntegration(context.Background(), confstore.StoredIntegration{
		ID: id, UserID: testUser, Port: port, Kind: "fake", Name: id,
		Config: map[string]any{}, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

func (x *env) do(t *testing.T, method, path string, body any, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, x.ts.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(x.authed(req))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, data
}

// newTicket creates a ticket on the test workshop's internal tracker (no
// run) and returns its id — its key too. branch "" = none.
func (x *env) newTicket(t *testing.T, title, branch string) string {
	t.Helper()
	return x.newTicketOn(t, testProject, title, branch)
}

// newTicketOn is newTicket on another workshop of the test user's.
func (x *env) newTicketOn(t *testing.T, projectID, title, branch string) string {
	t.Helper()
	body := map[string]string{"title": title, "goal": "g"}
	if branch != "" {
		body["base_branch"] = branch
	}
	resp, data := x.do(t, "POST", "/api/projects/"+projectID+"/tickets", body, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ticket = %d: %s", resp.StatusCode, data)
	}
	got := decode[TicketDetail](t, data)
	if got.TicketID == "" || got.Key != got.TicketID {
		t.Fatalf("bad ticket response: %s", data)
	}
	return got.TicketID
}

// ticketPath is a ticket's route on a workshop.
func ticketPath(projectID, key string) string {
	return "/api/projects/" + projectID + "/tickets/" + url.PathEscape(key)
}

// startRun starts a run under a ticket of the test workshop, returning the
// raw response (some tests assert the capacity 409 here — capacity is
// checked at run start, not ticket creation).
func (x *env) startRun(t *testing.T, key, flow string) (*http.Response, []byte) {
	t.Helper()
	var body any
	if flow != "" {
		body = map[string]string{"flow": flow}
	}
	return x.do(t, "POST", ticketPath(testProject, key)+"/runs", body, nil)
}

// startedRun reads a run start's answer.
func startedRun(t *testing.T, resp *http.Response, data []byte) string {
	t.Helper()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start run = %d: %s", resp.StatusCode, data)
	}
	out := decode[RunRef](t, data)
	if out.RunID == "" {
		t.Fatalf("bad run response: %s", data)
	}
	return out.RunID
}

// createTicketFlow files a ticket and starts a run on a named flow, returning
// the run id — the common "give me a running run" path.
func (x *env) createTicketFlow(t *testing.T, title, flow string) string {
	t.Helper()
	resp, data := x.startRun(t, x.newTicket(t, title, ""), flow)
	return startedRun(t, resp, data)
}

func (x *env) createTicket(t *testing.T, title string) string {
	return x.createTicketFlow(t, title, "loop")
}

// runOnProject creates a ticket on an arbitrary workshop (confEnv tests use
// a wizard-created one, not testProject) and starts its run there,
// returning the run id.
func (x *env) runOnProject(t *testing.T, projectID, title string) string {
	t.Helper()
	key := x.newTicketOn(t, projectID, title, "")
	resp, data := x.do(t, "POST", ticketPath(projectID, key)+"/runs", nil, nil)
	return startedRun(t, resp, data)
}

// configure makes a configuration of flowName (one the workshop's owner's
// library or the built-ins resolve) on a workshop, as its owner, returning
// its id.
func (x *env) configure(t *testing.T, projectID, name, flowName string, params map[string]string) string {
	t.Helper()
	data := x.expect(t, "configuration "+name, nil, "POST", "/api/projects/"+projectID+"/configurations",
		ConfigurationRequest{Name: name, FlowName: flowName, Params: params}, http.StatusCreated)
	return decode[confstore.ConfigurationView](t, data).ID
}

// builderParams are values for what the built-in builder leaves unbound
// (its model and its tracker statuses), so a configuration of it saves.
func builderParams(more ...string) map[string]string {
	p := map[string]string{"harness": "fake", "model": "fake/model", "todo_status": "To do", "in_progress_status": "In progress",
		"in_review_status": "In review", "done_status": "Done"}
	for i := 0; i+1 < len(more); i += 2 {
		p[more[i]] = more[i+1]
	}
	return p
}

// TestTicketEntityFlow drives the ticket-first path end to end: create a
// ticket, start a run under it, and confirm the run is linked (ticket_id) and
// filterable by ?ticket=.
func TestTicketEntityFlow(t *testing.T) {
	x := newEnv(t, engine.Config{})

	tid := x.newTicket(t, "Add a health endpoint", "fix/task-9")

	// The ticket is a real, gettable entity carrying the base branch, by
	// its key on the workshop and as a record by id.
	resp, data := x.do(t, "GET", ticketPath(testProject, tid), nil, nil)
	if got := decode[TicketDetail](t, data); resp.StatusCode != http.StatusOK || got.BaseBranch != "fix/task-9" || !got.Internal {
		t.Fatalf("get ticket = %d: %s", resp.StatusCode, data)
	}
	resp, data = x.do(t, "GET", "/api/tickets/"+tid, nil, nil)
	rec := decode[TicketRecord](t, data)
	if resp.StatusCode != http.StatusOK || rec.Ticket.BaseBranch != "fix/task-9" || rec.Key != tid ||
		len(rec.Workshops) != 1 || rec.Workshops[0].ID != testProject || rec.Source == nil || rec.Source.Kind != confstore.KindInternal {
		t.Fatalf("ticket record = %s", data)
	}

	// Start a run under it; the run derives its suffixed branch and links back.
	resp, data = x.startRun(t, tid, "loop")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start run = %d: %s", resp.StatusCode, data)
	}
	var out struct {
		RunID string `json:"run_id"`
	}
	_ = json.Unmarshal(data, &out)

	// GET /api/runs?ticket=<id> returns exactly this run, linked + suffixed.
	_, data = x.do(t, "GET", "/api/runs?ticket="+tid, nil, nil)
	var views []run.View
	if err := json.Unmarshal(data, &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].RunID != out.RunID {
		t.Fatalf("runs?ticket = %+v, want the one run", views)
	}
	if views[0].TicketID != tid {
		t.Errorf("run.ticket_id = %q, want %q", views[0].TicketID, tid)
	}
	if !strings.HasPrefix(views[0].Branch, "fix/task-9-") {
		t.Errorf("run.branch = %q, want fix/task-9-<tail>", views[0].Branch)
	}
}

func TestPostRebuild(t *testing.T) {
	x := newEnv(t, engine.Config{})

	// Unknown run → 404.
	resp, _ := x.do(t, "POST", "/api/runs/nope/rebuild", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown run rebuild = %d, want 404", resp.StatusCode)
	}

	// A completed run whose provisioner doesn't support rebuild → 409. (The
	// fake envp has no Rebuild; the 202 happy path is engine-tested.)
	runID := x.createTicket(t, "T")
	x.e.Wait(runID)
	resp, data := x.do(t, "POST", "/api/runs/"+runID+"/rebuild", nil, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("unsupported rebuild = %d (%s), want 409", resp.StatusCode, data)
	}
}

func TestPostOpenEditor(t *testing.T) {
	x := newEnv(t, engine.Config{})
	// The bare test engine has no port relay, so OpenEditor short-circuits to
	// ErrPortsOff → 503. This asserts the route + error mapping are wired; the
	// 200 / idempotent / unsupported behavior is engine-tested (editor_test).
	runID := x.createTicket(t, "T")
	x.e.Wait(runID)
	resp, data := x.do(t, "POST", "/api/runs/"+runID+"/open-editor", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("open-editor (no relay) = %d (%s), want 503", resp.StatusCode, data)
	}
}

func TestTicketRunsAndDetail(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runID := x.createTicket(t, "Add search")
	x.e.Wait(runID)

	resp, data := x.do(t, "GET", "/api/runs", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/runs = %d", resp.StatusCode)
	}
	var views []run.View
	if err := json.Unmarshal(data, &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].RunID != runID || views[0].State != run.Completed {
		t.Errorf("runs = %+v", views)
	}

	resp, data = x.do(t, "GET", "/api/runs/"+runID, nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET run = %d", resp.StatusCode)
	}
	var detail struct {
		Run    run.View          `json:"run"`
		Events []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Run.TicketTitle != "Add search" || len(detail.Events) < 5 {
		t.Errorf("detail = %+v (%d events)", detail.Run, len(detail.Events))
	}

	resp, _ = x.do(t, "GET", "/api/runs/nope", nil, nil)
	if resp.StatusCode != 404 {
		t.Errorf("unknown run = %d, want 404", resp.StatusCode)
	}
}

func TestSSEReplayAndLive(t *testing.T) {
	x := newEnv(t, engine.Config{})
	block := make(chan struct{})
	x.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		<-block
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	runID := x.createTicket(t, "T")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", x.ts.URL+"/api/runs/"+runID+"/events?after_seq=1", nil)
	resp, err := http.DefaultClient.Do(x.authed(req))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type = %q", ct)
	}

	sc := bufio.NewScanner(resp.Body)
	var types []string
	var firstSeq int64
	readEvent := func() event.Event {
		t.Helper()
		var ev event.Event
		for sc.Scan() {
			line := sc.Text()
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					t.Fatalf("bad SSE data %q: %v", data, err)
				}
				return ev
			}
		}
		t.Fatal("stream ended early")
		return ev
	}
	ev := readEvent() // replay starts after seq 1
	firstSeq = ev.Seq
	types = append(types, string(ev.Type))
	if firstSeq != 2 {
		t.Errorf("first streamed seq = %d, want 2 (after_seq=1)", firstSeq)
	}

	close(block) // run continues; live events must arrive on the same stream
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ev := readEvent()
		types = append(types, string(ev.Type))
		if ev.Type == event.TypeRunCompleted {
			break
		}
	}
	if types[len(types)-1] != string(event.TypeRunCompleted) {
		t.Errorf("stream types = %v, want trailing run_completed", types)
	}
}

// TestShimProtocol drives the full §10 contract over HTTP: POST with token
// → 204 + X-Ping-ID (hold expired) → GET re-poll → 200 with the answer.
func TestShimProtocol(t *testing.T) {
	x := newEnv(t, engine.Config{}, `name: ping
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
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
`)
	x.srv.HoldTimeout = 5 * time.Millisecond

	// shimCall avoids t.Fatal (this runs on a non-test goroutine).
	shimCall := func(method, path string, body any, token string) (*http.Response, []byte, error) {
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return nil, nil, err
			}
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, x.ts.URL+path, rd)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, data, nil
	}
	runIDCh := make(chan string, 1)
	gotAnswer := make(chan string, 1)
	fail := func(format string, args ...any) (agentport.AgentResult, error) {
		err := fmt.Errorf(format, args...)
		gotAnswer <- "SHIM ERROR: " + err.Error()
		return agentport.AgentResult{}, err
	}
	x.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		runID := <-runIDCh
		token := x.e.RunToken(runID)

		resp, data, err := shimCall("POST", "/api/runs/"+runID+"/pings",
			map[string]string{"type": "blocker", "question": "migration destroys data — proceed?"}, token)
		if err != nil {
			return fail("POST ping: %v", err)
		}
		if resp.StatusCode != http.StatusNoContent {
			// The answer arrived within the hold window (fast path);
			// the test delays its answer to make this practically impossible.
			return fail("POST ping = %d (%s), want 204", resp.StatusCode, data)
		}
		pid := resp.Header.Get("X-Ping-ID")
		if pid == "" {
			return fail("no X-Ping-ID header")
		}
		for { // shim re-poll loop
			resp, data, err := shimCall("GET", "/api/runs/"+runID+"/pings/"+pid, nil, token)
			if err != nil {
				return fail("re-poll: %v", err)
			}
			if resp.StatusCode == http.StatusNoContent {
				continue
			}
			if resp.StatusCode != http.StatusOK {
				return fail("re-poll = %d (%s)", resp.StatusCode, data)
			}
			var out struct {
				Answer  string         `json:"answer"`
				Text    string         `json:"text"`
				Content map[string]any `json:"content"`
			}
			if err := json.Unmarshal(data, &out); err != nil {
				return fail("re-poll body: %v", err)
			}
			// text is the engine-composed answer the shim hands the agent
			// verbatim; a lone free-text field composes to its value, which
			// the content carries raw (what an ACP elicitation is answered
			// with).
			if out.Answer != "accept" || out.Text != out.Content["answer"] {
				return fail("composed text = %q, answer = %q, content = %v", out.Text, out.Answer, out.Content)
			}
			gotAnswer <- out.Text
			return agentport.AgentResult{TurnsUsed: 1}, nil
		}
	}

	runID := x.createTicketFlow(t, "T", "ping")
	runIDCh <- runID

	// Inbox shows the pending ping; answer it via the CPUI endpoint.
	var pid string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && pid == "" {
		_, data := x.do(t, "GET", "/api/pings?status=pending", nil, nil)
		var pings []struct {
			PingID string `json:"ping_id"`
			Type   string `json:"type"`
		}
		_ = json.Unmarshal(data, &pings)
		if len(pings) > 0 {
			if pings[0].Type != "blocker" {
				t.Fatalf("inbox ping = %+v", pings[0])
			}
			pid = pings[0].PingID
		}
		time.Sleep(2 * time.Millisecond)
	}
	if pid == "" {
		t.Fatal("ping never reached the inbox")
	}
	// Let the first long-poll hold (5 ms) expire so the 204 + re-poll path
	// is what the shim actually exercises.
	time.Sleep(100 * time.Millisecond)
	resp, data := x.do(t, "POST", "/api/pings/"+pid+"/answer", map[string]any{"answer": "accept", "content": map[string]any{"answer": "yes, staging data only"}}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("answer = %d: %s", resp.StatusCode, data)
	}
	if got := <-gotAnswer; got != "yes, staging data only" {
		t.Errorf("shim received %q", got)
	}
	x.e.Wait(runID)

	// Re-answer after the run ended → 404: the engine prunes a finished
	// run's pings (they would otherwise be permanently unanswerable inbox
	// zombies). A double answer while the run is live is refused with 409
	// via the answered flag.
	resp, _ = x.do(t, "POST", "/api/pings/"+pid+"/answer", map[string]any{"answer": "accept", "content": map[string]any{"answer": "again"}}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("post-run answer = %d, want 404", resp.StatusCode)
	}
}

func TestPingAuthRequired(t *testing.T) {
	x := newEnv(t, engine.Config{})
	block := make(chan struct{})
	x.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		<-block
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	runID := x.createTicket(t, "T")
	defer close(block)

	for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer wrong"}} {
		resp, _ := x.do(t, "POST", "/api/runs/"+runID+"/pings",
			map[string]string{"type": "clarification", "question": "q"}, hdr)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("hdr %v: status = %d, want 401", hdr, resp.StatusCode)
		}
	}
}

func TestObservedPortsEndpoint(t *testing.T) {
	x := newEnv(t, engine.Config{})
	block := make(chan struct{})
	x.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		<-block
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	runID := x.createTicket(t, "T")
	defer close(block)

	// Run-token auth, like the ping endpoints.
	for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer wrong"}} {
		resp, _ := x.do(t, "POST", "/api/runs/"+runID+"/observed-ports",
			map[string]any{"ports": []map[string]any{{"port": 3000}}}, hdr)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("hdr %v: status = %d, want 401", hdr, resp.StatusCode)
		}
	}

	// The run loop mints the token as it starts, which can trail the
	// creation response: wait for it rather than race it.
	var token string
	for deadline := time.Now().Add(5 * time.Second); token == "" && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		token = x.e.RunToken(runID)
	}
	tok := map[string]string{"Authorization": "Bearer " + token}
	resp, _ := x.do(t, "POST", "/api/runs/"+runID+"/observed-ports",
		map[string]any{"ports": []map[string]any{{"port": 3000, "process": "node"}, {"port": 0}}}, tok)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("report status = %d, want 204", resp.StatusCode)
	}

	// The discovered (but unexposed) port surfaces in the ports listing; the
	// out-of-range :0 was dropped.
	_, body := x.do(t, "GET", "/api/runs/"+runID+"/ports", nil, nil)
	var got struct {
		Observed []struct {
			Port    int    `json:"port"`
			Process string `json:"process"`
		} `json:"observed"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("bad body %s: %v", body, err)
	}
	if len(got.Observed) != 1 || got.Observed[0].Port != 3000 || got.Observed[0].Process != "node" {
		t.Errorf("observed = %+v, want one {3000 node}", got.Observed)
	}

	// Oversize list is refused.
	big := make([]map[string]any, 129)
	for i := range big {
		big[i] = map[string]any{"port": 1000 + i}
	}
	resp, _ = x.do(t, "POST", "/api/runs/"+runID+"/observed-ports", map[string]any{"ports": big}, tok)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("oversize status = %d, want 400", resp.StatusCode)
	}
}

func TestAbortAndArchiveAndCapacity(t *testing.T) {
	x := newEnv(t, engine.Config{})
	x.settings.L.MaxEnvironments = 1
	if _, err := x.reg.Add(testUser, "test", nil); err != nil {
		t.Fatal(err)
	}
	runID := x.createTicket(t, "first")
	x.e.Wait(runID) // completed; env kept until archive/reaper

	// Env cap reached → 409 naming the archivable run + blocker notification.
	// Capacity is checked at run start, so the ticket is fine but its run 409s.
	resp, data := x.startRun(t, x.newTicket(t, "second", ""), "loop")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("at capacity = %d: %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), runID) {
		t.Errorf("409 body should name archivable run: %s", data)
	}
	sent := x.fakeCh.Sent()
	if len(sent) != 1 || sent[0].Type != "blocker" || !strings.Contains(sent[0].Body, runID) {
		t.Errorf("blocker notification = %+v", sent)
	}

	// Archive frees the env; ticket now accepted.
	resp, data = x.do(t, "POST", "/api/runs/"+runID+"/archive", nil, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("archive = %d: %s", resp.StatusCode, data)
	}
	if len(x.envp.Destroyed) != 1 {
		t.Errorf("archive destroyed %d envs, want 1", len(x.envp.Destroyed))
	}
	id2 := x.createTicket(t, "second")
	x.e.Wait(id2)

	// Abort an in-flight run via the API.
	block := make(chan struct{})
	x.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		close(block)
		<-ctx.Done()
		return agentport.AgentResult{}, ctx.Err()
	}
	// Second env still live → archive id2 first to stay under the cap.
	if resp, _ := x.do(t, "POST", "/api/runs/"+id2+"/archive", nil, nil); resp.StatusCode != 202 {
		t.Fatalf("archive id2 = %d", resp.StatusCode)
	}
	id3 := x.createTicket(t, "third")
	<-block
	if resp, _ := x.do(t, "POST", "/api/runs/"+id3+"/abort", nil, nil); resp.StatusCode != 202 {
		t.Fatalf("abort = %d", resp.StatusCode)
	}
	x.e.Wait(id3)
	// An aborted run is ABANDONED: a person stopping the work is a decision,
	// not an engine fault (PLAN5 M24).
	_, data = x.do(t, "GET", "/api/runs/"+id3, nil, nil)
	if !strings.Contains(string(data), `"state":"abandoned"`) || strings.Contains(string(data), `"archived_at"`) {
		t.Errorf("aborted run detail: %s", data)
	}

	// Archiving a non-terminal (never-started) run → 409; unknown → 404.
	if resp, _ := x.do(t, "POST", "/api/runs/nope/archive", nil, nil); resp.StatusCode != 404 {
		t.Errorf("archive unknown = %d, want 404", resp.StatusCode)
	}
}

// The abort's body is optional; asking for the archive in it archives the
// run once its loop has abandoned it, and destroys its workspace.
func TestAbortCanArchive(t *testing.T) {
	x := newEnv(t, engine.Config{})
	if _, err := x.reg.Add(testUser, "test", nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		body     any
		archive  bool
		destroys int
	}{
		{"no body", nil, false, 0},
		{"an empty body", map[string]any{}, false, 0},
		{"archive", map[string]any{"archive": true}, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			block := make(chan struct{})
			x.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
				close(block)
				<-ctx.Done()
				return agentport.AgentResult{}, ctx.Err()
			}
			id := x.createTicket(t, c.name)
			<-block
			destroyed := len(x.envp.Destroyed)
			if resp, data := x.do(t, "POST", "/api/runs/"+id+"/abort", c.body, nil); resp.StatusCode != http.StatusAccepted {
				t.Fatalf("abort = %d: %s", resp.StatusCode, data)
			}
			x.e.Wait(id)
			_, data := x.do(t, "GET", "/api/runs/"+id, nil, nil)
			if !strings.Contains(string(data), `"state":"abandoned"`) || strings.Contains(string(data), `"archived_at"`) != c.archive {
				t.Errorf("aborted run detail: %s", data)
			}
			if got := len(x.envp.Destroyed) - destroyed; got != c.destroys {
				t.Errorf("destroyed %d workspaces", got)
			}
		})
	}
}

// The abort cannot be taken back, so a body it cannot read (malformed,
// mistyped, oversized, more than one value) is a 400 that aborts nothing:
// the run keeps going, and an abort that can be read still stops it.
func TestAbortRefusesABodyItCannotRead(t *testing.T) {
	x := newEnv(t, engine.Config{})
	if _, err := x.reg.Add(testUser, "test", nil); err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	x.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		close(block)
		<-ctx.Done()
		return agentport.AgentResult{}, ctx.Err()
	}
	id := x.createTicket(t, "bad abort bodies")
	<-block
	for name, body := range map[string]string{
		"malformed":     `{"archive":`,
		"a string flag": `{"archive":"true"}`,
		"not an object": `"archive"`,
		"two values":    `{"archive":true} {}`,
		"oversized":     `{"pad":"` + strings.Repeat("x", 1<<20) + `"}`,
	} {
		req, err := http.NewRequest("POST", x.ts.URL+"/api/runs/"+id+"/abort", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(x.authed(req))
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "invalid JSON body") {
			t.Errorf("%s: abort = %d %s", name, resp.StatusCode, data)
		}
	}
	if _, data := x.do(t, "GET", "/api/runs/"+id, nil, nil); strings.Contains(string(data), `"state":"abandoned"`) {
		t.Fatalf("a refused abort abandoned the run: %s", data)
	}
	if resp, data := x.do(t, "POST", "/api/runs/"+id+"/abort", map[string]any{"archive": true}, nil); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("abort after the refused ones = %d: %s", resp.StatusCode, data)
	}
	x.e.Wait(id)
	if _, data := x.do(t, "GET", "/api/runs/"+id, nil, nil); !strings.Contains(string(data), `"state":"abandoned"`) || !strings.Contains(string(data), `"archived_at"`) {
		t.Errorf("aborted run detail: %s", data)
	}
}

func TestChannelsCRUD(t *testing.T) {
	x := newEnv(t, engine.Config{})

	resp, data := x.do(t, "POST", "/api/channels",
		map[string]any{"kind": "test", "room_id": "!ops:matrix.local"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add channel = %d: %s", resp.StatusCode, data)
	}
	var entry channels.Entry
	if err := json.Unmarshal(data, &entry); err != nil || entry.ID == "" || entry.Kind != "test" {
		t.Fatalf("entry = %s", data)
	}
	if entry.Config["room_id"] != "!ops:matrix.local" {
		t.Errorf("config = %+v", entry.Config)
	}

	_, data = x.do(t, "GET", "/api/channels", nil, nil)
	var list []channels.Entry
	if err := json.Unmarshal(data, &list); err != nil || len(list) != 1 {
		t.Fatalf("list = %s", data)
	}

	if resp, _ := x.do(t, "POST", "/api/channels", map[string]any{"kind": "carrier-pigeon"}, nil); resp.StatusCode != 400 {
		t.Errorf("unknown kind = %d, want 400", resp.StatusCode)
	}
	if resp, _ := x.do(t, "DELETE", "/api/channels/"+entry.ID, nil, nil); resp.StatusCode != 204 {
		t.Errorf("delete = %d, want 204", resp.StatusCode)
	}
	if resp, _ := x.do(t, "DELETE", "/api/channels/"+entry.ID, nil, nil); resp.StatusCode != 404 {
		t.Errorf("double delete = %d, want 404", resp.StatusCode)
	}
}

func TestLogsEndpoint(t *testing.T) {
	dir := t.TempDir()
	files := newTestFiles(t, 1<<20, []string{"text/*"}) // logs serve from snapshots (DESIGN-FILES §5.4)
	x := newEnvWith(t, engine.Config{RunsDir: dir}, files.deps)
	files.serve(x)
	x.envp.ExecFunc = func(env *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		if strings.Contains(cmd.Script, "make lint") {
			return envport.ExecResult{ExitCode: 0, Output: "=== RUN TestAll\n--- PASS: all 42 tests"}, nil
		}
		return envport.ExecResult{ExitCode: 0}, nil
	}
	runID := x.createTicket(t, "T")
	x.e.Wait(runID)

	resp, data := x.do(t, "GET", "/api/runs/"+runID+"/logs/test", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), "PASS: all 42 tests") {
		t.Errorf("log = %d %q", resp.StatusCode, data)
	}
	// Tail truncation via ?n=.
	_, data = x.do(t, "GET", "/api/runs/"+runID+"/logs/test?n=8", nil, nil)
	if string(data) != "42 tests" {
		t.Errorf("tail = %q, want last 8 bytes", data)
	}
	if resp, _ := x.do(t, "GET", "/api/runs/"+runID+"/logs/nosuch", nil, nil); resp.StatusCode != 404 {
		t.Errorf("unknown stage log = %d, want 404", resp.StatusCode)
	}
}

// TestPingArtifact serves a gate's reviewed document from its raise-time
// snapshot: 200 with content for file payloads, 404 for unknown pings. The
// content comes from the record, not the live workspace (DESIGN-FILES §5.2).
func TestPingArtifact(t *testing.T) {
	stores := newTestFiles(t, 1<<20, []string{"text/*"})
	x := newEnvWith(t, engine.Config{}, stores.deps, `name: gated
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
  - { id: plan, type: agent, harness: $harness, model: $model, agent: planner, output: { plan: { to: artifacts/plan.md, type: file } } }
  - { id: gate, type: human_gate, question: "Approve the plan?", input: { doc: { from: artifacts/plan.md, type: file } },
      on_reject: { to: plan, max: 2 } }
`)
	stores.serve(x)
	x.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		if err := x.envp.WriteFile(ctx, call.Env, "/apothecary/run/artifacts/plan.md", []byte("# Plan\n\n## Steps\ndo things\n"), 0o644); err != nil {
			return agentport.AgentResult{}, err
		}
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	x.createTicketFlow(t, "T", "gated")

	var pid string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && pid == "" {
		_, d := x.do(t, "GET", "/api/pings?status=pending", nil, nil)
		var pings []struct {
			PingID string `json:"ping_id"`
		}
		_ = json.Unmarshal(d, &pings)
		if len(pings) > 0 {
			pid = pings[0].PingID
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pid == "" {
		t.Fatal("no gate ping appeared")
	}

	// The files list is the review workbench's ONE fetch: primary first,
	// each captured ref carrying its snapshot id.
	resp, data := x.do(t, "GET", "/api/pings/"+pid+"/files", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("files list = %d: %s", resp.StatusCode, data)
	}
	var files struct {
		Files []struct {
			Path       string `json:"path"`
			SnapshotID string `json:"snapshot_id"`
			Captured   bool   `json:"captured"`
		} `json:"files"`
		Link string `json:"link"`
	}
	_ = json.Unmarshal(data, &files)
	if len(files.Files) != 1 || files.Files[0].Path != "artifacts/plan.md" ||
		!files.Files[0].Captured || files.Files[0].SnapshotID == "" || files.Link != "" {
		t.Fatalf("files = %s", data)
	}

	// The reviewed document's content comes from its raise-time snapshot.
	resp, body := x.do(t, "GET", "/api/snapshots/"+files.Files[0].SnapshotID, nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "## Steps") {
		t.Errorf("snapshot bytes = %d %q", resp.StatusCode, body)
	}

	resp, _ = x.do(t, "GET", "/api/pings/nope/files", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown ping files = %d, want 404", resp.StatusCode)
	}
}

// TestPingHistory covers the PLAN4 M15 durable surface: answered pings
// stay queryable with both sides of the exchange and their stage.
func TestPingHistory(t *testing.T) {
	x := newEnv(t, engine.Config{}, `name: gated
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
  - { id: plan, type: agent, harness: $harness, model: $model, agent: planner, output: { plan: { to: artifacts/plan.md, type: file } } }
  - { id: gate, type: human_gate, question: "Approve the plan?", input: { doc: { from: artifacts/plan.md, type: file } },
      on_reject: { to: plan, max: 2 } }
`)
	x.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		_ = x.envp.WriteFile(ctx, call.Env, "/apothecary/run/artifacts/plan.md", []byte("# P\n"), 0o644)
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	x.createTicketFlow(t, "T", "gated")

	var pid string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && pid == "" {
		_, d := x.do(t, "GET", "/api/pings", nil, nil)
		var pings []run.PingView
		_ = json.Unmarshal(d, &pings)
		if len(pings) > 0 {
			pid = pings[0].PingID
			if pings[0].StageID != "gate" || pings[0].Status != "pending" {
				t.Errorf("pending ping = %+v", pings[0])
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pid == "" {
		t.Fatal("no ping appeared in the projection list")
	}

	resp, _ := x.do(t, "POST", "/api/pings/"+pid+"/answer", map[string]string{"answer": "approve"}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("answer = %d", resp.StatusCode)
	}

	// History: the pair survives the answer (and the run's end).
	deadline = time.Now().Add(5 * time.Second)
	var got run.PingView
	for time.Now().Before(deadline) {
		resp, d := x.do(t, "GET", "/api/pings/"+pid, nil, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("get ping = %d", resp.StatusCode)
		}
		_ = json.Unmarshal(d, &got)
		if got.Status == "answered" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got.Status != "answered" || got.Answer != "approve" || got.StageID != "gate" || got.AnsweredAt == nil {
		t.Errorf("stored ping = %+v", got)
	}
	_, d := x.do(t, "GET", "/api/pings?status=answered", nil, nil)
	var answered []run.PingView
	_ = json.Unmarshal(d, &answered)
	if len(answered) != 1 || answered[0].PingID != pid {
		t.Errorf("answered list = %+v", answered)
	}
	resp, _ = x.do(t, "GET", "/api/pings?status=bogus", nil, nil)
	if resp.StatusCode != 400 {
		t.Errorf("bogus status = %d", resp.StatusCode)
	}
}

// TestOptionPingOverHTTP: a question's form travels to the inbox,
// off-option answers are refused, and the recorded pair keeps the chosen
// option in the content.
func TestOptionPingOverHTTP(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runIDCh := make(chan string, 1)
	done := make(chan struct{})
	x.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		id := <-runIDCh
		p, err := x.e.RaisePing(id, "clarification", "pick a db", "", []string{"postgres", "sqlite"}, []string{"artifacts/dbs.md"})
		if err != nil {
			return agentport.AgentResult{}, err
		}
		p.Await(context.Background())
		close(done)
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	runID := x.createTicket(t, "T")
	runIDCh <- runID

	var ping run.PingView
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ping.PingID == "" {
		_, d := x.do(t, "GET", "/api/pings", nil, nil)
		var pings []run.PingView
		_ = json.Unmarshal(d, &pings)
		if len(pings) > 0 {
			ping = pings[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ping.PingID == "" {
		t.Fatal("no option ping appeared")
	}
	if ping.AnswerKind != "form" || ping.Form == nil || len(ping.Form.Fields[0].Options) != 2 || ping.PayloadRef != "artifacts/dbs.md" {
		t.Errorf("ping = %+v", ping)
	}

	resp, data := x.do(t, "POST", "/api/pings/"+ping.PingID+"/answer", map[string]any{"answer": "accept", "content": map[string]any{"answer": "mysql"}}, nil)
	if resp.StatusCode != 400 || !strings.Contains(string(data), "not one of the options") {
		t.Errorf("off-option = %d: %s", resp.StatusCode, data)
	}
	resp, _ = x.do(t, "POST", "/api/pings/"+ping.PingID+"/answer", map[string]any{"answer": "accept", "feedback": "keep it simple", "content": map[string]any{"answer": "sqlite"}}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("answer = %d", resp.StatusCode)
	}
	<-done
	x.e.Wait(runID)

	_, d := x.do(t, "GET", "/api/pings/"+ping.PingID, nil, nil)
	var stored run.PingView
	_ = json.Unmarshal(d, &stored)
	if stored.Answer != "accept" || stored.Content["answer"] != "sqlite" || stored.Feedback != "keep it simple" || stored.Form == nil {
		t.Errorf("stored = %+v", stored)
	}
}

// The read path overlays the reconciler's config-dirty hint on the list and
// the detail, like env_status.
func TestRunViewsCarryEnvDirty(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runID := x.createTicket(t, "Add search")
	x.e.Wait(runID)
	_, d := x.do(t, "GET", "/api/runs/"+runID, nil, nil)
	var detail struct {
		Run run.View `json:"run"`
	}
	_ = json.Unmarshal(d, &detail)
	if detail.Run.EnvID == "" || detail.Run.EnvDirty {
		t.Fatalf("setup: %+v", detail.Run)
	}
	x.envp.Dirty = map[envport.EnvID]bool{envport.EnvID(detail.Run.EnvID): true}
	if err := x.srv.EnvState.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, d = x.do(t, "GET", "/api/runs/"+runID, nil, nil)
	_ = json.Unmarshal(d, &detail)
	if !detail.Run.EnvDirty {
		t.Errorf("detail env_dirty = false after a dirty reconcile")
	}
	_, d = x.do(t, "GET", "/api/runs", nil, nil)
	var list []run.View
	_ = json.Unmarshal(d, &list)
	if len(list) != 1 || !list[0].EnvDirty {
		t.Errorf("list = %+v, want env_dirty on the one run", list)
	}
}

// TestRerunRun: a terminal run restarts as a FRESH run with the same
// ticket/flow/project; active runs refuse with 409, unknown runs 404.
func TestRerunRun(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runID := x.createTicket(t, "Add search")
	x.e.Wait(runID)

	resp, data := x.do(t, "POST", "/api/runs/"+runID+"/rerun", nil, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("restart = %d: %s", resp.StatusCode, data)
	}
	var out struct {
		RunID string `json:"run_id"`
	}
	_ = json.Unmarshal(data, &out)
	if out.RunID == "" || out.RunID == runID {
		t.Fatalf("new run id = %q", out.RunID)
	}
	x.e.Wait(out.RunID)
	_, d := x.do(t, "GET", "/api/runs/"+out.RunID, nil, nil)
	var detail struct {
		Run run.View `json:"run"`
	}
	_ = json.Unmarshal(d, &detail)
	if detail.Run.State != run.Completed || detail.Run.TicketTitle != "Add search" || detail.Run.FlowName != "loop" {
		t.Errorf("restarted run = %+v", detail.Run)
	}

	// Active runs refuse.
	block := make(chan struct{})
	x.runner.RunFunc = func(ctx context.Context, _ fake.RunCall) (agentport.AgentResult, error) {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	activeID := x.createTicket(t, "Busy")
	resp, _ = x.do(t, "POST", "/api/runs/"+activeID+"/rerun", nil, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("active restart = %d, want 409", resp.StatusCode)
	}
	close(block)
	x.e.Wait(activeID)

	resp, _ = x.do(t, "POST", "/api/runs/nope/rerun", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown restart = %d, want 404", resp.StatusCode)
	}
}

// TestWorkspaceLog: the live tail rides the optional ExecLogTailer
// capability (the fake provisioner records an in-memory transcript).
func TestWorkspaceLog(t *testing.T) {
	x := newEnv(t, engine.Config{})
	block := make(chan struct{})
	x.runner.RunFunc = func(ctx context.Context, _ fake.RunCall) (agentport.AgentResult, error) {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	runID := x.createTicket(t, "T")

	// While the agent stage is parked, bootstrap output is already visible.
	var got string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, data := x.do(t, "GET", "/api/runs/"+runID+"/workspace-log", nil, nil)
		if resp.StatusCode == 200 && strings.Contains(string(data), "git clone") {
			got = string(data)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(got, "git clone") || !strings.Contains(got, "--- [dir=") {
		t.Errorf("live log = %q", got)
	}
	close(block)
	x.e.Wait(runID)

	resp, _ := x.do(t, "GET", "/api/runs/nope/workspace-log", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown run = %d, want 404", resp.StatusCode)
	}
}

// TestEgressAllow: the "add to egress" button unblocks the live run (instant,
// via the provisioner's per-project gateway) and persists the host to the
// project's extra_domains.
func TestEgressAllow(t *testing.T) {
	x := newConfEnv(t)
	projectID := x.wizard(t)

	out := x.runOnProject(t, projectID, "T")

	resp, data := x.do(t, "POST", "/api/runs/"+out+"/egress-allow", map[string]string{"host": "models.dev"}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("allow = %d: %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), `"persisted":true`) {
		t.Errorf("allow response = %s", data)
	}
	// Persisted to the project's extra_domains.
	p, _ := x.conf.GetProject(t.Context(), projectID)
	if !slices.Contains(p.Workspace.ExtraDomains, "models.dev") {
		t.Errorf("extra_domains = %v", p.Workspace.ExtraDomains)
	}

	// Bad host shapes are refused.
	resp, _ = x.do(t, "POST", "/api/runs/"+out+"/egress-allow", map[string]string{"host": "http://x/y"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad host = %d, want 400", resp.StatusCode)
	}
}

// The shim asks for a SHORT grace hold so the tool call ends well inside any
// harness's timeout; the server clamps it to its own limit either way.
func TestHoldForClampsGraceHold(t *testing.T) {
	s := &Server{HoldTimeout: 55 * time.Second}
	for _, c := range []struct {
		ms   int
		want time.Duration
	}{
		{0, 55 * time.Second},     // unset: hold the maximum (pre-hold_ms shims)
		{-1, 55 * time.Second},    // nonsense: same
		{20000, 20 * time.Second}, // the shim's grace hold
		{90000, 55 * time.Second}, // never longer than the server allows
	} {
		if got := s.holdFor(c.ms); got != c.want {
			t.Errorf("holdFor(%d) = %s, want %s", c.ms, got, c.want)
		}
	}
}

// The ask_human long-poll: an expired hold (204) does NOT hand the turn
// back — the agent's turn stays live, blocked in the tool call, and the shim
// polls again. Only the engine parking the run (after the live hold) hands it
// back, and from then on the poll answers 410 so the call stops waiting.
func TestPingLongPollStaysLiveUntilTheRunParks(t *testing.T) {
	// The hold is the room the first poll has to land before the park: a
	// loaded CI runner can take a good part of it.
	x := newEnv(t, engine.Config{AskHumanHold: 500 * time.Millisecond}, `name: hold
version: 5
parameters: { harness: fake, model: fake/model }
agents:
  - name: builder
    prompt: build the thing
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
`)
	x.srv.HoldTimeout = 5 * time.Millisecond

	runIDCh := make(chan string, 1)
	statuses := make(chan []int, 1)
	x.runner.RunFunc = func(ctx context.Context, _ fake.RunCall) (agentport.AgentResult, error) {
		runID := <-runIDCh
		p, err := x.e.RaisePing(runID, "clarification", "which db?", "", nil, nil)
		if err != nil {
			return agentport.AgentResult{}, err
		}
		poll := func() int {
			req, _ := http.NewRequest("GET", x.ts.URL+"/api/runs/"+runID+"/pings/"+p.ID, nil)
			req.Header.Set("Authorization", "Bearer "+x.e.RunToken(runID))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return -1
			}
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			return resp.StatusCode
		}
		var seen []int
		seen = append(seen, poll()) // still open: 204, and the turn is NOT handed back
		if p.HandedBack() {
			t.Error("an expired hold handed the turn back")
		}
		<-ctx.Done() // the engine parks the run: it cancels this turn
		seen = append(seen, poll())
		statuses <- seen
		return agentport.AgentResult{TurnsUsed: 1, Session: "s"}, ctx.Err()
	}

	runID := x.createTicketFlow(t, "T", "hold")
	runIDCh <- runID
	select {
	case seen := <-statuses:
		if len(seen) != 2 || seen[0] != http.StatusNoContent || seen[1] != http.StatusGone {
			t.Errorf("poll statuses = %v, want [204 410]", seen)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run never parked")
	}
}

// A message reaches the agent only while an agent invocation is running to
// take it; otherwise the API says so instead of queueing it into a void.
func TestSendMessageToTheRunningAgent(t *testing.T) {
	x := newEnv(t, engine.Config{}, `name: msg
version: 5
parameters: { harness: fake, model: fake/model }
agents:
  - name: builder
    prompt: build the thing
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
`)
	got := make(chan string, 1)
	x.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		select {
		case <-call.In.Inbox.Wake():
		case <-ctx.Done():
			return agentport.AgentResult{}, ctx.Err()
		}
		msgs := call.In.Inbox.Take()
		call.In.Events(agentport.AgentEvent{Kind: agentport.AgentEvUserMessage, Messages: msgs})
		got <- msgs[0].Text
		return agentport.AgentResult{TurnsUsed: 1, Session: "s"}, nil
	}
	runID := x.createTicketFlow(t, "T", "msg")
	// Nobody talks to an agent without taking it over.
	if resp, data := x.do(t, "POST", "/api/runs/"+runID+"/messages", map[string]any{"text": "use sqlite"}, nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("message without a take-over = %d: %s", resp.StatusCode, data)
	}
	var status int
	var data []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var resp *http.Response
		resp, data = x.do(t, "POST", "/api/runs/"+runID+"/hold", nil, nil)
		status = resp.StatusCode
		if status != http.StatusConflict {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if status != http.StatusAccepted {
		t.Fatalf("take over = %d: %s", status, data)
	}
	resp, data := x.do(t, "POST", "/api/runs/"+runID+"/messages", map[string]any{"text": "use sqlite"}, nil)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(string(data), `"message_id"`) {
		t.Fatalf("send = %d: %s", resp.StatusCode, data)
	}
	if text := <-got; text != "use sqlite" {
		t.Errorf("delivered %q", text)
	}
	x.e.Wait(runID)
	resp, data = x.do(t, "POST", "/api/runs/"+runID+"/messages", map[string]any{"text": "too late"}, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("message to a finished run = %d: %s", resp.StatusCode, data)
	}
	resp, _ = x.do(t, "POST", "/api/runs/"+runID+"/messages", map[string]any{"text": "  "}, nil)
	if resp.StatusCode != http.StatusConflict && resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty message = %d", resp.StatusCode)
	}
}

// Without a sidecar-capable provisioner the workspace views say so honestly.
func TestWorkspaceViewsWithoutASidecar(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runID := x.createTicketFlow(t, "T", "loop")
	x.e.Wait(runID)
	for _, path := range []string{"/workspace/tree", "/workspace/file?path=a", "/workspace/changes", "/workspace/diff?path=a", "/terminal"} {
		resp, data := x.do(t, "GET", "/api/runs/"+runID+path, nil, nil)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s = %d: %s", path, resp.StatusCode, data)
		}
	}
}

// The run's checkouts are listed from its own record — no sidecar needed.
func TestWorkspaceReposListsTheCheckouts(t *testing.T) {
	x := newEnv(t, engine.Config{})
	runID := x.createTicketFlow(t, "T", "loop")
	x.e.Wait(runID)
	resp, data := x.do(t, "GET", "/api/runs/"+runID+"/workspace/repos", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"name":"repo"`) || !strings.Contains(string(data), `"primary":true`) {
		t.Fatalf("repos = %d: %s", resp.StatusCode, data)
	}
	resp, _ = x.do(t, "GET", "/api/runs/"+runID+"/workspace/tree?repo=nope", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable && resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown checkout = %d", resp.StatusCode)
	}
}

// Starting a phase by hand takes its subject in the body; a run with no
// loop to take the request is a 409 like every other refusal — and a run
// that does not exist (or is not the caller's) is a 404 before anything.
func TestStartPhaseTakesASubjectBody(t *testing.T) {
	x := newEnv(t, engine.Config{})
	resp, data := x.do(t, "POST", "/api/runs/nope/phases/polish/start", map[string]string{"subject": "repo"}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("start phase on an unknown run = %d: %s", resp.StatusCode, data)
	}
	runID := x.createTicket(t, "T")
	x.e.Wait(runID)
	resp, data = x.do(t, "POST", "/api/runs/"+runID+"/phases/polish/start", map[string]string{"subject": "repo"}, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("start phase on a finished run = %d: %s", resp.StatusCode, data)
	}
}
