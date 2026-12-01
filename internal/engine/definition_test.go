package engine

import (
	"context"
	"testing"

	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/runinput"
)

// A run's workspace is provisioned with the workshop's definition, a
// custom one's document with it; a rebuild builds from them too.
func TestTheWorkshopsDefinitionReachesTheSandbox(t *testing.T) {
	h := newHarness(t, mustFlow(t, loopFlowDoc))
	custom := envport.CustomWorkspace{OnSandboxStart: "apt-get install -y jq", OnWorkspaceCreate: "npm ci"}
	h.res.WorkspaceDefinition, h.res.WorkspaceCustom = envport.DefinitionCustom, custom
	id, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "loop", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v := h.view(t, id)
	e := h.envp.Env(envport.EnvID(v.EnvID))
	if e == nil || e.Spec.Definition != envport.DefinitionCustom || e.Spec.Custom != custom {
		t.Fatalf("provisioned %q with %+v", v.EnvID, e)
	}
	spec, err := runEnvSpec(run.View{RunID: id, Branch: "b"}, h.res, nil)
	if err != nil || spec.Definition != envport.DefinitionCustom || spec.Custom != custom {
		t.Errorf("rebuild spec = %+v %v", spec, err)
	}
}
