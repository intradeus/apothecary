package confstore

// Configurations: a workshop's named ways of running a flow — the flow (its
// owner's, or a built-in), values for the flow's parameters, the owner's
// skillsets — and which one a start gets when it names none, per kind of
// work item and type (docs/notes/2026-12-03-configurations-replace-flow-bindings.md).
//
// A save checks what is stored: the flow resolves and parses, the values
// resolve and leave nothing unbound, the workshop's stored side holds what
// the flow names (resolution.StoredRefs), and every skillset is the
// workshop owner's. What needs a live resolution — model lists, credential
// probes — stays at the start and in preflight. A configuration can break
// later (its flow edited or deleted, a command gone): nothing prevents that,
// its view carries the problem, and the next start finds it.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"apothecary/internal/flow"
	"apothecary/internal/project/resolution"
	"apothecary/internal/workitem/items"
)

// ConfigurationView is a configuration as a reader sees it: what its flow
// starts on, its skillsets' names, the secrets its flow reads, and its
// problem — empty, or what the save check says of it now.
type ConfigurationView struct {
	Configuration
	// OperatesOn is what its flow's runs are started on ("" when the flow
	// does not resolve).
	OperatesOn string `json:"operates_on"`
	// FlowBuiltin: the flow is a built-in the workshop's owner has not
	// saved a flow of that name over.
	FlowBuiltin bool `json:"flow_builtin"`
	// SkillsetNames are the names of Skillsets, in order ("" for one gone).
	SkillsetNames []string `json:"skillset_names"`
	// Secrets are the workshop secrets the flow reads (${secrets.<name>}).
	Secrets []string `json:"secrets"`
	Problem string   `json:"problem,omitempty"`
}

// ConfigurationDefaultView is a default with its configuration's name and
// its problem: the configuration's own, or that its flow no longer starts
// on the kind (such a default is skipped by a start).
type ConfigurationDefaultView struct {
	ConfigurationDefault
	ConfigurationName string `json:"configuration_name"`
	Problem           string `json:"problem,omitempty"`
}

// ConfigurationProblem names a configuration of one of a person's workshops
// that has a problem: what saving a flow answers with.
type ConfigurationProblem struct {
	ProjectID       string `json:"project_id"`
	ProjectName     string `json:"project_name"`
	ConfigurationID string `json:"configuration_id"`
	Name            string `json:"name"`
	Problem         string `json:"problem"`
}

// SkillsetOwner is what a configuration needs to know of a skillset: whose
// it is, and its name. Wired to the skill store (which imports confstore,
// so the reverse import would be a cycle).
type SkillsetOwner func(ctx context.Context, id string) (userID, name string, err error)

// configCheck is a configuration checked against its workshop now: the flow
// as it resolves, and the problem ("" = none).
type configCheck struct {
	flow    *flow.Flow
	builtin bool
	secrets []string
	names   []string
	problem string
}

// check runs the save check on c in the workshop p. A problem is an
// answer, not an error: err is only a store that failed.
func (s *Service) check(ctx context.Context, p Project, c Configuration) (configCheck, error) {
	var out configCheck
	out.names = make([]string, len(c.Skillsets))
	for i, id := range c.Skillsets {
		if s.Skillsets == nil {
			continue
		}
		owner, name, err := s.Skillsets(ctx, id)
		switch {
		case errors.Is(err, ErrNotFound):
			if out.problem == "" {
				out.problem = fmt.Sprintf("skillset %s does not exist", id)
			}
			continue
		case err != nil:
			return out, err
		}
		out.names[i] = name
		if owner != p.UserID && out.problem == "" {
			out.problem = fmt.Sprintf("skillset %s is not the workshop owner's: a configuration installs the owner's skillsets only", name)
		}
	}
	src, err := s.flowText(ctx, p.UserID, c.FlowName)
	if errors.Is(err, ErrNotFound) {
		return failed(out, fmt.Sprintf("flow %q not found: neither the workshop owner's nor a built-in", c.FlowName)), nil
	}
	if err != nil {
		return out, err
	}
	if _, saved := s.db.GetFlow(ctx, p.UserID, c.FlowName); errors.Is(saved, ErrNotFound) {
		out.builtin = true
	}
	out.secrets = flowSecrets(src)
	f, err := flow.Parse(c.FlowName, []byte(src))
	if err != nil {
		return failed(out, fmt.Sprintf("flow %q does not parse: %v", c.FlowName, err)), nil
	}
	out.flow = f
	// The values a start would lay over the flow's defaults: one for a
	// parameter the flow no longer declares is dropped (a start warns), the
	// rest are re-parsed with the document, so each parameter's own rules
	// apply.
	values := map[string]string{}
	for k, v := range c.Params {
		if f.Param(k) != nil {
			values[k] = v
		}
	}
	bound, err := flow.ParseBound(c.FlowName, []byte(src), values)
	if err != nil {
		return failed(out, err.Error()), nil
	}
	if err := flow.UnboundError(bound.Unbound()); err != nil {
		return failed(out, err.Error()), nil
	}
	st, err := s.stored(ctx, p)
	if err != nil {
		return out, err
	}
	if err := resolution.StoredRefs(st, bound); err != nil {
		return failed(out, err.Error()), nil
	}
	return out, nil
}

func failed(c configCheck, problem string) configCheck {
	if c.problem == "" {
		c.problem = problem
	}
	return c
}

// flowSecrets are the workshop secrets a document reads, in order, once each.
func flowSecrets(src string) []string {
	var out []string
	for _, name := range flow.SecretRefs(src) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// stored is the workshop's stored side, as a configuration is checked
// against it.
func (s *Service) stored(ctx context.Context, p Project) (resolution.Stored, error) {
	st := resolution.Stored{Commands: p.Commands}
	for _, id := range p.HarnessIDs {
		in, err := s.db.GetIntegration(ctx, id)
		if err != nil {
			return st, err
		}
		if !slices.Contains(st.HarnessKinds, in.Kind) {
			st.HarnessKinds = append(st.HarnessKinds, in.Kind)
		}
	}
	secrets, err := s.db.ListProjectSecrets(ctx, p.ID)
	if err != nil {
		return st, err
	}
	for _, sec := range secrets {
		st.Secrets = append(st.Secrets, sec.Name)
	}
	for _, svc := range p.Workspace.Services {
		st.Services = append(st.Services, svc.Name)
	}
	return st, nil
}

func (s *Service) view(ctx context.Context, p Project, c Configuration) (ConfigurationView, error) {
	ck, err := s.check(ctx, p, c)
	if err != nil {
		return ConfigurationView{}, err
	}
	v := ConfigurationView{Configuration: c, FlowBuiltin: ck.builtin, SkillsetNames: ck.names, Secrets: ck.secrets, Problem: ck.problem}
	if v.Skillsets == nil {
		v.Skillsets = []string{}
	}
	if v.Secrets == nil {
		v.Secrets = []string{}
	}
	if ck.flow != nil {
		v.OperatesOn = ck.flow.OperatesOn
	}
	return v, nil
}

// normalize trims a configuration and drops its empty values and repeated
// skillsets.
func normalize(c *Configuration) {
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	c.FlowName = strings.TrimSpace(c.FlowName)
	values := map[string]string{}
	for k, v := range c.Params {
		if v = strings.TrimSpace(v); v != "" {
			values[strings.TrimSpace(k)] = v
		}
	}
	c.Params = values
	var sets []string
	for _, id := range c.Skillsets {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(sets, id) {
			sets = append(sets, id)
		}
	}
	c.Skillsets = sets
}

// validate is the save check, refusing what it finds.
func (s *Service) validate(ctx context.Context, p Project, c *Configuration) (configCheck, error) {
	normalize(c)
	if c.Name == "" {
		return configCheck{}, invalidf("configuration needs a name")
	}
	if strings.ContainsAny(c.Description, "\r\n") {
		return configCheck{}, invalidf("configuration %q: the description is one line", c.Name)
	}
	if c.FlowName == "" {
		return configCheck{}, invalidf("configuration %q needs a flow", c.Name)
	}
	ck, err := s.check(ctx, p, *c)
	if err != nil {
		return ck, err
	}
	if ck.problem != "" {
		return ck, invalidf("configuration %q: %s", c.Name, ck.problem)
	}
	// What the flow declares is all that is stored.
	for k := range c.Params {
		if ck.flow.Param(k) == nil {
			return ck, invalidf("configuration %q: parameter %q is not declared by flow %q", c.Name, k, c.FlowName)
		}
	}
	return ck, nil
}

// ListConfigurations lists the project's configurations, by name, each with
// its problem.
func (s *Service) ListConfigurations(ctx context.Context, projectID string) ([]ConfigurationView, error) {
	p, err := s.db.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.ListConfigurations(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]ConfigurationView, 0, len(rows))
	for _, c := range rows {
		v, err := s.view(ctx, p, c)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// configurationOf is the project's configuration id: ErrNotFound when it is
// another project's (ids are global).
func (s *Service) configurationOf(ctx context.Context, projectID, id string) (Configuration, error) {
	c, err := s.db.GetConfiguration(ctx, id)
	if err != nil {
		return c, err
	}
	if c.ProjectID != projectID {
		return Configuration{}, notFound("configuration", id)
	}
	return c, nil
}

// GetConfiguration is the project's configuration id, with its problem.
func (s *Service) GetConfiguration(ctx context.Context, projectID, id string) (ConfigurationView, error) {
	p, err := s.db.GetProject(ctx, projectID)
	if err != nil {
		return ConfigurationView{}, err
	}
	c, err := s.configurationOf(ctx, projectID, id)
	if err != nil {
		return ConfigurationView{}, err
	}
	return s.view(ctx, p, c)
}

// CreateConfiguration saves a new configuration of c.ProjectID, refused
// unless the save check passes.
func (s *Service) CreateConfiguration(ctx context.Context, c Configuration) (ConfigurationView, error) {
	p, err := s.db.GetProject(ctx, c.ProjectID)
	if err != nil {
		return ConfigurationView{}, err
	}
	if _, err := s.validate(ctx, p, &c); err != nil {
		return ConfigurationView{}, err
	}
	c.ID = s.newID()
	c.CreatedAt = s.now().UTC()
	c.UpdatedAt = c.CreatedAt
	if err := s.db.UpsertConfiguration(ctx, c); err != nil {
		return ConfigurationView{}, err
	}
	return s.view(ctx, p, c)
}

// UpdateConfiguration replaces the project's configuration id. Its flow may
// change only to one every automation naming it still fits, and every
// default naming it still fits.
func (s *Service) UpdateConfiguration(ctx context.Context, projectID, id string, upd Configuration) (ConfigurationView, error) {
	p, err := s.db.GetProject(ctx, projectID)
	if err != nil {
		return ConfigurationView{}, err
	}
	cur, err := s.configurationOf(ctx, projectID, id)
	if err != nil {
		return ConfigurationView{}, err
	}
	upd.ID, upd.ProjectID, upd.CreatedAt = cur.ID, cur.ProjectID, cur.CreatedAt
	ck, err := s.validate(ctx, p, &upd)
	if err != nil {
		return ConfigurationView{}, err
	}
	autos, err := s.db.ListAutomations(ctx, projectID)
	if err != nil {
		return ConfigurationView{}, err
	}
	for _, a := range autos {
		if a.ConfigurationID != id {
			continue
		}
		if err := AutomationFits(&a, upd.Name, ck.flow); err != nil {
			return ConfigurationView{}, invalidf("automation %q names this configuration: %v", a.Name, err)
		}
	}
	defs, err := s.db.ListConfigurationDefaults(ctx, projectID)
	if err != nil {
		return ConfigurationView{}, err
	}
	for _, d := range defs {
		if d.ConfigurationID == id && ck.flow.OperatesOn != d.Kind {
			return ConfigurationView{}, invalidf("configuration %q is the default for %s: its flow must start on %s (flow %q starts on %s)",
				upd.Name, describeDefault(d.Kind, d.Type), d.Kind, upd.FlowName, ck.flow.OperatesOn)
		}
	}
	upd.UpdatedAt = s.now().UTC()
	if err := s.db.UpsertConfiguration(ctx, upd); err != nil {
		return ConfigurationView{}, err
	}
	return s.view(ctx, p, upd)
}

// DeleteConfiguration removes the project's configuration id and the
// defaults naming it; refused while an automation names it.
func (s *Service) DeleteConfiguration(ctx context.Context, projectID, id string) error {
	if _, err := s.configurationOf(ctx, projectID, id); err != nil {
		return err
	}
	return s.db.DeleteConfiguration(ctx, id)
}

// RunConfiguration is the project's configuration id as a start reads it,
// with no check: the start checks what it resolves.
func (s *Service) RunConfiguration(ctx context.Context, projectID, id string) (Configuration, error) {
	return s.configurationOf(ctx, projectID, id)
}

// FlowConfigured reports whether a configuration of the project names the
// flow.
func (s *Service) FlowConfigured(ctx context.Context, projectID, flowName string) (bool, error) {
	rows, err := s.db.ListConfigurations(ctx, projectID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(rows, func(c Configuration) bool { return c.FlowName == flowName }), nil
}

// FlowSecrets are the secrets the flow name reads as the project resolves
// it (none when it does not resolve).
func (s *Service) FlowSecrets(ctx context.Context, projectID, flowName string) ([]string, error) {
	src, err := s.ProjectFlowText(ctx, projectID, flowName)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return flowSecrets(src), nil
}

// ConfigurationProblems are the configurations of userID's workshops that
// name the flow and have a problem now: what saving or deleting a flow
// answers with. The save goes through either way.
func (s *Service) ConfigurationProblems(ctx context.Context, userID, flowName string) ([]ConfigurationProblem, error) {
	projects, err := s.db.ListProjects(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []ConfigurationProblem{}
	for _, p := range projects {
		if p.UserID != userID {
			continue
		}
		rows, err := s.db.ListConfigurations(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range rows {
			if c.FlowName != flowName {
				continue
			}
			ck, err := s.check(ctx, p, c)
			if err != nil {
				return nil, err
			}
			if ck.problem != "" {
				out = append(out, ConfigurationProblem{ProjectID: p.ID, ProjectName: p.Name,
					ConfigurationID: c.ID, Name: c.Name, Problem: ck.problem})
			}
		}
	}
	return out, nil
}

// --- defaults -----------------------------------------------------------------

// describeDefault names a default for a person: "tickets of type fix".
func describeDefault(kind, typ string) string {
	noun := strings.ReplaceAll(kind, "_", " ")
	if typ == "" {
		return noun + "s"
	}
	return noun + "s of type " + typ
}

// checkKind: a kind of work item, and a type it has ("" = any).
func checkKind(kind, typ string) error {
	k, ok := items.All().Get(kind)
	if !ok {
		var names []string
		for _, k := range items.All().Kinds() {
			names = append(names, k.Name())
		}
		return invalidf("kind %q is not one of %s", kind, strings.Join(names, ", "))
	}
	if typ != "" && !slices.Contains(k.Types(), typ) {
		if len(k.Types()) == 0 {
			return invalidf("a %s has no types: its default is for any", k.Noun())
		}
		return invalidf("type %q is not one of a %s's: %s", typ, k.Noun(), strings.Join(k.Types(), ", "))
	}
	return nil
}

// ListConfigurationDefaults lists the project's defaults, by kind then
// type, each with its configuration's name and problem.
func (s *Service) ListConfigurationDefaults(ctx context.Context, projectID string) ([]ConfigurationDefaultView, error) {
	p, err := s.db.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	defs, err := s.db.ListConfigurationDefaults(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]ConfigurationDefaultView, 0, len(defs))
	for _, d := range defs {
		c, err := s.db.GetConfiguration(ctx, d.ConfigurationID)
		if err != nil {
			return nil, err
		}
		v, err := s.view(ctx, p, c)
		if err != nil {
			return nil, err
		}
		dv := ConfigurationDefaultView{ConfigurationDefault: d, ConfigurationName: c.Name, Problem: v.Problem}
		if v.OperatesOn != "" && v.OperatesOn != d.Kind {
			dv.Problem = fmt.Sprintf("flow %q starts its runs on %s, not on a %s: this default is skipped",
				c.FlowName, v.OperatesOn, strings.ReplaceAll(d.Kind, "_", " "))
		}
		out = append(out, dv)
	}
	return out, nil
}

// SetConfigurationDefault makes the project's configuration the default for
// (kind, type), refused unless its flow starts on that kind.
func (s *Service) SetConfigurationDefault(ctx context.Context, d ConfigurationDefault) (ConfigurationDefaultView, error) {
	d.Kind, d.Type = strings.TrimSpace(d.Kind), strings.TrimSpace(d.Type)
	if err := checkKind(d.Kind, d.Type); err != nil {
		return ConfigurationDefaultView{}, err
	}
	p, err := s.db.GetProject(ctx, d.ProjectID)
	if err != nil {
		return ConfigurationDefaultView{}, err
	}
	c, err := s.configurationOf(ctx, d.ProjectID, d.ConfigurationID)
	if errors.Is(err, ErrNotFound) {
		return ConfigurationDefaultView{}, invalidf("configuration %s is not one of this workshop's", d.ConfigurationID)
	}
	if err != nil {
		return ConfigurationDefaultView{}, err
	}
	v, err := s.view(ctx, p, c)
	if err != nil {
		return ConfigurationDefaultView{}, err
	}
	if v.OperatesOn != d.Kind {
		on := v.OperatesOn
		if on == "" {
			on = "nothing it can resolve (" + v.Problem + ")"
		}
		return ConfigurationDefaultView{}, invalidf("configuration %q cannot be the default for %s: its flow %q starts its runs on %s",
			c.Name, describeDefault(d.Kind, d.Type), c.FlowName, on)
	}
	if err := s.db.PutConfigurationDefault(ctx, d); err != nil {
		return ConfigurationDefaultView{}, err
	}
	return ConfigurationDefaultView{ConfigurationDefault: d, ConfigurationName: c.Name, Problem: v.Problem}, nil
}

// DeleteConfigurationDefault removes the project's default for (kind, type).
func (s *Service) DeleteConfigurationDefault(ctx context.Context, projectID, kind, typ string) error {
	return s.db.DeleteConfigurationDefault(ctx, projectID, kind, typ)
}

// DefaultConfiguration is the configuration a start on an item of kind,
// of type typ, gets when it names none: the type's default, else the kind's
// for any type. A default whose configuration's flow now starts on another
// kind is skipped; one whose flow is gone or no longer parses is still the
// default, so the start that uses it is refused naming it, rather than
// falling through to another configuration. ok is false when none is left.
func (s *Service) DefaultConfiguration(ctx context.Context, projectID, kind, typ string) (Configuration, bool, error) {
	defs, err := s.db.ListConfigurationDefaults(ctx, projectID)
	if err != nil {
		return Configuration{}, false, err
	}
	byType := map[string]string{}
	for _, d := range defs {
		if d.Kind == kind {
			byType[d.Type] = d.ConfigurationID
		}
	}
	tries := []string{typ}
	if typ != "" {
		tries = append(tries, "")
	}
	for _, t := range tries {
		id, ok := byType[t]
		if !ok {
			continue
		}
		c, err := s.db.GetConfiguration(ctx, id)
		if err != nil {
			return Configuration{}, false, err
		}
		f, err := s.ParsedFlow(ctx, projectID, c.FlowName)
		switch {
		case errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid):
			// Its flow is gone or broken: the start refuses it by name.
		case err != nil:
			return Configuration{}, false, err
		case f.OperatesOn != kind:
			continue
		}
		c.Params = maps.Clone(c.Params)
		return c, true, nil
	}
	return Configuration{}, false, nil
}
