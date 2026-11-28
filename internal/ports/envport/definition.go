package envport

import "fmt"

// The workspace definitions: how a run's workspace is set up inside its
// sandbox. A workshop picks one.
const (
	// DefinitionDevcontainer is the repository's own devcontainer, built
	// and run on the sandbox's docker daemon. A workshop that names no
	// definition uses it.
	DefinitionDevcontainer = "devcontainer"
	// DefinitionCustom is the workshop's own document (CustomWorkspace):
	// the workspace runs in the sandbox container itself, set up by two
	// scripts.
	DefinitionCustom = "custom"
)

// Definitions lists the definitions, the default first.
func Definitions() []string { return []string{DefinitionDevcontainer, DefinitionCustom} }

// ParseDefinition reads a definition's name; "" is the default.
func ParseDefinition(s string) (string, error) {
	switch s {
	case "", DefinitionDevcontainer:
		return DefinitionDevcontainer, nil
	case DefinitionCustom:
		return DefinitionCustom, nil
	}
	return "", fmt.Errorf("unknown workspace definition %q (known: devcontainer, custom)", s)
}

// DefinitionNeeds is what a definition asks of the sandbox's runtime: a
// devcontainer is built and run on the sandbox's own docker daemon; a
// custom workspace runs its root script in the sandbox itself, so the
// sandbox must be contained from its node.
func DefinitionNeeds(def string) RuntimeCapabilities {
	if def == DefinitionCustom {
		return RuntimeCapabilities{Contained: true}
	}
	return RuntimeCapabilities{NestedContainers: true}
}

// CustomWorkspace is a workshop's custom definition, parsed (the document
// is internal/workspace/customdef's). Each script runs under
// `bash -eo pipefail`; either may be empty.
type CustomWorkspace struct {
	// OnSandboxStart runs as root each time the run's sandbox starts (a new
	// run, a wake, a rebuild), before anything of the agent's: system
	// packages, which go with the sandbox's container.
	OnSandboxStart string `json:"on_sandbox_start,omitempty"`
	// OnWorkspaceCreate runs as the workspace's user, in the checkout, when
	// the run's workspace is made (a new run, a rebuild): toolchains and
	// dependencies, in the home and the checkout, which a stop keeps.
	OnWorkspaceCreate string `json:"on_workspace_create,omitempty"`
}
