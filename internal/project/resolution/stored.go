package resolution

import (
	"fmt"
	"slices"
	"strings"

	"apothecary/internal/flow"
)

// Stored is what a workshop's saved settings say a flow may use, with
// nothing resolved live: its commands, the kinds of its harnesses, the
// names of its secrets and of its services. A configuration's save checks a
// flow against it (confstore), and run creation checks the same through its
// Resolution (Stored), before what only a live resolution can say.
type Stored struct {
	Commands     map[string]string
	HarnessKinds []string
	Secrets      []string
	Services     []string
}

// Stored is the resolution's stored side.
func (r *Resolution) Stored() Stored {
	st := Stored{Commands: r.Commands, HarnessKinds: r.HarnessSet()}
	for name := range r.Secrets {
		st.Secrets = append(st.Secrets, name)
	}
	slices.Sort(st.Secrets)
	for _, s := range r.Services {
		st.Services = append(st.Services, s.Name)
	}
	return st
}

// StoredRefs checks what a flow names against the workshop's stored side:
// every run_ref one of its commands, every harness a stage or the Ask pane
// pins one of its kinds, every secret its MCP servers read one it has, every
// service it uses one it declares.
func StoredRefs(st Stored, fl *flow.Flow) error {
	for _, name := range fl.Services() {
		if !slices.Contains(st.Services, name) {
			declared := "none — declare it in the project's workspace settings"
			if len(st.Services) > 0 {
				declared = strings.Join(st.Services, ", ")
			}
			return fmt.Errorf("service %q is not one of the project's services (%s)", name, declared)
		}
	}
	for _, m := range fl.MCPServers {
		for _, s := range m.Secrets {
			if !slices.Contains(st.Secrets, s) {
				return fmt.Errorf("mcp server %q reads project secret %q, which the project does not have — add it in Workshop → Settings → Secrets", m.Name, s)
			}
		}
	}
	inSet := func(kind string) bool { return slices.Contains(st.HarnessKinds, kind) }
	if fl.Ask != nil && !inSet(fl.Ask.Harness) {
		return fmt.Errorf("ask: harness %q is not in the project's harness set %v", fl.Ask.Harness, st.HarnessKinds)
	}
	for i := range fl.Stages {
		s := &fl.Stages[i]
		if s.Type == flow.StageCommand && s.RunRef != "" {
			if _, ok := st.Commands[s.RunRef]; !ok {
				return fmt.Errorf("stage %q: run_ref %q not found in project.commands", s.ID, s.RunRef)
			}
		}
		if s.Type == flow.StageAgent && s.Harness != "" && !inSet(s.Harness) {
			return fmt.Errorf("stage %q pins harness %q, which is not in the project's harness set %v", s.ID, s.Harness, st.HarnessKinds)
		}
	}
	return nil
}
