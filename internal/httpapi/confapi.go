package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/flow"
	"apothecary/internal/flow/actionspec"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/flow/builtin"
	"apothecary/internal/flow/harnessspec"
	"apothecary/internal/flow/signalspec"
	"apothecary/internal/platform/secrets"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/kinds"
	"apothecary/internal/project/resolution"
	"apothecary/internal/workspace/customdef"
	"apothecary/internal/workspace/envcheck"
	"apothecary/internal/workspace/resources"
	"apothecary/internal/workspace/wsinfo"
)

// flowResp / agentResp decorate store rows with the built-in layering
// flags (internal/flow/builtin): builtin = served from the binary, no DB row —
// saving under the same name creates the editable override; shadows_builtin
// = a DB row that overrides a built-in name — deleting it resets to the
// compiled-in default.
type flowResp struct {
	confstore.FlowRow
	Builtin        bool `json:"builtin,omitempty"`
	ShadowsBuiltin bool `json:"shadows_builtin,omitempty"`
	// OperatesOn, Parameters and Phases describe the document: what its runs
	// work on (ticket or merge_request), what a project may bind,
	// and its main chain, watchers and outcomes. Absent when the document
	// no longer parses.
	OperatesOn string         `json:"operates_on,omitempty"`
	Parameters []flow.Param   `json:"parameters,omitempty"`
	Phases     []PhaseSummary `json:"phases,omitempty"`
}

// describeFlow presents a row with what a project configures and what its
// runs are started on: the document's operates_on, parameters and phases. A
// row whose document no longer parses is served without them — the editor
// shows the parse error, and the rest of the listing stays usable.
func describeFlow(row confstore.FlowRow, isBuiltin bool) flowResp {
	out := flowResp{FlowRow: row, Builtin: isBuiltin, ShadowsBuiltin: !isBuiltin && builtin.Flow(row.Name) != nil}
	f := builtin.Flow(row.Name)
	if !isBuiltin {
		parsed, err := flow.Parse(row.Name, []byte(row.YAML))
		if err != nil {
			return out
		}
		f = parsed
	}
	if f == nil {
		return out
	}
	out.OperatesOn, out.Parameters, out.Phases = f.OperatesOn, f.Params, phaseSummaries(f)
	return out
}

// builtinFlowRow presents a compiled-in template as a row. projectID is the
// project it is being offered TO — the document has no project of its own
// until that project saves it, and Builtin on the response says which it is.
func builtinFlowRow(projectID, name string) (confstore.FlowRow, bool) {
	y, ok := builtin.FlowYAML(name)
	if !ok {
		return confstore.FlowRow{}, false
	}
	return confstore.FlowRow{ProjectID: projectID, Name: name, YAML: y, Hash: builtin.Flow(name).Hash}, true
}

// Config-plane routes (DESIGN2 §10). Secrets are write-only: requests carry
// plaintext values, responses only masks (§3).

// IntegrationOps is the slice of the resolver these routes need — an
// interface so tests can stub it without a kinds registry.
type IntegrationOps interface {
	TestIntegration(ctx context.Context, id string) (warnings []string, err error)
	ListRepos(ctx context.Context, id string) ([]kinds.RepoInfo, error)
	ListModels(ctx context.Context, id string) ([]kinds.ModelInfo, error)
	// ListBranches lists the branches of a PROJECT's repo (source-branch
	// picker) — project-scoped, so it resolves the repository host + locator
	// itself.
	ListBranches(ctx context.Context, projectID string) ([]kinds.BranchInfo, error)
}

// confErr maps confstore errors to statuses: not found 404, conflicts and
// referenced-deletes 409, validation 400, everything else (DB outages,
// decryption failures) 500.
func confErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, confstore.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, confstore.ErrConflict), errors.Is(err, confstore.ErrReferenced):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, confstore.ErrInvalid), errors.Is(err, resolution.ErrUnresolvable):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

// --- kinds ------------------------------------------------------------------

func (s *Server) listKinds(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Kinds.Descriptors())
}

// --- integrations -----------------------------------------------------------

type integrationJSON struct {
	ID        string            `json:"id"`
	Port      string            `json:"port"`
	Kind      string            `json:"kind"`
	Name      string            `json:"name"`
	Config    map[string]any    `json:"config"`
	Secrets   map[string]string `json:"secrets"` // masked, never values
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

func toIntegrationJSON(in confstore.Integration) integrationJSON {
	return integrationJSON{
		ID: in.ID, Port: in.Port, Kind: in.Kind, Name: in.Name,
		Config: in.Config, Secrets: secrets.MaskAll(in.Secrets),
		CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt,
	}
}

func (s *Server) listIntegrations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Conf.ListIntegrations(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]integrationJSON, 0, len(rows))
	for _, in := range rows {
		out = append(out, toIntegrationJSON(in))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createIntegration(w http.ResponseWriter, r *http.Request) {
	var body IntegrationRequest
	if !readJSON(w, r, &body) {
		return
	}
	if body.Port == confstore.PortProvisioner {
		writeErr(w, http.StatusBadRequest, "the provisioner is the instance's, not a person's: an admin sets it in System → Provisioner (PUT /api/provisioner)")
		return
	}
	in, err := s.Conf.CreateIntegration(r.Context(), confstore.Integration{
		UserID: auth.UserID(r.Context()),
		Port:   body.Port, Kind: body.Kind, Name: body.Name,
		Config: body.Config, Secrets: body.Secrets,
	})
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toIntegrationJSON(in))
}

func (s *Server) getIntegration(w http.ResponseWriter, r *http.Request) {
	in, err := s.Conf.GetIntegration(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toIntegrationJSON(in))
}

func (s *Server) updateIntegration(w http.ResponseWriter, r *http.Request) {
	// §3 secret merge: a present key replaces, "" deletes, an absent key keeps.
	var body IntegrationUpdate
	if !readJSON(w, r, &body) {
		return
	}
	in, err := s.Conf.UpdateIntegration(r.Context(), r.PathValue("id"), body.Name, body.Config, body.Secrets)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toIntegrationJSON(in))
}

// deleteIntegration deletes an integration nothing references: one a
// workshop uses (its ticket source included) is refused naming the
// workshops, and the internal tracker always is.
func (s *Server) deleteIntegration(w http.ResponseWriter, r *http.Request) {
	if err := s.Conf.DeleteIntegration(r.Context(), r.PathValue("id")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testIntegration(w http.ResponseWriter, r *http.Request) {
	s.test(w, r, r.PathValue("id"))
}

func (s *Server) test(w http.ResponseWriter, r *http.Request, id string) {
	if s.Ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "integration testing is not wired")
		return
	}
	warnings, err := s.Ops.TestIntegration(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusOK, TestResult{Error: err.Error(), Warnings: warnings})
		return
	}
	writeJSON(w, http.StatusOK, TestResult{OK: true, Warnings: warnings})
}

// --- the instance's provisioner ----------------------------------------------

// getProvisioner is the instance's provisioner (secrets masked): what every
// workshop's workspaces are built on.
func (s *Server) getProvisioner(w http.ResponseWriter, r *http.Request) {
	in, err := s.Conf.InstanceProvisioner(r.Context())
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toIntegrationJSON(in))
}

// updateProvisioner changes it (admin), with the integrations' write rules:
// config replaces whole, secrets merge.
func (s *Server) updateProvisioner(w http.ResponseWriter, r *http.Request) {
	var body IntegrationUpdate
	if !readJSON(w, r, &body) {
		return
	}
	cur, err := s.Conf.InstanceProvisioner(r.Context())
	if err != nil {
		confErr(w, err)
		return
	}
	in, err := s.Conf.UpdateIntegration(r.Context(), cur.ID, body.Name, body.Config, body.Secrets)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toIntegrationJSON(in))
}

// testProvisioner checks it can reach its cluster (admin).
func (s *Server) testProvisioner(w http.ResponseWriter, r *http.Request) {
	cur, err := s.Conf.InstanceProvisioner(r.Context())
	if err != nil {
		confErr(w, err)
		return
	}
	s.test(w, r, cur.ID)
}

func (s *Server) listIntegrationRepos(w http.ResponseWriter, r *http.Request) {
	if s.Ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "repo listing is not wired")
		return
	}
	repos, err := s.Ops.ListRepos(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	if repos == nil {
		repos = []kinds.RepoInfo{}
	}
	writeJSON(w, http.StatusOK, repos)
}

func (s *Server) listProjectBranches(w http.ResponseWriter, r *http.Request) {
	if s.Ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "branch listing is not wired")
		return
	}
	branches, err := s.Ops.ListBranches(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	if branches == nil {
		branches = []kinds.BranchInfo{}
	}
	writeJSON(w, http.StatusOK, branches)
}

func (s *Server) listIntegrationModels(w http.ResponseWriter, r *http.Request) {
	if s.Ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "model listing is not wired")
		return
	}
	models, err := s.Ops.ListModels(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	if models == nil {
		models = []kinds.ModelInfo{}
	}
	writeJSON(w, http.StatusOK, models)
}

// --- projects ---------------------------------------------------------------

type projectBody struct {
	Name          string `json:"name"`
	RepoAccountID string `json:"repo_account_id"`
	ProvisionerID string `json:"provisioner_id"`
	// HarnessIDs is the project's set of available harness integrations (no
	// default — the flow names the harness kind).
	HarnessIDs []string             `json:"harness_ids"`
	Repo       confstore.RepoConfig `json:"repo"`
	// Repos are the additional repositories of a multi-repo project.
	Repos       []confstore.ExtraRepo     `json:"repos,omitempty"`
	Commands    map[string]string         `json:"commands"`
	Workspace   confstore.WorkspaceConfig `json:"workspace"`
	DefaultFlow string                    `json:"default_flow"`
	// TicketSourceID is the workshop's ticket source: a ticketsource
	// integration of the owner's; empty on a create is the owner's internal
	// tracker, on an update the current one.
	TicketSourceID string `json:"ticket_source_id"`
}

func (b projectBody) toProject() confstore.Project {
	return confstore.Project{
		Name: b.Name, RepoAccountID: b.RepoAccountID, ProvisionerID: b.ProvisionerID,
		HarnessIDs: b.HarnessIDs, Repo: b.Repo, Repos: b.Repos,
		Commands: b.Commands, Workspace: b.Workspace, DefaultFlow: b.DefaultFlow,
		TicketSourceID: b.TicketSourceID,
	}
}

// listProjects is the workshops the caller sees: its own and those shared
// with it, each with what the caller may do there.
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	v, err := s.visible(r.Context(), authz.KindProject)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, err := s.Conf.ListVisibleProjects(r.Context(), v.UserID, v.ProjectIDs)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]ProjectView, 0, len(rows))
	seen := newProjectLookups()
	for _, p := range rows {
		pv, err := s.projectView(r.Context(), p, seen)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, pv)
	}
	writeJSON(w, http.StatusOK, out)
}

// projectView is a workshop as the caller sees it. seen caches owners'
// handles and ticket sources across a list.
func (s *Server) projectView(ctx context.Context, p confstore.Project, seen projectLookups) (ProjectView, error) {
	pr, _ := auth.PrincipalFrom(ctx)
	role, acts, err := s.Authz.Access(ctx, pr, p.ID)
	if err != nil {
		return ProjectView{}, err
	}
	out := ProjectView{Project: p, Access: ProjectAccess{Role: string(role), Actions: make([]string, 0, len(acts))}}
	for _, a := range acts {
		out.Access.Actions = append(out.Access.Actions, string(a))
	}
	if p.UserID != pr.User.ID {
		h, ok := seen.handles[p.UserID]
		if !ok {
			if u, err := s.Auth.GetUser(ctx, p.UserID); err == nil {
				h = u.Handle
			}
			seen.handles[p.UserID] = h
		}
		out.OwnerHandle = h
	}
	if out.TicketSource, err = s.ticketSourceView(ctx, p.TicketSourceID, seen); err != nil {
		return ProjectView{}, err
	}
	return out, nil
}

// writeProject answers with a workshop as the caller sees it.
func (s *Server) writeProject(w http.ResponseWriter, r *http.Request, status int, p confstore.Project) {
	pv, err := s.projectView(r.Context(), p, newProjectLookups())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, status, pv)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body projectBody
	if !readJSON(w, r, &body) {
		return
	}
	if !s.sandboxSizeFits(w, r, "", body.Workspace.Size) || !s.runtimeFits(w, r, body.ProvisionerID, "", body.Workspace) ||
		!s.idleFits(w, r, body.ProvisionerID, "", body.Workspace) {
		return
	}
	p := body.toProject()
	p.UserID = auth.UserID(r.Context())
	p, err := s.Conf.CreateProject(r.Context(), p)
	if err != nil {
		confErr(w, err)
		return
	}
	s.writeProject(w, r, http.StatusCreated, p)
}

// sandboxSizeFits refuses (400) a workshop's sandbox size out of bounds or
// above the instance's ceiling (System → Limits), when it is saved: a
// ceiling lowered later caps the size at the next provision instead. On an
// update (projectID) only a field the save changes is checked, so a ceiling
// lowered under the workshop's size does not refuse its every later save.
func (s *Server) sandboxSizeFits(w http.ResponseWriter, r *http.Request, projectID string, size envport.SandboxSize) bool {
	l, err := s.currentLimits(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return false
	}
	var prev envport.SandboxSize
	if projectID != "" {
		// Unreadable (or gone, the update's own 404): every field is checked.
		if p, err := s.Conf.GetProject(r.Context(), projectID); err == nil {
			prev = p.Workspace.Size
		}
	}
	if err := l.Sandbox.CheckChange(prev, size); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// idleFits refuses (400) a workshop idle setting out of range, and one that
// would stop sandboxes its provisioner cannot keep (emptyDir storage, a VM
// runtime), saying why. The provisioner is found as runtimeFits finds it.
func (s *Server) idleFits(w http.ResponseWriter, r *http.Request, provisionerID, projectID string, ws confstore.WorkspaceConfig) bool {
	if err := envport.ValidateIdle(ws.IdleMinutes); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	if ws.IdleMinutes <= 0 || s.Runtimes == nil {
		return true
	}
	provisionerID, ok := s.provisionerFor(w, r, provisionerID, projectID)
	if !ok || provisionerID == "" {
		return ok // none yet: nothing to refuse against
	}
	c, offered, err := s.Runtimes.RuntimeChoice(r.Context(), provisionerID)
	if why := c.SleepRefusal(ws.Runtime); err == nil && offered && why != "" {
		writeErr(w, http.StatusBadRequest, "idle sandboxes cannot be stopped here: "+why)
		return false
	}
	return true
}

// provisionerFor is the provisioner a workshop's settings are checked
// against: the body's, else the workshop's own (an update), else the
// instance's ("" when there is none yet). false: the answer is written.
func (s *Server) provisionerFor(w http.ResponseWriter, r *http.Request, provisionerID, projectID string) (string, bool) {
	ctx := r.Context()
	if provisionerID == "" && projectID != "" {
		p, err := s.Conf.GetProject(ctx, projectID)
		if err != nil {
			confErr(w, err)
			return "", false
		}
		provisionerID = p.ProvisionerID
	}
	if provisionerID == "" {
		in, err := s.Conf.InstanceProvisioner(ctx)
		if errors.Is(err, confstore.ErrNotFound) {
			return "", true
		}
		if err != nil {
			confErr(w, err)
			return "", false
		}
		provisionerID = in.ID
	}
	return provisionerID, true
}

// RuntimeOffers is the resolver's sandbox runtime surface.
type RuntimeOffers interface {
	RuntimeChoice(ctx context.Context, provisionerID string) (envport.RuntimeChoice, bool, error)
	CheckRuntime(ctx context.Context, provisionerID string, w confstore.WorkspaceConfig) error
}

// runtimeFits refuses (400) a workshop whose sandbox runtime its provisioner
// does not approve, or that cannot give what the workshop needs, naming
// the fix. The provisioner is the body's, else the workshop's own (an
// update), else the instance's (a create; none yet is the create's refusal).
func (s *Server) runtimeFits(w http.ResponseWriter, r *http.Request, provisionerID, projectID string, ws confstore.WorkspaceConfig) bool {
	if s.Runtimes == nil {
		return true
	}
	provisionerID, ok := s.provisionerFor(w, r, provisionerID, projectID)
	if !ok || provisionerID == "" {
		return ok
	}
	if err := s.Runtimes.CheckRuntime(r.Context(), provisionerID, ws); err != nil {
		if errors.Is(err, confstore.ErrNotFound) {
			confErr(w, err)
			return false
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// getRuntimeOffer is what the instance's provisioner offers workshops for
// their sandbox runtime: the default, the approved ones and what each can
// run. Offered is false for a provisioner without a choice (or none yet).
func (s *Server) getRuntimeOffer(w http.ResponseWriter, r *http.Request) {
	out := RuntimeOffer{Approved: []RuntimeInfo{}}
	in, err := s.Conf.InstanceProvisioner(r.Context())
	if errors.Is(err, confstore.ErrNotFound) || s.Runtimes == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if err != nil {
		confErr(w, err)
		return
	}
	c, ok, err := s.Runtimes.RuntimeChoice(r.Context(), in.ID)
	if err != nil {
		out.Error = err.Error()
	}
	if !ok {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Offered, out.Default, out.NoSleep = true, c.Default, c.NoSleep
	for _, rt := range c.Approved {
		out.Approved = append(out.Approved, RuntimeInfo{Name: rt, Capabilities: c.Capabilities(rt), NoSleep: c.NoSleepUnder[rt]})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.Conf.GetProject(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	s.writeProject(w, r, http.StatusOK, p)
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	var body projectBody
	if !readJSON(w, r, &body) {
		return
	}
	if !s.sandboxSizeFits(w, r, r.PathValue("id"), body.Workspace.Size) || !s.runtimeFits(w, r, body.ProvisionerID, r.PathValue("id"), body.Workspace) ||
		!s.idleFits(w, r, body.ProvisionerID, r.PathValue("id"), body.Workspace) {
		return
	}
	p, err := s.Conf.UpdateProject(r.Context(), r.PathValue("id"), body.toProject())
	if err != nil {
		confErr(w, err)
		return
	}
	s.writeProject(w, r, http.StatusOK, p)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	if err := s.Conf.DeleteProject(r.Context(), r.PathValue("id")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getSandboxUsage serves the workshop's recent runs' sandbox usage (the
// sampler's memory; empty without one).
func (s *Server) getSandboxUsage(w http.ResponseWriter, r *http.Request) {
	out := SandboxUsage{Runs: []resources.RunUsage{}}
	if s.Resources != nil {
		out.Runs = s.Resources.Usage(r.PathValue("id"))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) preflightProject(w http.ResponseWriter, r *http.Request) {
	steps := s.Runs.PreflightProject(r.Context(), r.PathValue("id"))
	ok := true
	for _, st := range steps {
		ok = ok && st.OK
	}
	writeJSON(w, http.StatusOK, PreflightResult{OK: ok, Steps: steps})
}

// startEnvCheck launches the §9 compliance gate for a project: provisions a
// throwaway workspace and verifies the derived contract. 202 + check id;
// the UI polls GET /api/envchecks/{id}.
func (s *Server) startEnvCheck(w http.ResponseWriter, r *http.Request) {
	var body EnvCheckRequest
	if r.ContentLength > 0 && !readJSON(w, r, &body) {
		return
	}
	id, err := s.EnvCheck.Start(r.Context(), r.PathValue("id"), body.Keep)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, EnvCheckRef{CheckID: id})
}

func (s *Server) getEnvCheck(w http.ResponseWriter, r *http.Request) {
	snap, ok := s.EnvCheck.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "envcheck not found (only the last 20 are kept)")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) getLatestEnvCheck(w http.ResponseWriter, r *http.Request) {
	snap, ok := s.EnvCheck.Latest(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "no envcheck has run for this project since the engine started")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) cancelEnvCheck(w http.ResponseWriter, r *http.Request) {
	if !s.EnvCheck.Cancel(r.PathValue("id")) {
		writeErr(w, http.StatusNotFound, "envcheck not found (only the last 20 are kept)")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- agents (DESIGN3 §1) ----------------------------------------------------

type agentBody struct {
	Description string                 `json:"description"`
	ReadOnly    bool                   `json:"read_only"`
	AllowBash   bool                   `json:"allow_bash"`
	Prompt      string                 `json:"prompt"`
	Inputs      []agentspec.InputDecl  `json:"inputs"`
	Outputs     []agentspec.OutputDecl `json:"outputs"`
}

// listActions serves the compiled-in action registry: the slugs an `action`
// stage may name, with the signature the editor renders binding rows from.
func (s *Server) listActions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, actionspec.Registry())
}

// listHarnessOptions serves the compiled-in harness option registry: what an
// agent stage's harness_options may set, per harness kind.
func (s *Server) listHarnessOptions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, harnessspec.Registry())
}

// listSignals serves the compiled-in signal registry: what a wait stage may
// block on and what a gate may be auto-answered by.
func (s *Server) listSignals(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, signalspec.Registry())
}

// --- flows ------------------------------------------------------------------

// getFlowSchema serves the flow document's JSON Schema (flow.Schema).
func (s *Server) getFlowSchema(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/schema+json")
	_, _ = w.Write(flow.Schema())
}

// listFlows serves one project's flows, or every one of the caller's
// projects' when no project is addressed (the overview). Built-in templates
// ride along on a project listing as the names that project could adopt but
// has not.
func (s *Server) listFlows(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	rows, err := s.Conf.ListFlows(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if projectID == "" {
		// The overview: every flow of the workshops the caller sees, no one
		// else's.
		v, err := s.visible(r.Context(), authz.KindProject)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		kept := rows[:0]
		for _, row := range rows {
			if slices.Contains(v.ProjectIDs, row.ProjectID) {
				kept = append(kept, row)
			}
		}
		rows = kept
	}
	out := make([]flowResp, 0, len(rows)+1)
	have := map[string]bool{}
	for _, row := range rows {
		have[row.Name] = true
		out = append(out, describeFlow(row, false))
	}
	if projectID != "" {
		// A built-in is a template until this project saves it, at which
		// point it becomes the project's own row above.
		for _, name := range builtin.FlowNames() {
			if have[name] {
				continue
			}
			row, _ := builtinFlowRow(projectID, name)
			out = append(out, describeFlow(row, true))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectID != out[j].ProjectID {
			return out[i].ProjectID < out[j].ProjectID
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, http.StatusOK, out)
}

// listBuiltinFlows serves the compiled-in templates on their own: the library
// a project copies from, with no project of their own.
func (s *Server) listBuiltinFlows(w http.ResponseWriter, r *http.Request) {
	out := make([]flowResp, 0, len(builtin.FlowNames()))
	for _, name := range builtin.FlowNames() {
		row, _ := builtinFlowRow("", name)
		out = append(out, describeFlow(row, true))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createFlow(w http.ResponseWriter, r *http.Request) {
	var body CreateFlowRequest
	if !readJSON(w, r, &body) {
		return
	}
	projectID := r.PathValue("id")
	if !s.flowSecretsAllowed(w, r, projectID, body.YAML) {
		return
	}
	if _, err := s.Conf.GetFlow(r.Context(), projectID, body.Name); err == nil {
		writeErr(w, http.StatusConflict, "flow "+body.Name+" already exists in this project (PUT to update)")
		return
	} else if !errors.Is(err, confstore.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	row, err := s.Conf.SaveFlow(r.Context(), projectID, body.Name, body.YAML, body.Layout)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, describeFlow(row, false))
}

// flowSecretsAllowed: a flow that reads the workshop's secrets
// (${secrets.<name>}) also needs project:secrets to save. A flow is code that
// runs with what it reads, so writing one that reads a secret reads it: a
// token granted project:author alone (the token form's Authoring) must not
// reach the secrets it was never given. A person who writes flows holds
// both.
func (s *Server) flowSecretsAllowed(w http.ResponseWriter, r *http.Request, projectID, yaml string) bool {
	if !strings.Contains(yaml, "${secrets.") {
		return true
	}
	return s.projectIn(w, r, authz.ProjectSecrets, projectID)
}

// copyFlow clones a flow into another project — how a good flow spreads now
// that flows are owned rather than shared. The source may be one of this
// project's flows or a built-in template it has not adopted yet.
func (s *Server) copyFlow(w http.ResponseWriter, r *http.Request) {
	var body CopyFlowRequest
	if !readJSON(w, r, &body) {
		return
	}
	// The target is named in the body: the guard covered the source only.
	if !s.projectIn(w, r, authz.ProjectAuthor, body.ToProjectID) {
		return
	}
	if src, err := s.Conf.GetFlow(r.Context(), r.PathValue("id"), r.PathValue("name")); err == nil &&
		!s.flowSecretsAllowed(w, r, body.ToProjectID, src.YAML) {
		return
	}
	row, err := s.Conf.CopyFlow(r.Context(), r.PathValue("id"), r.PathValue("name"),
		body.ToProjectID, body.Name)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, describeFlow(row, false))
}

// copyFlowTemplate adopts a compiled-in template into a project. Templates
// belong to no project, so they get their own route: addressing one through
// /api/projects/{id}/flows/{name}/copy would need an empty id, and a path
// cannot carry one (the mux collapses the empty segment and the request lands
// on the UI's catch-all as a 405).
func (s *Server) copyFlowTemplate(w http.ResponseWriter, r *http.Request) {
	var body CopyFlowRequest
	if !readJSON(w, r, &body) {
		return
	}
	if !s.projectIn(w, r, authz.ProjectAuthor, body.ToProjectID) {
		return
	}
	row, err := s.Conf.CopyTemplate(r.Context(), r.PathValue("name"), body.ToProjectID, body.Name)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, describeFlow(row, false))
}

func (s *Server) getFlow(w http.ResponseWriter, r *http.Request) {
	projectID, name := r.PathValue("id"), r.PathValue("name")
	row, err := s.Conf.GetFlow(r.Context(), projectID, name)
	if errors.Is(err, confstore.ErrNotFound) {
		// Not saved here yet: serve the built-in template this project would
		// run, marked as such so the editor offers "save to this project".
		if brow, ok := builtinFlowRow(projectID, name); ok {
			writeJSON(w, http.StatusOK, describeFlow(brow, true))
			return
		}
	}
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, describeFlow(row, false))
}

func (s *Server) putFlow(w http.ResponseWriter, r *http.Request) {
	var body UpdateFlowRequest
	if !readJSON(w, r, &body) || !s.flowSecretsAllowed(w, r, r.PathValue("id"), body.YAML) {
		return
	}
	row, err := s.Conf.SaveFlow(r.Context(), r.PathValue("id"), r.PathValue("name"), body.YAML, body.Layout)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, describeFlow(row, false))
}

func (s *Server) deleteFlow(w http.ResponseWriter, r *http.Request) {
	projectID, name := r.PathValue("id"), r.PathValue("name")
	if err := s.Conf.DeleteFlow(r.Context(), projectID, name); err != nil {
		if errors.Is(err, confstore.ErrNotFound) && builtin.Flow(name) != nil {
			// Deleting this project's copy IS "reset to the template"; with no
			// copy there is nothing to delete — built-ins live in the binary.
			writeErr(w, http.StatusConflict, "flow "+name+" is the built-in template; this project has no copy to delete")
			return
		}
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- flow bindings ----------------------------------------------------------
//
// A project configures a flow without touching it: its values for the
// document's parameters live beside the flow (confstore.FlowBinding), laid
// over the defaults at run creation. A template is configurable without
// being copied.

func (s *Server) listFlowBindings(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Conf.ListFlowBindings(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []confstore.FlowBinding{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) getFlowBinding(w http.ResponseWriter, r *http.Request) {
	b, err := s.Conf.GetFlowBinding(r.Context(), r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) putFlowBinding(w http.ResponseWriter, r *http.Request) {
	var body FlowBindingRequest
	if !readJSON(w, r, &body) {
		return
	}
	b, err := s.Conf.PutFlowBinding(r.Context(), r.PathValue("id"), r.PathValue("name"), body.Params)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) deleteFlowBinding(w http.ResponseWriter, r *http.Request) {
	if err := s.Conf.DeleteFlowBinding(r.Context(), r.PathValue("id"), r.PathValue("name")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// validateCustomWorkspace answers the workshop form with what saving the
// document would say of it (customdef, as confstore reads it).
func (s *Server) validateCustomWorkspace(w http.ResponseWriter, r *http.Request) {
	var body ValidateCustomWorkspaceRequest
	if !readJSON(w, r, &body) {
		return
	}
	if _, err := customdef.Parse(body.Document); err != nil {
		writeJSON(w, http.StatusOK, CustomWorkspaceValidation{Errors: []string{err.Error()}})
		return
	}
	writeJSON(w, http.StatusOK, CustomWorkspaceValidation{OK: true})
}

// validateFlow answers the editor with the document's real verdict. Since v3
// a flow carries its agents, so every contract violation is a parse error and
// there is no second, project-aware pass to fold in: `errors` refuse the
// document, `warnings` are advisory only (PLAN5 M24 — this endpoint used to
// report binding errors as warnings with ok:true, which read as advice).
func (s *Server) validateFlow(w http.ResponseWriter, r *http.Request) {
	var body ValidateFlowRequest
	if !readJSON(w, r, &body) {
		return
	}
	f, err := flow.Parse("flow", []byte(body.YAML))
	if err != nil {
		writeJSON(w, http.StatusOK, FlowValidation{Errors: []string{err.Error()}})
		return
	}
	// doc is the raw schema shape the graph editor edits (DESIGN3 §2.3).
	doc, err := flow.ParseDoc("flow", []byte(body.YAML))
	if err != nil {
		writeJSON(w, http.StatusOK, FlowValidation{Errors: []string{err.Error()}})
		return
	}
	out := FlowValidation{
		OK: true, Name: f.Name, Hash: f.Hash, OperatesOn: f.OperatesOn,
		Stages: len(f.Stages), Agents: len(f.Agents), Doc: doc,
		Warnings: f.Warnings, Parameters: f.Params, Refs: f.Refs, Phases: phaseSummaries(f),
	}
	// Bound values (a workshop's) are validated by the same rules as the
	// author's defaults; a value that breaks one is an error of the document
	// as that workshop would run it.
	if len(body.Params) > 0 {
		if bound, err := f.Resolve(body.Params); err != nil {
			out.OK, out.Errors = false, []string{err.Error()}
		} else {
			out.Warnings, out.Phases = bound.Warnings, phaseSummaries(bound)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listFlowVersions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Conf.FlowVersions(r.Context(), r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		confErr(w, err)
		return
	}
	if rows == nil {
		rows = []confstore.FlowVersion{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) getFlowVersion(w http.ResponseWriter, r *http.Request) {
	v, err := s.Conf.FlowVersion(r.Context(), r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// --- settings ---------------------------------------------------------------

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	set, err := s.Conf.Settings(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	// Decode over the *stored* settings so absent fields keep their current
	// values instead of reverting to compile-time defaults.
	me := auth.UserID(r.Context())
	set, err := s.Conf.Settings(r.Context(), me)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !readJSON(w, r, &set) {
		return
	}
	if err := s.Conf.PutSettings(r.Context(), me, set); err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

// --- build cache -------------------------------------------------------------

// getBuildCache reports the project's devcontainer build cache. A provisioner
// without one answers 503: the UI then says so rather than showing an empty
// cache that will never fill.
func (s *Server) getBuildCache(w http.ResponseWriter, r *http.Request) {
	info, err := s.Workspaces.BuildCache(r.Context(), r.PathValue("id"))
	if errors.Is(err, wsinfo.ErrBuildCacheOff) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, BuildCacheInfo{Available: info.Available, Bytes: info.Bytes})
}

// deleteBuildCache empties it. The next build repopulates it, so this is a
// safe button: the worst case is one slow build.
func (s *Server) deleteBuildCache(w http.ResponseWriter, r *http.Request) {
	err := s.Workspaces.ClearBuildCache(r.Context(), r.PathValue("id"))
	if errors.Is(err, wsinfo.ErrBuildCacheOff) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getFolderCaches reports the project's cached folders, as its gateway keeps
// them.
func (s *Server) getFolderCaches(w http.ResponseWriter, r *http.Request) {
	fc, err := s.Workspaces.FolderCaches(r.Context(), r.PathValue("id"))
	if errors.Is(err, wsinfo.ErrFolderCachesOff) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		confErr(w, err)
		return
	}
	out := FolderCachesInfo{Available: fc.Available, Bytes: fc.Bytes, Caches: []FolderCacheInfo{}, Misses: fc.Misses}
	if out.Misses == nil {
		out.Misses = map[string]int64{}
	}
	for _, c := range fc.Caches {
		info := FolderCacheInfo{Name: c.Name, Arch: c.Arch, Version: c.Version, Commit: c.Commit, Run: c.Run,
			Bytes: c.Bytes, Unpacked: c.Unpacked, Files: c.Files, Hits: c.Hits, SavedAt: c.SavedAt}
		if !c.UsedAt.IsZero() {
			used := c.UsedAt
			info.UsedAt = &used
		}
		out.Caches = append(out.Caches, info)
	}
	writeJSON(w, http.StatusOK, out)
}

// deleteFolderCache deletes one cached folder ({name}), or all of them.
func (s *Server) deleteFolderCache(w http.ResponseWriter, r *http.Request) {
	err := s.Workspaces.ClearFolderCache(r.Context(), r.PathValue("id"), r.PathValue("name"))
	if errors.Is(err, wsinfo.ErrFolderCachesOff) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// registryRoutes is the kinds, actions and signals this build offers.
func (s *Server) registryRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/kinds", ID: "listKinds", Tag: tagSystem,
			Summary: "Every port kind this build carries, with its config fields",
			Handler: s.listKinds, Returns: []kinds.Descriptor{}, Enabled: haveKinds, Action: authz.IntegrationRead},
		{Method: "GET", Path: "/api/actions", ID: "listActions", Tag: tagSystem,
			Summary: "Actions an `action` stage may name",
			Handler: s.listActions, Returns: []actionspec.Action{}, Enabled: haveConf, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/harness-options", ID: "listHarnessOptions", Tag: tagSystem,
			Summary: "Options an agent stage's harness_options may set, per harness kind",
			Handler: s.listHarnessOptions, Returns: []harnessspec.Harness{}, Enabled: haveConf, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/signals", ID: "listSignals", Tag: tagSystem,
			Summary: "Signals a `wait` stage or a gate's auto-answer may name",
			Handler: s.listSignals, Returns: []signalspec.Signal{}, Enabled: haveConf, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/settings", ID: "getSettings", Tag: tagSystem,
			Summary: "One's policy settings: the reaper and retention windows",
			Handler: s.getSettings, Returns: confstore.Settings{}, Enabled: haveConf, Action: authz.SettingsRead},
		{Method: "PUT", Path: "/api/settings", ID: "updateSettings", Tag: tagSystem,
			Summary: "Replace one's policy settings",
			Handler: s.putSettings, Body: confstore.Settings{}, Returns: confstore.Settings{}, Enabled: haveConf, Action: authz.SettingsWrite},
	}
}

// integrationRoutes is a user's integrations.
func (s *Server) integrationRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/integrations", ID: "listIntegrations", Tag: tagIntegrations,
			Summary: "One's integrations (secrets masked)",
			Handler: s.listIntegrations, Returns: []integrationJSON{}, Enabled: haveConf, Action: authz.IntegrationRead},
		{Method: "POST", Path: "/api/integrations", ID: "createIntegration", Tag: tagIntegrations,
			Summary: "Configure an integration",
			Doc:     "Repositories, harnesses and ticket sources; a provisioner is the instance's (PUT /api/provisioner), 400 here.",
			Handler: s.createIntegration, Body: IntegrationRequest{}, Returns: integrationJSON{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.IntegrationWrite},
		{Method: "GET", Path: "/api/integrations/{id}", ID: "getIntegration", Tag: tagIntegrations,
			Summary: "One integration",
			Handler: s.getIntegration, Returns: integrationJSON{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationRead},
		{Method: "PUT", Path: "/api/integrations/{id}", ID: "updateIntegration", Tag: tagIntegrations,
			Summary: "Change an integration (secrets merge: present replaces, \"\" deletes, absent keeps)",
			Handler: s.updateIntegration, Body: IntegrationUpdate{}, Returns: integrationJSON{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationWrite},
		{Method: "DELETE", Path: "/api/integrations/{id}", ID: "deleteIntegration", Tag: tagIntegrations,
			Summary: "Delete an integration",
			Doc: "One a workshop uses — its repository account, provisioner, harness or ticket source — is refused with 409 naming the workshops. " +
				"A deleted ticket source's records stay, and their runs. The internal tracker cannot be deleted (400).",
			Handler: s.deleteIntegration, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationWrite},
		{Method: "POST", Path: "/api/integrations/{id}/test", ID: "testIntegration", Tag: tagIntegrations,
			Summary: "Check an integration's credentials against the real service",
			Handler: s.testIntegration, Returns: TestResult{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationWrite},
		{Method: "GET", Path: "/api/integrations/{id}/repos", ID: "listIntegrationRepos", Tag: tagIntegrations,
			Summary: "Repositories a repository integration (GitLab, GitHub) can see",
			Handler: s.listIntegrationRepos, Returns: []kinds.RepoInfo{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationRead},
		{Method: "GET", Path: "/api/integrations/{id}/models", ID: "listIntegrationModels", Tag: tagIntegrations,
			Summary: "Models a harness integration's credentials can reach",
			Handler: s.listIntegrationModels, Returns: []kinds.ModelInfo{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationRead},
		{Method: "GET", Path: "/api/integrations/{id}/statuses", ID: "listTrackerStatuses", Tag: tagIntegrations,
			Summary: "A ticket source's statuses, in order",
			Doc: "The internal tracker's rows, edited here; a remote tracker's list read live from it, read_only (is_done: its done category). " +
				"A tracker holding off for its rate limit with nothing cached is 503 with Retry-After.",
			Query:   []Param{{Name: "refresh", Doc: "1 = read the remote tracker now rather than the cached copy", Enum: []string{"1"}}},
			Handler: s.listTrackerStatuses, Returns: TrackerStatusList{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationRead},
		{Method: "PUT", Path: "/api/integrations/{id}/statuses", ID: "putTrackerStatuses", Tag: tagIntegrations,
			Summary: "Save the internal tracker's statuses",
			Doc: "A row with no id is new, a missing one is deleted, names are unique, the order given is kept. " +
				"Deleting a status tickets use needs replace_with[id] (409 without). A remote tracker's statuses are its own (400).",
			Handler: s.putTrackerStatuses, Body: TrackerStatusesUpdate{}, Returns: TrackerStatusList{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationWrite},
		{Method: "GET", Path: "/api/integrations/{id}/types", ID: "listTrackerTypes", Tag: tagIntegrations,
			Summary: "A ticket source's issue types, in order",
			Doc:     "A remote tracker's are read from it first, a type not listed yet added with its change type guessed from its name.",
			Query:   []Param{{Name: "refresh", Doc: "1 = read the remote tracker now rather than the cached copy", Enum: []string{"1"}}},
			Handler: s.listTrackerTypes, Returns: TrackerTypeList{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationRead},
		{Method: "GET", Path: "/api/provisioner", ID: "getProvisioner", Tag: tagIntegrations,
			Summary: "The instance's provisioner (secrets masked)",
			Doc:     "Every workshop's workspaces are built on it. 404 while the instance has none (a deployment without APOTHECARY_K8S_NAMESPACE).",
			Handler: s.getProvisioner, Returns: integrationJSON{}, Enabled: haveConf, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/provisioner/runtimes", ID: "getRuntimeOffer", Tag: tagIntegrations,
			Summary: "The sandbox runtimes a workshop may choose: the instance provisioner's default and approved ones, with what each can run",
			Handler: s.getRuntimeOffer, Returns: RuntimeOffer{}, Enabled: haveConf, Action: authz.ProjectRead},
		{Method: "PUT", Path: "/api/provisioner", ID: "updateProvisioner", Tag: tagIntegrations,
			Summary: "Change the instance's provisioner (admin; secrets merge: present replaces, \"\" deletes, absent keeps)",
			Doc:     "An empty field takes the deployment's value (APOTHECARY_K8S_*). Runs pick the change up on their next workspace.",
			Handler: s.updateProvisioner, Body: IntegrationUpdate{}, Returns: integrationJSON{}, Enabled: haveConf, Action: authz.InstanceAdmin},
		{Method: "POST", Path: "/api/provisioner/test", ID: "testProvisioner", Tag: tagIntegrations,
			Summary: "Check the instance's provisioner reaches its cluster (admin)",
			Handler: s.testProvisioner, Returns: TestResult{}, Enabled: haveConf, Action: authz.InstanceAdmin},
		{Method: "PUT", Path: "/api/integrations/{id}/types", ID: "putTrackerTypes", Tag: tagIntegrations,
			Summary: "Save a ticket source's issue types",
			Doc: "A remote tracker's rows only take change_type; the internal tracker's are the user's. Every type needs a change type (400). " +
				"Deleting a type tickets use needs replace_with[id] (409 without).",
			Handler: s.putTrackerTypes, Body: TrackerTypesUpdate{}, Returns: TrackerTypeList{}, Enabled: haveConf, Scope: ScopeIntegration, Action: authz.IntegrationWrite},
	}
}

// projectRoutes is projects (workshops).
func (s *Server) projectRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/projects", ID: "listProjects", Tag: tagProjects,
			Summary: "The projects one sees: one's own and those shared with one, each with one's access",
			Handler: s.listProjects, Returns: []ProjectView{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_workshops", Doc: "List the workshops you can see: your own and those shared with you. Each has its id, name, repositories, ticket source and default flow, and your role in it. Most other tools take a workshop id from here."}},
		{Method: "POST", Path: "/api/projects", ID: "createProject", Tag: tagProjects,
			Summary: "Create a project",
			Handler: s.createProject, Body: projectBody{}, Returns: ProjectView{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.ProjectCreate},
		{Method: "GET", Path: "/api/projects/{id}", ID: "getProject", Tag: tagProjects,
			Summary: "One project, with one's access", Handler: s.getProject, Returns: ProjectView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_workshop", Doc: "One workshop: its repositories, ticket source, default flow, settings and your role in it.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "PUT", Path: "/api/projects/{id}", ID: "updateProject", Tag: tagProjects,
			Summary: "Replace a project",
			Handler: s.updateProject, Body: projectBody{}, Returns: ProjectView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectWrite},
		{Method: "DELETE", Path: "/api/projects/{id}", ID: "deleteProject", Tag: tagProjects,
			Summary: "Delete a project", Handler: s.deleteProject, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectDelete},
		{Method: "GET", Path: "/api/projects/{id}/branches", ID: "listProjectBranches", Tag: tagProjects,
			Summary: "Branches of the project's repository",
			Handler: s.listProjectBranches, Returns: []kinds.BranchInfo{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_workshop_branches", Doc: "The branches of a workshop's repository.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: "/api/projects/{id}/mrs", ID: "listProjectMRs", Tag: tagProjects,
			Summary: "Open merge requests of a project's repository, with the runs on each",
			Doc:     "The repository's open merge requests, newest first: each with its author and head, and the runs that went through it here — how many have it in their data (started on it, or opened it) and the newest. What a run of a flow started on merge requests (operates_on: merge_request) may be started on.",
			Query:   []Param{{Name: "repo", Doc: "the repository: \"repo\" (the default) for the primary, an extra repository's name", Type: "string"}},
			Handler: s.listProjectMRs, Returns: []MRRow{}, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/projects/{id}/mrs/{iid}", ID: "getProjectMR", Tag: tagProjects,
			Summary: "One merge request, with its description and the runs on it",
			Query:   []Param{{Name: "repo", Doc: "the repository: \"repo\" (the default) for the primary, an extra repository's name", Type: "string"}},
			Handler: s.getProjectMR, Returns: MRRow{}, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "POST", Path: "/api/projects/{id}/mrs/{iid}/runs", ID: "startMRRun", Tag: tagProjects,
			Summary: "Start a run of a flow on a merge request",
			Doc:     "Starts a run on the merge request of a flow whose runs are started on one (operates_on: merge_request; the project's default flow unless the body names another), given its title and description as its work. No ticket is made. 409 while another run is still working on it.",
			Body:    MRRunRequest{}, Returns: MRRunStarted{}, Status: http.StatusCreated,
			Handler: s.startMRRun, Enabled: haveConf, Scope: ScopeProject, Action: authz.RunOperate},
		{Method: "POST", Path: "/api/projects/{id}/runs", ID: "startNothingRun", Tag: tagProjects,
			Summary: "Start a run on nothing: a workspace on a branch, with no ticket or merge request",
			Doc: "Starts a run of a flow whose runs are started on nothing (operates_on: nothing; the project's default flow unless the body names another): " +
				"400 for a flow started on a ticket or a merge request. Everything in the body is optional: a title (\"manual run - \" and the time when left out), " +
				"the branch to start from (the repository's default), new_branch to name the fresh branch forked from it (named after the run when left out), " +
				"or on_branch to work on the branch itself, with nothing forked. " +
				"Any number may run at once, up to the environment cap (409).",
			Body: NothingRunRequest{}, Returns: RunRef{}, Status: http.StatusCreated,
			Handler: s.startNothingRun, Enabled: haveConf, Scope: ScopeProject, Action: authz.RunOperate},
		{Method: "GET", Path: "/api/projects/{id}/egress-audit", ID: "getProjectEgressAudit", Tag: tagEgress,
			Summary: "Everything this project's workspaces reached or were blocked from",
			Query:   auditQuery, Handler: s.getProjectEgressAudit, Returns: []egressport.EgressAuditRow{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/projects/{id}/sandbox-usage", ID: "getSandboxUsage", Tag: tagProjects,
			Summary: "What the workshop's recent runs' sandboxes reached: peak memory, its limit, processes killed at it",
			Handler: s.getSandboxUsage, Returns: SandboxUsage{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "POST", Path: "/api/projects/{id}/preflight", ID: "preflightProject", Tag: tagProjects,
			Summary: "Check a project is ready to run, step by step",
			Handler: s.preflightProject, Returns: PreflightResult{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectWrite},
		{Method: "POST", Path: "/api/projects/{id}/envcheck", ID: "startEnvCheck", Tag: tagProjects,
			Summary: "Prove the project's workspace actually builds (throwaway provision)",
			Doc:     "Starting a check cancels the project's running one, if any: the newest check is the one that matters.",
			Handler: s.startEnvCheck, Body: EnvCheckRequest{}, Returns: EnvCheckRef{},
			Status: http.StatusAccepted, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectWrite},
		{Method: "GET", Path: "/api/projects/{id}/build-cache", ID: "getBuildCache", Tag: tagProjects,
			Summary: "What the project's devcontainer build cache holds",
			Doc:     "The cache is per project and outlives its runs — it is what stops every run rebuilding the image into its own throwaway daemon.",
			Handler: s.getBuildCache, Returns: BuildCacheInfo{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "DELETE", Path: "/api/projects/{id}/build-cache", ID: "clearBuildCache", Tag: tagProjects,
			Summary: "Empty the project's build cache",
			Doc:     "Safe: the next build repopulates it, so the cost of clearing needlessly is one slow build.",
			Handler: s.deleteBuildCache, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectWrite},
		{Method: "GET", Path: "/api/projects/{id}/caches", ID: "getFolderCaches", Tag: tagProjects,
			Summary: "What the project keeps of its cached folders",
			Doc:     "Each of the workshop's cached folders (workspace.caches), per architecture, as the project's gateway keeps it: its size, the commit and run that saved it, its hits, and by name the reads that found nothing yet.",
			Handler: s.getFolderCaches, Returns: FolderCachesInfo{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "DELETE", Path: "/api/projects/{id}/caches", ID: "clearFolderCaches", Tag: tagProjects,
			Summary: "Delete every cached folder the project keeps",
			Doc:     "Safe: the next clean run saves each one afresh, so clearing costs one slower setup.",
			Handler: s.deleteFolderCache, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectWrite},
		{Method: "DELETE", Path: "/api/projects/{id}/caches/{name}", ID: "clearFolderCache", Tag: tagProjects,
			Summary: "Delete one cached folder the project keeps",
			Doc:     "Every architecture of it. The next clean run saves it afresh.",
			Handler: s.deleteFolderCache, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectWrite},
		{Method: "GET", Path: "/api/projects/{id}/secrets", ID: "listProjectSecrets", Tag: tagProjects,
			Summary: "The project's secrets, by name",
			Doc:     "What a flow's MCP servers read where they say ${secrets.<name>}. Names and when each was last set — never a value.",
			Handler: s.listProjectSecrets, Returns: []confstore.ProjectSecret{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectSecrets},
		{Method: "PUT", Path: "/api/projects/{id}/secrets/{name}", ID: "setProjectSecret", Tag: tagProjects,
			Summary: "Set one project secret",
			Doc:     "Creates or replaces it; sealed at rest. A name is a lowercase slug. The next agent stage that reads it gets the new value — no new run needed.",
			Body:    ProjectSecretRequest{}, Handler: s.putProjectSecret, Returns: confstore.ProjectSecret{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectSecrets},
		{Method: "DELETE", Path: "/api/projects/{id}/secrets/{name}", ID: "deleteProjectSecret", Tag: tagProjects,
			Summary: "Remove one project secret",
			Doc:     "A flow that reads it is refused at its next run's creation.",
			Handler: s.deleteProjectSecret, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectSecrets},
		{Method: "GET", Path: "/api/projects/{id}/browser", ID: "getProjectBrowser", Tag: tagProjects,
			Summary: "The project's browser: its toggle and its container",
			Doc:     "One container per project, a Chromium per agent session (the builtin browser MCP server). The toggle is the project's workspace.browser.enabled; this says whether the container runs, with what image, and how many sessions use it.",
			Handler: s.getProjectBrowser, Returns: BrowserInfo{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/envchecks/{id}", ID: "getEnvCheck", Tag: tagProjects,
			Summary: "Poll a workspace check",
			Handler: s.getEnvCheck, Returns: envcheck.CheckRun{}, Enabled: haveConf, Scope: ScopeEnvCheck, Action: authz.ProjectRead},
		{Method: "DELETE", Path: "/api/envchecks/{id}", ID: "cancelEnvCheck", Tag: tagProjects,
			Summary: "Cancel a running workspace check",
			Doc:     "The check stops at its next step and still destroys its workspace.",
			Handler: s.cancelEnvCheck, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeEnvCheck, Action: authz.ProjectWrite},
		{Method: "GET", Path: "/api/projects/{id}/envcheck", ID: "getLatestEnvCheck", Tag: tagProjects,
			Summary: "The project's most recent workspace check",
			Doc:     "Running or finished — what a page opened mid-check follows.",
			Handler: s.getLatestEnvCheck, Returns: envcheck.CheckRun{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
	}
}

// flowRoutes is flows and automations.
func (s *Server) flowRoutes() []Route {
	return []Route{
		// A flow belongs to a project: its stages name that project's commands
		// and its agents know that repository. The built-ins stay global
		// templates, and copying is how a good flow reaches another project.
		{Method: "GET", Path: "/api/flows", ID: "listAllFlows", Tag: tagFlows,
			Summary: "Every flow of one's projects, for the cross-project overview",
			Handler: s.listFlows, Returns: []flowResp{}, Enabled: haveConf, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/flow-templates", ID: "listFlowTemplates", Tag: tagFlows,
			Summary: "The compiled-in flow templates a project can adopt or copy",
			Handler: s.listBuiltinFlows, Returns: []flowResp{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_flow_templates", Doc: "The built-in flows, with their YAML: examples of the flow language, and what a workshop's flows can start from."}},
		{Method: "POST", Path: "/api/flow-templates/{name}/copy", ID: "copyFlowTemplate", Tag: tagFlows,
			Summary: "Copy a compiled-in template into a project",
			Doc:     "A template belongs to no project, so it is copied from here rather than from under one. Copying it under its own name adopts it: the project gets its own editable document, which shadows the template from then on.",
			Handler: s.copyFlowTemplate, Body: CopyFlowRequest{}, Returns: flowResp{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/flows/schema", ID: "getFlowSchema", Tag: tagFlows,
			Summary: "The JSON Schema of a flow document as it is written",
			Doc:     "The YAML with its shorthand, for an editor to validate, complete and document as a person types; its lists (stage types, signals, actions and their inputs) come from the registries. The parser stays the authority: validate a document for the rules a schema cannot say.",
			Handler: s.getFlowSchema, Returns: map[string]any{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_flow_schema", Doc: "The JSON Schema of a flow document: every field, stage type, signal and action. Read it before writing a flow; validate_flow checks what a schema cannot."}},
		{Method: "POST", Path: "/api/flows/validate", ID: "validateFlow", Tag: tagFlows,
			Summary: "Validate a flow document without saving it",
			Doc:     "Project-independent: the parser checks the document itself, and a flow carries its own agents.",
			Handler: s.validateFlow, Body: ValidateFlowRequest{}, Returns: FlowValidation{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "validate_flow", Doc: "Check a flow's YAML without saving it. Answers its errors, or on success its parameters, what its runs operate on and its phases. Stores nothing.",
				Args: map[string]string{
					"yaml":   "The whole flow document, as YAML.",
					"params": "Values for the flow's parameters by name, as a workshop binds them (list_flow_bindings); omit to check the document with its own defaults.",
				}}},

		{Method: "POST", Path: "/api/workspace/custom/validate", ID: "validateCustomWorkspace", Tag: tagProjects,
			Summary: "Validate a custom workspace document without saving it",
			Doc:     "The workshop form's check as a person types: the engine's own reading of the document, each error naming its key and line. Stores nothing.",
			Handler: s.validateCustomWorkspace, Body: ValidateCustomWorkspaceRequest{}, Returns: CustomWorkspaceValidation{},
			Enabled: haveConf, Action: authz.ProjectRead},

		{Method: "GET", Path: "/api/projects/{id}/flows", ID: "listFlows", Tag: tagFlows,
			Summary: "A project's flows, with the templates it has not adopted",
			Handler: s.listFlows, Returns: []flowResp{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_flows", Doc: "A workshop's flows, each with its YAML document, and the built-in templates it has not adopted. A flow says what a run does, stage by stage.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "POST", Path: "/api/projects/{id}/flows", ID: "createFlow", Tag: tagFlows,
			Summary: "Create a flow in a project",
			Handler: s.createFlow, Body: CreateFlowRequest{}, Returns: flowResp{},
			Status: http.StatusCreated, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "create_flow", Doc: "Save a new flow in a workshop from its YAML document (get_flow_schema gives the language; validate_flow checks a document first).", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: "/api/projects/{id}/flows/{name}", ID: "getFlow", Tag: tagFlows,
			Summary: "One of a project's flows",
			Doc:     "Falls back to the built-in template of that name, marked builtin, when the project has not saved its own.",
			Handler: s.getFlow, Returns: flowResp{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_flow", Doc: "One of a workshop's flows, with its YAML document. A name the workshop has not saved falls back to the built-in template of that name.", Args: map[string]string{"id": argWorkshop, "name": argFlow}}},
		{Method: "PUT", Path: "/api/projects/{id}/flows/{name}", ID: "updateFlow", Tag: tagFlows,
			Summary: "Replace one of a project's flows",
			Doc:     "Saving a built-in template's name for the first time creates this project's own copy of it.",
			Handler: s.putFlow, Body: UpdateFlowRequest{}, Returns: flowResp{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "update_flow", Doc: "Replace a workshop's flow with a new version of its YAML document. New runs start on it; runs going keep the version they started on.", Args: map[string]string{"id": argWorkshop, "name": argFlow}}},
		{Method: "DELETE", Path: "/api/projects/{id}/flows/{name}", ID: "deleteFlow", Tag: tagFlows,
			Summary: "Delete a project's flow (resets to the template, when there is one)",
			Handler: s.deleteFlow, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "POST", Path: "/api/projects/{id}/flows/{name}/copy", ID: "copyFlow", Tag: tagFlows,
			Summary: "Copy a flow into another project",
			Handler: s.copyFlow, Body: CopyFlowRequest{}, Returns: flowResp{},
			Status: http.StatusCreated, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/projects/{id}/automations", ID: "listAutomations", Tag: tagAutomations,
			Summary: "The project's automations: how runs begin without a person",
			Handler: s.listAutomations, Returns: []confstore.Automation{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_automations", Doc: "A workshop's automations: how its runs begin without a person (schedules, new tickets, merge requests).", Args: map[string]string{"id": argWorkshop}}},
		{Method: "POST", Path: "/api/projects/{id}/automations", ID: "createAutomation", Tag: tagAutomations,
			Summary: "Create an automation",
			Doc:     "Validated the way a firing would be: the integration is a ticket source, the schedule parses, the flow resolves and its operates_on fits the kind (merge_request for a merge_request automation, ticket otherwise — or nothing for a cron automation, which then takes no ticket_id: each slot starts a run of its own, skipped while the previous one is still going), the params are ones it accepts.",
			Handler: s.createAutomation, Body: AutomationRequest{}, Returns: confstore.Automation{},
			Status: http.StatusCreated, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "create_automation", Doc: "Add an automation to a workshop: a schedule, or a tracker query polled for new tickets, that starts runs without a person.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: "/api/projects/{id}/automations/{aid}", ID: "getAutomation", Tag: tagAutomations,
			Summary: "One automation, with what the watcher last did with it",
			Handler: s.getAutomation, Returns: confstore.Automation{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "PUT", Path: "/api/projects/{id}/automations/{aid}", ID: "updateAutomation", Tag: tagAutomations,
			Summary: "Replace an automation (its last poll, firing and error are kept)",
			Handler: s.updateAutomation, Body: AutomationRequest{}, Returns: confstore.Automation{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "update_automation", Doc: "Replace one of a workshop's automations (enabling or disabling it too).", Args: map[string]string{"id": argWorkshop, "aid": "The automation's id, from list_automations."}}},
		{Method: "DELETE", Path: "/api/projects/{id}/automations/{aid}", ID: "deleteAutomation", Tag: tagAutomations,
			Summary: "Delete an automation (the tickets it recorded and their runs stay)",
			Handler: s.deleteAutomation, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/projects/{id}/flow-bindings", ID: "listFlowBindings", Tag: tagFlows,
			Summary: "The project's parameter bindings, one per configured flow",
			Handler: s.listFlowBindings, Returns: []confstore.FlowBinding{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_flow_bindings", Doc: "A workshop's parameter bindings, one per flow it has configured: the values (harness, model and others) its runs of that flow get.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: "/api/projects/{id}/flows/{name}/binding", ID: "getFlowBinding", Tag: tagFlows,
			Summary: "The project's values for a flow's parameters",
			Doc:     "404 when the project bound nothing: the flow runs on its declared defaults. A template is configurable without being copied.",
			Handler: s.getFlowBinding, Returns: confstore.FlowBinding{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "PUT", Path: "/api/projects/{id}/flows/{name}/binding", ID: "putFlowBinding", Tag: tagFlows,
			Summary: "Bind values to a flow's parameters for this project",
			Doc:     "Replaces the binding. Every key must be a parameter the flow declares (the engine-known names included) and every value one it accepts — checked the way a run checks them; an empty value unbinds. A binding left with no values is removed. The document itself is untouched.",
			Handler: s.putFlowBinding, Body: FlowBindingRequest{}, Returns: confstore.FlowBinding{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "DELETE", Path: "/api/projects/{id}/flows/{name}/binding", ID: "deleteFlowBinding", Tag: tagFlows,
			Summary: "Put the project back to the flow's declared defaults",
			Handler: s.deleteFlowBinding, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/projects/{id}/flows/{name}/versions", ID: "listFlowVersions", Tag: tagFlows,
			Summary: "A flow's version history within its project",
			Handler: s.listFlowVersions, Returns: []confstore.FlowVersion{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_flow_versions", Doc: "A flow's saved versions in a workshop, newest first, each with its content hash.", Args: map[string]string{"id": argWorkshop, "name": argFlow}}},
		{Method: "GET", Path: "/api/projects/{id}/flow-versions/{hash}", ID: "getFlowVersion", Tag: tagFlows,
			Summary: "One flow version by content hash",
			Handler: s.getFlowVersion, Returns: confstore.FlowVersion{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_flow_version", Doc: "One saved version of a workshop's flow, by content hash, with its YAML.", Args: map[string]string{"id": argWorkshop, "hash": "The version's content hash, from list_flow_versions."}}},
	}
}
