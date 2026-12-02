package kinds

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"apothecary/internal/account/providers"
	"apothecary/internal/platform/telemetry"
)

// Custom providers (providers.CustomProvider) in a harness: an admin's
// OpenAI-compatible endpoint. Nothing about one comes from a catalog — its
// models are what its own `GET /models` answers, asked engine-side with the
// credential's key (none for a keyless endpoint), and that answer is also its
// probe.

// EgressEndpointer is an OPTIONAL Harness capability: the raw `ip:port`
// pairs its providers need opened past the gateway's name filter (a custom
// provider on a LAN address off ports 80/443).
type EgressEndpointer interface {
	EgressEndpoints() []string
}

// customTimeout bounds one call to a custom endpoint: it is on a LAN or
// behind the admin's HTTPS, and a model list is small.
const customTimeout = 10 * time.Second

// customClient is the engine's client for custom endpoints. Package var so
// tests can stub it.
var customClient = &http.Client{Transport: telemetry.HTTPTransport(http.DefaultTransport), Timeout: customTimeout}

// customRefused is a custom endpoint saying no to the credential (401/403).
type customRefused struct{ status int }

func (e *customRefused) Error() string {
	return fmt.Sprintf("the endpoint refused the API key (%d)", e.status)
}

// customModels asks a custom provider for its model ids, sorted.
func customModels(ctx context.Context, p providers.Provider, key string) ([]string, error) {
	if p.Custom == nil {
		return nil, fmt.Errorf("%s is not a custom provider", p.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, customTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Custom.BaseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := customClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s unreachable from the engine: %w", p.Name, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &customRefused{status: resp.StatusCode}
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s models: %d", p.Name, resp.StatusCode)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("%s models: not an OpenAI-compatible list: %w", p.Name, err)
	}
	ids := make([]string, 0, len(body.Data))
	seen := map[string]bool{}
	for _, m := range body.Data {
		if m.ID != "" && !seen[m.ID] {
			seen[m.ID] = true
			ids = append(ids, m.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// checkCustoms probes the custom providers among held: each one models
// route through (every one when all), once, by listing its models. The
// endpoint refusing the key rejects; a model it does not serve rejects too
// (the flow names it); an endpoint the engine cannot reach is unverified.
func checkCustoms(ctx context.Context, harness string, held []bound, models []string, all bool) AuthResult {
	var out AuthResult
	want := map[string][]string{}
	for _, m := range models {
		if id, model, ok := strings.Cut(m, "/"); ok {
			want[id] = append(want[id], model)
		}
	}
	for _, b := range held {
		if b.provider.Custom == nil {
			continue
		}
		routed, used := want[b.native.ID]
		if !used && !all {
			continue
		}
		label := harness + " provider " + b.native.ID
		ids, err := customModels(ctx, b.provider, b.Key)
		if refused, ok := err.(*customRefused); ok {
			out.Rejected = append(out.Rejected, fmt.Sprintf("%s: %v — fix the %s credential under System → Model providers", label, refused, b.provider.Name))
			continue
		}
		if err != nil {
			out.Unverified = append(out.Unverified, fmt.Sprintf("%s: %v", label, err))
			continue
		}
		served := map[string]bool{}
		for _, id := range ids {
			served[id] = true
		}
		for _, model := range routed {
			if !served[model] {
				out.Rejected = append(out.Rejected, fmt.Sprintf("%s model %s/%s: %s does not serve it — pick another model in the flow", harness, b.native.ID, model, b.provider.Name))
			}
		}
	}
	return out
}

// customOnly reports whether every bound credential is a custom provider's:
// nothing then needs a catalog.
func customOnly(bs []bound) bool {
	for _, b := range bs {
		if b.provider.Custom == nil {
			return false
		}
	}
	return true
}

// customEndpoints are the raw egress pairs of the bound custom providers.
func customEndpoints(bs []bound) []string {
	var out []string
	for _, b := range bs {
		if b.provider.Custom != nil {
			out = append(out, b.provider.Custom.Endpoints...)
		}
	}
	return uniqueSorted(out)
}

// customModelInfos lists a bound custom provider's models as the picker and
// the model check read them: `<provider id>/<model>`.
func customModelInfos(ctx context.Context, b bound) ([]ModelInfo, error) {
	ids, err := customModels(ctx, b.provider, b.Key)
	if err != nil {
		return nil, err
	}
	out := make([]ModelInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, ModelInfo{ID: b.native.ID + "/" + id, Name: b.provider.Name + " · " + id})
	}
	return out, nil
}

// customModelsFor is a harness config's model list for one bound custom
// provider, as Prepare writes it: what the endpoint serves now. An endpoint
// the engine cannot reach leaves the list empty — the run's preflight has
// already said so (CheckAuth), and a flow not using this provider runs on.
func customModelsFor(ctx context.Context, b bound) []string {
	ids, _ := customModels(ctx, b.provider, b.Key)
	return ids
}

// ProbeCustomProvider asks a custom provider for its models with no key: the
// admin's check that the engine reaches it. A key-taking endpoint that
// refuses is reachable — its credentials are tested on their own.
func ProbeCustomProvider(ctx context.Context, p providers.Provider) (models []string, unverified string, err error) {
	models, err = customModels(ctx, p, "")
	if _, refused := err.(*customRefused); refused {
		return nil, "reachable; it asks for an API key — test a credential for it under Model providers", nil
	}
	return models, "", err
}
