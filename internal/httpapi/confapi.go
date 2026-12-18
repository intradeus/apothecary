package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/flow/actionspec"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/flow/harnessspec"
	"apothecary/internal/flow/signalspec"
	"apothecary/internal/platform/secrets"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/kinds"
	"apothecary/internal/project/resolution"
	"apothecary/internal/workspace/customdef"
	"apothecary/internal/workspace/envcheck"
	"apothecary/internal/workspace/resources"
	"apothecary/internal/workspace/wsinfo"
)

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
	Repos     []confstore.ExtraRepo     `json:"repos,omitempty"`
	Commands  map[string]string         `json:"commands"`
	Workspace confstore.WorkspaceConfig `json:"workspace"`
	// TicketSourceID is the workshop's ticket source: a ticketsource
	// integration of the owner's; empty on a create is the owner's internal
	// tracker, on an update the current one.
	TicketSourceID string `json:"ticket_source_id"`
}

func (b projectBody) toProject() confstore.Project {
	return confstore.Project{
		Name: b.Name, RepoAccountID: b.RepoAccountID, ProvisionerID: b.ProvisionerID,
		HarnessIDs: b.HarnessIDs, Repo: b.Repo, Repos: b.Repos,
		Commands: b.Commands, Workspace: b.Workspace,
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

// preflightProject checks the workshop once and, per configuration (the one
// the query names, else each one a default names), its flow, values, models
// and harnesses.
func (s *Server) preflightProject(w http.ResponseWriter, r *http.Request) {
	projectID, cid := r.PathValue("id"), r.URL.Query().Get("configuration")
	if cid != "" {
		if _, err := s.Conf.RunConfiguration(r.Context(), projectID, cid); err != nil {
			confErr(w, err)
			return
		}
	}
	steps := s.Runs.PreflightProject(r.Context(), projectID, cid)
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
	projectID := r.PathValue("id")
	if body.Configuration != "" {
		if _, err := s.Conf.RunConfiguration(r.Context(), projectID, body.Configuration); err != nil {
			confErr(w, err)
			return
		}
	}
	id, err := s.EnvCheck.Start(r.Context(), projectID, body.Configuration, body.Keep)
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
			Tool: &Tool{Name: "list_workshops", Doc: "List the workshops you can see: your own and those shared with you. Each has its id, name, repositories and ticket source, and your role in it. Most other tools take a workshop id from here."}},
		{Method: "POST", Path: "/api/projects", ID: "createProject", Tag: tagProjects,
			Summary: "Create a project",
			Handler: s.createProject, Body: projectBody{}, Returns: ProjectView{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.ProjectCreate},
		{Method: "GET", Path: "/api/projects/{id}", ID: "getProject", Tag: tagProjects,
			Summary: "One project, with one's access", Handler: s.getProject, Returns: ProjectView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_workshop", Doc: "One workshop: its repositories, ticket source, settings and your role in it. Its configurations (what its runs run) are list_configurations.", Args: map[string]string{"id": argWorkshop}}},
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
			Summary: "Merge requests of a project's repository, open ones unless filtered, with the runs on each",
			Doc: "The repository's merge requests matching the filters, newest first: each with its author, head, assignees, reviewers and labels, what it is stacked on among the open ones, and the runs that went through it here — how many have it in their data (started on it, or opened it) and the newest. " +
				"The filters combine with AND and go to the repository host as its own query; @me is the host's own account. One the host cannot apply is left out and named in warnings. " +
				"view reads one of the caller's saved merge request views (its repository when repo is absent); a filter parameter that is present replaces the view's. " +
				"What a run of a flow started on merge requests (operates_on: merge_request) may be started on.",
			Query: []Param{
				{Name: "repo", Doc: "the repository: \"repo\" (the default) for the primary, an extra repository's name", Type: "string"},
				viewParam,
				{Name: repoport.FilterState, Doc: "open, merged, closed or any; absent = the view's, else open", Enum: []string{"open", "merged", "closed", "any"}},
				{Name: repoport.FilterAssignee, Doc: userParamDoc("whom the merge request is assigned to", false)},
				{Name: repoport.FilterAuthor, Doc: userParamDoc("who opened it", false)},
				{Name: repoport.FilterReviewer, Doc: userParamDoc("who is asked to review it", false)},
				{Name: repoport.FilterDraft, Doc: "yes: drafts only, no: no drafts; empty = either (present: replaces the view's)", Enum: []string{"yes", "no"}},
				{Name: repoport.FilterApproved, Doc: "yes: approved only, no: not approved; empty = either (present: replaces the view's)", Enum: []string{"yes", "no"}},
				{Name: repoport.FilterTarget, Doc: "the branch it merges into (present: replaces the view's)"},
				labelParam,
				textParam,
			},
			Handler: s.listProjectMRs, Returns: MRListPage{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/projects/{id}/mr-labels", ID: "listProjectMRLabels", Tag: tagProjects,
			Summary: "The labels a project repository's merge requests can be filtered by",
			Doc:     "Its repository host's list; none from a host that cannot list them.",
			Query:   []Param{{Name: "repo", Doc: "the repository: \"repo\" (the default) for the primary, an extra repository's name", Type: "string"}},
			Handler: s.listProjectMRLabels, Returns: []string{}, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/projects/{id}/mrs/{iid}", ID: "getProjectMR", Tag: tagProjects,
			Summary: "One merge request, with its description and the runs on it",
			Query:   []Param{{Name: "repo", Doc: "the repository: \"repo\" (the default) for the primary, an extra repository's name", Type: "string"}},
			Handler: s.getProjectMR, Returns: MRRow{}, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "POST", Path: "/api/projects/{id}/mrs/{iid}/runs", ID: "startMRRun", Tag: tagProjects,
			Summary: "Start a run on a merge request",
			Doc:     "Starts a run on the merge request — of the configuration the body names, a custom start of a flow, or the workshop's default configuration for merge requests — whose flow is started on one (operates_on: merge_request), given its title and description as its work. No ticket is made. Unknown body fields are 400. 409 while another run is still working on it.",
			Body:    MRRunRequest{}, Returns: MRRunStarted{}, Status: http.StatusCreated,
			Handler: s.startMRRun, Enabled: haveConf, Scope: ScopeProject, Action: authz.RunOperate},
		{Method: "POST", Path: "/api/projects/{id}/runs", ID: "startNothingRun", Tag: tagProjects,
			Summary: "Start a run on nothing: a workspace on a branch, with no ticket or merge request",
			Doc: "Starts a run — of the configuration the body names, a custom start of a flow, or the workshop's default configuration for runs on nothing — whose flow is started on nothing (operates_on: nothing): " +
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
			Doc:     "The workshop's steps once, then the flow, values, models and harnesses of each configuration a default names — or of the one configuration names. Each such step carries its configuration's name; with no default and none named, the flow step is skipped and the check does not pass.",
			Query:   []Param{{Name: "configuration", Doc: "a configuration's id: check that one only"}},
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

// automationRoutes is automations, and the custom workspace check.
func (s *Server) automationRoutes() []Route {
	return []Route{
		{Method: "POST", Path: "/api/workspace/custom/validate", ID: "validateCustomWorkspace", Tag: tagProjects,
			Summary: "Validate a custom workspace document without saving it",
			Doc:     "The workshop form's check as a person types: the engine's own reading of the document, each error naming its key and line. Stores nothing.",
			Handler: s.validateCustomWorkspace, Body: ValidateCustomWorkspaceRequest{}, Returns: CustomWorkspaceValidation{},
			Enabled: haveConf, Action: authz.ProjectRead},

		{Method: "GET", Path: "/api/projects/{id}/automations", ID: "listAutomations", Tag: tagAutomations,
			Summary: "The project's automations: how runs begin without a person",
			Handler: s.listAutomations, Returns: []confstore.Automation{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_automations", Doc: "A workshop's automations: how its runs begin without a person (schedules, new tickets, merge requests).", Args: map[string]string{"id": argWorkshop}}},
		{Method: "POST", Path: "/api/projects/{id}/automations", ID: "createAutomation", Tag: tagAutomations,
			Summary: "Create an automation",
			Doc:     "Validated the way a firing would be: the integration is a ticket source, the schedule parses, the configuration is the workshop's and its flow's operates_on fits the kind (merge_request for a merge_request automation, ticket otherwise — or nothing for a cron automation, which then takes no ticket_id: each slot starts a run of its own, skipped while the previous one is still going). Enabled needs a configuration_id (400 without one); a configuration of another workshop is 404.",
			Handler: s.createAutomation, Body: AutomationRequest{}, Returns: confstore.Automation{},
			Status: http.StatusCreated, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "create_automation", Doc: "Add an automation to a workshop: a schedule, a tracker query polled for new tickets, or a watch on merge requests, that starts runs without a person. configuration_id (from list_configurations) is what each firing runs; enabling one needs it.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: "/api/projects/{id}/automations/{aid}", ID: "getAutomation", Tag: tagAutomations,
			Summary: "One automation, with what the watcher last did with it",
			Handler: s.getAutomation, Returns: confstore.Automation{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "PUT", Path: "/api/projects/{id}/automations/{aid}", ID: "updateAutomation", Tag: tagAutomations,
			Summary: "Replace an automation (its last poll, firing and error are kept)",
			Handler: s.updateAutomation, Body: AutomationRequest{}, Returns: confstore.Automation{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "update_automation", Doc: "Replace one of a workshop's automations (enabling or disabling it too): send every field, configuration_id included (from list_configurations).", Args: map[string]string{"id": argWorkshop, "aid": "The automation's id, from list_automations."}}},
		{Method: "DELETE", Path: "/api/projects/{id}/automations/{aid}", ID: "deleteAutomation", Tag: tagAutomations,
			Summary: "Delete an automation (the tickets it recorded and their runs stay)",
			Handler: s.deleteAutomation, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
	}
}
