package kinds

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"apothecary/internal/account/providers"
	"apothecary/internal/adapters/fake"
	"apothecary/internal/ports/envport"
)

// openAICompatible is a self-hosted endpoint: /v1/models answers the model
// list (to the bearer key when one is set), /bad/models fails, /junk/models
// answers something that is not a list.
func openAICompatible(t *testing.T, key string, models ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		data := []map[string]string{}
		for _, m := range models {
			data = append(data, map[string]string{"id": m, "object": "model"})
		}
		data = append(data, map[string]string{"id": ""}, map[string]string{"id": models[0]})
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	})
	mux.HandleFunc("GET /bad/models", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	mux.HandleFunc("GET /junk/models", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// withCustom registers custom providers for one test.
func withCustom(t *testing.T, cs ...providers.CustomProvider) {
	t.Helper()
	providers.SetCustom(cs)
	t.Cleanup(func() { providers.SetCustom(nil) })
}

// customEnv is a keyed endpoint (custom-keyed, key sk-good) and a keyless
// one (custom-open), registered, with a credential for each.
func customEnv(t *testing.T) (keyed, open *httptest.Server, creds []providers.Credential) {
	t.Helper()
	keyed = openAICompatible(t, "sk-good", "acme-large:32b", "acme-small")
	open = openAICompatible(t, "", "acme-mini")
	withCustom(t,
		providers.CustomProvider{ID: "custom-keyed", Name: "Keyed", BaseURL: keyed.URL + "/v1", KeyRequired: true},
		providers.CustomProvider{ID: "custom-open", Name: "Open", BaseURL: open.URL + "/v1"},
	)
	return keyed, open, []providers.Credential{apiKey("custom-keyed", "sk-good"), apiKey("custom-open", "")}
}

// A failing catalog: a custom-only harness must never need it.
func noCatalog(t *testing.T) {
	t.Helper()
	stubCatalog(t, "not json")
	stubOmpCatalog(t, http.StatusInternalServerError, "")
}

func modelIDs(ms []ModelInfo) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

// Both harnesses list a custom provider's models from its own /models, with
// its key or none, and need no catalog for it.
func TestCustomProviderModels(t *testing.T) {
	_, _, creds := customEnv(t)
	noCatalog(t)
	want := []string{"custom-keyed/acme-large:32b", "custom-keyed/acme-small", "custom-open/acme-mini"}
	for _, kind := range []HarnessKind{Opencode{}, Omp{}} {
		h, _ := kind.New(withCreds(creds...), nil)
		got, err := h.Models(context.Background())
		if err != nil || !slices.Equal(modelIDs(got), want) {
			t.Errorf("%T models = %v, %v", kind, modelIDs(got), err)
		}
		if len(got) > 0 && got[0].Name != "Keyed · acme-large:32b" {
			t.Errorf("%T name = %q", kind, got[0].Name)
		}
		// A wrong key: the list says why.
		bad, _ := kind.New(withCreds(apiKey("custom-keyed", "sk-bad")), nil)
		if _, err := bad.Models(context.Background()); err == nil || !strings.Contains(err.Error(), "refused the API key (401)") {
			t.Errorf("%T wrong key = %v", kind, err)
		}
	}
}

// Beside a catalog provider, the catalog serves the rest.
func TestCustomProviderBesideCatalogProviders(t *testing.T) {
	_, _, creds := customEnv(t)
	stubCatalog(t, `{"groq":{"name":"Groq","models":{"acme-x":{"name":"Acme X"}}}}`)
	h, _ := Opencode{}.New(withCreds(append(creds, apiKey("groq", "k"))...), nil)
	got, err := h.Models(context.Background())
	if err != nil || !slices.Contains(modelIDs(got), "groq/acme-x") || !slices.Contains(modelIDs(got), "custom-open/acme-mini") {
		t.Errorf("models = %v, %v", modelIDs(got), err)
	}
	// The probe skips the custom ones in the catalog's loop: they are
	// probed by their model list, the groq key by its own probe (unprobeable
	// here, so unverified).
	res := h.(AuthChecker).CheckCredentials(context.Background())
	if len(res.Rejected) != 0 || slices.ContainsFunc(res.Unverified, func(s string) bool { return strings.Contains(s, "custom-") }) {
		t.Errorf("check = %+v", res)
	}

	stubOmpCatalog(t, http.StatusOK, `{"groq":{"acme-x":{"name":"Acme X","baseUrl":"https://api.groq.com/openai/v1"}}}`)
	o, _ := Omp{}.New(withCreds(append(creds, apiKey("groq", "k"))...), nil)
	got, err = o.Models(context.Background())
	if err != nil || !slices.Contains(modelIDs(got), "groq/acme-x") || !slices.Contains(modelIDs(got), "custom-keyed/acme-large:32b") {
		t.Errorf("omp models = %v, %v", modelIDs(got), err)
	}
	for _, kind := range []HarnessKind{Opencode{}, Omp{}} {
		broken, _ := kind.New(withCreds(apiKey("custom-keyed", "sk-bad"), apiKey("groq", "k")), nil)
		if _, err := broken.Models(context.Background()); err == nil {
			t.Errorf("%T: a refused custom provider listed", kind)
		}
	}
	stubCatalog(t, "not json")
	stubOmpCatalog(t, http.StatusInternalServerError, "")
	for _, kind := range []HarnessKind{Opencode{}, Omp{}} {
		h, _ := kind.New(withCreds(append(creds, apiKey("groq", "k"))...), nil)
		if _, err := h.Models(context.Background()); err == nil {
			t.Errorf("%T: a catalog provider listed without its catalog", kind)
		}
	}
}

// The preflight: a model the endpoint does not serve and a refused key
// reject; an endpoint out of reach is unverified; a custom provider no
// model routes through is not asked.
func TestCustomProviderCheckAuth(t *testing.T) {
	keyed, _, creds := customEnv(t)
	noCatalog(t)
	for _, kind := range []HarnessKind{Opencode{}, Omp{}} {
		h, _ := kind.New(withCreds(creds...), nil)
		ac := h.(AuthChecker)
		res := ac.CheckAuth(context.Background(), []string{"custom-keyed/acme-large:32b", "custom-keyed/gone"})
		if len(res.Rejected) != 1 || !strings.Contains(res.Rejected[0], "custom-keyed/gone: Keyed does not serve it") || len(res.Unverified) != 0 {
			t.Errorf("%T model check = %+v", kind, res)
		}
		if res := ac.CheckCredentials(context.Background()); len(res.Rejected)+len(res.Unverified) != 0 {
			t.Errorf("%T credentials = %+v", kind, res)
		}

		bad, _ := kind.New(withCreds(apiKey("custom-keyed", "sk-bad"), apiKey("custom-open", "")), nil)
		res = bad.(AuthChecker).CheckAuth(context.Background(), []string{"custom-keyed/acme-large:32b"})
		if len(res.Rejected) != 1 || !strings.Contains(res.Rejected[0], "refused the API key") {
			t.Errorf("%T wrong key = %+v", kind, res)
		}
	}
	keyed.Close()
	for _, kind := range []HarnessKind{Opencode{}, Omp{}} {
		h, _ := kind.New(withCreds(creds...), nil)
		res := h.(AuthChecker).CheckCredentials(context.Background())
		if len(res.Rejected) != 0 || len(res.Unverified) != 1 || !strings.Contains(res.Unverified[0], "unreachable from the engine") {
			t.Errorf("%T out of reach = %+v", kind, res)
		}
		// Not routed through: not asked.
		if res := h.(AuthChecker).CheckAuth(context.Background(), []string{"custom-open/acme-mini"}); len(res.Rejected)+len(res.Unverified) != 0 {
			t.Errorf("%T unused provider asked = %+v", kind, res)
		}
	}
}

// What reaches the workspace: the raw egress pair, opencode's provider
// entry and auth.json key, omp's models.yml and provider.env key — and no
// key for the keyless endpoint anywhere.
func TestCustomProviderInTheWorkspace(t *testing.T) {
	keyed, open, creds := customEnv(t)
	noCatalog(t)
	ctx := context.Background()
	hostport := func(ts *httptest.Server) string { return strings.TrimPrefix(ts.URL, "http://") }

	envp, id := newEnv(t)
	oc, _ := Opencode{}.New(withCreds(creds...), envp)
	if got := oc.(EgressEndpointer).EgressEndpoints(); !slices.Equal(got, uniqueSorted([]string{hostport(keyed), hostport(open)})) {
		t.Errorf("opencode endpoints = %v", got)
	}
	if d := oc.EgressDomains(); slices.ContainsFunc(d, func(s string) bool { return strings.HasPrefix(s, "127.") }) {
		t.Errorf("an endpoint is among the domains: %v", d)
	}
	if err := oc.Prepare(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	if err := oc.SeedAuth(ctx, id, noRegister); err != nil {
		t.Fatal(err)
	}
	cfg := readWorkspaceFile(t, envp, id, "opencode.json")
	var doc struct {
		Provider map[string]struct {
			NPM     string         `json:"npm"`
			Options map[string]any `json:"options"`
			Models  map[string]any `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal([]byte(cfg), &doc); err != nil {
		t.Fatal(err)
	}
	kp := doc.Provider["custom-keyed"]
	if kp.NPM != "@ai-sdk/openai-compatible" || kp.Options["baseURL"] != keyed.URL+"/v1" || len(kp.Models) != 2 || doc.Provider["custom-open"].Models["acme-mini"] == nil {
		t.Errorf("opencode.json = %s", cfg)
	}
	auth := readWorkspaceFile(t, envp, id, "auth.json")
	if !strings.Contains(auth, `"custom-keyed":{"key":"sk-good","type":"api"}`) || strings.Contains(auth, "custom-open") {
		t.Errorf("auth.json = %s", auth)
	}

	envp2, id2 := newEnv(t)
	om, _ := Omp{}.New(withCreds(creds...), envp2)
	if got := om.(EgressEndpointer).EgressEndpoints(); len(got) != 2 {
		t.Errorf("omp endpoints = %v", got)
	}
	if env := om.EnvVars(); len(env) != 1 || env["APO_PROVIDER_KEYED_API_KEY"] != "sk-good" {
		t.Errorf("omp env = %v", env)
	}
	if err := om.Prepare(ctx, id2, nil); err != nil {
		t.Fatal(err)
	}
	models := readWorkspaceFile(t, envp2, id2, "models.yml")
	for _, want := range []string{`"apiKey": "APO_PROVIDER_KEYED_API_KEY"`, `"auth": "none"`, `"id": "acme-large:32b"`, `"api": "openai-completions"`, keyed.URL + "/v1"} {
		if !strings.Contains(models, want) {
			t.Errorf("models.yml lacks %s:\n%s", want, models)
		}
	}
	if strings.Contains(models, "sk-good") {
		t.Error("models.yml holds the key")
	}

	// An endpoint the engine cannot reach is written with no models: the
	// preflight has said so, and a flow not using it runs on.
	keyed.Close()
	if err := om.Prepare(ctx, id2, nil); err != nil {
		t.Fatal(err)
	}
	if models := readWorkspaceFile(t, envp2, id2, "models.yml"); strings.Contains(models, "acme-large") || !strings.Contains(models, `"custom-keyed"`) {
		t.Errorf("unreachable endpoint's models.yml:\n%s", models)
	}
}

// readWorkspaceFile reads the one file under the workspace whose path ends in name.
func readWorkspaceFile(t *testing.T, envp *fake.EnvProvisioner, id envport.EnvID, name string) string {
	t.Helper()
	for _, p := range []string{
		"/home/apothecary/.config/opencode/" + name,
		"/home/apothecary/.local/share/opencode/" + name,
		"/home/apothecary/.omp/agent/" + name,
	} {
		if b, err := envp.ReadFile(context.Background(), id, p); err == nil {
			return string(b)
		}
	}
	t.Fatalf("%s not written", name)
	return ""
}

// One credential's test, and the admin's: the model list is the probe.
func TestCheckCustomCredential(t *testing.T) {
	keyed, open, _ := customEnv(t)
	ctx := context.Background()
	if u, err := CheckCredential(ctx, apiKey("custom-keyed", "sk-good")); u != "" || err != nil {
		t.Errorf("good key = %q, %v", u, err)
	}
	if _, err := CheckCredential(ctx, apiKey("custom-keyed", "sk-bad")); err == nil || !strings.Contains(err.Error(), "Keyed: the endpoint refused") {
		t.Errorf("bad key = %v", err)
	}

	p, _ := providers.Get("custom-open")
	if models, u, err := ProbeCustomProvider(ctx, p); err != nil || u != "" || !slices.Equal(models, []string{"acme-mini"}) {
		t.Errorf("admin test = %v %q %v", models, u, err)
	}
	k, _ := providers.Get("custom-keyed")
	if models, u, err := ProbeCustomProvider(ctx, k); err != nil || models != nil || !strings.Contains(u, "asks for an API key") {
		t.Errorf("admin test of a keyed endpoint = %v %q %v", models, u, err)
	}

	for _, base := range []string{"/bad", "/junk"} {
		withCustom(t, providers.CustomProvider{ID: "custom-x", Name: "X", BaseURL: open.URL + base})
		x, _ := providers.Get("custom-x")
		if _, _, err := ProbeCustomProvider(ctx, x); err == nil {
			t.Errorf("%s: no error", base)
		}
	}
	keyed.Close()
	withCustom(t, providers.CustomProvider{ID: "custom-keyed", Name: "Keyed", BaseURL: keyed.URL + "/v1", KeyRequired: true})
	if u, err := CheckCredential(ctx, apiKey("custom-keyed", "sk-good")); err != nil || !strings.Contains(u, "unreachable") {
		t.Errorf("out of reach = %q, %v", u, err)
	}
	if _, err := customModels(ctx, providers.Provider{ID: "openai"}, ""); err == nil {
		t.Error("a table provider listed as custom")
	}
	bad := providers.Provider{ID: "custom-y", Name: "Y", Custom: &providers.Endpoint{BaseURL: "http://\x7f"}}
	if _, err := customModels(ctx, bad, ""); err == nil {
		t.Error("an unparseable base URL listed")
	}
}
