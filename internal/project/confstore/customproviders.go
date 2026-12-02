package confstore

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"apothecary/internal/account/providers"
)

// Custom model providers (providers.CustomProvider): OpenAI-compatible
// endpoints the instance admin adds — one list for everyone, like the
// limits. They are stored as one instance setting (owner ""), a JSON list;
// the providers registry holds the engine's copy, loaded at boot
// (LoadCustomProviders) and replaced on every change here.

const keyCustomProviders = "providers.custom"

// ListCustomProviders is the instance's custom providers, by id.
func (s *Service) ListCustomProviders(ctx context.Context) ([]providers.CustomProvider, error) {
	settings, err := s.db.GetSettings(ctx, "")
	if err != nil {
		return nil, err
	}
	out := []providers.CustomProvider{}
	if raw, ok := settings[keyCustomProviders]; ok {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fmt.Errorf("custom providers: %w", err)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// LoadCustomProviders hands the stored custom providers to the providers
// registry: what every lookup (credentials, harnesses, egress) reads.
func (s *Service) LoadCustomProviders(ctx context.Context) error {
	list, err := s.ListCustomProviders(ctx)
	if err != nil {
		return err
	}
	providers.SetCustom(list)
	return nil
}

// CreateCustomProvider adds one; its id must be new.
func (s *Service) CreateCustomProvider(ctx context.Context, c providers.CustomProvider) (providers.CustomProvider, error) {
	if err := c.Validate(); err != nil {
		return c, invalidf("custom provider: %v", err)
	}
	list, err := s.ListCustomProviders(ctx)
	if err != nil {
		return c, err
	}
	for _, o := range list {
		if o.ID == c.ID {
			return c, fmt.Errorf("custom provider %s: %w", c.ID, ErrConflict)
		}
	}
	return c, s.saveCustomProviders(ctx, append(list, c))
}

// UpdateCustomProvider changes one's name, base URL or key requirement; its
// id stays (credentials and flows name it).
func (s *Service) UpdateCustomProvider(ctx context.Context, c providers.CustomProvider) (providers.CustomProvider, error) {
	if err := c.Validate(); err != nil {
		return c, invalidf("custom provider: %v", err)
	}
	list, err := s.ListCustomProviders(ctx)
	if err != nil {
		return c, err
	}
	for i, o := range list {
		if o.ID == c.ID {
			list[i] = c
			return c, s.saveCustomProviders(ctx, list)
		}
	}
	return c, fmt.Errorf("custom provider %s: %w", c.ID, ErrNotFound)
}

// DeleteCustomProvider removes one no credential uses: a credential outliving
// its provider would leave its harness integrations naming nothing.
func (s *Service) DeleteCustomProvider(ctx context.Context, id string) error {
	list, err := s.ListCustomProviders(ctx)
	if err != nil {
		return err
	}
	at := -1
	for i, o := range list {
		if o.ID == id {
			at = i
		}
	}
	if at < 0 {
		return fmt.Errorf("custom provider %s: %w", id, ErrNotFound)
	}
	creds, err := s.db.ListCredentials(ctx, "")
	if err != nil {
		return err
	}
	var refs []string
	for _, pc := range creds {
		if pc.Provider == id {
			refs = append(refs, pc.Name)
		}
	}
	if len(refs) > 0 {
		sort.Strings(refs)
		return fmt.Errorf("custom provider %s is used by %d credential(s): %s: %w", list[at].Name, len(refs), strings.Join(refs, ", "), ErrReferenced)
	}
	return s.saveCustomProviders(ctx, append(list[:at], list[at+1:]...))
}

func (s *Service) saveCustomProviders(ctx context.Context, list []providers.CustomProvider) error {
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := s.db.PutSetting(ctx, "", keyCustomProviders, string(raw)); err != nil {
		return err
	}
	providers.SetCustom(list)
	return nil
}
