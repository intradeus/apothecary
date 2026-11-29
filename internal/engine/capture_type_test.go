package engine

import (
	"context"
	"fmt"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// An output's snapshot records its port's type, and its snapshot_captured
// event carries the same one (the projection rebuild reads it from there);
// a log or a ping file has none.
func TestCapturedSnapshotsRecordTheirPortType(t *testing.T) {
	doc := `name: typed
version: 5
parameters: { harness: fake, model: fake/model }
agents:
  - name: reviewer
    prompt: review it
    outputs:
      - { name: verdict, type: verdict, description: "the verdict" }
      - { name: shot, type: file, description: "a screenshot" }
main:
  - { id: review, type: agent, harness: $harness, model: $model, agent: reviewer,
      output: { verdict: { to: artifacts/verdict.json, type: verdict }, shot: { to: artifacts/shot.md, type: file } } }
`
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, doc))
	runIDCh := make(chan string, 1)
	h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		id := <-runIDCh
		h.writeFile(t, call.Env, "artifacts/verdict.json", `{"verdict":"APPROVE","comments":[]}`)
		h.writeFile(t, call.Env, "artifacts/shot.md", "# shot")
		h.writeFile(t, call.Env, "artifacts/asked.md", "shown")
		p, err := h.e.RaisePing(id, "clarification", "ok?", "", nil, []string{"artifacts/asked.md"})
		if err != nil {
			return agentport.AgentResult{}, err
		}
		if _, ok := p.Await(context.Background()); !ok {
			return agentport.AgentResult{}, fmt.Errorf("ping was not answered")
		}
		return agentport.AgentResult{TurnsUsed: 1, Output: "printed"}, nil
	}
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "typed", testProject)
	if err != nil {
		t.Fatal(err)
	}
	runIDCh <- runID
	p := h.waitPing(t, "clarification")
	if err := h.e.AnswerPing(p.ID, textAnswer("yes")); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)

	want := map[string]string{"verdict": "verdict", "shot": "file"}
	kinds := map[filestore.SnapshotKind]int{}
	rows := map[string]filestore.Snapshot{}
	for _, sn := range snapshotsFor(t, snaps, runID) {
		kinds[sn.Kind]++
		rows[sn.ID] = sn
		if sn.Kind != filestore.KindOutput {
			if sn.Type != "" {
				t.Errorf("%s %s: type = %q, want none", sn.Kind, sn.Filename, sn.Type)
			}
			continue
		}
		if sn.Type != want[sn.Name] {
			t.Errorf("output %s: type = %q, want %q", sn.Name, sn.Type, want[sn.Name])
		}
	}
	if kinds[filestore.KindOutput] != 2 || kinds[filestore.KindPingFile] != 1 || kinds[filestore.KindLog] == 0 {
		t.Fatalf("captured %v, want two outputs, a ping file and a log", kinds)
	}
	events := 0
	for _, ev := range h.events(t, runID) {
		p, ok := ev.Payload.(*event.SnapshotCaptured)
		if !ok {
			continue
		}
		events++
		if row := rows[p.SnapshotID]; p.PortType != row.Type {
			t.Errorf("snapshot_captured %s: port_type = %q, the row's type %q", p.SnapshotID, p.PortType, row.Type)
		}
	}
	if events != len(rows) {
		t.Errorf("%d snapshot_captured events for %d rows", events, len(rows))
	}
}
