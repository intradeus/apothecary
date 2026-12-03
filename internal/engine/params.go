package engine

// Parameters (FLOWLANG §1): a flow declares its knobs with defaults; a
// workshop's configuration sets values (the storage plane's
// Configurations), and a start may lay its own over them. The values a run
// uses are resolved once, at creation, and recorded on run_created — every
// declared parameter, so recovery, a rebuild and the phases listing all
// resolve the pinned document to the same flow, whatever the defaults or
// the configuration say later.

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"apothecary/internal/flow"
	"apothecary/internal/platform/logs"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
	"apothecary/internal/skills"
)

// Configuration is a workshop configuration as a start reads it: the flow
// it runs, its values for the flow's parameters, and the ids of the
// workshop owner's skillsets it installs (at their latest version).
type Configuration struct {
	ID        string
	Name      string
	FlowName  string
	Params    map[string]string
	Skillsets []string
}

// ConfigurationDefault is one of a workshop's defaults as stored: the
// configuration a start on an item of Kind, of type Type ("" = any), gets.
type ConfigurationDefault struct {
	Kind, Type    string
	Configuration Configuration
}

// Configurations is the storage plane's configurations, read when a run is
// created (confstore, through cmd's adapter).
type Configurations interface {
	// Configuration is the workshop's configuration id; an error wrapping
	// ErrNoConfiguration when no configuration of that id is the
	// workshop's.
	Configuration(ctx context.Context, projectID, id string) (Configuration, error)
	// DefaultConfiguration is what a start on an item of kind, of type
	// typ, gets when it names none: the type's default, else the kind's for
	// any type, skipping one whose flow no longer starts on the kind. ok is
	// false when none is set.
	DefaultConfiguration(ctx context.Context, projectID, kind, typ string) (c Configuration, ok bool, err error)
	// FlowConfigured reports whether a configuration of the workshop names
	// the flow: what lets a flow that reads the workshop's secrets run
	// there, whoever starts it.
	FlowConfigured(ctx context.Context, projectID, flowName string) (bool, error)
	// Defaults are the workshop's defaults as stored, each whether or not
	// its configuration's flow still starts on its kind: what preflight
	// checks.
	Defaults(ctx context.Context, projectID string) ([]ConfigurationDefault, error)
}

// resolveParams layers a run's parameter values: the flow's defaults, then
// the configuration's values, then this start's own. A configured value for
// a parameter the flow no longer declares is dropped with a warning (a stale
// configuration must not block runs); a start's own for one is refused (the
// request is wrong). The result names every declared parameter.
func (e *Engine) resolveParams(fl *flow.Flow, projectID string, configured, override map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(fl.Params))
	for _, pr := range fl.Params {
		// A parameter with no default (the model, the harness a flow leaves
		// to the configuration) has no value until a layer above gives one;
		// one whose default reads another parameter is filled in last, from
		// the value that parameter ends up with.
		if pr.Required || pr.DefaultRef != "" {
			continue
		}
		out[pr.Name] = pr.Default
	}
	for k, v := range configured {
		if fl.Param(k) == nil {
			e.log.Warn("configuration names a parameter the flow no longer declares; ignored",
				logs.ProjectID, projectID, "flow", fl.Name, "param", k)
			continue
		}
		out[k] = v
	}
	for k, v := range override {
		if fl.Param(k) == nil {
			return nil, fmt.Errorf("parameter %q is not declared by flow %q", k, fl.Name)
		}
		out[k] = v
	}
	// default: $other — follow the chain to a value, when there is one (the
	// parser refuses cycles, so this terminates).
	for _, pr := range fl.Params {
		if _, has := out[pr.Name]; has || pr.DefaultRef == "" {
			continue
		}
		for name := pr.DefaultRef; name != ""; {
			if v, ok := out[name]; ok {
				out[pr.Name] = v
				break
			}
			target := fl.Param(name)
			if target == nil {
				break
			}
			name = target.DefaultRef
		}
	}
	return out, nil
}

// configuredFlow is c's flow as it is now, resolved with c's values and
// nothing else: what a workshop-level check (preflight, the environment
// probe) sees. Nothing may be left unbound — a configuration's save refuses
// that, so one here is a flow edited since.
func (e *Engine) configuredFlow(ctx context.Context, projectID string, c Configuration) (fl, bound *flow.Flow, err error) {
	if fl, err = e.flows.Get(ctx, projectID, c.FlowName); err != nil {
		return nil, nil, err
	}
	params, err := e.resolveParams(fl, projectID, c.Params, nil)
	if err != nil {
		return fl, nil, err
	}
	if bound, err = fl.Resolve(params); err != nil {
		return fl, nil, err
	}
	if err := flow.UnboundError(bound.Unbound()); err != nil {
		return fl, nil, err
	}
	return fl, bound, nil
}

// defaultConfigurations are the configurations the workshop's defaults
// name as a start looks them up (DefaultConfiguration), each once, by kind
// (registration order: tickets first) then type (any type first).
func (e *Engine) defaultConfigurations(ctx context.Context, projectID string) ([]Configuration, error) {
	if e.configurations == nil {
		return nil, nil
	}
	var out []Configuration
	seen := map[string]bool{}
	for _, k := range e.items.Kinds() {
		for _, typ := range append([]string{""}, k.Types()...) {
			c, ok, err := e.configurations.DefaultConfiguration(ctx, projectID, k.Name(), typ)
			if err != nil {
				return nil, err
			}
			if ok && !seen[c.ID] {
				seen[c.ID] = true
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// defaultRows are the workshop's defaults as stored — a default its
// configuration's flow no longer fits included — in the order of
// defaultConfigurations.
func (e *Engine) defaultRows(ctx context.Context, projectID string) ([]ConfigurationDefault, error) {
	if e.configurations == nil {
		return nil, nil
	}
	rows, err := e.configurations.Defaults(ctx, projectID)
	if err != nil {
		return nil, err
	}
	rank := map[string]int{}
	for _, k := range e.items.Kinds() {
		for _, typ := range append([]string{""}, k.Types()...) {
			rank[k.Name()+"/"+typ] = len(rank)
		}
	}
	slices.SortStableFunc(rows, func(a, b ConfigurationDefault) int {
		return cmp.Compare(rank[a.Kind+"/"+a.Type], rank[b.Kind+"/"+b.Type])
	})
	return rows, nil
}

// ConfiguredFlow is a configuration's flow resolved with its values, and the
// configuration's name: what the environment check probes. configurationID
// "" is the workshop's default for tickets of any type, else the first
// default it has; none is ErrNoDefault.
func (e *Engine) ConfiguredFlow(ctx context.Context, projectID, configurationID string) (*flow.Flow, string, error) {
	var c Configuration
	if configurationID != "" {
		var err error
		if c, err = e.configuration(ctx, projectID, configurationID); err != nil {
			return nil, "", err
		}
	} else {
		defs, err := e.defaultConfigurations(ctx, projectID)
		if err != nil {
			return nil, "", err
		}
		if len(defs) == 0 {
			return nil, "", fmt.Errorf("%w set in the workshop", ErrNoDefault)
		}
		c = defs[0]
	}
	_, bound, err := e.configuredFlow(ctx, projectID, c)
	if err != nil {
		return nil, c.Name, fmt.Errorf("configuration %q: %w", c.Name, err)
	}
	return bound, c.Name, nil
}

// configuration is the workshop's configuration id (ErrNoConfiguration
// when there is none of that id, or no configurations at all).
func (e *Engine) configuration(ctx context.Context, projectID, id string) (Configuration, error) {
	if e.configurations == nil {
		return Configuration{}, fmt.Errorf("configuration %s: %w", id, ErrNoConfiguration)
	}
	return e.configurations.Configuration(ctx, projectID, id)
}

// startConfiguration is the configuration a start runs: the one it names,
// else — when it names no flow either — the workshop's default for the
// kind and type of item it is on. nil is a custom start.
func (e *Engine) startConfiguration(ctx context.Context, t runinput.Ticket, flowName, projectID string, in runinput.Input) (*Configuration, error) {
	switch {
	case in.Configuration != "":
		c, err := e.configuration(ctx, projectID, in.Configuration)
		if err != nil {
			return nil, err
		}
		return &c, nil
	case flowName != "":
		return nil, nil
	}
	kind, typ := e.items.On(projectID, t, in)
	if e.configurations != nil {
		c, ok, err := e.configurations.DefaultConfiguration(ctx, projectID, kind, typ)
		if err != nil {
			return nil, fmt.Errorf("default configuration: %w", err)
		}
		if ok {
			return &c, nil
		}
	}
	return nil, fmt.Errorf("%w for runs on %s — set one in the workshop's configurations, or name a configuration or a flow", ErrNoDefault, e.itemsOf(kind, typ))
}

// itemsOf names the items of kind, of type typ ("" = any), for a person:
// "tickets of type fix", "merge requests", "nothing".
func (e *Engine) itemsOf(kind, typ string) string {
	what := kind
	if k, ok := e.items.Get(kind); ok {
		what = k.Noun()
	}
	if what != "nothing" {
		what += "s"
	}
	if typ != "" {
		what += " of type " + typ
	}
	return what
}

// startSkillsets pins a start's skillsets. A custom start installs the
// starter's only. A configuration start with none named installs the ones
// the configuration lists — the workshop owner's, at their latest; named
// ones are each the starter's own (at any version) or one the
// configuration lists (at its latest only), in the order named.
func (e *Engine) startSkillsets(ctx context.Context, owner, starter string, conf *Configuration, refs []skills.Ref) ([]event.SkillsetPin, error) {
	starter = cmp.Or(starter, owner)
	if conf == nil {
		return e.resolveSkillsets(ctx, starter, refs)
	}
	if refs == nil {
		listed := make([]skills.Ref, 0, len(conf.Skillsets))
		for _, id := range conf.Skillsets {
			listed = append(listed, skills.Ref{ID: id})
		}
		return e.resolveSkillsets(ctx, owner, listed)
	}
	var pins []event.SkillsetPin
	seen := map[string]bool{}
	for _, r := range refs {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		// A set the configuration lists is the owner's (its save checked):
		// someone else starting it gets it at its latest, never a version
		// they name; anything else is the starter's own, at any version.
		as := starter
		if starter != owner && slices.Contains(conf.Skillsets, r.ID) {
			if r.Seq > 0 {
				return nil, fmt.Errorf("skillset %s v%d: not found — a configuration's skillset installs at its latest version", r.ID, r.Seq)
			}
			as = owner
		}
		p, err := e.resolveSkillsets(ctx, as, []skills.Ref{r})
		if err != nil {
			return nil, err
		}
		pins = append(pins, p...)
	}
	return pins, nil
}

// secretsAllowed is the rule for a person running a flow by hand: one that
// reads a workshop secret (beyond those in had) runs only when a
// configuration of the workshop names it — made by someone who may hold
// the secrets — or the person holds the secrets permission (checked by the
// caller).
func (e *Engine) secretsAllowed(ctx context.Context, projectID string, fl *flow.Flow, had []string) error {
	var read string
	for _, s := range fl.Secrets() {
		if !slices.Contains(had, s) {
			read = s
			break
		}
	}
	if read == "" {
		return nil
	}
	if e.configurations != nil {
		ok, err := e.configurations.FlowConfigured(ctx, projectID, fl.Name)
		if err != nil {
			return fmt.Errorf("configurations of flow %q: %w", fl.Name, err)
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("%w: flow %q reads the workshop's secret %q — it runs here from a configuration, made by someone holding the secrets permission",
		ErrSecretsNotAllowed, fl.Name, read)
}

// RunFlow is the document a run executes: the version pinned at creation,
// resolved with the values recorded then. Every loader of a running run's
// flow goes through here, so they all see the same resolved flow.
func (e *Engine) RunFlow(ctx context.Context, v run.View) (*flow.Flow, error) {
	fl, err := e.pinnedFlow(ctx, v.ProjectID, v.FlowName, v.FlowHash)
	if err != nil {
		return nil, err
	}
	return fl.Resolve(v.Params)
}
