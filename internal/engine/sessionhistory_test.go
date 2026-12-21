package engine

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// history is one captured session history, read back line by line.
type history struct {
	snap  filestore.Snapshot
	raw   string
	lines []map[string]any
}

func (h history) types() string {
	var ts []string
	for _, l := range h.lines {
		ts = append(ts, l["type"].(string))
	}
	return strings.Join(ts, " ")
}

func (h history) of(typ string) []map[string]any {
	var out []map[string]any
	for _, l := range h.lines {
		if l["type"] == typ {
			out = append(out, l)
		}
	}
	return out
}

func (h history) end() map[string]any { return h.lines[len(h.lines)-1] }

// histories reads the run's session histories for stage, oldest first.
func histories(t *testing.T, snaps *filestore.Snapshots, runID, stage string) []history {
	t.Helper()
	var out []history
	for _, sn := range snapshotsFor(t, snaps, runID) {
		if sn.Kind != filestore.KindSession || sn.StageID != stage {
			continue
		}
		raw := snapshotBody(t, snaps, sn.ID)
		h := history{snap: sn, raw: raw}
		for i, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("line %d does not parse: %v: %q", i+1, err, line)
			}
			h.lines = append(h.lines, m)
		}
		if len(h.lines) < 2 || h.lines[0]["type"] != "header" || h.end()["type"] != "end" {
			t.Fatalf("history is not framed by a header and an end: %s", h.types())
		}
		out = append(out, h)
	}
	return out
}

// sessionHarness is a harness whose captures land in a real snapshot store,
// with an uncut store in a temporary runs directory.
func sessionHarness(t *testing.T, doc string, max int64) (*harness, *filestore.Snapshots) {
	t.Helper()
	mem := filestore.NewMem()
	snaps := filestore.NewSnapshots(mem, filestore.NewBlobs(t.TempDir()), max)
	h := newHarnessWith(t, func(_ *harness, d *Deps) {
		d.Snapshots = snaps
		d.Config.RunsDir = t.TempDir()
	}, mustFlow(t, doc))
	return h, snaps
}

func startRun(t *testing.T, h *harness, flowName string, tk runinput.Ticket) string {
	t.Helper()
	if tk.Title == "" {
		tk.Title = "T"
	}
	runID, err := h.e.CreateRun(context.Background(), tk, flowName, testProject)
	if err != nil {
		t.Fatal(err)
	}
	return runID
}

func TestSessionHistoryRecordsTheWholeAttemptInOrder(t *testing.T) {
	h, snaps := sessionHarness(t, askFlowDoc, 1<<20)
	var prompt string
	h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		prompt = call.In.Prompt
		emitAll(call.In,
			agentport.AgentEvent{Kind: agentport.AgentEvSession, Text: "sess-1"},
			agentport.AgentEvent{Kind: agentport.AgentEvTurnStart, Turn: "T1"},
			agentport.AgentEvent{Kind: agentport.AgentEvThought, Turn: "T1", Text: "the handler first"},
			agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: "Reading the handler."},
			agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "r", Title: "Read main.go", Kind: "read", Status: "pending", Input: `{"path":"main.go"}`}},
			agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "r", Status: "completed", Output: "package main"}},
			agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "x", Title: "go test ./...", Kind: "execute", Status: "completed", Output: "ok"}},
			agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "e", Title: "Edit main.go", Kind: "edit", Status: "completed",
				Diffs: []agentport.AgentDiff{{Path: "main.go", OldText: "package main", NewText: "package main\n\nfunc main() {}"}}}},
			agentport.AgentEvent{Kind: agentport.AgentEvPlan, Turn: "T1", Plan: []agentport.AgentPlanEntry{{Content: "add main", Status: "completed"}}},
			agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: "Done."},
			agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"},
		)
		return agentport.AgentResult{Session: "sess-1", TurnsUsed: 1, Output: "Done."}, nil
	}
	runID := startRun(t, h, "ask", runinput.Ticket{})
	h.e.Wait(runID)

	hs := histories(t, snaps, runID, "build")
	if len(hs) != 1 {
		t.Fatalf("session histories = %d, want 1", len(hs))
	}
	hist := hs[0]
	if hist.snap.Attempt != 1 || hist.snap.Filename != "build.session.jsonl" || hist.snap.Mime != "application/x-ndjson" || hist.snap.Truncated {
		t.Errorf("snapshot = %+v", hist.snap)
	}
	want := "header prompt session thought message tool tool tool plan message stage_end end"
	if got := hist.types(); got != want {
		t.Fatalf("history = %s\nwant      %s", got, want)
	}
	if p := hist.of("prompt")[0]; p["text"] != prompt || p["kind"] != event.PromptStage {
		t.Errorf("prompt record is not what the agent was sent: %v", p["kind"])
	}
	head := hist.lines[0]
	if head["stage"] != "build" || head["attempt"] != 1.0 || head["over"] != true || head["stop"] != "completed" ||
		head["run_id"] != runID || head["format"] != 1.0 {
		t.Errorf("header = %v", head)
	}
	tools := hist.of("tool")
	if tools[0]["title"] != "Read main.go" || tools[0]["input"] != `{"path":"main.go"}` || tools[0]["output"] != "package main" || tools[0]["turn"] != "T1" {
		t.Errorf("read tool = %v", tools[0])
	}
	diffs := tools[2]["diffs"].([]any)
	if d := diffs[0].(map[string]any); d["path"] != "main.go" || d["new_text"] != "package main\n\nfunc main() {}" {
		t.Errorf("edit diffs = %v", diffs)
	}
	if e := hist.end(); e["outcome"] != "completed" || e["cuts"] != 0.0 || e["entries"] != 10.0 {
		t.Errorf("end = %v", e)
	}
	// Seqs ascend: the history is in the log's order.
	var last float64
	for _, l := range hist.lines[1 : len(hist.lines)-1] {
		if s := l["seq"].(float64); s <= last {
			t.Fatalf("seq %v after %v", s, last)
		} else {
			last = s
		}
	}
}

// What the log cuts of prompts, messages and thoughts, the history holds
// whole; the log itself is cut as before.
func TestSessionHistoryHoldsTheTextsTheLogCuts(t *testing.T) {
	long := func(n int, c string) string { return strings.Repeat(c, n) }
	goal := long(maxPromptText+500, "g")
	msg := long(maxMessageText+700, "m")
	thought := long(maxThoughtText+300, "t")
	run := func(t *testing.T, runsDir bool) (history, []event.Event) {
		h, snaps := sessionHarness(t, askFlowDoc, 1<<22)
		if !runsDir {
			h.e.cfg.RunsDir = ""
		}
		h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			emitAll(call.In,
				agentport.AgentEvent{Kind: agentport.AgentEvThought, Turn: "T1", Text: thought},
				agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: msg},
				agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"},
			)
			return agentport.AgentResult{Session: "s"}, nil
		}
		runID := startRun(t, h, "ask", runinput.Ticket{Goal: goal})
		h.e.Wait(runID)
		hs := histories(t, snaps, runID, "build")
		if len(hs) != 1 {
			t.Fatalf("histories = %d", len(hs))
		}
		return hs[0], h.events(t, runID)
	}
	t.Run("kept whole", func(t *testing.T) {
		hist, evs := run(t, true)
		p, _ := findPayload[*event.AgentPrompted](evs)
		if !p.Truncated || len(p.Text) != maxPromptText || p.Uncut == "" || p.Bytes <= maxPromptText {
			t.Errorf("agent_prompted = truncated %v, %d bytes, uncut %q, whole %d", p.Truncated, len(p.Text), p.Uncut, p.Bytes)
		}
		var thoughtEv, msgEv *event.AgentMessage
		for _, ev := range evs {
			if m, ok := ev.Payload.(*event.AgentMessage); ok {
				if m.Thought {
					thoughtEv = m
				} else {
					msgEv = m
				}
			}
		}
		if !msgEv.Truncated || msgEv.Text != msg[:maxMessageText]+logCutMark || msgEv.Bytes != len(msg) {
			t.Errorf("agent_message cut = %v, %d bytes", msgEv.Truncated, len(msgEv.Text))
		}
		if !thoughtEv.Truncated || len(thoughtEv.Text) != maxThoughtText+len(logCutMark) {
			t.Errorf("thought cut = %v, %d bytes", thoughtEv.Truncated, len(thoughtEv.Text))
		}
		if pr := hist.of("prompt")[0]["text"].(string); len(pr) != p.Bytes || !strings.Contains(pr, goal) {
			t.Errorf("prompt in the history = %d bytes, want %d with the whole goal", len(pr), p.Bytes)
		}
		if got := hist.of("message")[0]["text"]; got != msg {
			t.Errorf("message in the history is %d bytes, want %d", len(got.(string)), len(msg))
		}
		if got := hist.of("thought")[0]["text"]; got != thought {
			t.Errorf("thought in the history is %d bytes, want %d", len(got.(string)), len(thought))
		}
		if n := len(hist.of("cut")); n != 0 {
			t.Errorf("cuts = %d, want none", n)
		}
	})
	t.Run("no runs directory", func(t *testing.T) {
		hist, _ := run(t, false)
		cuts := hist.of("cut")
		if len(cuts) != 3 {
			t.Fatalf("cuts = %d, want one per cut text: %s", len(cuts), hist.types())
		}
		byEntry := map[any]map[string]any{}
		for _, c := range cuts {
			byEntry[c["entry"]] = c
		}
		if c := byEntry["message"]; c["kept"] != float64(maxMessageText) || c["bytes"] != float64(len(msg)) || !strings.Contains(c["reason"].(string), "no runs directory") {
			t.Errorf("message cut = %v", c)
		}
		if c := byEntry["thought"]; c["kept"] != float64(maxThoughtText) || c["bytes"] != float64(len(thought)) {
			t.Errorf("thought cut = %v", c)
		}
		if c := byEntry["prompt"]; c["kept"] != float64(maxPromptText) || c["field"] != "text" {
			t.Errorf("prompt cut = %v", c)
		}
		if e := hist.end(); e["cuts"] != 3.0 || len(e["cut_list"].([]any)) != 3 {
			t.Errorf("end = %v", e)
		}
	})
}

const spoolPath = "/apothecary/sidecar-spool/sess/c1.json"

// Tool payloads the sidecar cut come back whole from its spool; a spool
// that cannot be read, and an older sidecar's marker, are cuts on record.
func TestSessionHistoryHoldsTheToolPayloadsTheSidecarCut(t *testing.T) {
	whole := strings.Repeat("o", 40<<10)
	newText := strings.Repeat("n", 50<<10)
	capped := whole[:8<<10] + "\n… [24576 bytes elided] …\n" + whole[len(whole)-8<<10:]
	cut := &agentport.ToolCut{Spool: spoolPath, OutputBytes: len(whole), Diffs: []agentport.DiffCut{{NewBytes: len(newText)}}}
	spool, _ := json.Marshal(map[string]any{
		"output": map[string]any{"text": whole, "bytes": len(whole)},
		"diffs":  []any{map[string]any{"path": "big.txt", "new": map[string]any{"text": newText, "bytes": len(newText)}}},
	})
	cases := []struct {
		name    string
		spool   []byte
		cut     *agentport.ToolCut
		check   func(t *testing.T, tool map[string]any, cuts []map[string]any)
		wantCut int
	}{
		{name: "spooled", spool: spool, cut: cut, check: func(t *testing.T, tool map[string]any, _ []map[string]any) {
			if tool["output"] != whole {
				t.Errorf("output = %d bytes, want the whole %d", len(tool["output"].(string)), len(whole))
			}
			if d := tool["diffs"].([]any)[0].(map[string]any); d["new_text"] != newText {
				t.Errorf("diff new text = %d bytes, want %d", len(d["new_text"].(string)), len(newText))
			}
		}},
		{name: "spool missing", cut: cut, wantCut: 2, check: func(t *testing.T, tool map[string]any, cuts []map[string]any) {
			if tool["output"] != capped {
				t.Errorf("output is not the log's copy")
			}
			c := cuts[0]
			if c["entry"] != "tool" || c["field"] != "output" || c["kept"] != float64(len(capped)) || c["bytes"] != float64(len(whole)) ||
				!strings.Contains(c["reason"].(string), "could not be read") {
				t.Errorf("cut = %v", c)
			}
			if cuts[1]["field"] != "diffs[0].new_text" {
				t.Errorf("diff cut = %v", cuts[1])
			}
		}},
		{name: "older sidecar", wantCut: 1, check: func(t *testing.T, _ map[string]any, cuts []map[string]any) {
			if c := cuts[0]; c["field"] != "output" || c["bytes"] != float64(len(whole)) || c["kept"] != float64(16<<10) {
				t.Errorf("cut = %v", c)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, snaps := sessionHarness(t, askFlowDoc, 1<<22)
			h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
				if tc.spool != nil {
					if err := h.envp.WriteFile(context.Background(), call.Env, spoolPath, tc.spool, 0o600); err != nil {
						return agentport.AgentResult{}, err
					}
				}
				var diffs []agentport.AgentDiff
				if tc.cut != nil {
					diffs = []agentport.AgentDiff{{Path: "big.txt", NewText: "capped"}}
				}
				emitAll(call.In,
					agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "c1", Title: "cat big.txt", Kind: "execute",
						Status: "completed", Output: capped, Diffs: diffs, Cut: tc.cut}},
					agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"},
				)
				return agentport.AgentResult{Session: "s"}, nil
			}
			runID := startRun(t, h, "ask", runinput.Ticket{})
			h.e.Wait(runID)
			// The log's copy is the sidecar's, capped, with the cut on it.
			ev, _ := findPayload[*event.AgentTool](h.events(t, runID))
			if ev.Output != capped || (tc.cut != nil && (ev.Cut == nil || ev.Cut.Spool != spoolPath || ev.Cut.OutputBytes != len(whole))) {
				t.Errorf("agent_tool = %d bytes, cut %+v", len(ev.Output), ev.Cut)
			}
			hist := histories(t, snaps, runID, "build")[0]
			cuts := hist.of("cut")
			if len(cuts) != tc.wantCut {
				t.Fatalf("cuts = %v, want %d", cuts, tc.wantCut)
			}
			tc.check(t, hist.of("tool")[0], cuts)
		})
	}
}

// Every way an attempt stops captures its session.
func TestSessionHistoryIsCapturedWhateverTheOutcome(t *testing.T) {
	const outDoc = `name: out
version: 2
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: planner, output: { plan: { to: artifacts/plan.md, type: file } } }
`
	const slowDoc = `name: slow
version: 2
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder, timeout: 50ms }
`
	said := func(call fake.RunCall) {
		emitAll(call.In,
			agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: "working"},
			agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"})
	}
	cases := []struct {
		name, doc, flow, stop, outcome string
		agent                          func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error)
	}{
		{"output contract", outDoc, "out", "failed", "failed", func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			said(call)
			return agentport.AgentResult{}, nil
		}},
		{"timeout", slowDoc, "slow", "timeout", "failed", func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			said(call)
			<-ctx.Done()
			return agentport.AgentResult{}, ctx.Err()
		}},
		{"harness error", askFlowDoc, "ask", "harness_error", "failed", func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			said(call)
			return agentport.AgentResult{}, errors.New("the agent process died")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, snaps := sessionHarness(t, tc.doc, 1<<20)
			h.runner.RunFunc = tc.agent
			runID := startRun(t, h, tc.flow, runinput.Ticket{})
			h.e.Wait(runID)
			hs := histories(t, snaps, runID, "build")
			if len(hs) != 1 {
				t.Fatalf("histories = %d, want 1", len(hs))
			}
			hist := hs[0]
			if head := hist.lines[0]; head["stop"] != tc.stop || head["over"] != true {
				t.Errorf("header stop = %v over = %v, want %s", head["stop"], head["over"], tc.stop)
			}
			if e := hist.end(); e["outcome"] != tc.outcome {
				t.Errorf("end = %v", e)
			}
			if len(hist.of("message")) != 1 || len(hist.of("stage_end")) != 1 {
				t.Errorf("history = %s", hist.types())
			}
		})
	}

	t.Run("abort mid-turn", func(t *testing.T) {
		h, snaps := sessionHarness(t, askFlowDoc, 1<<20)
		started := make(chan struct{})
		h.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			said(call)
			close(started)
			<-ctx.Done()
			return agentport.AgentResult{}, ctx.Err()
		}
		runID := startRun(t, h, "ask", runinput.Ticket{})
		<-started
		if err := h.e.Abort(runID, false); err != nil {
			t.Fatal(err)
		}
		h.e.Wait(runID)
		hs := histories(t, snaps, runID, "build")
		if len(hs) != 1 || hs[0].lines[0]["stop"] != "aborted" || hs[0].lines[0]["over"] != true || len(hs[0].of("message")) != 1 {
			t.Fatalf("histories = %d: %v", len(hs), hs)
		}
		// Captured before the run ended.
		var shot, abandoned int64
		for _, ev := range h.events(t, runID) {
			switch p := ev.Payload.(type) {
			case *event.SnapshotCaptured:
				if p.Kind == string(filestore.KindSession) {
					shot = ev.Seq
				}
			case *event.RunAbandoned:
				abandoned = ev.Seq
			}
		}
		if shot == 0 || abandoned == 0 || shot > abandoned {
			t.Errorf("session snapshot at %d, run_abandoned at %d", shot, abandoned)
		}
	})

	t.Run("pause then play", func(t *testing.T) {
		h, snaps := sessionHarness(t, askFlowDoc, 1<<20)
		started := make(chan struct{})
		var calls atomic.Int32
		h.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			said(call)
			if calls.Add(1) == 1 {
				close(started)
				<-ctx.Done()
				return agentport.AgentResult{}, ctx.Err()
			}
			return agentport.AgentResult{}, nil
		}
		runID := startRun(t, h, "ask", runinput.Ticket{})
		<-started
		if err := h.e.Pause(runID); err != nil {
			t.Fatal(err)
		}
		h.e.Wait(runID)
		if err := h.e.Play(context.Background(), runID); err != nil {
			t.Fatal(err)
		}
		h.e.Wait(runID)
		hs := histories(t, snaps, runID, "build")
		if len(hs) != 2 {
			t.Fatalf("histories = %d, want one at the pause and one at the end", len(hs))
		}
		first, second := hs[0], hs[1]
		if first.lines[0]["stop"] != "paused" || first.lines[0]["over"] != false || second.lines[0]["stop"] != "completed" {
			t.Errorf("stops = %v / %v", first.lines[0]["stop"], second.lines[0]["stop"])
		}
		if first.snap.Attempt != 1 || second.snap.Attempt != 1 {
			t.Errorf("attempts = %d / %d", first.snap.Attempt, second.snap.Attempt)
		}
		// The second holds everything the first did, and more.
		for _, l := range first.lines[1 : len(first.lines)-1] {
			found := false
			for _, m := range second.lines {
				if m["seq"] == l["seq"] && m["type"] == l["type"] {
					found = true
				}
			}
			if !found {
				t.Errorf("entry %v of the paused history is missing from the final one", l["seq"])
			}
		}
		if len(second.of("prompt")) != 2 || len(second.of("run")) == 0 {
			t.Errorf("final history = %s", second.types())
		}
	})

	t.Run("an attempt that never prompted", func(t *testing.T) {
		doc := structuredDoc + `main:
  - { id: make, type: command, run: "make-report" }
  - { id: read, type: agent, harness: $harness, model: $model, agent: reader, input: { report: { from: repo:reports/report.json, schema: report } }, on_fail: abort }
`
		h, snaps := sessionHarness(t, doc, 1<<20)
		h.envp.ExecFunc = func(e *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
			if cmd.Script == "make-report" {
				e.Files["reports/report.json"] = []byte(`{"passed": "all"}`)
			}
			return envport.ExecResult{}, nil
		}
		runID := startRun(t, h, "structured", runinput.Ticket{})
		h.e.Wait(runID)
		if n := len(h.runner.SnapshotRunCalls()); n != 0 {
			t.Fatalf("the agent ran %d times", n)
		}
		if hs := histories(t, snaps, runID, "read"); len(hs) != 0 {
			t.Errorf("histories = %d, want none", len(hs))
		}
	})
}

// Parked on a question: a history at the park, the final one with the
// question and its answer — and a re-entry that parks again at once with
// nothing new captures nothing.
func TestSessionHistoryAcrossAPark(t *testing.T) {
	h, snaps := sessionHarness(t, askFlowDoc, 1<<20)
	runIDCh := make(chan string, 1)
	h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		id := <-runIDCh
		emitAll(call.In, agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: "asking"})
		if _, err := h.e.RaisePing(id, "clarification", "one endpoint or two?", "", nil, nil); err != nil {
			return agentport.AgentResult{}, err
		}
		return agentport.AgentResult{Session: "sess-1"}, nil
	}
	h.runner.ResumeFunc = func(_ context.Context, call fake.ResumeCall) (agentport.AgentResult, error) {
		emitAll(call.In, agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T2", Text: "two it is"})
		return agentport.AgentResult{Session: "sess-1"}, nil
	}
	runID := startRun(t, h, "ask", runinput.Ticket{})
	runIDCh <- runID
	p := h.waitPing(t, "clarification")
	h.e.Wait(runID)
	if hs := histories(t, snaps, runID, "build"); len(hs) != 1 || hs[0].lines[0]["stop"] != "waiting_on_human" || hs[0].lines[0]["over"] != false {
		t.Fatalf("park-time histories = %v", hs)
	}
	// A re-entry with the question still open parks again: nothing new.
	if err := h.e.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if hs := histories(t, snaps, runID, "build"); len(hs) != 1 {
		t.Fatalf("histories after an empty re-entry = %d, want still 1", len(hs))
	}
	if err := h.e.AnswerPing(p.ID, textAnswer("two")); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s", v.State)
	}
	hs := histories(t, snaps, runID, "build")
	if len(hs) != 2 {
		t.Fatalf("histories = %d, want 2", len(hs))
	}
	final := hs[1]
	// The question is raised mid-turn, before the turn's text is flushed;
	// the answer lands while the run is parked, before the re-entry.
	want := "header prompt question message paused answer resumed prompt message stage_end end"
	got := strings.ReplaceAll(final.types(), " run", "") // the run's park and wake, wherever they fall
	if got != want {
		t.Errorf("final history = %s\nwant            %s", got, want)
	}
	if a := final.of("answer")[0]; a["ping_id"] != p.ID {
		t.Errorf("answer = %v", a)
	}
	if q := final.of("question")[0]; q["question"] != "one endpoint or two?" || q["ping_id"] != p.ID {
		t.Errorf("question = %v", q)
	}
}

// Each attempt keeps a history of its own; a later one leaves an earlier
// one as it was.
func TestSessionHistoryPerAttempt(t *testing.T) {
	doc := `name: retry
version: 2
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder, input: { failure: { from: edge.failure, type: failure, optional: true } }, on_success: check }
  - { id: check, type: command, run: verify, on_success: done, on_fail: { to: build, max: 1 } }
`
	h, snaps := sessionHarness(t, doc, 1<<20)
	var n atomic.Int32
	h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		emitAll(call.In, agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T", Text: "attempt " + string(rune('0'+n.Add(1)))})
		return agentport.AgentResult{}, nil
	}
	checks := 0
	h.envp.ExecFunc = func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		if strings.Contains(cmd.Script, "verify") {
			checks++
			if checks == 1 {
				return envport.ExecResult{ExitCode: 1, Output: "boom"}, nil
			}
		}
		return envport.ExecResult{}, nil
	}
	runID := startRun(t, h, "retry", runinput.Ticket{})
	h.e.Wait(runID)
	hs := histories(t, snaps, runID, "build")
	if len(hs) != 2 || hs[0].snap.Attempt != 1 || hs[1].snap.Attempt != 2 {
		t.Fatalf("histories = %d", len(hs))
	}
	for i, hist := range hs {
		msgs := hist.of("message")
		if len(msgs) != 1 || msgs[0]["text"] != "attempt "+string(rune('1'+i)) {
			t.Errorf("attempt %d history = %s %v", i+1, hist.types(), msgs)
		}
		if hist.lines[0]["attempt"] != float64(i+1) {
			t.Errorf("header attempt = %v", hist.lines[0]["attempt"])
		}
	}
}

// A take-over is on the record: the hold, the holder's message and its
// delivery, the release, and the handback prompt, in order.
func TestSessionHistoryRecordsATakeOver(t *testing.T) {
	h, snaps := sessionHarness(t, askFlowDoc, 1<<20)
	r := &heldRunner{firstEnd: make(chan struct{}), stoppable: true}
	h.runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		r.turn(call.In, "working on it", r.firstEnd)
		return r.drive(ctx, call.In)
	}
	runID := startRun(t, h, "ask", runinput.Ticket{})
	waitEvent[*event.AgentSession](t, h, runID) // the turn is open
	takeOverWhenLive(t, h, runID, "u1", true)
	waitUntil(t, "the agent's turn to stop", func() bool { return len(r.stoppedTurns()) == 1 })
	if _, err := h.e.SendMessage(runID, "u1", "use sqlite", nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the message to be answered", func() bool { return agentSaid(h.events(t, runID), "answer: use sqlite") })
	if err := h.e.Release(runID, "u1"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, h, runID)
	hs := histories(t, snaps, runID, "build")
	if len(hs) == 0 {
		t.Fatal("no history")
	}
	got := hs[len(hs)-1].types()
	for _, seq := range [][]string{{"hold_taken", "human_message", "delivered", "hold_released", "prompt"}} {
		at := 0
		for _, typ := range seq {
			i := strings.Index(got[at:], typ)
			if i < 0 {
				t.Fatalf("history %q lacks %s in order", got, typ)
			}
			at += i + len(typ)
		}
	}
	if m := hs[len(hs)-1].of("human_message")[0]; m["text"] != "use sqlite" {
		t.Errorf("human message = %v", m)
	}
	if p := hs[len(hs)-1].of("prompt"); p[len(p)-1]["kind"] != event.PromptHandback {
		t.Errorf("last prompt = %v", p[len(p)-1]["kind"])
	}
}

// No secret reaches the history: not in the log's texts, not in the uncut
// ones, not in a spooled payload — not even one JSON would escape.
func TestSessionHistoryIsRedacted(t *testing.T) {
	for _, secret := range []string{"sk-plain-0123456789", `sk-"q\uo<te>&9`} {
		t.Run(secret, func(t *testing.T) {
			h, snaps := sessionHarness(t, askFlowDoc, 1<<22)
			h.res.ProviderEnv = map[string]string{"ANTHROPIC_API_KEY": secret}
			bigOut := strings.Repeat("x", 30<<10) + secret
			spool, _ := json.Marshal(map[string]any{"output": map[string]any{"text": bigOut, "bytes": len(bigOut)}})
			h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
				if err := h.envp.WriteFile(context.Background(), call.Env, spoolPath, spool, 0o600); err != nil {
					return agentport.AgentResult{}, err
				}
				emitAll(call.In,
					agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: "the key is " + secret},
					agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "a", Status: "completed", Output: "KEY=" + secret}},
					agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "c1", Status: "completed", Output: "capped",
						Cut: &agentport.ToolCut{Spool: spoolPath, OutputBytes: len(bigOut)}}},
					agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"},
				)
				return agentport.AgentResult{}, nil
			}
			runID := startRun(t, h, "ask", runinput.Ticket{Goal: strings.Repeat("g", maxPromptText) + " " + secret})
			h.e.Wait(runID)
			hist := histories(t, snaps, runID, "build")[0]
			enc, _ := json.Marshal(secret)
			for _, form := range []string{secret, string(enc[1 : len(enc)-1])} {
				if strings.Contains(hist.raw, form) {
					t.Errorf("the history holds the secret as %q", form)
				}
			}
			if len(hist.of("cut")) != 0 || !strings.HasPrefix(hist.of("tool")[1]["output"].(string), strings.Repeat("x", 30<<10)) {
				t.Errorf("the uncut texts did not come back: %s", hist.types())
			}
		})
	}
}

// Too big for the store: the largest texts are shortened, each on record,
// and the store never cuts the file's tail.
func TestSessionHistoryFitsTheSizeLimit(t *testing.T) {
	h, snaps := sessionHarness(t, askFlowDoc, 24<<10)
	h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		emitAll(call.In,
			agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: strings.Repeat("a", 30<<10)},
			agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "T1", Tool: &agentport.AgentTool{ID: "a", Status: "completed", Output: strings.Repeat("b", 15<<10)}},
			agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: "short and kept"},
			agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"},
		)
		return agentport.AgentResult{}, nil
	}
	runID := startRun(t, h, "ask", runinput.Ticket{})
	h.e.Wait(runID)
	hist := histories(t, snaps, runID, "build")[0]
	if hist.snap.Truncated || hist.snap.Size > 24<<10 {
		t.Fatalf("snapshot = %d bytes, truncated %v", hist.snap.Size, hist.snap.Truncated)
	}
	cuts := hist.of("cut")
	fields := map[string]bool{}
	for _, c := range cuts {
		if !strings.Contains(c["reason"].(string), "size limit") || c["kept"].(float64) >= c["bytes"].(float64) {
			t.Errorf("cut = %v", c)
		}
		fields[c["entry"].(string)+"."+c["field"].(string)] = true
	}
	if !fields["message.text"] || !fields["tool.output"] {
		t.Errorf("cuts = %v, want the long message and the long output shortened", fields)
	}
	if hist.of("message")[1]["text"] != "short and kept" {
		t.Errorf("a short text was shortened")
	}
	if e := hist.end(); e["cuts"] != float64(len(cuts)) {
		t.Errorf("end = %v", e)
	}
}

// failingSessionDB refuses to store a session history.
type failingSessionDB struct{ *filestore.Mem }

func (f failingSessionDB) InsertSnapshot(ctx context.Context, s filestore.Snapshot) error {
	if s.Kind == filestore.KindSession {
		return errors.New("disk full")
	}
	return f.Mem.InsertSnapshot(ctx, s)
}

// A history that cannot be stored is a warning: the run goes on.
func TestSessionHistoryNeverFailsTheRun(t *testing.T) {
	var logs lockedBuf
	snaps := filestore.NewSnapshots(failingSessionDB{filestore.NewMem()}, filestore.NewBlobs(t.TempDir()), 1<<20)
	h := newHarnessWith(t, func(_ *harness, d *Deps) {
		d.Snapshots = snaps
		d.Log = slog.New(slog.NewTextHandler(&logs, nil))
	}, mustFlow(t, askFlowDoc))
	runID := startRun(t, h, "ask", runinput.Ticket{})
	h.e.Wait(runID)
	if v := h.view(t, runID); v.State != run.Completed {
		t.Fatalf("state = %s", v.State)
	}
	for _, ev := range h.events(t, runID) {
		if p, ok := ev.Payload.(*event.SnapshotCaptured); ok && p.Kind == string(filestore.KindSession) {
			t.Error("a session snapshot is on the log though none was stored")
		}
	}
	if !strings.Contains(logs.String(), "disk full") {
		t.Errorf("no warning logged: %s", logs.String())
	}
}

// A run's uncut texts go when it ends.
func TestSessionUncutStoreGoesWithTheRun(t *testing.T) {
	big := strings.Repeat("m", maxMessageText+1)
	t.Run("completed", func(t *testing.T) {
		h, _ := sessionHarness(t, askFlowDoc, 1<<22)
		var kept bool
		h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			emitAll(call.In,
				agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: big},
				agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "T1"})
			return agentport.AgentResult{}, nil
		}
		runID := startRun(t, h, "ask", runinput.Ticket{})
		h.e.Wait(runID)
		m, _ := findPayload[*event.AgentMessage](h.events(t, runID))
		kept = m.Uncut != ""
		if !kept {
			t.Fatal("the message's whole text was not kept")
		}
		if _, err := os.Stat(filepath.Join(h.e.cfg.RunsDir, "sessions", runID)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the run's uncut store is still there: %v", err)
		}
	})
	t.Run("aborted while dormant", func(t *testing.T) {
		h, _ := sessionHarness(t, askFlowDoc, 1<<22)
		runIDCh := make(chan string, 1)
		h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
			id := <-runIDCh
			emitAll(call.In, agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: "T1", Text: big})
			if _, err := h.e.RaisePing(id, "clarification", "?", "", nil, nil); err != nil {
				return agentport.AgentResult{}, err
			}
			return agentport.AgentResult{Session: "s"}, nil
		}
		runID := startRun(t, h, "ask", runinput.Ticket{})
		runIDCh <- runID
		h.waitPing(t, "clarification")
		h.e.Wait(runID)
		dir := filepath.Join(h.e.cfg.RunsDir, "sessions", runID)
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("parked run's uncut store: %v", err)
		}
		if err := h.e.Abort(runID, false); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the aborted run's uncut store is still there")
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}
