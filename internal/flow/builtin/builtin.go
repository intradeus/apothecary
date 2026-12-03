// Package builtin holds what ships compiled in: the built-in flows — every
// flows/*.yaml, each registered under its filename — and the suggested
// egress-allowlist defaults (EgressDefaults). They are embedded in the
// binary, so a completely empty database still offers flows to run — no
// seeding step, no drift, nothing to delete by accident. Note the egress
// list is OFFERED, not enforced: a project opts in via the form, unlike
// flows which back a resolve.
//
// No code names a built-in: which flow a workshop runs is its configurations'
// choice (Workshop → Configurations), and a built-in is found like any other
// flow, by the name a configuration or a start gives. A flow carries its own
// agents (FLOWLANG §1), so there is no separate built-in agent library.
//
// Layering contract (shadowing): a person's library always wins. A flow the
// workshop's owner saved under a built-in's name overrides the built-in for
// every workshop of theirs; deleting it falls back to the built-in ("reset to
// default"). Nothing here is ever written to the database.
//
// This package may import only flow and agentspec — stores and the engine
// import it, never the other way around.
package builtin

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"apothecary/internal/flow"
)

//go:embed flows/*.yaml
var flowFS embed.FS

type registry struct {
	flows    map[string]*flow.Flow
	flowYAML map[string]string
}

// load parses the embedded documents once. The content is compiled in and
// locked by tests, so a parse failure is a broken build — panic loudly
// rather than limp along without defaults.
var load = sync.OnceValue(func() *registry {
	r := &registry{
		flows:    map[string]*flow.Flow{},
		flowYAML: map[string]string{},
	}
	fentries, err := flowFS.ReadDir("flows")
	if err != nil {
		panic(fmt.Sprintf("builtin: reading embedded flows: %v", err))
	}
	for _, e := range fentries {
		data, err := flowFS.ReadFile("flows/" + e.Name())
		if err != nil {
			panic(fmt.Sprintf("builtin: %v", err))
		}
		f, err := flow.Parse(e.Name(), data)
		if err != nil {
			panic(fmt.Sprintf("builtin: embedded flow %s does not parse: %v", e.Name(), err))
		}
		if stem := strings.TrimSuffix(e.Name(), path.Ext(e.Name())); f.Name != stem {
			panic(fmt.Sprintf("builtin: flow %s is named %q; the name must equal the filename stem", e.Name(), f.Name))
		}
		r.flows[f.Name] = f
		r.flowYAML[f.Name] = string(data)
	}
	return r
})

// Flow returns the parsed built-in flow, or nil.
func Flow(name string) *flow.Flow { return load().flows[name] }

// FlowYAML returns the built-in flow's raw document, for the editor/UI.
func FlowYAML(name string) (string, bool) {
	y, ok := load().flowYAML[name]
	return y, ok
}

// FlowNames lists the built-in flows, sorted.
func FlowNames() []string {
	r := load()
	names := make([]string, 0, len(r.flows))
	for n := range r.flows {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// FlowSource layers the built-ins under another source: the database wins,
// missing names fall back to the compiled-in defaults. Wrap the store's
// source with this everywhere the engine resolves flows.
func FlowSource(next flow.Source) flow.Source { return layeredSource{next: next} }

type layeredSource struct{ next flow.Source }

func (s layeredSource) Get(ctx context.Context, projectID, name string) (*flow.Flow, error) {
	f, err := s.next.Get(ctx, projectID, name)
	if errors.Is(err, flow.ErrNotFound) {
		if b := Flow(name); b != nil {
			return b, nil
		}
	}
	return f, err
}

// GetVersion layers the built-in under the store's version history: a run
// pinned to a built-in's hash keeps resolving after a restart, since the
// compiled-in document was never written to the database (flow.PinnedSource).
func (s layeredSource) GetVersion(ctx context.Context, projectID, name, hash string) (*flow.Flow, error) {
	if ps, ok := s.next.(flow.PinnedSource); ok {
		f, err := ps.GetVersion(ctx, projectID, name, hash)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, flow.ErrNotFound) {
			return nil, err
		}
	}
	if b := Flow(name); b != nil && b.Hash == hash {
		return b, nil
	}
	return nil, fmt.Errorf("flow %q version %s: %w", name, hash, flow.ErrNotFound)
}
