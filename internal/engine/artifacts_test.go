package engine

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// newFiles wires REAL filestore stores over the in-package Mem — the engine's
// two ports are satisfied by the concrete types, so the tests exercise the
// same claim/capture semantics production runs (DESIGN-FILES §5.2).
func newFiles(t *testing.T) (*filestore.Attachments, *filestore.Snapshots, *filestore.Mem) {
	t.Helper()
	mem := filestore.NewMem()
	blobs := filestore.NewBlobs(t.TempDir())
	att := filestore.NewAttachments(mem, blobs, 1<<20, []string{"text/*", "application/pdf", "image/png"})
	snaps := filestore.NewSnapshots(mem, blobs, 1<<20)
	return att, snaps, mem
}

// snapshotsFor lists a run's captured snapshots via the store.
func snapshotsFor(t *testing.T, snaps *filestore.Snapshots, runID string) []filestore.Snapshot {
	t.Helper()
	out, err := snaps.ForRun(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func snapshotBody(t *testing.T, snaps *filestore.Snapshots, id string) string {
	t.Helper()
	data, _, err := snaps.Bytes(context.Background(), id)
	if err != nil {
		t.Fatalf("snapshot %s bytes: %v", id, err)
	}
	return string(data)
}

// A run takes its starter's uploads: a goal naming someone else's id claims
// nothing, so nothing of theirs reaches this workspace.
func TestGoalCannotClaimAnotherUsersUpload(t *testing.T) {
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, loopFlowDoc))
	up, err := att.Save(context.Background(), "someone-else", "secret.txt", "text/plain", strings.NewReader("s"))
	if err != nil {
		t.Fatal(err)
	}
	runID, err := h.e.CreateRun(context.Background(),
		runinput.Ticket{Title: "T", AttachmentIDs: []string{up.ID}}, "loop", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if got, err := att.Get(context.Background(), up.ID); err != nil || !got.Unclaimed() {
		t.Fatalf("their upload after the run = %+v, %v", got, err)
	}
}

// A collaborator starting a run on someone else's workshop attaches their own
// uploads: the run stays the owner's, the files are the starter's.
func TestGoalClaimsTheStartersUploads(t *testing.T) {
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, loopFlowDoc))
	ctx := context.Background()
	mine := uploadAs(t, att, "collab", "spec.md", "the spec")
	owners := uploadAs(t, att, "", "owners.md", "the owner's")
	runID, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T", AttachmentIDs: []string{mine.ID, owners.ID}},
		"loop", testProject, runinput.Input{Starter: "collab"})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)
	if got, err := att.Get(ctx, mine.ID); err != nil || got.RunID != runID {
		t.Errorf("the starter's upload = %+v, %v, want claimed for the run", got, err)
	}
	if got, err := att.Get(ctx, owners.ID); err != nil || !got.Unclaimed() {
		t.Errorf("the owner's upload, sent by another = %+v, %v, want unclaimed", got, err)
	}
}

// Goal attachments are delivered into the workspace (under the git-excluded
// .apothecary/ tree) AND listed in the agent's prompt so it can read them.
func TestGoalAttachmentsDeliveredAndPrompted(t *testing.T) {
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, loopFlowDoc))

	up, err := att.Save(context.Background(), "", "spec.pdf", "application/pdf", strings.NewReader("%PDF-1.4"))
	if err != nil {
		t.Fatal(err)
	}
	runID, err := h.e.CreateRun(context.Background(),
		runinput.Ticket{Title: "T", AttachmentIDs: []string{up.ID}}, "loop", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)

	// The upload was claimed for the run at create.
	got, err := att.Get(context.Background(), up.ID)
	if err != nil || got.RunID != runID {
		t.Fatalf("attachment not claimed for the run: %+v (%v)", got, err)
	}

	wantPath := "inbox/ticket/spec.pdf"
	// The builder prompt lists the attachment (path + filename + mime).
	var prompt string
	for _, c := range h.runner.RunCalls {
		prompt = c.In.Prompt
	}
	if !strings.Contains(prompt, "# ATTACHED FILES") || !strings.Contains(prompt, wantPath) {
		t.Errorf("prompt missing attached-files section / path:\n%s", prompt)
	}
	// The file was actually written into the workspace.
	env := h.view(t, runID).EnvID
	data, err := h.envp.ReadFile(context.Background(), envport.EnvID(env), wsPath(wantPath))
	if err != nil || string(data) != "%PDF-1.4" {
		t.Errorf("attachment not delivered into workspace: %q, %v", data, err)
	}
}

// The provisioning window of the workspace exec log (clone + build +
// bootstrap) is captured as a log snapshot under the pseudo-stage id — it
// used to live only in the adapter's exec.log and die with the workspace.
func TestProvisionLogPublished(t *testing.T) {
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, loopFlowDoc))

	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "loop", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)

	var log string
	for _, sn := range snapshotsFor(t, snaps, runID) {
		if sn.StageID == provisionLogStage && sn.Kind == filestore.KindLog {
			if sn.Attempt != 1 || sn.Filename != "_provision.log" {
				t.Errorf("provision log attempt = %d, named %q; want 1, _provision.log", sn.Attempt, sn.Filename)
			}
			log = snapshotBody(t, snaps, sn.ID)
		}
	}
	if !strings.Contains(log, "git clone") {
		t.Errorf("provision log = %q, want the bootstrap transcript", log)
	}
}

// A bootstrap failure ends the run with env_failed — exactly when a human
// needs the provisioning log, and exactly when it used to vanish with the
// workspace. The capture must happen on that exit path too.
func TestProvisionLogPublishedOnBootstrapFailure(t *testing.T) {
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, loopFlowDoc))

	h.envp.ExecFunc = func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		if strings.Contains(cmd.Script, "git clone") {
			return envport.ExecResult{ExitCode: 1, Output: "fatal: repository not found"}, nil
		}
		return envport.ExecResult{}, nil
	}

	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "loop", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)

	var log string
	for _, sn := range snapshotsFor(t, snaps, runID) {
		if sn.StageID == provisionLogStage && sn.Kind == filestore.KindLog {
			log = snapshotBody(t, snaps, sn.ID)
		}
	}
	if !strings.Contains(log, "git clone") {
		t.Errorf("provision log after bootstrap failure = %q, want the transcript", log)
	}
}

// TestAttemptSnapshotsSurviveRetries is the point of the attempt record:
// attempt 1's output stays inspectable after attempt 2 overwrites the file.
// Before, a retry left nothing behind — the workspace holds one version per
// path and the event store kept only 8 KB tails, so "the plan the human
// rejected" was gone.
func TestAttemptSnapshotsSurviveRetries(t *testing.T) {
	doc := `name: snap
version: 2
parameters: { harness: fake, model: fake/model }
main:
  - { id: plan, type: agent, harness: $harness, model: $model, agent: planner, output: { plan: { to: artifacts/plan.md, type: file } }, input: { failure: { from: edge.failure, type: failure, optional: true } }, on_success: check }
  - { id: check, type: command, run: verify, on_success: done,
      on_fail: { to: plan, max: 1 } }
`
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, doc))

	attempt := 0
	h.agentScript(map[string]func(fake.RunCall) (agentport.AgentResult, error){
		"planner": func(c fake.RunCall) (agentport.AgentResult, error) {
			attempt++
			h.writeFile(t, c.Env, "artifacts/plan.md", fmt.Sprintf("plan revision %d", attempt))
			return agentport.AgentResult{}, nil
		},
	})
	// The check fails once, so the planner runs twice and rewrites the file.
	checks := 0
	h.envp.ExecFunc = func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		if !strings.Contains(cmd.Script, "verify") {
			return envport.ExecResult{}, nil
		}
		checks++
		if checks == 1 {
			return envport.ExecResult{ExitCode: 1, Output: "boom"}, nil
		}
		return envport.ExecResult{}, nil
	}

	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "snap", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)

	// Both revisions are captured, attributed to their attempt, with the
	// role and path in their OWN fields (no OutputName overload).
	want := map[int]string{1: "plan revision 1", 2: "plan revision 2"}
	found := map[int]string{}
	for _, sn := range snapshotsFor(t, snaps, runID) {
		if sn.StageID == "plan" && sn.Kind == filestore.KindOutput {
			found[sn.Attempt] = snapshotBody(t, snaps, sn.ID)
			if sn.Name != "plan" || sn.Path != "artifacts/plan.md" {
				t.Errorf("snapshot name/path = %q/%q, want plan/artifacts/plan.md", sn.Name, sn.Path)
			}
		}
	}
	for iter, body := range want {
		if found[iter] != body {
			t.Errorf("attempt %d snapshot = %q, want %q", iter, found[iter], body)
		}
	}

	// The failing command's whole log is captured too, not just its tail.
	var log string
	for _, sn := range snapshotsFor(t, snaps, runID) {
		if sn.StageID == "check" && sn.Kind == filestore.KindLog {
			log = snapshotBody(t, snaps, sn.ID)
			if sn.Filename != "check.log" {
				t.Errorf("check log named %q, want check.log", sn.Filename)
			}
		}
	}
	if !strings.Contains(log, "boom") {
		t.Errorf("check log = %q, want the command's output", log)
	}

	// Every snapshot is linked from the timeline by reference, never by value.
	published := 0
	for _, ev := range h.events(t, runID) {
		if p, ok := ev.Payload.(*event.SnapshotCaptured); ok {
			published++
			if p.SnapshotID == "" || p.Kind == "" {
				t.Errorf("snapshot_captured carries no id/kind: %+v", p)
			}
		}
	}
	if published < 3 { // 2 plan outputs + at least one log
		t.Errorf("snapshot_captured count = %d, want the outputs and logs of every attempt", published)
	}
}

// A ping's attached files are snapshotted when the ping is RAISED, which is
// what makes the event log's file refs mean anything later: they used to be
// repo-relative paths read live out of the workspace, so an answered ping
// stopped being answerable the moment the workspace was reaped — and
// re-opening one showed the file's CURRENT content, not what was reviewed.
func TestPingAttachmentsAreSnapshotted(t *testing.T) {
	doc := `name: ping
version: 2
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder }
`
	att, snaps, _ := newFiles(t)
	h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, doc))

	runIDCh := make(chan string, 1)
	h.runner.RunFunc = func(_ context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		id := <-runIDCh
		h.writeFile(t, call.Env, "artifacts/dbs.md", "as reviewed")
		p, err := h.e.RaisePing(id, "clarification", "which db?", "", nil, []string{"artifacts/dbs.md"})
		if err != nil {
			return agentport.AgentResult{}, err
		}
		if _, ok := p.Await(context.Background()); !ok {
			return agentport.AgentResult{}, fmt.Errorf("ping was not answered")
		}
		// The agent keeps working and rewrites the very file the human was
		// shown. The record must not follow it.
		h.writeFile(t, call.Env, "artifacts/dbs.md", "rewritten afterwards")
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "ping", testProject)
	if err != nil {
		t.Fatal(err)
	}
	runIDCh <- runID

	p := h.waitPing(t, "clarification")
	if err := h.e.AnswerPing(p.ID, textAnswer("postgres")); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(runID)

	// Captured under the ping, the ref verbatim in Path (its own field).
	pingSnaps, err := snaps.ForPing(context.Background(), p.ID)
	if err != nil || len(pingSnaps) != 1 {
		t.Fatalf("ping snapshots = %+v (%v), want exactly one", pingSnaps, err)
	}
	sn := pingSnaps[0]
	if sn.Kind != filestore.KindPingFile || sn.Path != "artifacts/dbs.md" || sn.Filename != "dbs.md" {
		t.Errorf("snapshot = %+v, want a ping_file named by its ref", sn)
	}

	// The snapshot holds what the human was shown — not the rewrite.
	if got := snapshotBody(t, snaps, sn.ID); got != "as reviewed" {
		t.Errorf("snapshot body = %q, want the content as reviewed", got)
	}

	// And it survives the workspace: destroying the env leaves the record
	// intact (reads go through the store, never the env).
	if err := h.envp.Destroy(context.Background(), envport.EnvID(h.view(t, runID).EnvID)); err != nil {
		t.Fatal(err)
	}
	if got := snapshotBody(t, snaps, sn.ID); got != "as reviewed" {
		t.Errorf("post-destroy read = %q", got)
	}
	// The event carries the ping id — the log alone answers "what did this
	// ping show" (DESIGN-FILES §4).
	linked := false
	for _, ev := range h.events(t, runID) {
		if sc, ok := ev.Payload.(*event.SnapshotCaptured); ok && sc.PingID == p.ID {
			linked = true
			if sc.Path != "artifacts/dbs.md" || sc.Kind != string(filestore.KindPingFile) {
				t.Errorf("snapshot_captured for ping = %+v", sc)
			}
		}
	}
	if !linked {
		t.Error("no snapshot_captured event names the ping")
	}
}

// A ping's file is read up to pingFileTries times when it is captured: the
// capture is its only one, and a workspace that answers badly for a moment
// must not leave the gate's document "not captured" for good. Past the
// tries the gate still opens, without it.
func TestPingFileCaptureTriesAgain(t *testing.T) {
	doc := `name: gated
version: 5
parameters: { harness: fake, model: fake/model }
main:
  - { id: seed, type: command, run: seed }
  - { id: gate, type: human_gate, question: "Approve?", input: { doc: { from: repo:docs/plan.md, type: file } } }
`
	for _, tc := range []struct {
		name  string
		fails int // reads that fail before one succeeds
		snaps int
	}{
		{"nine failures, then the file", pingFileTries - 1, 1},
		{"never readable", pingFileTries + 5, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			att, snaps, _ := newFiles(t)
			h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Attachments, d.Snapshots = att, snaps }, mustFlow(t, doc))
			h.envp.ExecFunc = func(e *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
				if cmd.Script == "seed" {
					e.Files["docs/plan.md"] = []byte("the plan")
				}
				return envport.ExecResult{}, nil
			}
			var reads atomic.Int32
			h.envp.ReadErr = func(path string) error {
				if path != "docs/plan.md" {
					return nil
				}
				if int(reads.Add(1)) <= tc.fails {
					return fmt.Errorf("%s: %w", path, fs.ErrNotExist) // a blip that reads as missing
				}
				return nil
			}
			runID, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: "T"}, "gated", testProject)
			if err != nil {
				t.Fatal(err)
			}
			p := h.waitPing(t, "gate")
			// The ping is open before its files are captured; the gate parks
			// after.
			waitUntil(t, "the gate to park", func() bool {
				_, ok := findPayload[*event.PhaseParked](h.events(t, runID))
				return ok
			})
			pingSnaps, err := snaps.ForPing(context.Background(), p.ID)
			if err != nil || len(pingSnaps) != tc.snaps {
				t.Fatalf("ping snapshots = %+v (%v), want %d", pingSnaps, err, tc.snaps)
			}
			if tc.snaps == 1 && snapshotBody(t, snaps, pingSnaps[0].ID) != "the plan" {
				t.Errorf("captured %q", snapshotBody(t, snaps, pingSnaps[0].ID))
			}
			if got := int(reads.Load()); got != min(tc.fails+1, pingFileTries) {
				t.Errorf("%d reads, want %d", got, min(tc.fails+1, pingFileTries))
			}
			if err := h.e.AnswerPing(p.ID, PingAnswer{Answer: "approve"}); err != nil {
				t.Fatal(err)
			}
			h.e.Wait(runID)
		})
	}
}
