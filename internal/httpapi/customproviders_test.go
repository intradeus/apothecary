package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/providers"
)

// Custom providers are the admin's to define and everyone's to use: a member
// can neither list nor change them, but sees them among the providers and
// adds a credential for one — keyless when the endpoint takes no key.
func TestCustomProvidersAPI(t *testing.T) {
	x := newConfEnv(t)
	t.Cleanup(func() { providers.SetCustom(nil) })
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"acme-large:32b"},{"id":"acme-mini"}]}`))
	}))
	t.Cleanup(ollama.Close)
	member := x.account(t, "member", auth.RoleMember)

	for _, c := range []struct{ method, path string }{
		{"GET", "/api/custom-providers"}, {"POST", "/api/custom-providers"},
		{"PUT", "/api/custom-providers/custom-x"}, {"DELETE", "/api/custom-providers/custom-x"},
		{"POST", "/api/custom-providers/custom-x/test"},
	} {
		if resp, _ := x.do(t, c.method, c.path, map[string]any{"id": "x", "name": "x", "base_url": "https://a.test"}, member); resp.StatusCode != http.StatusForbidden {
			t.Errorf("member %s %s = %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}

	resp, data := x.do(t, "POST", "/api/custom-providers", map[string]any{"id": "gpu", "name": "GPU box", "base_url": ollama.URL + "/v1/"}, nil)
	var created providers.CustomProvider
	_ = json.Unmarshal(data, &created)
	if resp.StatusCode != http.StatusCreated || created.ID != "custom-gpu" || created.BaseURL != ollama.URL+"/v1" {
		t.Fatalf("create = %d: %s", resp.StatusCode, data)
	}
	if resp, _ := x.do(t, "POST", "/api/custom-providers", map[string]any{"id": "gpu", "name": "Again", "base_url": "https://a.test"}, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("duplicate = %d", resp.StatusCode)
	}
	if resp, data := x.do(t, "POST", "/api/custom-providers", map[string]any{"id": "lan", "name": "LAN", "base_url": "http://gpu.lan:11434/v1"}, nil); resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "IPv4 address") {
		t.Errorf("hostname off 80/443 = %d: %s", resp.StatusCode, data)
	}
	if resp, _ := x.do(t, "POST", "/api/custom-providers", "not an object", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad body = %d", resp.StatusCode)
	}

	resp, data = x.do(t, "POST", "/api/custom-providers/custom-gpu/test", nil, nil)
	var tr CustomProviderTest
	_ = json.Unmarshal(data, &tr)
	if resp.StatusCode != 200 || !tr.OK || strings.Join(tr.Models, ",") != "acme-large:32b,acme-mini" {
		t.Errorf("test = %d: %s", resp.StatusCode, data)
	}
	if resp, _ := x.do(t, "POST", "/api/custom-providers/openai/test", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("test a table provider = %d", resp.StatusCode)
	}

	// Everyone sees it among the providers, for the harnesses that take it.
	resp, data = x.do(t, "GET", "/api/providers?harness=omp", nil, member)
	var ps []ProviderInfo
	_ = json.Unmarshal(data, &ps)
	var got *ProviderInfo
	for i := range ps {
		if ps[i].ID == "custom-gpu" {
			got = &ps[i]
		}
	}
	if resp.StatusCode != 200 || got == nil || !got.Custom || !got.KeyOptional || !got.Key || got.Login || strings.Join(got.Harnesses, ",") != "omp,opencode" {
		t.Errorf("providers = %d: %+v", resp.StatusCode, got)
	}

	// A member's keyless credential for it.
	resp, data = x.do(t, "POST", "/api/credentials", map[string]any{"provider": "custom-gpu", "key": ""}, member)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("keyless credential = %d: %s", resp.StatusCode, data)
	}
	var pc struct{ ID string }
	_ = json.Unmarshal(data, &pc)

	resp, data = x.do(t, "PUT", "/api/custom-providers/custom-gpu", map[string]any{"name": "GPU box 2", "base_url": ollama.URL + "/v1", "key_required": true}, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"key_required":true`) {
		t.Errorf("update = %d: %s", resp.StatusCode, data)
	}
	if resp, _ := x.do(t, "PUT", "/api/custom-providers/custom-gpu", map[string]any{"id": "custom-other", "name": "x", "base_url": "https://a.test"}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("renaming the id = %d", resp.StatusCode)
	}
	if resp, _ := x.do(t, "PUT", "/api/custom-providers/custom-gpu", "nope", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad update body = %d", resp.StatusCode)
	}
	if resp, _ := x.do(t, "PUT", "/api/custom-providers/custom-nope", map[string]any{"name": "x", "base_url": "https://a.test"}, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("update unknown = %d", resp.StatusCode)
	}

	resp, data = x.do(t, "GET", "/api/custom-providers", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), "GPU box 2") {
		t.Errorf("list = %d: %s", resp.StatusCode, data)
	}

	// The member's credential holds it until it goes.
	if resp, _ := x.do(t, "DELETE", "/api/custom-providers/custom-gpu", nil, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("delete while used = %d", resp.StatusCode)
	}
	if resp, _ := x.do(t, "DELETE", "/api/credentials/"+pc.ID, nil, member); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete credential = %d", resp.StatusCode)
	}
	if resp, _ := x.do(t, "DELETE", "/api/custom-providers/custom-gpu", nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete = %d", resp.StatusCode)
	}
	if resp, _ := x.do(t, "POST", "/api/custom-providers/custom-gpu/test", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("test a deleted provider = %d", resp.StatusCode)
	}

	// An endpoint out of reach: the test says so, it does not fail.
	ollama.Close()
	if resp, _ := x.do(t, "POST", "/api/custom-providers", map[string]any{"id": "gone", "name": "Gone", "base_url": ollama.URL + "/v1"}, nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create gone = %d", resp.StatusCode)
	}
	resp, data = x.do(t, "POST", "/api/custom-providers/custom-gone/test", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"ok":false`) || !strings.Contains(string(data), "unreachable") || !strings.Contains(string(data), `"models":[]`) {
		t.Errorf("test unreachable = %d: %s", resp.StatusCode, data)
	}
}
