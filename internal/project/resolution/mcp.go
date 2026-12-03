package resolution

import (
	"fmt"

	"apothecary/internal/flow"
)

// MCPAvailable is run creation's live check of what the flow's MCP servers
// need: the browser on when an agent uses it. The secrets they read are the
// stored side's (StoredRefs). A command server's program cannot be checked
// before the workspace exists; a missing one fails its stage.
func (r *Resolution) MCPAvailable(fl *flow.Flow, haveBrowser bool) error {
	if fl.UsesBuiltin(flow.MCPBrowser) {
		if !r.Browser {
			return fmt.Errorf("an agent uses the builtin %q mcp server, and the project's browser is off — turn on the project's browser in Workshop → Settings", flow.MCPBrowser)
		}
		if !haveBrowser {
			return fmt.Errorf("an agent uses the builtin %q mcp server, and this apothecary runs no project browser", flow.MCPBrowser)
		}
	}
	return nil
}
