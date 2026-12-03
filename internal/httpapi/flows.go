package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/flow"
	"apothecary/internal/flow/builtin"
	"apothecary/internal/project/confstore"
	"apothecary/internal/run"
)

// Flows are a person's library, like skills: the library's routes
// (/api/flows…) are the caller's own, and a workshop runs its owner's flows,
// else the built-in of the name. A member of a workshop reads through it
// (/api/projects/{id}/flows…): the flows its configurations name and the
// built-ins it runs, or the owner's whole library with project:author.

// LibraryFlow is a flow as a library lists it: a saved document, or a
// built-in nobody saved (builtin). shadows_builtin is a saved flow over a
// built-in's name: deleting it puts the built-in back. operates_on,
// parameters and phases describe the document, absent when it no longer
// parses. configured_in is the configurations naming it, by workshop: the
// caller's own workshops on the library's routes, the one workshop when read
// through it.
type LibraryFlow struct {
	Name           string             `json:"name"`
	YAML           string             `json:"yaml"`
	Hash           string             `json:"hash"`
	Layout         json.RawMessage    `json:"layout,omitempty"`
	UpdatedAt      *time.Time         `json:"updated_at,omitempty"`
	Builtin        bool               `json:"builtin"`
	ShadowsBuiltin bool               `json:"shadows_builtin"`
	OperatesOn     string             `json:"operates_on,omitempty"`
	Parameters     []flow.Param       `json:"parameters,omitempty"`
	Phases         []PhaseSummary     `json:"phases,omitempty"`
	ConfiguredIn   []FlowConfiguredIn `json:"configured_in"`
}

// FlowConfiguredIn is one workshop's configurations naming a flow, by name.
type FlowConfiguredIn struct {
	ProjectID      string   `json:"project_id"`
	ProjectName    string   `json:"project_name"`
	Configurations []string `json:"configurations"`
}

// FlowSaved answers a save: the flow, and the configurations of the
// caller's workshops naming it that have a problem now. The save went
// through either way.
type FlowSaved struct {
	Flow     LibraryFlow                      `json:"flow"`
	Problems []confstore.ConfigurationProblem `json:"problems"`
}

// FlowDeleted answers a delete: the configurations naming the flow that
// have a problem now (those that fell back to a built-in it shadowed).
type FlowDeleted struct {
	Problems []confstore.ConfigurationProblem `json:"problems"`
}

// describeFlow presents a saved row (builtin false) or a built-in with what
// a configuration and a start need of it: what its runs are started on, its
// parameters and phases. A document that no longer parses is served without
// them — the editor shows the parse error, the rest of the list stays
// usable.
func describeFlow(row confstore.FlowRow, isBuiltin bool, in []FlowConfiguredIn) LibraryFlow {
	out := LibraryFlow{Name: row.Name, YAML: row.YAML, Hash: row.Hash, Layout: row.Layout, Builtin: isBuiltin,
		ShadowsBuiltin: !isBuiltin && builtin.Flow(row.Name) != nil, ConfiguredIn: in}
	if out.ConfiguredIn == nil {
		out.ConfiguredIn = []FlowConfiguredIn{}
	}
	f := builtin.Flow(row.Name)
	if !isBuiltin {
		at := row.UpdatedAt
		out.UpdatedAt = &at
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

// builtinFlowRow presents a compiled-in flow as a row of no one's.
func builtinFlowRow(name string) (confstore.FlowRow, bool) {
	y, ok := builtin.FlowYAML(name)
	if !ok {
		return confstore.FlowRow{}, false
	}
	return confstore.FlowRow{Name: name, YAML: y, Hash: builtin.Flow(name).Hash}, true
}

// libraryWithBuiltins is the rows, then every built-in none of them
// shadows, each described with its configurations; keep filters the rows.
func libraryWithBuiltins(rows []confstore.FlowRow, keep func(name string) bool, in func(name string) []FlowConfiguredIn) []LibraryFlow {
	out := make([]LibraryFlow, 0, len(rows)+len(builtin.FlowNames()))
	saved := map[string]bool{}
	for _, row := range rows {
		saved[row.Name] = true
		if keep(row.Name) {
			out = append(out, describeFlow(row, false, in(row.Name)))
		}
	}
	for _, name := range builtin.FlowNames() {
		if saved[name] {
			continue
		}
		row, _ := builtinFlowRow(name)
		out = append(out, describeFlow(row, true, in(name)))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// configuredIn is where the workshops' configurations name each flow: flow
// name → one entry per workshop, in the workshops' order.
func (s *Server) configuredIn(ctx context.Context, projects []confstore.Project) (map[string][]FlowConfiguredIn, error) {
	out := map[string][]FlowConfiguredIn{}
	for _, p := range projects {
		cs, err := s.Conf.ListConfigurations(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			list := out[c.FlowName]
			if n := len(list); n > 0 && list[n-1].ProjectID == p.ID {
				list[n-1].Configurations = append(list[n-1].Configurations, c.Name)
				continue
			}
			out[c.FlowName] = append(list, FlowConfiguredIn{ProjectID: p.ID, ProjectName: p.Name, Configurations: []string{c.Name}})
		}
	}
	return out, nil
}

// ownWorkshops are the workshops userID owns: the ones its library runs in.
func (s *Server) ownWorkshops(ctx context.Context, userID string) ([]confstore.Project, error) {
	ps, err := s.Conf.ListProjects(ctx, userID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ps, func(p confstore.Project) bool { return p.UserID != userID }), nil
}

// libraryConfiguredIn is configuredIn over the caller's own workshops: those
// of them its token is limited to, when it is limited to some.
func (s *Server) libraryConfiguredIn(ctx context.Context) (map[string][]FlowConfiguredIn, error) {
	ps, err := s.ownWorkshops(ctx, auth.UserID(ctx))
	if err != nil {
		return nil, err
	}
	if p, _ := auth.PrincipalFrom(ctx); p.Token != nil && p.Token.ProjectIDs != nil {
		ps = slices.DeleteFunc(ps, func(pr confstore.Project) bool { return !slices.Contains(p.Token.ProjectIDs, pr.ID) })
	}
	return s.configuredIn(ctx, ps)
}

// flowSecretsAllowed: a flow that reads a workshop's secrets
// (${secrets.<name>}, as the document decodes) reads them in every
// workshop of its owner that runs it, so a token writes one only when it
// holds project:secrets and is limited to no workshop. A person's session,
// or a full-access token (the account itself), always may.
func flowSecretsAllowed(w http.ResponseWriter, r *http.Request, yaml string) bool {
	if len(flow.DocSecrets([]byte(yaml))) == 0 {
		return true
	}
	p, _ := auth.PrincipalFrom(r.Context())
	if p.Token == nil || !p.Token.Scoped() ||
		(slices.Contains(p.Token.Actions, string(authz.ProjectSecrets)) && len(p.Token.ProjectIDs) == 0) {
		return true
	}
	writeErr(w, http.StatusForbidden, "this flow reads a workshop's secrets: a token writes it only holding "+
		string(authz.ProjectSecrets)+" and limited to no workshop")
	return false
}

// --- the library ---------------------------------------------------------------

func (s *Server) listLibraryFlows(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.Conf.ListFlows(ctx, auth.UserID(ctx))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err := s.libraryConfiguredIn(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, libraryWithBuiltins(rows, func(string) bool { return true },
		func(name string) []FlowConfiguredIn { return in[name] }))
}

// libraryFlow is the caller's flow name: saved, else the built-in.
func (s *Server) libraryFlow(ctx context.Context, name string) (LibraryFlow, error) {
	in, err := s.libraryConfiguredIn(ctx)
	if err != nil {
		return LibraryFlow{}, err
	}
	row, err := s.Conf.GetFlow(ctx, auth.UserID(ctx), name)
	if err == nil {
		return describeFlow(row, false, in[name]), nil
	}
	if !errors.Is(err, confstore.ErrNotFound) {
		return LibraryFlow{}, err
	}
	if brow, ok := builtinFlowRow(name); ok {
		return describeFlow(brow, true, in[name]), nil
	}
	return LibraryFlow{}, err
}

func (s *Server) getLibraryFlow(w http.ResponseWriter, r *http.Request) {
	f, err := s.libraryFlow(r.Context(), r.PathValue("name"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) createLibraryFlow(w http.ResponseWriter, r *http.Request) {
	var body CreateFlowRequest
	if !readJSON(w, r, &body) || !flowSecretsAllowed(w, r, body.YAML) {
		return
	}
	ctx := r.Context()
	if _, err := s.Conf.GetFlow(ctx, auth.UserID(ctx), body.Name); err == nil {
		writeErr(w, http.StatusConflict, "flow "+body.Name+" is in your library already (PUT to update)")
		return
	} else if !errors.Is(err, confstore.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := s.Conf.SaveFlow(ctx, auth.UserID(ctx), body.Name, body.YAML, body.Layout); err != nil {
		confErr(w, err)
		return
	}
	s.writeFlowSaved(w, r, http.StatusCreated, body.Name)
}

func (s *Server) updateLibraryFlow(w http.ResponseWriter, r *http.Request) {
	var body UpdateFlowRequest
	if !readJSON(w, r, &body) || !flowSecretsAllowed(w, r, body.YAML) {
		return
	}
	ctx, name := r.Context(), r.PathValue("name")
	if _, err := s.Conf.SaveFlow(ctx, auth.UserID(ctx), name, body.YAML, body.Layout); err != nil {
		confErr(w, err)
		return
	}
	s.writeFlowSaved(w, r, http.StatusOK, name)
}

// writeFlowSaved answers a save with the flow as saved and the
// configurations it left with a problem.
func (s *Server) writeFlowSaved(w http.ResponseWriter, r *http.Request, status int, name string) {
	ctx := r.Context()
	f, err := s.libraryFlow(ctx, name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "flow "+name+" saved; reading it back: "+err.Error())
		return
	}
	problems, err := s.Conf.ConfigurationProblems(ctx, auth.UserID(ctx), name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "flow "+name+" saved; checking its configurations: "+err.Error())
		return
	}
	writeJSON(w, status, FlowSaved{Flow: f, Problems: problems})
}

func (s *Server) deleteLibraryFlow(w http.ResponseWriter, r *http.Request) {
	ctx, name := r.Context(), r.PathValue("name")
	if err := s.Conf.DeleteFlow(ctx, auth.UserID(ctx), name); err != nil {
		if errors.Is(err, confstore.ErrNotFound) && builtin.Flow(name) != nil {
			// Built-ins live in the binary: with nothing saved over this one
			// there is nothing to delete.
			writeErr(w, http.StatusConflict, "flow "+name+" is a built-in: your library has no flow of that name to delete")
			return
		}
		confErr(w, err)
		return
	}
	problems, err := s.Conf.ConfigurationProblems(ctx, auth.UserID(ctx), name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "flow "+name+" deleted; checking its configurations: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, FlowDeleted{Problems: problems})
}

// copyLibraryFlow copies a flow of the library, or a built-in, to a new
// name in it.
func (s *Server) copyLibraryFlow(w http.ResponseWriter, r *http.Request) {
	var body CopyFlowRequest
	if !readJSON(w, r, &body) {
		return
	}
	ctx, from := r.Context(), r.PathValue("name")
	src, err := s.libraryFlow(ctx, from)
	if err != nil {
		confErr(w, err)
		return
	}
	if !flowSecretsAllowed(w, r, src.YAML) {
		return
	}
	row, err := s.Conf.CopyFlow(ctx, auth.UserID(ctx), from, body.Name)
	if err != nil {
		confErr(w, err)
		return
	}
	in, err := s.libraryConfiguredIn(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, describeFlow(row, false, in[row.Name]))
}

func (s *Server) listLibraryFlowVersions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.Conf.FlowVersions(ctx, auth.UserID(ctx), r.PathValue("name"))
	if err != nil {
		confErr(w, err)
		return
	}
	if rows == nil {
		rows = []confstore.FlowVersion{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) getLibraryFlowVersion(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := s.Conf.FlowVersion(ctx, auth.UserID(ctx), r.PathValue("hash"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// listBuiltinFlows serves the compiled-in flows on their own: what a
// library starts from, whatever anyone saved over them.
func (s *Server) listBuiltinFlows(w http.ResponseWriter, r *http.Request) {
	out := make([]LibraryFlow, 0, len(builtin.FlowNames()))
	for _, name := range builtin.FlowNames() {
		row, _ := builtinFlowRow(name)
		out = append(out, describeFlow(row, true, nil))
	}
	writeJSON(w, http.StatusOK, out)
}

// getFlowSchema serves the flow document's JSON Schema (flow.Schema).
func (s *Server) getFlowSchema(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/schema+json")
	_, _ = w.Write(flow.Schema())
}

// validateFlow answers the editor with the document's real verdict. Since v3
// a flow carries its agents, so every contract violation is a parse error and
// there is no second, workshop-aware pass to fold in: `errors` refuse the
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
	// A configuration's values are validated by the same rules as the
	// author's defaults; a value that breaks one is an error of the document
	// as that configuration would run it.
	if len(body.Params) > 0 {
		if bound, err := f.Resolve(body.Params); err != nil {
			out.OK, out.Errors = false, []string{err.Error()}
		} else {
			out.Warnings, out.Phases = bound.Warnings, phaseSummaries(bound)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// --- through a workshop ----------------------------------------------------------

// workshopFlows is what the caller reads of a workshop's flows: its owner's
// library filtered to what the caller may read (all of it with
// project:author, else the flows its configurations name), and where the
// workshop's configurations name each flow.
type workshopFlows struct {
	owner  string
	author bool
	rows   []confstore.FlowRow
	in     map[string][]FlowConfiguredIn
}

func (s *Server) workshopFlows(ctx context.Context, projectID string) (workshopFlows, error) {
	p, err := s.Conf.GetProject(ctx, projectID)
	if err != nil {
		return workshopFlows{}, err
	}
	rows, err := s.Conf.ListFlows(ctx, p.UserID)
	if err != nil {
		return workshopFlows{}, err
	}
	in, err := s.configuredIn(ctx, []confstore.Project{p})
	if err != nil {
		return workshopFlows{}, err
	}
	return workshopFlows{owner: p.UserID, author: s.mayIn(ctx, authz.ProjectAuthor, projectID), rows: rows, in: in}, nil
}

// reads reports a flow of the owner's library the caller may read.
func (wf workshopFlows) reads(name string) bool { return wf.author || len(wf.in[name]) > 0 }

func (wf workshopFlows) configuredIn(name string) []FlowConfiguredIn { return wf.in[name] }

func (s *Server) listWorkshopFlows(w http.ResponseWriter, r *http.Request) {
	wf, err := s.workshopFlows(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, libraryWithBuiltins(wf.rows, wf.reads, wf.configuredIn))
}

func (s *Server) getWorkshopFlow(w http.ResponseWriter, r *http.Request) {
	wf, err := s.workshopFlows(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	name := r.PathValue("name")
	if i := slices.IndexFunc(wf.rows, func(row confstore.FlowRow) bool { return row.Name == name }); i >= 0 {
		if !wf.reads(name) {
			writeErr(w, http.StatusNotFound, "flow "+name+" not found")
			return
		}
		writeJSON(w, http.StatusOK, describeFlow(wf.rows[i], false, wf.in[name]))
		return
	}
	brow, ok := builtinFlowRow(name)
	if !ok {
		writeErr(w, http.StatusNotFound, "flow "+name+" not found")
		return
	}
	writeJSON(w, http.StatusOK, describeFlow(brow, true, wf.in[name]))
}

// listWorkshopFlowVersions is a flow's history in the workshop owner's
// library: project:author's, as the whole library is.
func (s *Server) listWorkshopFlowVersions(w http.ResponseWriter, r *http.Request) {
	owner, err := s.projectOwner(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	rows, err := s.Conf.FlowVersions(r.Context(), owner, r.PathValue("name"))
	if err != nil {
		confErr(w, err)
		return
	}
	if rows == nil {
		rows = []confstore.FlowVersion{}
	}
	writeJSON(w, http.StatusOK, rows)
}

// getWorkshopFlowVersion is a version of a flow the workshop ran: one a run
// of it is pinned to, or a built-in. project:author reads any version of
// the owner's library. Hashes travel in telemetry, so a hash alone opens
// nothing.
func (s *Server) getWorkshopFlowVersion(w http.ResponseWriter, r *http.Request) {
	ctx, projectID, hash := r.Context(), r.PathValue("id"), r.PathValue("hash")
	owner, err := s.projectOwner(ctx, projectID)
	if err != nil {
		confErr(w, err)
		return
	}
	_, isBuiltin := confstore.BuiltinVersion(hash)
	if !isBuiltin && !s.mayIn(ctx, authz.ProjectAuthor, projectID) {
		runs, err := (&run.Reader{Store: s.Store}).List(ctx,
			run.ListFilter{Seen: run.Seen{ProjectIDs: []string{projectID}}, ProjectID: projectID})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !slices.ContainsFunc(runs, func(v run.View) bool { return v.FlowHash == hash }) {
			writeErr(w, http.StatusNotFound, "flow version "+hash+" not found")
			return
		}
	}
	v, err := s.Conf.FlowVersion(ctx, owner, hash)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// getRunFlowVersion is the flow version a run is pinned to, read by what
// the run recorded (its owner and the hash), never through its workshop: a
// run's page outlives the workshop it ran in. Only the run's own hash is
// served, to whoever may read the run.
func (s *Server) getRunFlowVersion(w http.ResponseWriter, r *http.Request) {
	v, ok := s.runView(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if v.FlowHash == "" {
		writeErr(w, http.StatusNotFound, "run "+v.RunID+" is pinned to no flow version")
		return
	}
	fv, err := s.Conf.FlowVersion(r.Context(), v.UserID, v.FlowHash)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fv)
}

// flowRoutes is the flow library, the flow language's catalogue, and a
// workshop's flows read through it.
func (s *Server) flowRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/flows", ID: "listAllFlows", Tag: tagFlows,
			Summary: "One's flow library: one's saved flows and the built-ins none of them shadows",
			Doc:     "Each with where the configurations of one's own workshops name it (configured_in). Every workshop of one's runs a flow of the name from here, else the built-in.",
			Handler: s.listLibraryFlows, Returns: []LibraryFlow{}, Enabled: haveConf, Action: authz.FlowRead,
			Tool: &Tool{Name: "list_flows", Doc: "Your flow library: your saved flows, each with its YAML document, and the built-ins none of them shadows. A flow says what a run does, stage by stage; every workshop of yours runs a flow of the name from here, and configured_in says which configurations name it."}},
		{Method: "POST", Path: "/api/flows", ID: "createFlow", Tag: tagFlows,
			Summary: "Save a new flow in one's library",
			Doc:     "409 when the library has a flow of the name; a built-in's name saves a flow over the built-in, in every workshop of one's. Answers the flow and the configurations of one's workshops naming it that have a problem now. A flow that reads a workshop's secrets needs, from a token, project:secrets and no workshop limit.",
			Handler: s.createLibraryFlow, Body: CreateFlowRequest{}, Returns: FlowSaved{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.FlowWrite,
			Tool: &Tool{Name: "create_flow", Doc: "Save a new flow in your library from its YAML document (get_flow_schema gives the language; validate_flow checks a document first). Every workshop of yours can then configure it. Answers the configurations it left with a problem."}},
		{Method: "GET", Path: "/api/flows/schema", ID: "getFlowSchema", Tag: tagFlows,
			Summary: "The JSON Schema of a flow document as it is written",
			Doc:     "The YAML with its shorthand, for an editor to validate, complete and document as a person types; its lists (stage types, signals, actions and their inputs) come from the registries. The parser stays the authority: validate a document for the rules a schema cannot say.",
			Handler: s.getFlowSchema, Returns: map[string]any{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_flow_schema", Doc: "The JSON Schema of a flow document: every field, stage type, signal and action. Read it before writing a flow; validate_flow checks what a schema cannot."}},
		{Method: "POST", Path: "/api/flows/validate", ID: "validateFlow", Tag: tagFlows,
			Summary: "Validate a flow document without saving it",
			Doc:     "Workshop-independent: the parser checks the document itself, and a flow carries its own agents. params checks a configuration's values with it.",
			Handler: s.validateFlow, Body: ValidateFlowRequest{}, Returns: FlowValidation{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "validate_flow", Doc: "Check a flow's YAML without saving it. Answers its errors, or on success its parameters, what its runs operate on and its phases. Stores nothing.",
				Args: map[string]string{
					"yaml":   "The whole flow document, as YAML.",
					"params": "Values for the flow's parameters by name, as a configuration sets them (get_configuration); omit to check the document with its own defaults.",
				}}},
		{Method: "GET", Path: "/api/flows/{name}", ID: "getFlow", Tag: tagFlows,
			Summary: "One flow of one's library",
			Doc:     "Falls back to the built-in of the name, marked builtin, when one's library has none.",
			Handler: s.getLibraryFlow, Returns: LibraryFlow{}, Enabled: haveConf, Action: authz.FlowRead,
			Tool: &Tool{Name: "get_flow", Doc: "One flow of your library, with its YAML document and the configurations naming it. A name your library has not saved falls back to the built-in of that name.", Args: map[string]string{"name": argFlow}}},
		{Method: "PUT", Path: "/api/flows/{name}", ID: "updateFlow", Tag: tagFlows,
			Summary: "Replace a flow of one's library",
			Doc:     "Saving a built-in's name the first time saves one's own flow over it, in every workshop of one's. Answers the flow and the configurations of one's workshops naming it that have a problem now. A flow that reads a workshop's secrets needs, from a token, project:secrets and no workshop limit.",
			Handler: s.updateLibraryFlow, Body: UpdateFlowRequest{}, Returns: FlowSaved{}, Enabled: haveConf, Action: authz.FlowWrite,
			Tool: &Tool{Name: "update_flow", Doc: "Replace a flow of your library with a new version of its YAML document. New runs of every workshop of yours start on it; runs going keep the version they started on. Answers the configurations it left with a problem.", Args: map[string]string{"name": argFlow}}},
		{Method: "DELETE", Path: "/api/flows/{name}", ID: "deleteFlow", Tag: tagFlows,
			Summary: "Delete a flow of one's library",
			Doc:     "Over a built-in, the delete puts the built-in back, and the configurations naming it run that. Otherwise refused (409) while a configuration of one's workshops names it, and always while a live run is on it. 409 too for a built-in nothing is saved over. Answers the configurations naming it that have a problem now.",
			Handler: s.deleteLibraryFlow, Returns: FlowDeleted{}, Enabled: haveConf, Action: authz.FlowWrite},
		{Method: "POST", Path: "/api/flows/{name}/copy", ID: "copyFlow", Tag: tagFlows,
			Summary: "Copy a flow of one's library, or a built-in, to a new name in it",
			Doc:     "The copy is a new document with its own history. 409 when the library has a flow of the new name.",
			Handler: s.copyLibraryFlow, Body: CopyFlowRequest{}, Returns: LibraryFlow{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.FlowWrite},
		{Method: "GET", Path: "/api/flows/{name}/versions", ID: "listFlowVersions", Tag: tagFlows,
			Summary: "A flow's saved versions in one's library, newest first",
			Handler: s.listLibraryFlowVersions, Returns: []confstore.FlowVersion{}, Enabled: haveConf, Action: authz.FlowRead,
			Tool: &Tool{Name: "list_flow_versions", Doc: "A flow's saved versions in your library, newest first, each with its content hash.", Args: map[string]string{"name": argFlow}}},
		{Method: "GET", Path: "/api/flow-versions/{hash}", ID: "getFlowVersion", Tag: tagFlows,
			Summary: "One version of a flow of one's library by content hash (or a built-in's)",
			Handler: s.getLibraryFlowVersion, Returns: confstore.FlowVersion{}, Enabled: haveConf, Action: authz.FlowRead,
			Tool: &Tool{Name: "get_flow_version", Doc: "One saved version of a flow of your library, or a built-in, by content hash, with its YAML.", Args: map[string]string{"hash": "The version's content hash, from list_flow_versions or a run."}}},
		{Method: "GET", Path: "/api/flow-templates", ID: "listFlowTemplates", Tag: tagFlows,
			Summary: "The compiled-in flows, whatever anyone saved over them",
			Handler: s.listBuiltinFlows, Returns: []LibraryFlow{}, Enabled: haveConf, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_flow_templates", Doc: "The built-in flows, with their YAML: examples of the flow language, and what a library's flows can start from."}},

		{Method: "GET", Path: "/api/projects/{id}/flows", ID: "listWorkshopFlows", Tag: tagFlows,
			Summary: "A workshop's flows, as its member may read them",
			Doc:     "The flows its configurations name and the built-ins it runs (those its owner saved nothing over); with project:author, its owner's whole library. configured_in is this workshop's configurations.",
			Handler: s.listWorkshopFlows, Returns: []LibraryFlow{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_workshop_flows", Doc: "The flows a workshop runs that you may read: those its configurations name and the built-ins, each with its YAML document (its owner's whole library when you write its configurations).", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: "/api/projects/{id}/flows/{name}", ID: "getWorkshopFlow", Tag: tagFlows,
			Summary: "One flow as a workshop runs it, as its member may read it",
			Doc:     "Its owner's flow of the name, else the built-in. 404 for a flow of the owner's that no configuration of the workshop names, unless the caller holds project:author.",
			Handler: s.getWorkshopFlow, Returns: LibraryFlow{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_workshop_flow", Doc: "One flow as a workshop runs it, with its YAML document: one its configurations name, or a built-in.", Args: map[string]string{"id": argWorkshop, "name": "The flow's name, from list_workshop_flows or a configuration."}}},
		{Method: "GET", Path: "/api/projects/{id}/flows/{name}/versions", ID: "listWorkshopFlowVersions", Tag: tagFlows,
			Summary: "A flow's saved versions in the workshop owner's library",
			Handler: s.listWorkshopFlowVersions, Returns: []confstore.FlowVersion{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/projects/{id}/flow-versions/{hash}", ID: "getWorkshopFlowVersion", Tag: tagFlows,
			Summary: "One flow version a workshop ran, by content hash",
			Doc:     "One a run of the workshop is pinned to, or a built-in's; with project:author, any version of its owner's library. 404 otherwise.",
			Handler: s.getWorkshopFlowVersion, Returns: confstore.FlowVersion{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/runs/{id}/flow-version", ID: "getRunFlowVersion", Tag: tagFlows,
			Summary: "The flow version a run is pinned to",
			Doc:     "Read by the run's owner and its recorded hash, so a run keeps its stage view after its workshop is deleted. 404 for a run pinned to no version, or one no longer stored.",
			Handler: s.getRunFlowVersion, Returns: confstore.FlowVersion{}, Enabled: haveConf, Scope: ScopeRun, Action: authz.RunRead},
	}
}
