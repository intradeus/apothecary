package httpapi

// A workshop's configurations: a flow of its owner's library (or a
// built-in) with values for its parameters and the owner's skillsets — what
// its runs run, named. The defaults say which one a start that names none
// runs, per kind of work item and type. The save checks are confstore's;
// here are the permissions and the reads the configuration sheet needs from
// someone who is not the owner (the workshop's harnesses, their models, the
// owner's skillsets).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"apothecary/internal/account/authz"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/kinds"
)

// ProjectHarness is one of a workshop's harness integrations, as its
// configuration sheet names it: no config, no secrets.
type ProjectHarness struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// ProjectSkillset is one of the workshop owner's skillsets a configuration
// may install: its name, never its contents or versions.
type ProjectSkillset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *Server) listConfigurations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Conf.ListConfigurations(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	if rows == nil {
		rows = []confstore.ConfigurationView{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) getConfiguration(w http.ResponseWriter, r *http.Request) {
	c, err := s.Conf.GetConfiguration(r.Context(), r.PathValue("id"), r.PathValue("cid"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// configurationSecrets refuses a configuration of a flow reading the
// workshop's secrets to a caller who does not hold them: the configuration
// is what lets anyone who starts it hand the flow those secrets. flowName is
// the name the save will store (trimmed, as the service trims it), so the
// gate and the save always mean the same flow.
func (s *Server) configurationSecrets(w http.ResponseWriter, r *http.Request, flowName string) bool {
	projectID := r.PathValue("id")
	names, err := s.Conf.FlowSecrets(r.Context(), projectID, flowName)
	if err != nil {
		confErr(w, err)
		return false
	}
	if len(names) == 0 {
		return true
	}
	if s.mayIn(r.Context(), authz.ProjectSecrets, projectID) {
		return true
	}
	writeErr(w, http.StatusForbidden, fmt.Sprintf("flow %q reads the workshop's secret %s: a configuration of it needs %s", flowName, strings.Join(names, ", "), authz.ProjectSecrets))
	return false
}

func configurationFrom(projectID string, body ConfigurationRequest) confstore.Configuration {
	return confstore.Configuration{
		ProjectID: projectID, Name: body.Name, Description: body.Description,
		FlowName: body.FlowName, Params: body.Params, Skillsets: body.Skillsets,
	}
}

func (s *Server) createConfiguration(w http.ResponseWriter, r *http.Request) {
	var body ConfigurationRequest
	if !readJSON(w, r, &body) {
		return
	}
	body.FlowName = strings.TrimSpace(body.FlowName)
	if !s.configurationSecrets(w, r, body.FlowName) {
		return
	}
	c, err := s.Conf.CreateConfiguration(r.Context(), configurationFrom(r.PathValue("id"), body))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) updateConfiguration(w http.ResponseWriter, r *http.Request) {
	projectID, id := r.PathValue("id"), r.PathValue("cid")
	if _, err := s.Conf.RunConfiguration(r.Context(), projectID, id); err != nil {
		confErr(w, err)
		return
	}
	var body ConfigurationRequest
	if !readJSON(w, r, &body) {
		return
	}
	body.FlowName = strings.TrimSpace(body.FlowName)
	if !s.configurationSecrets(w, r, body.FlowName) {
		return
	}
	c, err := s.Conf.UpdateConfiguration(r.Context(), projectID, id, configurationFrom(projectID, body))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) deleteConfiguration(w http.ResponseWriter, r *http.Request) {
	if err := s.Conf.DeleteConfiguration(r.Context(), r.PathValue("id"), r.PathValue("cid")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listConfigurationDefaults(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Conf.ListConfigurationDefaults(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	if rows == nil {
		rows = []confstore.ConfigurationDefaultView{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) setConfigurationDefault(w http.ResponseWriter, r *http.Request) {
	var body ConfigurationDefaultRequest
	if !readJSON(w, r, &body) {
		return
	}
	projectID := r.PathValue("id")
	// Another workshop's configuration is not found here, as on every
	// route naming one.
	if _, err := s.Conf.RunConfiguration(r.Context(), projectID, body.ConfigurationID); err != nil {
		confErr(w, err)
		return
	}
	d, err := s.Conf.SetConfigurationDefault(r.Context(), confstore.ConfigurationDefault{
		ProjectID: projectID, Kind: body.Kind, Type: body.Type, ConfigurationID: body.ConfigurationID,
	})
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) deleteConfigurationDefault(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if err := s.Conf.DeleteConfigurationDefault(r.Context(), r.PathValue("id"), q.Get("kind"), q.Get("type")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// projectHarnessIDs is the workshop's harness integrations.
func (s *Server) projectHarnessIDs(ctx context.Context, projectID string) ([]string, error) {
	p, err := s.Conf.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return p.HarnessIDs, nil
}

// listProjectHarnesses is the workshop's harnesses, read by anyone who reads
// the workshop: a maintainer's sheet names the owner's integrations, which
// the integrations list (the caller's own) does not hold.
func (s *Server) listProjectHarnesses(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ids, err := s.projectHarnessIDs(ctx, r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	out := []ProjectHarness{}
	for _, id := range ids {
		in, err := s.Conf.GetIntegration(ctx, id)
		if errors.Is(err, confstore.ErrNotFound) {
			continue
		}
		if err != nil {
			confErr(w, err)
			return
		}
		out = append(out, ProjectHarness{ID: in.ID, Kind: in.Kind, Name: in.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

// listProjectHarnessModels is the models one of the workshop's harnesses
// offers; a harness that is not the workshop's is not found here.
func (s *Server) listProjectHarnessModels(w http.ResponseWriter, r *http.Request) {
	ids, err := s.projectHarnessIDs(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	hid := r.PathValue("hid")
	if !slices.Contains(ids, hid) {
		writeErr(w, http.StatusNotFound, "harness "+hid+" is not one of this workshop's")
		return
	}
	if s.Ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "model listing is not wired")
		return
	}
	models, err := s.Ops.ListModels(r.Context(), hid)
	if err != nil {
		confErr(w, err)
		return
	}
	if models == nil {
		models = []kinds.ModelInfo{}
	}
	writeJSON(w, http.StatusOK, models)
}

// listProjectSkillsets is the workshop owner's skillsets a configuration may
// install, by name: an author picks from them without reading them.
func (s *Server) listProjectSkillsets(w http.ResponseWriter, r *http.Request) {
	out := []ProjectSkillset{}
	if s.Skills == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	owner, err := s.projectOwner(r.Context(), r.PathValue("id"))
	if err != nil {
		confErr(w, err)
		return
	}
	rows, err := s.Skills.ListSkillsets(r.Context(), owner)
	if err != nil {
		confErr(w, err)
		return
	}
	for _, ss := range rows {
		out = append(out, ProjectSkillset{ID: ss.ID, Name: ss.Name, Description: ss.Description})
	}
	writeJSON(w, http.StatusOK, out)
}

const argConfiguration = "The configuration's id, from list_configurations."

// configurationRoutes is a workshop's configurations, its defaults, and the
// workshop reads its configuration sheet needs.
func (s *Server) configurationRoutes() []Route {
	const one = "/api/projects/{id}/configurations/{cid}"
	return []Route{
		{Method: "GET", Path: "/api/projects/{id}/configurations", ID: "listConfigurations", Tag: tagConfigurations,
			Summary: "A workshop's configurations: what its runs run",
			Doc:     "Each names a flow (the owner's, or a built-in), its parameter values and the skillsets its runs install, with what the flow starts on, the secrets it reads and its problem now (a flow gone or changed under it), if any.",
			Handler: s.listConfigurations, Returns: []confstore.ConfigurationView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_configurations", Doc: "A workshop's configurations: each a flow with its values and skillsets, what a run is started of. Each has its id, name, flow_name, operates_on (what its runs start on) and problem, if it has one now.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "POST", Path: "/api/projects/{id}/configurations", ID: "createConfiguration", Tag: tagConfigurations,
			Summary: "Create a configuration",
			Doc:     "Refused (400) unless the flow resolves in the owner's library or the built-ins, every value is one its parameter accepts, nothing it needs is left unbound and every skillset is the owner's. A flow reading the workshop's secrets needs project:secrets too (403). A name in use is 409.",
			Handler: s.createConfiguration, Body: ConfigurationRequest{}, Returns: confstore.ConfigurationView{},
			Status: http.StatusCreated, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "create_configuration", Doc: "Add a configuration to a workshop: a name, a one-line description, flow_name (from list_flows), params (values for the flow's parameters) and skillsets (ids of the workshop owner's skillsets). Its runs get exactly that.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "GET", Path: one, ID: "getConfiguration", Tag: tagConfigurations,
			Summary: "One configuration, with its problem now",
			Handler: s.getConfiguration, Returns: confstore.ConfigurationView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "get_configuration", Doc: "One of a workshop's configurations: its flow, values, skillsets and problem, if any.", Args: map[string]string{"id": argWorkshop, "cid": argConfiguration}}},
		{Method: "PUT", Path: one, ID: "updateConfiguration", Tag: tagConfigurations,
			Summary: "Replace a configuration",
			Doc:     "Checked as a create, and refused while it would leave an automation or a default naming it on a flow that no longer fits.",
			Handler: s.updateConfiguration, Body: ConfigurationRequest{}, Returns: confstore.ConfigurationView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "update_configuration", Doc: "Replace one of a workshop's configurations: send every field. Runs already started keep what they started with.", Args: map[string]string{"id": argWorkshop, "cid": argConfiguration}}},
		{Method: "DELETE", Path: one, ID: "deleteConfiguration", Tag: tagConfigurations,
			Summary: "Delete a configuration (and the defaults naming it)",
			Doc:     "409 naming the automations that run it while any does.",
			Handler: s.deleteConfiguration, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/projects/{id}/configuration-defaults", ID: "listConfigurationDefaults", Tag: tagConfigurations,
			Summary: "Which configuration a start naming none runs, per kind and type",
			Doc:     "kind is ticket, merge_request or nothing; type \"\" is any type of that kind. A ticket start takes its type's default, else the kind's.",
			Handler: s.listConfigurationDefaults, Returns: []confstore.ConfigurationDefaultView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead,
			Tool: &Tool{Name: "list_configuration_defaults", Doc: "A workshop's default configurations: for each kind of work (ticket, merge_request, nothing) and type (\"\" = any), the configuration a start that names none runs.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "PUT", Path: "/api/projects/{id}/configuration-defaults", ID: "setConfigurationDefault", Tag: tagConfigurations,
			Summary: "Make a configuration the default for a kind and type",
			Doc:     "Refused (400) unless its flow starts on that kind. A configuration of another workshop is 404.",
			Handler: s.setConfigurationDefault, Body: ConfigurationDefaultRequest{}, Returns: confstore.ConfigurationDefaultView{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor,
			Tool: &Tool{Name: "set_configuration_default", Doc: "Make a configuration (configuration_id, from list_configurations) the one a start on kind (ticket, merge_request or nothing) of type (\"\" = any) runs when it names none.", Args: map[string]string{"id": argWorkshop}}},
		{Method: "DELETE", Path: "/api/projects/{id}/configuration-defaults", ID: "deleteConfigurationDefault", Tag: tagConfigurations,
			Summary: "Remove the default for a kind and type",
			Query: []Param{
				{Name: "kind", Doc: "ticket, merge_request or nothing", Enum: []string{"ticket", "merge_request", "nothing"}},
				{Name: "type", Doc: "the type (\"\" or absent = any)"},
			},
			Handler: s.deleteConfigurationDefault, Status: http.StatusNoContent, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
		{Method: "GET", Path: "/api/projects/{id}/harnesses", ID: "listProjectHarnesses", Tag: tagConfigurations,
			Summary: "The workshop's harnesses, by kind and name",
			Doc:     "What a configuration's model parameters pick from; the integrations are the owner's, named only.",
			Handler: s.listProjectHarnesses, Returns: []ProjectHarness{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/projects/{id}/harnesses/{hid}/models", ID: "listProjectHarnessModels", Tag: tagConfigurations,
			Summary: "The models one of the workshop's harnesses offers",
			Doc:     "A harness that is not the workshop's is 404.",
			Handler: s.listProjectHarnessModels, Returns: []kinds.ModelInfo{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectRead},
		{Method: "GET", Path: "/api/projects/{id}/skillsets", ID: "listProjectSkillsets", Tag: tagConfigurations,
			Summary: "The workshop owner's skillsets a configuration may install",
			Doc:     "Names and descriptions only: never their contents or versions.",
			Handler: s.listProjectSkillsets, Returns: []ProjectSkillset{}, Enabled: haveConf, Scope: ScopeProject, Action: authz.ProjectAuthor},
	}
}
