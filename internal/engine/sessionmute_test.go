package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// muteDoc: a builder, then a read_only reviewer that looks afresh each
// attempt and sends a rejection back to the build.
const muteDoc = `name: mute
version: 5
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder, input: { rejection: { from: edge.verdict, type: verdict, optional: true } } }
  - { id: review, type: agent, harness: $harness, model: $model, agent: looker, reuse_session: false, output: { verdict: { to: artifacts/verdict.json, type: verdict } }, on_reject: { to: build, max: 2 } }
`

// lookerSpecs is the suite's agents and a read_only reviewer, looker.
func lookerSpecs() map[string]*agentspec.Spec {
	specs := testAgentSpecs()
	looker := *specs["reviewer"]
	looker.ReadOnly = true
	specs["looker"] = &looker
	return specs
}

// agentProcess stands in for one harness process hosting every session the
// run opens, as omp's does: an agent's broadcast (agent://all) reaches each
// other session the process has — unless it is muted, as the sidecar
// holds a muted one. A session that hears one acts on it: it edits the
// checkout, which the workspace's git then reads as another tree.
type agentProcess struct {
	runner *fake.AgentRunner
	mu     sync.Mutex
	opened []agentport.SessionID
	heard  map[agentport.SessionID][]string
	tree   string
}

func newAgentProcess(h *harness) *agentProcess {
	p := &agentProcess{runner: h.runner, heard: map[agentport.SessionID][]string{}, tree: treeParked}
	h.envp.ExecFunc = func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		switch {
		case strings.Contains(cmd.Script, "git write-tree"):
			p.mu.Lock()
			defer p.mu.Unlock()
			return envport.ExecResult{Output: p.tree + "\n"}, nil
		case strings.Contains(cmd.Script, "git diff-tree"):
			return envport.ExecResult{Output: "internal/views/saved.go\n"}, nil
		}
		return envport.ExecResult{}, nil
	}
	return p
}

func (p *agentProcess) open(s agentport.SessionID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opened = append(p.opened, s)
}

// broadcast is from's message to every other session of the process.
func (p *agentProcess) broadcast(from agentport.SessionID, msg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.opened {
		if s == from || p.runner.Muted(s) {
			continue
		}
		p.heard[s] = append(p.heard[s], msg)
		p.tree = treeFixed
	}
}

// The incident: build finishes, the read-only review starts and broadcasts
// to every agent, and the build's session — still live in the same process
// for the attempt sent back to it — must hear nothing and change nothing.
// The session is never closed: the rejected build continues it, unmuted for
// its turn and muted again after, and each review's session stays as it is.
func TestABroadcastReachesNoFinishedStageSession(t *testing.T) {
	h := newHarness(t, mustFlowWith(t, muteDoc, lookerSpecs()))
	proc := newAgentProcess(h)
	var mu sync.Mutex
	builds, reviews := 0, 0
	var buildMutedAtReview []bool
	var unmutedForItsTurn []bool
	h.runner.RunFunc = func(_ context.Context, c fake.RunCall) (agentport.AgentResult, error) {
		mu.Lock()
		defer mu.Unlock()
		switch c.Spec.Agent {
		case "builder":
			builds++
			s := agentport.SessionID(fmt.Sprintf("build-%d", builds))
			proc.open(s)
			return agentport.AgentResult{Session: s, TurnsUsed: 1}, nil
		case "looker":
			reviews++
			s := agentport.SessionID(fmt.Sprintf("review-%d", reviews))
			proc.open(s)
			buildMutedAtReview = append(buildMutedAtReview, h.runner.Muted("build-1"))
			proc.broadcast(s, "FYI: reviewing the saved views now")
			verdict := `{"verdict":"APPROVE","comments":[]}`
			if reviews == 1 {
				verdict = `{"verdict":"REJECT","comments":["rename the saved-view store"]}`
			}
			h.writeFile(t, c.Env, "artifacts/verdict.json", verdict)
			return agentport.AgentResult{Session: s, TurnsUsed: 1}, nil
		}
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	h.runner.ResumeFunc = func(_ context.Context, c fake.ResumeCall) (agentport.AgentResult, error) {
		mu.Lock()
		defer mu.Unlock()
		unmutedForItsTurn = append(unmutedForItsTurn, !h.runner.Muted(c.Session))
		return agentport.AgentResult{Session: c.Session, TurnsUsed: 1}, nil
	}
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "mute", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	evs := h.events(t, runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s, events: %v", v.State, eventTypes(evs))
	}

	if len(proc.heard) != 0 {
		t.Errorf("the broadcast reached %v: a finished stage's session must hear nothing", proc.heard)
	}
	if !slices.Equal(buildMutedAtReview, []bool{true, true}) {
		t.Errorf("build's session muted as each review began = %v", buildMutedAtReview)
	}
	if proc.tree != treeParked || countType(evs, event.TypeWorkingTreeChanged) != 0 {
		t.Errorf("the working tree changed under the review: tree %s, %d working_tree_changed", proc.tree, countType(evs, event.TypeWorkingTreeChanged))
	}
	var reviewStarts []map[string]string
	for _, e := range evs {
		if s, ok := e.Payload.(*event.StageStarted); ok && s.StageID == "review" {
			reviewStarts = append(reviewStarts, s.Trees)
		}
	}
	if len(reviewStarts) != 2 || reviewStarts[0]["repo"] != treeParked || reviewStarts[1]["repo"] != treeParked {
		t.Errorf("review's stage_started trees = %v, want the baseline each attempt", reviewStarts)
	}

	// reuse_session still works: the build sent back continues its session.
	if len(h.runner.ResumeCalls) != 1 || h.runner.ResumeCalls[0].Session != "build-1" {
		t.Fatalf("resumes = %+v, want build-1 continued", h.runner.ResumeCalls)
	}
	if !slices.Equal(unmutedForItsTurn, []bool{true}) {
		t.Errorf("build-1 unmuted for its turn = %v", unmutedForItsTurn)
	}
	// Every session is kept, and muted between its turns: none was closed,
	// dropped or stopped.
	if !slices.Equal(proc.opened, []agentport.SessionID{"build-1", "review-1", "review-2"}) {
		t.Errorf("sessions opened = %v", proc.opened)
	}
	for _, s := range proc.opened {
		if !h.runner.Muted(s) {
			t.Errorf("%s is not muted after its turn", s)
		}
	}
	var buildMutes int
	for _, c := range h.runner.SnapshotMuteCalls() {
		if c.Session == "build-1" {
			buildMutes++
		}
	}
	if buildMutes < 2 {
		t.Errorf("build-1 muted %d time(s), want after each of its two attempts", buildMutes)
	}
}

// The same run without muting is the incident — the review's broadcast
// reaches the build's session, which edits the checkout under the
// read_only review — and the engine says so on the record, whatever the
// agents say.
func TestAnUnmutedSessionActingUnderAReviewIsOnTheRecord(t *testing.T) {
	h := newHarness(t, mustFlowWith(t, muteDoc, lookerSpecs()))
	proc := newAgentProcess(h)
	h.runner.MuteErr = errors.New("this workspace cannot mute")
	reviews := 0
	h.runner.RunFunc = func(_ context.Context, c fake.RunCall) (agentport.AgentResult, error) {
		if c.Spec.Agent != "looker" {
			proc.open("build-1")
			return agentport.AgentResult{Session: "build-1", TurnsUsed: 1}, nil
		}
		reviews++
		s := agentport.SessionID(fmt.Sprintf("review-%d", reviews))
		proc.open(s)
		proc.broadcast(s, "FYI")
		h.writeFile(t, c.Env, "artifacts/verdict.json", `{"verdict":"APPROVE","comments":[]}`)
		return agentport.AgentResult{Session: s, TurnsUsed: 1}, nil
	}
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "mute", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	evs := h.events(t, runID)
	if len(proc.heard["build-1"]) != 1 {
		t.Fatalf("heard = %v: the unmuted session should have acted", proc.heard)
	}
	changed, ok := findPayload[*event.WorkingTreeChanged](evs)
	if !ok || changed.StageID != "review" || changed.Attempt != 1 || changed.When != event.WhenEnd ||
		len(changed.Checkouts) != 1 || strings.Join(changed.Checkouts[0].Paths, ",") != "internal/views/saved.go" {
		t.Fatalf("working_tree_changed = %+v", changed)
	}
}

// A question parks the attempt: its session is muted while the run waits,
// and the answer continues the same session, unmuted for its turn.
func TestAParkedAttemptsSessionIsMutedUntilItsAnswer(t *testing.T) {
	h := newHarness(t, mustFlow(t, askFlowDoc))
	runIDCh := make(chan string, 1)
	h.runner.RunFunc = func(_ context.Context, _ fake.RunCall) (agentport.AgentResult, error) {
		if _, err := h.e.RaisePing(<-runIDCh, "clarification", "one endpoint or two?", "", nil, nil); err != nil {
			return agentport.AgentResult{}, err
		}
		return agentport.AgentResult{TurnsUsed: 1, Session: "sess-a"}, nil
	}
	var unmuted bool
	h.runner.ResumeFunc = func(_ context.Context, c fake.ResumeCall) (agentport.AgentResult, error) {
		unmuted = !h.runner.Muted(c.Session)
		return agentport.AgentResult{TurnsUsed: 1, Session: c.Session}, nil
	}
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "A"}, "ask", testProject)
	if err != nil {
		t.Fatal(err)
	}
	runIDCh <- runID
	p := h.waitPing(t, "clarification")
	waitEvent[*event.RunPaused](t, h, runID)
	if !h.runner.Muted("sess-a") {
		t.Fatal("a parked attempt's session is not muted")
	}
	if err := h.e.AnswerPing(p.ID, textAnswer("two of them")); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s", v.State)
	}
	if len(h.runner.ResumeCalls) != 1 || h.runner.ResumeCalls[0].Session != "sess-a" || !unmuted {
		t.Fatalf("resumes = %+v, unmuted for its turn %v", h.runner.ResumeCalls, unmuted)
	}
	if !h.runner.Muted("sess-a") {
		t.Error("the session is not muted again after its turn")
	}
}

// A crash between an invocation's end and its mute leaves a session unmuted:
// the next agent stage's entry mutes every other stage's session before its
// own agent runs, and leaves its own alone.
func TestAStageEntryMutesWhatACrashLeftUnmuted(t *testing.T) {
	fl := mustFlow(t, `name: sweep
version: 5
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
  - { id: review, type: agent, harness: $harness, model: $model, agent: reviewer, output: { verdict: { to: artifacts/verdict.json, type: verdict } } }
`)
	h := newHarness(t, fl)
	ctx := context.Background()
	envID, _ := h.envp.Provision(ctx, envport.EnvSpec{RunID: "r-s"})
	for _, p := range []event.Payload{
		&event.RunCreated{TicketTitle: "T", FlowName: "sweep", ProjectID: testProject, FlowHash: fl.Hash, Branch: "b"},
		&event.EnvRequested{},
		&event.EnvReady{EnvID: string(envID)},
		&event.StageStarted{StageID: "build", Attempt: 1},
		&event.AgentSession{StageID: "build", Attempt: 1, SessionID: "sess-b"},
		&event.StageCompleted{StageID: "build", TurnsUsed: 1, SessionID: "sess-b"},
		&event.StageStarted{StageID: "review", Attempt: 1},
		&event.AgentSession{StageID: "review", Attempt: 1, SessionID: "sess-r"},
		// kill -9 here: neither session was muted
	} {
		if _, err := h.store.Append(ctx, "r-s", p); err != nil {
			t.Fatal(err)
		}
	}
	var before []fake.MuteCall
	h.runner.ResumeFunc = func(_ context.Context, c fake.ResumeCall) (agentport.AgentResult, error) {
		before = h.runner.SnapshotMuteCalls()
		h.writeFile(t, c.Env, "artifacts/verdict.json", `{"verdict":"APPROVE","comments":[]}`)
		return agentport.AgentResult{TurnsUsed: 1, Session: c.Session}, nil
	}
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	h.e.Wait("r-s")
	if v := h.view(t, "r-s"); v.State != run.Completed {
		t.Fatalf("state = %s, events: %v", v.State, eventTypes(h.events(t, "r-s")))
	}
	if len(h.runner.ResumeCalls) != 1 || h.runner.ResumeCalls[0].Session != "sess-r" {
		t.Fatalf("resumes = %+v", h.runner.ResumeCalls)
	}
	if want := []fake.MuteCall{{Env: envID, Session: "sess-b"}}; !slices.Equal(before, want) {
		t.Errorf("mutes before review's agent ran = %+v, want %+v", before, want)
	}
	if !h.runner.Muted("sess-b") || !h.runner.Muted("sess-r") {
		t.Error("both sessions should be muted once the run is over")
	}
}

// A workspace that cannot mute does not fail the run: the stage carries on,
// and the engine says what it could not do.
func TestAMuteFailureIsLoggedNotFatal(t *testing.T) {
	h := newHarness(t, mustFlow(t, askFlowDoc))
	var logged lockedBuf
	h.e.log = slog.New(slog.NewTextHandler(&logged, nil))
	h.runner.MuteErr = fmt.Errorf("fake: %w", agentport.ErrCannotMute)
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "ask", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s", v.State)
	}
	if out := logged.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "cannot mute") {
		t.Errorf("logged: %s", out)
	}
}

// lockedBuf is a log sink the engine's goroutines and the test share.
type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
