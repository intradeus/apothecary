package engine

// Capture: workspace → record (DESIGN-FILES §5.2). Everything the engine
// keeps from a workspace crosses HERE — scrubbed by construction (snapshots
// outlive the workspace security boundary), captured into the filestore, and
// linked to the run's timeline with a snapshot_captured event that carries
// everything a projection rebuild needs.
//
// Best-effort throughout: an audit trail must never be able to fail a run.
// Capture is part of RECORDING (unconditional, at attempt end); the output
// contract check is part of ROUTING (conditional, after) — a failed attempt's
// partial outputs are exactly what the human debugging it wants (§4).

import (
	"errors"
	"path"
	"time"

	"apothecary/internal/flow"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/logs"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run/event"
)

// capture is the one funnel: scrub → store → snapshot_captured. The caller
// sets an output's port type on snap (Type; "" for a log or a ping file),
// and the event copies it from the stored row, so the two cannot disagree.
// Both failure modes are warn-only.
func (x *exec) capture(snap filestore.Snapshot, data []byte) {
	if x.e.snapshots == nil {
		return
	}
	snap.RunID = x.rs.RunID
	stored, err := x.e.snapshots.Capture(x.bg, snap, x.redact.Scrub, data)
	if err != nil {
		x.e.log.WarnContext(x.bg, "capturing snapshot", logs.RunID, x.rs.RunID, logs.StageID, snap.StageID, "kind", snap.Kind, "err", err)
		return
	}
	if err := x.append(&event.SnapshotCaptured{
		StageID:    stored.StageID,
		Attempt:    stored.Attempt,
		Kind:       string(stored.Kind),
		Name:       stored.Name,
		PortType:   stored.Type,
		Path:       stored.Path,
		PingID:     stored.PingID,
		SnapshotID: stored.ID,
		Filename:   stored.Filename,
		Mime:       stored.Mime,
		SHA256:     stored.SHA256,
		Size:       stored.Size,
		Truncated:  stored.Truncated,
	}); err != nil {
		x.e.log.WarnContext(x.bg, "recording snapshot", logs.RunID, x.rs.RunID, logs.StageID, snap.StageID, "err", err)
	}
}

// publishOutputs captures a stage attempt's declared outputs. Called on BOTH
// outcomes — with M18's delete-before-attempt, anything present here was
// written by the attempt that just ran, so a snapshot can never be polluted
// by a stale file from an earlier one.
func (x *exec) publishOutputs(st *flow.Stage, iter int, bindings []flow.Port) {
	if x.e.snapshots == nil {
		return
	}
	for _, b := range bindings {
		if b.Value == "" || flow.IsEngineSource(b.Value) {
			continue
		}
		if b.Type == agentspec.TypeFiles {
			x.publishDir(st, iter, b)
			continue
		}
		data, err := x.readFile(b.Value)
		if err != nil {
			continue // never written: the output contract reports it
		}
		x.capture(filestore.Snapshot{
			Kind: filestore.KindOutput, StageID: st.ID, Attempt: iter,
			Name: b.Name, Type: b.Type, Path: b.Value, Filename: path.Base(b.Value),
		}, data)
	}
}

// publishDir captures each file a files output holds, as one output snapshot
// per file under the port's name — the first attachmentMaxFiles of them, and
// none past attachmentMaxBytes: the store tail-truncates what is too big,
// which keeps a log readable and ruins an image, so a file that large is
// left out (and logged) rather than kept broken.
func (x *exec) publishDir(st *flow.Stage, iter int, b flow.Port) {
	files, err := x.dirFiles(b.Value)
	if err != nil {
		x.e.log.WarnContext(x.bg, "listing a files output", logs.RunID, x.rs.RunID, logs.StageID, st.ID, "path", b.Value, "err", err)
	}
	for i, f := range files {
		if i == attachmentMaxFiles {
			x.e.log.WarnContext(x.bg, "files output holds more files than are captured", logs.RunID, x.rs.RunID, logs.StageID, st.ID,
				"path", b.Value, "files", len(files), "captured", attachmentMaxFiles)
			break
		}
		if f.Size > attachmentMaxBytes {
			x.e.log.WarnContext(x.bg, "file too large to capture", logs.RunID, x.rs.RunID, logs.StageID, st.ID, "path", f.Path, "size", f.Size)
			continue
		}
		data, err := x.readFile(f.Path)
		if err != nil {
			continue
		}
		x.capture(filestore.Snapshot{
			Kind: filestore.KindOutput, StageID: st.ID, Attempt: iter,
			Name: b.Name, Type: b.Type, Path: f.Path, Filename: path.Base(f.Path),
		}, data)
	}
}

// publishLog captures what an attempt printed. Published on success too, not
// only on failure: a passing attempt's log is part of the record. The 8 KB
// tails on stage_failed / edge_taken stay what they are — a replay-cheap
// inline preview and the prompt feed — with the whole log one link away.
// It is named after its stage alone (review.log; the provisioning log
// _provision.log): like an output, the file keeps a name of its own, and its
// attempt's reference stands beside it.
func (x *exec) publishLog(stageID string, attempt int, output string) {
	if x.e.snapshots == nil || output == "" {
		return
	}
	x.capture(filestore.Snapshot{
		Kind: filestore.KindLog, StageID: stageID, Attempt: attempt,
		Filename: stageID + ".log",
	}, []byte(output))
}

// provisionLogStage is the pseudo-stage id the provisioning log is filed
// under — the snapshot's StageID, the runs-dir log filename and the
// /logs/{stage} path all use it. The leading underscore keeps it outside the
// flow grammar's stage-id slug (ids must start with a letter), so it can
// never collide with a real stage's logs.
const provisionLogStage = "_provision"

// provisionLogTail bounds how much of the workspace exec log one capture
// reads; Capture tail-truncates further to the store's own limit.
const provisionLogTail = 1 << 20

// publishProvisionLog persists the workspace exec log as it stands when
// provisioning ends: the clone + container build + bootstrap output that
// otherwise lives only in the adapter's exec.log and dies with the workspace
// (Destroy removes the run folder). Deferred from ensureEnv on every exit
// path past its Provision call — env_ready, env_failed and an abort mid-build
// all leave the same durable record a stage attempt gets. envName is the
// deterministic workspace name, which is the exec-log key even when Provision
// itself failed (rs.envID still empty).
func (x *exec) publishProvisionLog(envName string) {
	tailer, ok := x.res.Envp.(envport.ExecLogTailer)
	if !ok {
		return
	}
	env := x.rs.EnvID
	if env == "" {
		env = envport.EnvID(envName)
	}
	chunk, err := tailer.ReadExecLog(x.bg, env, -1, provisionLogTail)
	out := chunk.Data
	if err != nil || len(out) == 0 {
		return
	}
	// The next provisioning log's number; its snapshot_captured records it
	// (the fold keeps the pseudo-stage's counter from there).
	x.publishLog(provisionLogStage, x.rs.Attempts[provisionLogStage]+1, string(out))
}

// publishPingFiles snapshots the workspace files attached to a ping, at the
// moment the ping is raised. Two things this buys: the attachment survives
// the workspace (an answered ping stays answerable after the reaper), and it
// is pinned to WHAT THE HUMAN WAS SHOWN — the agent resumes the moment the
// ping is answered and must not retroactively change the document a decision
// was recorded against.
//
// This is the file's only capture: one that fails leaves the ping showing
// "not captured" for good, its document unreviewable. So each file is read
// up to pingFileTries times (readPingFile) before it is given up on.
func (x *exec) publishPingFiles(p *Ping, stageID string) {
	if x.e.snapshots == nil || x.rs.EnvID == "" {
		return
	}
	for _, ref := range p.Files {
		data, err := x.readPingFile(ref)
		if err != nil {
			x.e.log.WarnContext(x.bg, "snapshotting ping file", logs.RunID, x.rs.RunID, "ping", p.ID, "ref", ref,
				"tries", pingFileTries, "err", err)
			continue
		}
		x.capture(filestore.Snapshot{
			Kind: filestore.KindPingFile, StageID: stageID, PingID: p.ID,
			Path: ref, Filename: path.Base(ref),
		}, data)
	}
}

// pingFileTries bounds the reads of one ping file at its capture.
const pingFileTries = 10

// readPingFile reads a ping's file for its capture, up to pingFileTries
// times, Config.PingFileRetry apart. Every failure but an escape is tried
// again — "not there" included: a gate's file was just checked written by
// the stage before it, and a workspace that answers badly can say a file is
// missing that is there (run 01M8PP1ZZ5MH43G5SZT7ST6WKT's plan.html). An
// escape is the path's own answer, the same each time. Each read is itself
// tried again by the adapter when the workspace does not answer at all.
func (x *exec) readPingFile(ref string) ([]byte, error) {
	var err error
	for try := range pingFileTries {
		if try > 0 {
			select {
			case <-x.ctx.Done():
				return nil, err
			case <-time.After(x.e.cfg.PingFileRetry):
			}
		}
		var data []byte
		if data, err = x.readFile(ref); err == nil {
			return data, nil
		}
		if errors.Is(err, envport.ErrOutsideCheckout) {
			return nil, err
		}
	}
	return nil, err
}
