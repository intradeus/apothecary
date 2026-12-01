package integrations

import (
	"context"
	"slices"
	"testing"

	"apothecary/internal/account/providers"
	"apothecary/internal/platform/secrets"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/kinds"
)

// A project whose harnesses hold custom-provider credentials gets their
// egress: the https endpoint's host among the domains, the LAN endpoint's
// address:port as an allowed endpoint (once, though two harnesses hold it),
// and the keyed endpoint's key in provider.env under its own variable.
func TestCustomProviderEgressReachesTheResolution(t *testing.T) {
	key, _ := secrets.ParseKey(secrets.GenerateKey())
	svc := confstore.New(confstore.NewMem(), key)
	reg := kinds.NewRegistry()
	kinds.RegisterFakes(reg)
	reg.RegisterHarness(kinds.Opencode{})
	reg.RegisterHarness(kinds.Omp{})
	svc.KindValid = reg.Valid
	ctx := context.Background()
	t.Cleanup(func() { providers.SetCustom(nil) })

	for _, c := range []providers.CustomProvider{
		{ID: "lan", Name: "LAN Ollama", BaseURL: "http://192.168.1.50:11434/v1"},
		{ID: "hosted", Name: "Hosted", BaseURL: "https://llm.example.test/v1", KeyRequired: true},
	} {
		if _, err := svc.CreateCustomProvider(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	cred := func(c providers.Credential) any {
		pc, err := svc.CreateCredential(ctx, "u1", c, "")
		if err != nil {
			t.Fatal(err)
		}
		return pc.ID
	}
	lan := cred(providers.Credential{Provider: "custom-lan", Kind: providers.KindAPIKey})
	hosted := cred(providers.Credential{Provider: "custom-hosted", Kind: providers.KindAPIKey, Key: "sk-hosted"})
	harness := func(kind string, refs ...any) string {
		in, err := svc.CreateIntegration(ctx, confstore.Integration{UserID: "u1", Port: confstore.PortHarness, Kind: kind, Name: kind,
			Config: map[string]any{confstore.ConfigCredentialIDs: refs}})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	mk := func(port, name string) string {
		in, err := svc.CreateIntegration(ctx, confstore.Integration{UserID: "u1", Port: port, Kind: "fake", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	p, err := svc.CreateProject(ctx, confstore.Project{
		UserID: "u1", Name: "p1",
		RepoAccountID: mk(confstore.PortRepository, "repo"), ProvisionerID: mk(confstore.PortProvisioner, "prov"),
		HarnessIDs:  []string{harness("opencode", lan, hosted), harness("omp", lan, hosted)},
		Repo:        confstore.RepoConfig{URL: "https://gitlab.example.com/g/p.git", Locator: "1"},
		DefaultFlow: "builder",
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := New(svc, reg, "", 8080, "").Resolve(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Release()
	if !slices.Equal(res.EgressAllowedEndpoints, []string{"192.168.1.50:11434"}) {
		t.Errorf("endpoints = %v", res.EgressAllowedEndpoints)
	}
	if !slices.Contains(res.EgressDomains, "llm.example.test") || slices.Contains(res.EgressDomains, "192.168.1.50") {
		t.Errorf("domains = %v", res.EgressDomains)
	}
	if res.ProviderEnv["APO_PROVIDER_HOSTED_API_KEY"] != "sk-hosted" || len(res.ProviderEnv) != 1 {
		t.Errorf("provider.env = %v", res.ProviderEnv)
	}
}

// Several custom providers live side by side: one harness integration may
// reference a credential for each (their sinks differ, from each other and
// from a table provider's), every one reaches the harness config, and a
// second credential for the same provider is refused as before.
func TestSeveralCustomProvidersInOneHarness(t *testing.T) {
	key, _ := secrets.ParseKey(secrets.GenerateKey())
	svc := confstore.New(confstore.NewMem(), key)
	reg := kinds.NewRegistry()
	kinds.RegisterFakes(reg)
	reg.RegisterHarness(kinds.Opencode{})
	reg.RegisterHarness(kinds.Omp{})
	svc.KindValid = reg.Valid
	ctx := context.Background()
	t.Cleanup(func() { providers.SetCustom(nil) })

	for _, c := range []providers.CustomProvider{
		{ID: "a", Name: "A", BaseURL: "http://10.0.0.1:11434/v1", KeyRequired: true},
		{ID: "a-b", Name: "AB", BaseURL: "http://10.0.0.2:11434/v1", KeyRequired: true},
		{ID: "c", Name: "C", BaseURL: "https://c.example.test/v1"},
	} {
		if _, err := svc.CreateCustomProvider(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := svc.ListCustomProviders(ctx); len(list) != 3 {
		t.Fatalf("stored %d custom providers, want 3", len(list))
	}
	cred := func(provider, k string) any {
		pc, err := svc.CreateCredential(ctx, "u1", providers.Credential{Provider: provider, Kind: providers.KindAPIKey, Key: k}, "")
		if err != nil {
			t.Fatal(err)
		}
		return pc.ID
	}
	refs := []any{cred("custom-a", "sk-a"), cred("custom-a-b", "sk-ab"), cred("custom-c", ""), cred("openrouter", "sk-or")}
	for _, kind := range []string{"opencode", "omp"} {
		if _, err := svc.CreateIntegration(ctx, confstore.Integration{UserID: "u1", Port: confstore.PortHarness, Kind: kind, Name: kind,
			Config: map[string]any{confstore.ConfigCredentialIDs: refs}}); err != nil {
			t.Fatalf("%s with three custom providers and a table one: %v", kind, err)
		}
	}
	if _, err := svc.CreateIntegration(ctx, confstore.Integration{UserID: "u1", Port: confstore.PortHarness, Kind: "omp", Name: "twice",
		Config: map[string]any{confstore.ConfigCredentialIDs: []any{refs[0], cred("custom-a", "sk-a2")}}}); err == nil {
		t.Error("two credentials for one custom provider in one harness")
	}

	ints, _ := svc.ListIntegrations(ctx, "u1")
	var ids []string
	for _, in := range ints {
		if in.Name == "opencode" || in.Name == "omp" {
			ids = append(ids, in.ID)
		}
	}
	mk := func(port, name string) string {
		in, err := svc.CreateIntegration(ctx, confstore.Integration{UserID: "u1", Port: port, Kind: "fake", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	p, err := svc.CreateProject(ctx, confstore.Project{
		UserID: "u1", Name: "p1",
		RepoAccountID: mk(confstore.PortRepository, "repo"), ProvisionerID: mk(confstore.PortProvisioner, "prov"),
		HarnessIDs: ids, Repo: confstore.RepoConfig{URL: "https://gitlab.example.com/g/p.git", Locator: "1"}, DefaultFlow: "builder",
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := New(svc, reg, "", 8080, "").Resolve(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Release()
	if !slices.Equal(res.EgressAllowedEndpoints, []string{"10.0.0.1:11434", "10.0.0.2:11434"}) {
		t.Errorf("endpoints = %v", res.EgressAllowedEndpoints)
	}
	for _, d := range []string{"c.example.test", "openrouter.ai"} {
		if !slices.Contains(res.EgressDomains, d) {
			t.Errorf("domains %v lack %s", res.EgressDomains, d)
		}
	}
	for k, v := range map[string]string{"APO_PROVIDER_A_API_KEY": "sk-a", "APO_PROVIDER_A_B_API_KEY": "sk-ab", "OPENROUTER_API_KEY": "sk-or"} {
		if res.ProviderEnv[k] != v {
			t.Errorf("provider.env %s = %q (all: %v)", k, res.ProviderEnv[k], res.ProviderEnv)
		}
	}
}
