package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"apothecary/internal/account/authz"
	"apothecary/internal/account/providers"
	"apothecary/internal/project/kinds"
)

// Custom model providers (providers.CustomProvider): the OpenAI-compatible
// endpoints the instance admin adds — a self-hosted Ollama, vLLM, llama.cpp.
// Admin only: the engine itself calls a provider's base URL (its model list,
// its credentials' tests), so who may name one decides what the engine
// reaches. Everyone sees them in GET /api/providers, and adds credentials
// for them like for any other.

// CustomProviderTest is what reaching a custom provider found.
type CustomProviderTest struct {
	OK     bool     `json:"ok"`
	Error  string   `json:"error,omitempty"`
	Models []string `json:"models"`
	// Warning: reachable, but its models could not be listed without a key.
	Warning string `json:"warning,omitempty"`
}

func (s *Server) listCustomProviders(w http.ResponseWriter, r *http.Request) {
	list, err := s.Conf.ListCustomProviders(r.Context())
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createCustomProvider(w http.ResponseWriter, r *http.Request) {
	var body providers.CustomProvider
	if !readJSON(w, r, &body) {
		return
	}
	c, err := s.Conf.CreateCustomProvider(r.Context(), body)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) updateCustomProvider(w http.ResponseWriter, r *http.Request) {
	var body providers.CustomProvider
	if !readJSON(w, r, &body) {
		return
	}
	id := r.PathValue("id")
	if body.ID != "" && body.ID != id {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("custom provider %s: the id is fixed once created", id))
		return
	}
	body.ID = id
	c, err := s.Conf.UpdateCustomProvider(r.Context(), body)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) deleteCustomProvider(w http.ResponseWriter, r *http.Request) {
	if err := s.Conf.DeleteCustomProvider(r.Context(), r.PathValue("id")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testCustomProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := providers.Get(id)
	if !ok || p.Custom == nil || !strings.HasPrefix(id, providers.CustomPrefix) {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("custom provider %s: not found", id))
		return
	}
	models, warning, err := kinds.ProbeCustomProvider(r.Context(), p)
	res := CustomProviderTest{OK: err == nil, Models: models, Warning: warning}
	if res.Models == nil {
		res.Models = []string{}
	}
	if err != nil {
		res.Error = err.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) customProviderRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/custom-providers", ID: "listCustomProviders", Tag: tagIntegrations,
			Summary: "The instance's custom model providers: OpenAI-compatible endpoints (admin)",
			Handler: s.listCustomProviders, Returns: []providers.CustomProvider{}, Enabled: haveConf, Action: authz.InstanceAdmin},
		{Method: "POST", Path: "/api/custom-providers", ID: "createCustomProvider", Tag: tagIntegrations,
			Summary: "Add a custom model provider (admin)",
			Doc: "id is a slug (custom- is prefixed when missing), base_url the OpenAI-compatible root (Ollama: http://host:11434/v1). " +
				"On ports 80/443 its host joins the workspaces' allowed domains; on any other port it must be an IPv4 address, opened as that one address:port. 409 when the id is taken.",
			Handler: s.createCustomProvider, Body: providers.CustomProvider{}, Returns: providers.CustomProvider{},
			Status: http.StatusCreated, Enabled: haveConf, Action: authz.InstanceAdmin},
		{Method: "PUT", Path: "/api/custom-providers/{id}", ID: "updateCustomProvider", Tag: tagIntegrations,
			Summary: "Change a custom model provider's name, base URL or key requirement (admin)",
			Doc:     "The id is fixed. Runs pick the change up on their next workspace.",
			Handler: s.updateCustomProvider, Body: providers.CustomProvider{}, Returns: providers.CustomProvider{}, Enabled: haveConf, Action: authz.InstanceAdmin},
		{Method: "DELETE", Path: "/api/custom-providers/{id}", ID: "deleteCustomProvider", Tag: tagIntegrations,
			Summary: "Remove a custom model provider (admin); 409 while a credential uses it",
			Handler: s.deleteCustomProvider, Status: http.StatusNoContent, Enabled: haveConf, Action: authz.InstanceAdmin},
		{Method: "POST", Path: "/api/custom-providers/{id}/test", ID: "testCustomProvider", Tag: tagIntegrations,
			Summary: "List a custom model provider's models from the engine, with no key (admin)",
			Handler: s.testCustomProvider, Returns: CustomProviderTest{}, Enabled: haveConf, Action: authz.InstanceAdmin},
	}
}
