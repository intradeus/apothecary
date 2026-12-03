package confstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"apothecary/internal/flow/builtin"
)

// Two people, one name, two documents: a flow is in its owner's library, and
// each of the owner's workshops runs the owner's document of the name.
func TestFlowsAreOwnedPerPerson(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	a := seedOwnedProject(t, svc, "o1", "a")
	a2 := seedOwnedProject(t, svc, "o1", "a2")
	b := seedOwnedProject(t, svc, "o2", "b")

	const shape = `name: verify
version: 5
parameters: { harness: opencode, model: fake/model }
main:
  - { id: check, type: command, run: %q }
`
	if _, err := svc.SaveFlow(ctx, "o1", "verify", fmt.Sprintf(shape, "make verify"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveFlow(ctx, "o2", "verify", fmt.Sprintf(shape, "npm test"), nil); err != nil {
		t.Fatal(err)
	}

	rowA, err := svc.GetFlow(ctx, "o1", "verify")
	if err != nil || !strings.Contains(rowA.YAML, "make verify") || rowA.UserID != "o1" {
		t.Fatalf("o1's verify = %+v, %v", rowA, err)
	}
	rowB, err := svc.GetFlow(ctx, "o2", "verify")
	if err != nil || !strings.Contains(rowB.YAML, "npm test") {
		t.Fatalf("o2's verify = %q, %v", rowB.YAML, err)
	}
	if rowA.Hash == rowB.Hash {
		t.Error("two different documents must not share a hash")
	}
	// Every workshop of a person runs that person's document.
	for _, p := range []Project{a, a2} {
		if src, err := svc.ProjectFlowText(ctx, p.ID, "verify"); err != nil || !strings.Contains(src, "make verify") {
			t.Errorf("workshop %s runs %q, %v", p.Name, src, err)
		}
	}
	if f, err := svc.ParsedFlow(ctx, b.ID, "verify"); err != nil || f.Hash != rowB.Hash {
		t.Errorf("o2's workshop parses %v, %v", f, err)
	}

	// Each person's listing is their own...
	listA, err := svc.ListFlows(ctx, "o1")
	if err != nil || len(listA) != 1 || listA[0].Name != "verify" {
		t.Fatalf("o1's library = %+v, %v", listA, err)
	}
	// ...and the overview is everyone's.
	if all, err := svc.ListFlows(ctx, ""); err != nil || len(all) != 2 {
		t.Errorf("overview = %+v, %v", all, err)
	}

	// Deleting one person's flow leaves the other's alone.
	if err := svc.DeleteFlow(ctx, "o1", "verify"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetFlow(ctx, "o2", "verify"); err != nil {
		t.Errorf("deleting o1's flow took o2's: %v", err)
	}
	if _, err := svc.ProjectFlowText(ctx, a.ID, "verify"); !errors.Is(err, ErrNotFound) {
		t.Errorf("o1's workshop after the delete = %v, want not found", err)
	}
}

// A copy is a new document of the library with its own history: editing it
// never reaches back. A built-in copies the same way, which is how one is
// adopted for editing.
func TestCopyFlowWithinALibrary(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	p := seedProject(t, svc)
	me := p.UserID

	copied, err := svc.CopyFlow(ctx, me, "v1", "v2")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := svc.GetFlow(ctx, me, "v1")
	if copied.Name != "v2" || !strings.HasPrefix(copied.YAML, "name: v2") || copied.UserID != me {
		t.Fatalf("copy = %+v, want the document renamed to v2 in the same library", copied)
	}
	// Copying onto a name the library has is refused rather than replacing
	// that flow, its own name included.
	if _, err := svc.CopyFlow(ctx, me, "v1", "v2"); !errors.Is(err, ErrConflict) {
		t.Errorf("copy onto an existing name = %v, want ErrConflict", err)
	}
	if _, err := svc.CopyFlow(ctx, me, "v1", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("copy onto itself = %v, want ErrConflict", err)
	}
	// Editing the copy leaves the original alone.
	edited := strings.Replace(copied.YAML, "build the thing", "build it differently", 1)
	if _, err := svc.SaveFlow(ctx, me, "v2", edited, nil); err != nil {
		t.Fatal(err)
	}
	if again, _ := svc.GetFlow(ctx, me, "v1"); again.Hash != src.Hash {
		t.Error("editing the copy changed the original")
	}

	// A built-in nobody saved is not in the library; copying it under its
	// own name adopts it, and the copy is the built-in's document.
	if _, err := svc.GetFlow(ctx, me, "builder"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unadopted built-in = %v, want ErrNotFound (the engine layers it in)", err)
	}
	adopted, err := svc.CopyFlow(ctx, me, "builder", "")
	if err != nil {
		t.Fatal(err)
	}
	tmpl, _ := builtin.FlowYAML("builder")
	if adopted.Name != "builder" || adopted.YAML != tmpl {
		t.Errorf("adopted = %+v, want the built-in's document", adopted)
	}
	if renamed, err := svc.CopyFlow(ctx, me, "workspace-only", "ws"); err != nil || !strings.Contains(renamed.YAML, "name: ws") {
		t.Errorf("a built-in under a new name = %+v, %v", renamed, err)
	}
	// Someone else's library is untouched by any of it.
	if got, err := svc.ListFlows(ctx, "someone-else"); err != nil || len(got) != 0 {
		t.Errorf("another library = %+v, %v", got, err)
	}
	if _, err := svc.CopyFlow(ctx, me, "no-such-flow", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown source = %v, want ErrNotFound", err)
	}
}

// The library's routes sit beside /api/flows/{name}: those names are not a
// flow's.
func TestReservedFlowNames(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	for _, name := range ReservedFlowNames {
		doc := strings.Replace(testFlowDoc, "name: v1", "name: "+name, 1)
		if _, err := svc.SaveFlow(ctx, "o1", name, doc, nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("save %s = %v, want refused as reserved", name, err)
		}
	}
	if _, err := svc.CopyFlow(ctx, "o1", "builder", "schema"); !errors.Is(err, ErrInvalid) {
		t.Errorf("copy onto a reserved name = %v", err)
	}
}

// Saving under a built-in's name shadows the built-in in every workshop of
// that person, and deleting it is the reset: the configurations naming it
// run on the built-in again.
func TestASavedFlowShadowsTheBuiltin(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	p := seedOwnedProject(t, svc, "o1", "a")
	c, err := svc.CreateConfiguration(ctx, Configuration{ProjectID: p.ID, Name: "ws", FlowName: "workspace-only"})
	if err != nil {
		t.Fatal(err)
	}
	if !c.FlowBuiltin {
		t.Errorf("configuration on a built-in = %+v", c)
	}
	src, _ := builtin.FlowYAML("workspace-only")
	mine := strings.Replace(src, "the workspace is yours until you press Done", "mine", 1)
	if _, err := svc.SaveFlow(ctx, "o1", "workspace-only", mine, nil); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetConfiguration(ctx, p.ID, c.ID)
	if err != nil || got.FlowBuiltin {
		t.Errorf("configuration over the saved flow = %+v, %v", got, err)
	}
	if text, _ := svc.ProjectFlowText(ctx, p.ID, "workspace-only"); text != mine {
		t.Error("the workshop runs the built-in under its owner's flow of the name")
	}
	// The configuration does not hold the delete: a built-in is underneath.
	if err := svc.DeleteFlow(ctx, "o1", "workspace-only"); err != nil {
		t.Fatalf("reset = %v", err)
	}
	if got, err := svc.GetConfiguration(ctx, p.ID, c.ID); err != nil || !got.FlowBuiltin || got.Problem != "" {
		t.Errorf("configuration after the reset = %+v, %v", got, err)
	}
}

// seedOwnedProject is a workshop of owner on integrations of its own (the
// names would collide on (port, name) otherwise), with the opencode harness
// the test flows pin.
func seedOwnedProject(t *testing.T, svc *Service, owner, name string) Project {
	t.Helper()
	ctx := context.Background()
	mk := func(port, kind string) string {
		in, err := svc.CreateIntegration(ctx, Integration{UserID: owner, Port: port, Kind: kind, Name: name + "-" + port})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	p, err := svc.CreateProject(ctx, Project{
		UserID: owner, Name: name, RepoAccountID: mk(PortRepository, "gitlab"), ProvisionerID: mk(PortProvisioner, "devcontainer"),
		HarnessIDs: []string{mk(PortHarness, "opencode")},
		Repo:       RepoConfig{URL: "https://gitlab.com/g/" + name + ".git"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
