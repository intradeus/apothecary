package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
	"apothecary/internal/skills"
)

// fakeSkillLib is the engine's SkillStore for scenarios: sets by id with a
// head version, member skill names and an owner, trees by skill name.
type fakeSkillLib struct {
	sets  map[string]*fakeSet
	trees map[string]skills.Tree
	fail  error
}

type fakeSet struct {
	name   string
	head   int
	skills []string
	owner  string // "" = the harness's workshop owner
}

func (f *fakeSkillLib) ResolveSkillsets(_ context.Context, userID string, refs []skills.Ref) ([]event.SkillsetPin, error) {
	var pins []event.SkillsetPin
	seen := map[string]bool{}
	for _, r := range refs {
		if seen[r.ID] {
			continue // the real store collapses duplicates to the first
		}
		seen[r.ID] = true
		set, ok := f.sets[r.ID]
		if !ok || userID != set.owner {
			return nil, fmt.Errorf("skillset %s: not found", r.ID)
		}
		seq := r.Seq
		if seq == 0 {
			seq = set.head
		}
		pins = append(pins, event.SkillsetPin{ID: r.ID, Name: set.name, Seq: seq, Hash: fmt.Sprintf("hash-%d", seq)})
	}
	return pins, nil
}

func (f *fakeSkillLib) RepinSkillsets(_ context.Context, userID string, pins []event.SkillsetPin) ([]event.SkillsetPin, error) {
	out := make([]event.SkillsetPin, 0, len(pins))
	for _, p := range pins {
		set, ok := f.sets[p.ID]
		switch {
		case !ok:
			return nil, fmt.Errorf("skillset %s: not found", p.ID)
		case set.owner != userID:
			out = append(out, p)
		default:
			out = append(out, event.SkillsetPin{ID: p.ID, Name: set.name, Seq: set.head, Hash: fmt.Sprintf("hash-%d", set.head)})
		}
	}
	return out, nil
}

func (f *fakeSkillLib) SkillTrees(_ context.Context, pins []event.SkillsetPin) ([]skills.Tree, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	seen := map[string]bool{}
	var out []skills.Tree
	for _, p := range pins {
		for _, n := range f.sets[p.ID].skills {
			if !seen[n] {
				seen[n] = true
				out = append(out, f.trees[n])
			}
		}
	}
	return out, nil
}

func newSkillLib() *fakeSkillLib {
	tree := func(name string) skills.Tree {
		return skills.Tree{Name: name, Files: []envport.TreeFile{
			{Path: "SKILL.md", Data: []byte("---\nname: " + name + "\ndescription: d\n---\n")},
			{Path: "scripts/run.sh", Mode: 0o755, Data: []byte("echo")},
		}}
	}
	return &fakeSkillLib{
		sets: map[string]*fakeSet{
			"set1": {name: "One", head: 2, skills: []string{"alpha"}},
			"set2": {name: "Two", head: 1, skills: []string{"alpha", "beta"}},
		},
		trees: map[string]skills.Tree{"alpha": tree("alpha"), "beta": tree("beta")},
	}
}

// installRecorder stands in for Resolution.InstallSkills.
type installRecorder struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *installRecorder) fn(_ context.Context, _ envport.EnvID, names []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string(nil), names...))
	return nil
}

func (r *installRecorder) get() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.calls...)
}

func skillsResetScript() string {
	return "rm -rf '/apothecary/skills' && mkdir -p '/apothecary/skills'"
}

func (h *harness) execScripts() []string {
	var out []string
	for _, c := range h.envp.Execs() {
		out = append(out, c.Cmd.Script)
	}
	return out
}

// A run that pins skillsets gets them written once to the neutral tree,
// with a manifest, and installed into every harness; the pins ride
// run_created and the view.
func TestRunInstallsPinnedSkills(t *testing.T) {
	lib := newSkillLib()
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = lib }, mustFlow(t, loopFlowDoc))
	rec := &installRecorder{}
	h.res.InstallSkills = rec.fn
	ctx := context.Background()

	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject,
		runinput.Input{Skillsets: []skills.Ref{{ID: "set1"}, {ID: "set2", Seq: 1}, {ID: "set1"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v := h.view(t, id)
	if v.State != run.Completed {
		t.Fatalf("state = %s", v.State)
	}
	want := []event.SkillsetPin{{ID: "set1", Name: "One", Seq: 2, Hash: "hash-2"}, {ID: "set2", Name: "Two", Seq: 1, Hash: "hash-1"}}
	if fmt.Sprint(v.Skillsets) != fmt.Sprint(want) {
		t.Errorf("view pins = %+v, want %+v", v.Skillsets, want)
	}
	env := envport.EnvID(v.EnvID)
	md, err := h.envp.ReadFile(ctx, env, "/apothecary/skills/alpha/SKILL.md")
	if err != nil || !strings.Contains(string(md), "name: alpha") {
		t.Errorf("alpha SKILL.md = %q, %v", md, err)
	}
	if _, err := h.envp.ReadFile(ctx, env, "/apothecary/skills/beta/scripts/run.sh"); err != nil {
		t.Errorf("beta script: %v", err)
	}
	manifest, err := h.envp.ReadFile(ctx, env, "/apothecary/skills/manifest.json")
	if err != nil || !strings.Contains(string(manifest), `"set2"`) || !strings.Contains(string(manifest), `"beta"`) {
		t.Errorf("manifest = %s, %v", manifest, err)
	}
	if n := len(h.envp.Trees); n != 2 {
		t.Errorf("trees written = %d, want 2 (alpha once, though two sets list it)", n)
	}
	if got := rec.get(); len(got) != 1 || strings.Join(got[0], ",") != "alpha,beta" {
		t.Errorf("installed = %v, want one call with alpha,beta", got)
	}
	found := false
	for _, s := range h.execScripts() {
		if s == skillsResetScript() {
			found = true
		}
	}
	if !found {
		t.Error("bootstrap must reset /apothecary/skills before writing")
	}
}

// No skillsets: the neutral directory is still reset (a re-bootstrap must
// not keep an older selection), nothing is written or installed.
func TestRunWithoutSkillsResetsOnly(t *testing.T) {
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = newSkillLib() }, mustFlow(t, loopFlowDoc))
	rec := &installRecorder{}
	h.res.InstallSkills = rec.fn
	id := completedWithEnv(t, h)
	if v := h.view(t, id); len(v.Skillsets) != 0 {
		t.Errorf("pins = %+v", v.Skillsets)
	}
	if len(h.envp.Trees) != 0 || len(rec.get()) != 0 {
		t.Errorf("trees=%d installs=%d, want none", len(h.envp.Trees), len(rec.get()))
	}
	found := false
	for _, s := range h.execScripts() {
		if s == skillsResetScript() {
			found = true
		}
	}
	if !found {
		t.Error("the reset exec must run even with no skills")
	}
}

// An unknown (or another user's) skillset refuses the run at preflight; a
// server without a library refuses any request that names one.
func TestRunRefusesUnknownSkillset(t *testing.T) {
	h := newHarness(t, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	_, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject, runinput.Input{Skillsets: []skills.Ref{{ID: "set1"}}})
	if err == nil || !strings.Contains(err.Error(), "skills are not available") {
		t.Errorf("no library: err = %v", err)
	}
	h = newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = newSkillLib() }, mustFlow(t, loopFlowDoc))
	_, err = h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject, runinput.Input{Skillsets: []skills.Ref{{ID: "nope"}}})
	if err == nil || !strings.Contains(err.Error(), "skillset nope") {
		t.Errorf("unknown: err = %v", err)
	}
}

// A rerun carries the original's skillsets re-pinned to their latest; an
// explicit empty list clears them.
func TestRerunRepinsSkillsets(t *testing.T) {
	lib := newSkillLib()
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = lib }, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject, runinput.Input{Skillsets: []skills.Ref{{ID: "set2", Seq: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	lib.sets["set2"].head = 3

	again, err := h.e.Rerun(ctx, id, runinput.Input{})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(again)
	if v := h.view(t, again); len(v.Skillsets) != 1 || v.Skillsets[0].Seq != 3 {
		t.Errorf("rerun pins = %+v, want set2 at v3", v.Skillsets)
	}
	none, err := h.e.Rerun(ctx, again, runinput.Input{Skillsets: []skills.Ref{}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(none)
	if v := h.view(t, none); len(v.Skillsets) != 0 {
		t.Errorf("cleared rerun pins = %+v", v.Skillsets)
	}
}

// On a shared workshop the skillsets are the starter's: a collaborator
// names their own, never the owner's. A rerun re-pins only its starter's
// sets to their latest; anyone else's install at the version the original
// did, whoever reruns it.
func TestSkillsetsAreTheStarters(t *testing.T) {
	lib := newSkillLib()
	lib.sets["collabs"] = &fakeSet{name: "Collab's", head: 1, skills: []string{"beta"}, owner: "collab"}
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = lib }, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	start := func(in runinput.Input) string {
		t.Helper()
		id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject, in)
		if err != nil {
			t.Fatal(err)
		}
		h.e.Wait(id)
		return id
	}
	rerun := func(id string, in runinput.Input) []event.SkillsetPin {
		t.Helper()
		again, err := h.e.Rerun(ctx, id, in)
		if err != nil {
			t.Fatal(err)
		}
		h.e.Wait(again)
		return h.view(t, again).Skillsets
	}
	pinned := func(pins []event.SkillsetPin, id string, seq int) bool {
		return len(pins) == 1 && pins[0].ID == id && pins[0].Seq == seq
	}

	if _, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject,
		runinput.Input{Starter: "collab", Skillsets: []skills.Ref{{ID: "set1"}}}); err == nil || !strings.Contains(err.Error(), "skillset set1") {
		t.Errorf("a collaborator naming the owner's set: err = %v", err)
	}
	collabs := start(runinput.Input{Starter: "collab", Skillsets: []skills.Ref{{ID: "collabs"}}})
	if pins := h.view(t, collabs).Skillsets; !pinned(pins, "collabs", 1) {
		t.Errorf("collaborator's run pins = %+v, want their set at v1", pins)
	}
	owners := start(runinput.Input{Skillsets: []skills.Ref{{ID: "set1", Seq: 1}}})
	lib.sets["set1"].head, lib.sets["collabs"].head = 3, 2

	if pins := rerun(owners, runinput.Input{Starter: "collab"}); !pinned(pins, "set1", 1) {
		t.Errorf("collaborator's rerun of the owner's run = %+v, want set1 still at v1", pins)
	}
	if pins := rerun(collabs, runinput.Input{Starter: "collab"}); !pinned(pins, "collabs", 2) {
		t.Errorf("collaborator's rerun of their run = %+v, want their set at v2", pins)
	}
	if pins := rerun(collabs, runinput.Input{}); !pinned(pins, "collabs", 1) {
		t.Errorf("owner's rerun of the collaborator's run = %+v, want their set still at v1", pins)
	}
	if pins := rerun(owners, runinput.Input{}); !pinned(pins, "set1", 3) {
		t.Errorf("owner's rerun = %+v, want set1 at v3", pins)
	}
}

// A collaborator's rerun that edits the original's list keeps the owner's
// sets it still names at the version the original installed, beside their
// own; a version of them, or another set of the owner's, the original did
// not hold stays "not found".
func TestRerunEditingTheOwnersSkillsets(t *testing.T) {
	lib := newSkillLib()
	lib.sets["collabs"] = &fakeSet{name: "Collab's", head: 2, skills: []string{"beta"}, owner: "collab"}
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = lib }, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	rerun := func(id string, refs ...skills.Ref) []event.SkillsetPin {
		t.Helper()
		again, err := h.e.Rerun(ctx, id, runinput.Input{Starter: "collab", Skillsets: refs})
		if err != nil {
			t.Fatal(err)
		}
		h.e.Wait(again)
		return h.view(t, again).Skillsets
	}
	owners, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject,
		runinput.Input{Skillsets: []skills.Ref{{ID: "set1", Seq: 1}, {ID: "set2"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(owners)
	lib.sets["set1"].head, lib.sets["set2"].head = 3, 4

	// Unticks set2, adds their own.
	if pins := rerun(owners, skills.Ref{ID: "set1"}, skills.Ref{ID: "collabs"}); len(pins) != 2 ||
		pins[0].ID != "set1" || pins[0].Seq != 1 || pins[1].ID != "collabs" || pins[1].Seq != 2 {
		t.Errorf("edited rerun = %+v, want set1 still at v1, then collabs at v2", pins)
	}
	// Unticks set1 only.
	if pins := rerun(owners, skills.Ref{ID: "set2"}); len(pins) != 1 || pins[0].ID != "set2" || pins[0].Seq != 1 {
		t.Errorf("rerun unticking set1 = %+v, want set2 still at v1", pins)
	}
	lib.sets["other"] = &fakeSet{name: "Other", head: 1, skills: []string{"alpha"}}
	for _, ref := range []skills.Ref{{ID: "set1", Seq: 3}, {ID: "other"}} {
		if _, err := h.e.Rerun(ctx, owners, runinput.Input{Starter: "collab", Skillsets: []skills.Ref{ref}}); err == nil || !strings.Contains(err.Error(), "skillset "+ref.ID) {
			t.Errorf("a rerun naming the owner's %+v: err = %v", ref, err)
		}
	}
}

// On a configuration start the skillsets are the configuration's — the
// workshop owner's, at their latest — unless the start names its own list:
// then each is the starter's own (at any version) or one the configuration
// lists (at its latest only), in the order named. An empty list is none.
func TestConfigurationSkillsetsAreTheOwnersAtLatest(t *testing.T) {
	lib := newSkillLib()
	lib.sets["collabs"] = &fakeSet{name: "Collab's", head: 2, skills: []string{"beta"}, owner: "collab"}
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = lib }, mustFlow(t, loopFlowDoc))
	h.confs.set(Configuration{ID: "cfg-sk", Name: "skilled", FlowName: "loop", Skillsets: []string{"set1"}})
	ctx := context.Background()
	start := func(refs []skills.Ref) (run.View, error) {
		id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "", testProject,
			runinput.Input{Starter: "collab", Configuration: "cfg-sk", Skillsets: refs})
		if err != nil {
			return run.View{}, err
		}
		h.e.Wait(id)
		return h.view(t, id), nil
	}
	pins := func(v run.View) string {
		var out []string
		for _, p := range v.Skillsets {
			out = append(out, fmt.Sprintf("%s@%d", p.ID, p.Seq))
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		name       string
		refs       []skills.Ref
		want       string
		customized bool
	}{
		{"absent: the configuration's, the owner's latest", nil, "set1@2", false},
		{"empty: none", []skills.Ref{}, "", true},
		{"one it lists, at its latest", []skills.Ref{{ID: "set1"}}, "set1@2", true},
		{"the starter's own at a version, in the order named", []skills.Ref{{ID: "collabs", Seq: 1}, {ID: "set1"}}, "collabs@1,set1@2", true},
	} {
		v, err := start(c.refs)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := pins(v); got != c.want || v.Configuration == nil || v.Configuration.Customized != c.customized {
			t.Errorf("%s: pins %q (want %q), configuration %+v", c.name, got, c.want, v.Configuration)
		}
	}
	for _, c := range []struct {
		name string
		refs []skills.Ref
		want string
	}{
		{"a version of one it lists", []skills.Ref{{ID: "set1", Seq: 1}}, "skillset set1"},
		{"the owner's, not listed", []skills.Ref{{ID: "set2"}}, "skillset set2"},
	} {
		if _, err := start(c.refs); err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "not found") {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

// A rebuild lays the pinned skills down again in the fresh container.
func TestRebuildReinstallsSkills(t *testing.T) {
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = newSkillLib() }, mustFlow(t, loopFlowDoc))
	rec := &installRecorder{}
	h.res.InstallSkills = rec.fn
	ctx := context.Background()
	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject, runinput.Input{Skillsets: []skills.Ref{{ID: "set1"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	h.res.Envp = &rebuilderEnvp{EnvProvisioner: h.envp}
	if err := h.e.RebuildEnv(ctx, id, false); err != nil {
		t.Fatalf("RebuildEnv: %v", err)
	}
	if got := rec.get(); len(got) != 2 || strings.Join(got[1], ",") != "alpha" {
		t.Errorf("installs = %v, want a second call after rebuild", got)
	}
	if len(h.envp.Trees) != 2 {
		t.Errorf("trees = %d, want the tree written twice", len(h.envp.Trees))
	}
}

// Skill bytes that cannot be assembled fail the workspace like any other
// bootstrap failure.
func TestSkillTreeFailureFailsEnv(t *testing.T) {
	lib := newSkillLib()
	lib.fail = errors.New("content is no longer stored")
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Skills = lib }, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "t"}, "loop", testProject, runinput.Input{Skillsets: []skills.Ref{{ID: "set1"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v := h.view(t, id)
	if v.State == run.Completed || !v.State.Terminal() {
		t.Errorf("state = %s, want a failed run", v.State)
	}
	if !hasEvent(h.events(t, id), event.TypeEnvFailed) {
		t.Error("want env_failed on the log")
	}
}
