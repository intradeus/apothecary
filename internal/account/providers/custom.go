package providers

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Custom providers are OpenAI-compatible endpoints an instance admin adds —
// a self-hosted Ollama, vLLM or llama.cpp server — beside the closed table.
// What the table's doc says a provider needs, a custom one carries itself:
// its egress comes from its base URL, its probe and model list from the
// endpoint's own `GET /models`, its native mapping from the two harnesses
// that take an arbitrary OpenAI-compatible base URL (opencode's
// openai-compatible provider, omp's models.yml). Neither the keeper nor a
// login applies: a custom provider takes an API key, or none.

// CustomPrefix starts every custom provider's id: it can never collide with a
// table provider, nor with a provider a harness knows natively (opencode's
// models.dev database, omp's catalog both list an "ollama").
const CustomPrefix = "custom-"

// CustomProvider is an admin-defined endpoint, as stored and as the API shows
// it.
type CustomProvider struct {
	// ID is CustomPrefix + a slug: the provider id credentials reference and
	// the id flows write models under (`custom-gpu-box/acme-large:32b`). Fixed
	// once created.
	ID   string `json:"id"`
	Name string `json:"name"`
	// BaseURL is the OpenAI-compatible root, the one `/models` and
	// `/chat/completions` hang off (Ollama: http://host:11434/v1).
	BaseURL string `json:"base_url"`
	// KeyRequired: a credential for it must carry an API key. Off for an
	// endpoint that takes none (a stock Ollama).
	KeyRequired bool `json:"key_required"`
}

// Endpoint is a custom provider's connection, on its Provider.
type Endpoint struct {
	BaseURL     string
	KeyRequired bool
	// Endpoints are the raw `ip:port` egress a workspace needs to reach it
	// (a base URL off ports 80/443); its hostname is in Provider.Domains
	// otherwise.
	Endpoints []string
}

var customIDRe = regexp.MustCompile(`^custom-[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// Validate checks a custom provider and normalises it in place.
func (c *CustomProvider) Validate() error {
	c.ID = strings.ToLower(strings.TrimSpace(c.ID))
	if !strings.HasPrefix(c.ID, CustomPrefix) {
		c.ID = CustomPrefix + c.ID
	}
	if !customIDRe.MatchString(c.ID) {
		return fmt.Errorf("id %q: lowercase letters, digits and dashes, at most 40 after %q", strings.TrimPrefix(c.ID, CustomPrefix), CustomPrefix)
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return fmt.Errorf("a name is required")
	}
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	_, _, err := egressOf(c.BaseURL)
	return err
}

// egressOf is what a workspace must be let through to reach base: its host
// as an allowed domain on ports 80 and 443, where the gateway reads the
// SNI/Host; else an `ip:port` endpoint, which the gateway opens as exactly
// that pair. A hostname off 80/443 is refused: the gateway sees no name
// there, and an address resolved engine-side need not be the one a
// workspace resolves.
func egressOf(base string) (domains, endpoints []string, err error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, nil, fmt.Errorf("base URL %q: an http:// or https:// URL is required", base)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, nil, fmt.Errorf("base URL %q: no credentials, query or fragment — the API key goes on the credential", base)
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return nil, nil, fmt.Errorf("base URL %q: port %q", base, port)
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.To4() == nil {
		return nil, nil, fmt.Errorf("base URL %q: workspaces have no IPv6 egress — use an IPv4 address or a hostname", base)
	}
	if port == "80" || port == "443" {
		return []string{strings.ToLower(host)}, nil, nil
	}
	if ip == nil {
		return nil, nil, fmt.Errorf("base URL %q: on port %s the workspace firewall opens an address, not a name — use the machine's IPv4 address, or serve it on 443 (https) or 80", base, port)
	}
	return nil, []string{ip.String() + ":" + port}, nil
}

// EnvName is the variable omp reads a custom provider's key from
// (models.yml's apiKey names it): the key rides provider.env like every
// other, never a file. The engine's own prefix, which no project may set.
func EnvName(id string) string {
	slug := strings.TrimPrefix(id, CustomPrefix)
	return "APO_PROVIDER_" + strings.ToUpper(strings.ReplaceAll(slug, "-", "_")) + "_API_KEY"
}

// Provider is the custom provider as the table's shape: what credentials,
// harnesses and the gateway read. ok=false when it does not validate.
func (c CustomProvider) Provider() (Provider, bool) {
	domains, endpoints, err := egressOf(c.BaseURL)
	if err != nil {
		return Provider{}, false
	}
	return Provider{
		ID: c.ID, Name: c.Name, Key: true, Domains: domains,
		Custom: &Endpoint{BaseURL: c.BaseURL, KeyRequired: c.KeyRequired, Endpoints: endpoints},
		Harnesses: map[string]Native{
			Opencode: {ID: c.ID, Key: true},
			Omp:      {ID: c.ID, Env: EnvName(c.ID), Key: true},
		},
	}, true
}

// custom is the instance's custom providers, as the confstore last loaded
// them (SetCustom): one engine process holds one copy, set at boot and on
// every admin change.
var custom struct {
	sync.RWMutex
	byID map[string]Provider
}

// SetCustom replaces the custom providers. One that does not validate is
// left out — the API refuses those, so only a hand-edited row could be.
func SetCustom(cs []CustomProvider) {
	m := make(map[string]Provider, len(cs))
	for _, c := range cs {
		if p, ok := c.Provider(); ok && strings.HasPrefix(p.ID, CustomPrefix) {
			m[p.ID] = p
		}
	}
	custom.Lock()
	custom.byID = m
	custom.Unlock()
}

// customs lists the custom providers, by id.
func customs() []Provider {
	custom.RLock()
	defer custom.RUnlock()
	out := make([]Provider, 0, len(custom.byID))
	for _, p := range custom.byID {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func getCustom(id string) (Provider, bool) {
	custom.RLock()
	defer custom.RUnlock()
	p, ok := custom.byID[id]
	return p, ok
}
