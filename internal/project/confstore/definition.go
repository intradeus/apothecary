package confstore

import (
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/customdef"
)

// validateDefinition checks the workspace's definition: a known one (the
// default stored as ""), and under custom a document that reads, its error
// naming the key and the line.
func validateDefinition(w *WorkspaceConfig) error {
	def, err := envport.ParseDefinition(w.Definition)
	if err != nil {
		return invalidf("project: workspace.definition: %v", err)
	}
	if def == envport.DefinitionDevcontainer {
		w.Definition = ""
		return nil
	}
	w.Definition = def
	if _, err := customdef.Parse(w.Custom); err != nil {
		return invalidf("project: workspace.custom: %v", err)
	}
	return nil
}
