package providers

import (
	"slices"
	"strings"
	"testing"
)

// withCustom installs custom providers for one test.
func withCustom(t *testing.T, cs ...CustomProvider) {
	t.Helper()
	SetCustom(cs)
	t.Cleanup(func() { SetCustom(nil) })
}

func TestCustomProviderValidate(t *testing.T) {
	c := CustomProvider{ID: " GPU-Box ", Name: " GPU box ", BaseURL: " http://192.168.1.50:11434/v1/ "}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.ID != "custom-gpu-box" || c.Name != "GPU box" || c.BaseURL != "http://192.168.1.50:11434/v1" {
		t.Errorf("normalised = %+v", c)
	}
	// An id already prefixed keeps one prefix.
	c = CustomProvider{ID: "custom-ollama", Name: "x", BaseURL: "https://llm.example.test/v1"}
	if err := c.Validate(); err != nil || c.ID != "custom-ollama" {
		t.Errorf("prefixed = %q, %v", c.ID, err)
	}

	for _, tc := range []struct {
		c    CustomProvider
		want string
	}{
		{CustomProvider{ID: "", Name: "x", BaseURL: "https://a.test"}, "lowercase letters"},
		{CustomProvider{ID: "bad_id", Name: "x", BaseURL: "https://a.test"}, "lowercase letters"},
		{CustomProvider{ID: "ends-", Name: "x", BaseURL: "https://a.test"}, "lowercase letters"},
		{CustomProvider{ID: strings.Repeat("a", 41), Name: "x", BaseURL: "https://a.test"}, "at most 40"},
		{CustomProvider{ID: "ok", Name: " ", BaseURL: "https://a.test"}, "name is required"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: ""}, "http:// or https://"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "ftp://a.test"}, "http:// or https://"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "://nope"}, "http:// or https://"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "https://u:p@a.test"}, "no credentials"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "https://a.test/v1?key=1"}, "no credentials"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "http://10.0.0.5:0"}, "port"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "http://10.0.0.5:99999"}, "port"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "http://[fd00::1]:11434"}, "IPv6"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "http://gpu.lan:11434/v1"}, "IPv4 address"},
		{CustomProvider{ID: "ok", Name: "x", BaseURL: "https://llm.example.test:8443/v1"}, "IPv4 address"},
	} {
		c := tc.c
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: err = %v, want %q", tc.c, err, tc.want)
		}
	}
}

// What a workspace is let through to: a name on 80/443, where the gateway
// reads SNI/Host; an exact address:port anywhere else.
func TestCustomProviderEgress(t *testing.T) {
	for _, tc := range []struct {
		base               string
		domains, endpoints []string
	}{
		{"https://LLM.example.test/v1", []string{"llm.example.test"}, nil},
		{"http://llm.example.test/v1", []string{"llm.example.test"}, nil},
		{"https://llm.example.test:443/v1", []string{"llm.example.test"}, nil},
		{"http://192.168.1.50/v1", []string{"192.168.1.50"}, nil},
		{"http://192.168.1.50:11434/v1", nil, []string{"192.168.1.50:11434"}},
		{"https://10.0.0.7:8443", nil, []string{"10.0.0.7:8443"}},
	} {
		p, ok := CustomProvider{ID: "custom-x", Name: "X", BaseURL: tc.base}.Provider()
		if !ok {
			t.Fatalf("%s: not a provider", tc.base)
		}
		if !slices.Equal(p.Domains, tc.domains) || !slices.Equal(p.Custom.Endpoints, tc.endpoints) {
			t.Errorf("%s: domains %v endpoints %v, want %v %v", tc.base, p.Domains, p.Custom.Endpoints, tc.domains, tc.endpoints)
		}
	}
	if _, ok := (CustomProvider{ID: "custom-x", Name: "X", BaseURL: "gpu.lan:11434"}).Provider(); ok {
		t.Error("an invalid base URL made a provider")
	}
}

// Custom providers join every lookup but the importers', with the native
// mapping of the two harnesses that take an arbitrary base URL.
func TestCustomProvidersInRegistry(t *testing.T) {
	withCustom(t,
		CustomProvider{ID: "custom-gpu", Name: "GPU box", BaseURL: "http://10.1.2.3:11434/v1"},
		CustomProvider{ID: "custom-keyed", Name: "Keyed", BaseURL: "https://llm.example.test/v1", KeyRequired: true},
		CustomProvider{ID: "custom-broken", Name: "Broken", BaseURL: "http://gpu.lan:11434"},
		CustomProvider{ID: "openai", Name: "Not custom", BaseURL: "https://x.test"},
	)
	p, ok := Get("custom-gpu")
	if !ok || p.Name != "GPU box" || p.Custom == nil || p.Custom.KeyRequired || !p.Key || p.Flow != "" {
		t.Fatalf("custom-gpu = %+v, %v", p, ok)
	}
	if k, _ := Get("custom-keyed"); k.Custom == nil || !k.Custom.KeyRequired {
		t.Errorf("custom-keyed = %+v", k)
	}
	if _, ok := Get("custom-broken"); ok {
		t.Error("an invalid custom provider is registered")
	}
	if o, _ := Get("openai"); o.Custom != nil || o.Name != "OpenAI" {
		t.Errorf("a custom entry shadowed the table: %+v", o)
	}
	if kinds := p.Kinds(); !slices.Equal(kinds, []Kind{KindAPIKey}) {
		t.Errorf("kinds = %v", kinds)
	}
	ids := func(ps []Provider) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return out
	}
	if all := ids(All()); !slices.Contains(all, "custom-gpu") || !slices.Contains(all, "custom-keyed") || !slices.IsSorted(all) {
		t.Errorf("All = %v", all)
	}
	for _, h := range []string{Opencode, Omp} {
		if !slices.Contains(ids(For(h)), "custom-gpu") {
			t.Errorf("For(%s) lacks the custom provider", h)
		}
	}
	for _, h := range []string{Codex, ClaudeCode} {
		if slices.Contains(ids(For(h)), "custom-gpu") {
			t.Errorf("For(%s) offers a custom provider", h)
		}
	}
	if n, ok := p.Native(Omp, KindAPIKey); !ok || n.ID != "custom-gpu" || n.Env != "APO_PROVIDER_GPU_API_KEY" {
		t.Errorf("omp native = %+v, %v", n, ok)
	}
	if _, ok := p.Native(Opencode, KindOAuth); ok {
		t.Error("a custom provider takes a login")
	}
	if got := Sink(Opencode, p, KindAPIKey); got != "auth.json:custom-gpu" {
		t.Errorf("opencode sink = %q", got)
	}
	if got := Sink(Omp, p, KindAPIKey); got != "env:APO_PROVIDER_GPU_API_KEY" {
		t.Errorf("omp sink = %q", got)
	}
	if _, ok := ByNative(Opencode, "custom-gpu", KindAPIKey); ok {
		t.Error("an importer would create a custom provider's credential")
	}

	SetCustom(nil)
	if _, ok := Get("custom-gpu"); ok {
		t.Error("SetCustom(nil) kept a provider")
	}
}

func TestEnvName(t *testing.T) {
	if got := EnvName("custom-gpu-box-2"); got != "APO_PROVIDER_GPU_BOX_2_API_KEY" {
		t.Errorf("EnvName = %q", got)
	}
}
