package engine

import (
	"context"
	"strings"
	"sync"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// roDoc: one read_only reviewer, then a command.
const roDoc = `name: ro
version: 5
parameters: { harness: fake, model: fake/model }
main:
  - { id: review, type: agent, harness: $harness, model: $model, agent: AGENT, output: { verdict: { to: artifacts/verdict.json, type: verdict } } }
  - { id: after, type: command, run: "true", on_success: done }
`

// treeWorld answers the workspace's git: write-tree prints tree (""
// fails it), diff-tree prints diff; scripts are every git script asked.
type treeWorld struct {
	mu      sync.Mutex
	tree    string
	diff    string
	scripts []string
}

func (w *treeWorld) set(tree string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tree = tree
}

func (w *treeWorld) git() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.scripts...)
}

// roRun runs roDoc with agent as its reviewer over w; act is the agent's
// turn before it approves.
func roRun(t *testing.T, agent string, w *treeWorld, act func(ctx context.Context, h *harness, runID string) error) (*harness, string) {
	t.Helper()
	h := newHarness(t, mustFlowWith(t, strings.Replace(roDoc, "AGENT", agent, 1), lookerSpecs()))
	h.envp.ExecFunc = func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		switch {
		case strings.Contains(cmd.Script, "git write-tree"):
			w.scripts = append(w.scripts, "write-tree")
			if w.tree == "" {
				return envport.ExecResult{ExitCode: 128, Output: "fatal: not a git repository"}, nil
			}
			return envport.ExecResult{Output: w.tree + "\n"}, nil
		case strings.Contains(cmd.Script, "git diff-tree"):
			w.scripts = append(w.scripts, cmd.Script)
			return envport.ExecResult{Output: w.diff}, nil
		}
		return envport.ExecResult{}, nil
	}
	runIDCh := make(chan string, 1)
	h.runner.RunFunc = func(ctx context.Context, c fake.RunCall) (agentport.AgentResult, error) {
		id := <-runIDCh
		if act != nil {
			if err := act(ctx, h, id); err != nil {
				return agentport.AgentResult{}, err
			}
		}
		h.writeFile(t, c.Env, "artifacts/verdict.json", `{"verdict":"APPROVE","comments":[]}`)
		return agentport.AgentResult{Session: "s", TurnsUsed: 1}, nil
	}
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "ro", testProject)
	if err != nil {
		t.Fatal(err)
	}
	runIDCh <- runID
	return h, runID
}

// firstOf is the position of the first event of type ty, -1 for none.
func firstOf(evs []event.Event, ty event.Type) int {
	for i, e := range evs {
		if e.Type == ty {
			return i
		}
	}
	return -1
}

// The working copy moved while a read_only reviewer ran: the engine records
// the paths, against the tree its attempt started on, before the attempt
// completes — and the journal says so.
func TestAReadOnlyStagesTreeChangeIsRecorded(t *testing.T) {
	w := &treeWorld{tree: treeParked, diff: "a.go\ninternal/b.go\n"}
	h, runID := roRun(t, "looker", w, func(context.Context, *harness, string) error {
		w.set(treeFixed)
		return nil
	})
	h.e.Wait(runID)
	evs := h.events(t, runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s, events %v", v.State, eventTypes(evs))
	}
	started, _ := findPayload[*event.StageStarted](evs)
	if started == nil || started.Trees["repo"] != treeParked {
		t.Fatalf("stage_started = %+v", started)
	}
	changed, _ := findPayload[*event.WorkingTreeChanged](evs)
	if changed == nil || changed.StageID != "review" || changed.Attempt != 1 || changed.When != event.WhenEnd ||
		changed.Trees["repo"] != treeFixed || len(changed.Checkouts) != 1 ||
		strings.Join(changed.Checkouts[0].Paths, ",") != "a.go,internal/b.go" {
		t.Fatalf("working_tree_changed = %+v", changed)
	}
	if countType(evs, event.TypeWorkingTreeChanged) != 1 || firstOf(evs, event.TypeWorkingTreeChanged) > firstOf(evs, event.TypeStageCompleted) {
		t.Errorf("events = %v, want one working_tree_changed before stage_completed", eventTypes(evs))
	}
	git := w.git()
	if want := "git diff-tree -r --no-renames --name-only " + treeParked + " " + treeFixed; git[len(git)-1] != want {
		t.Errorf("diff = %q", git[len(git)-1])
	}
	j := buildJournal(evs, nil, nil)
	if got := attemptOutcome(j.byAttempt["review#1"]); !strings.Contains(got, "the working tree changed under it") {
		t.Errorf("history = %q", got)
	}
	if got := attemptRecord(j, j.byAttempt["review#1"]); !strings.Contains(got,
		"The working tree changed under it (as it ended, seen by the engine): repo: a.go, internal/b.go\n") {
		t.Errorf("record:\n%s", got)
	}
}

// A read_only agent asking after its tree moved: the engine's record
// precedes the question; the end, finding the same tree, adds nothing.
func TestAReadOnlyStagesTreeChangeIsRecordedBeforeItsQuestion(t *testing.T) {
	w := &treeWorld{tree: treeParked, diff: "a.go\n"}
	asked := make(chan *Ping, 1)
	h, runID := roRun(t, "looker", w, func(ctx context.Context, h *harness, id string) error {
		w.set(treeFixed)
		p, err := h.e.RaisePingKeyed(id, "k1", "blocker", "HEAD or the working tree?", "", nil, nil)
		if err != nil {
			return err
		}
		asked <- p
		if _, ok := p.Await(ctx); !ok {
			return ctx.Err()
		}
		return nil
	})
	p := <-asked
	if err := h.e.AnswerPing(p.ID, textAnswer("HEAD")); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	evs := h.events(t, runID)
	changed, _ := findPayload[*event.WorkingTreeChanged](evs)
	if changed == nil || changed.When != event.WhenQuestion || strings.Join(changed.Checkouts[0].Paths, ",") != "a.go" {
		t.Fatalf("working_tree_changed = %+v", changed)
	}
	if countType(evs, event.TypeWorkingTreeChanged) != 1 || firstOf(evs, event.TypeWorkingTreeChanged) > firstOf(evs, event.TypePingRaised) {
		t.Errorf("events = %v, want one working_tree_changed, before ping_raised", eventTypes(evs))
	}
	j := buildJournal(evs, nil, nil)
	if got := attemptRecord(j, j.byAttempt["review#1"]); !strings.Contains(got, "(as its agent asked a question, seen by the engine): repo: a.go") {
		t.Errorf("record:\n%s", got)
	}
}

// A stage whose agent may write takes no baseline: no git is asked of it.
func TestAWritingStageTakesNoTreeBaseline(t *testing.T) {
	w := &treeWorld{tree: treeParked}
	h, runID := roRun(t, "reviewer", w, func(context.Context, *harness, string) error {
		w.set(treeFixed)
		return nil
	})
	h.e.Wait(runID)
	evs := h.events(t, runID)
	if started, _ := findPayload[*event.StageStarted](evs); started == nil || started.Trees != nil {
		t.Errorf("stage_started = %+v", started)
	}
	if n := countType(evs, event.TypeWorkingTreeChanged); n != 0 || len(w.git()) != 0 {
		t.Errorf("%d working_tree_changed, git %v", n, w.git())
	}
}

// A tree that cannot be read at the end is said so, and the stage goes on.
func TestAReadOnlyStagesUnreadableTreeIsSaidSo(t *testing.T) {
	w := &treeWorld{tree: treeParked}
	h, runID := roRun(t, "looker", w, func(context.Context, *harness, string) error {
		w.set("")
		return nil
	})
	h.e.Wait(runID)
	evs := h.events(t, runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s", v.State)
	}
	changed, _ := findPayload[*event.WorkingTreeChanged](evs)
	if changed == nil || len(changed.Checkouts) != 1 || changed.Checkouts[0].Unknown != readOnlyTreeWhy.noAfter || len(changed.Trees) != 0 {
		t.Fatalf("working_tree_changed = %+v", changed)
	}
}
