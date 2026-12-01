package confstore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"apothecary/internal/account/providers"
)

// Custom providers are one instance list: stored as a setting, handed to the
// providers registry on every change and at boot, and never removed from
// under a credential.
func TestCustomProviderLifecycle(t *testing.T) {
	svc, mem := newSvc(t)
	ctx := context.Background()
	t.Cleanup(func() { providers.SetCustom(nil) })

	if list, err := svc.ListCustomProviders(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty list = %v, %v", list, err)
	}
	if _, err := svc.CreateCustomProvider(ctx, providers.CustomProvider{ID: "gpu", Name: "GPU", BaseURL: "http://gpu.lan:11434/v1"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a hostname off 80/443: %v", err)
	}
	gpu, err := svc.CreateCustomProvider(ctx, providers.CustomProvider{ID: "gpu", Name: "GPU", BaseURL: "http://10.0.0.5:11434/v1"})
	if err != nil || gpu.ID != "custom-gpu" {
		t.Fatalf("create = %+v, %v", gpu, err)
	}
	if _, err := svc.CreateCustomProvider(ctx, providers.CustomProvider{ID: "custom-gpu", Name: "Again", BaseURL: "https://a.test"}); !errors.Is(err, ErrConflict) {
		t.Errorf("a taken id: %v", err)
	}
	if _, err := svc.CreateCustomProvider(ctx, providers.CustomProvider{ID: "keyed", Name: "Keyed", BaseURL: "https://llm.example.test/v1", KeyRequired: true}); err != nil {
		t.Fatal(err)
	}
	if p, ok := providers.Get("custom-gpu"); !ok || p.Name != "GPU" {
		t.Errorf("the registry lacks the new provider: %+v", p)
	}

	if _, err := svc.UpdateCustomProvider(ctx, providers.CustomProvider{ID: "custom-gpu", Name: "GPU box", BaseURL: "https://gpu.example.test/v1"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := providers.Get("custom-gpu"); p.Name != "GPU box" || p.Domains[0] != "gpu.example.test" {
		t.Errorf("the registry kept the old provider: %+v", p)
	}
	if _, err := svc.UpdateCustomProvider(ctx, providers.CustomProvider{ID: "custom-nope", Name: "x", BaseURL: "https://a.test"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update unknown: %v", err)
	}
	if _, err := svc.UpdateCustomProvider(ctx, providers.CustomProvider{ID: "custom-gpu", Name: "", BaseURL: "https://a.test"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("update invalid: %v", err)
	}

	// A keyless endpoint's credential needs no key; a keyed one's does.
	pc, err := svc.CreateCredential(ctx, "u1", providers.Credential{Provider: "custom-gpu", Kind: providers.KindAPIKey}, "")
	if err != nil || pc.Name != "GPU box" {
		t.Fatalf("keyless credential = %+v, %v", pc, err)
	}
	if _, err := svc.CreateCredential(ctx, "u1", providers.Credential{Provider: "custom-keyed", Kind: providers.KindAPIKey}, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a keyed endpoint without a key: %v", err)
	}
	if _, err := svc.CreateCredential(ctx, "u1", providers.Credential{Provider: "custom-gpu", Kind: providers.KindOAuth, Access: "a", Refresh: "r"}, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a login for a custom endpoint: %v", err)
	}

	// The credential holds the provider; once it goes, the provider can.
	if err := svc.DeleteCustomProvider(ctx, "custom-gpu"); !errors.Is(err, ErrReferenced) || !strings.Contains(err.Error(), "GPU box") {
		t.Errorf("delete while used: %v", err)
	}
	if err := svc.DeleteCredential(ctx, pc.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteCustomProvider(ctx, "custom-gpu"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteCustomProvider(ctx, "custom-gpu"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	if _, ok := providers.Get("custom-gpu"); ok {
		t.Error("the registry kept a deleted provider")
	}

	// Boot: a fresh registry learns the stored list.
	providers.SetCustom(nil)
	if err := svc.LoadCustomProviders(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := providers.Get("custom-keyed"); !ok {
		t.Error("LoadCustomProviders did not register the stored list")
	}

	// A setting that is not a list is reported, not ignored.
	if err := mem.PutSetting(ctx, "", keyCustomProviders, `{"not":"a list"}`); err != nil {
		t.Fatal(err)
	}
	if err := svc.LoadCustomProviders(ctx); err == nil {
		t.Error("an unreadable list loaded")
	}
	if _, err := svc.CreateCustomProvider(ctx, providers.CustomProvider{ID: "x", Name: "x", BaseURL: "https://a.test"}); err == nil {
		t.Error("create over an unreadable list succeeded")
	}
	if _, err := svc.UpdateCustomProvider(ctx, providers.CustomProvider{ID: "custom-keyed", Name: "x", BaseURL: "https://a.test"}); err == nil {
		t.Error("update over an unreadable list succeeded")
	}
	if err := svc.DeleteCustomProvider(ctx, "custom-keyed"); err == nil {
		t.Error("delete over an unreadable list succeeded")
	}
}
