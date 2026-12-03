package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/account/authz"
	"apothecary/internal/engine"
	"apothecary/internal/run"
	"apothecary/internal/workspace/envstate"
)

// Runs: listing, reading and the lifecycle verbs (abort, pause, play,
// archive, rerun, retry, rebuild, phases) a person applies to a run.

// runViews is every run's read-model row (run.Reader.All: the store's
// projection when it keeps one, else every log reduced).
func (s *Server) runViews(ctx context.Context) ([]run.View, error) {
	return (&run.Reader{Store: s.Store}).All(ctx)
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	ticket := r.URL.Query().Get("ticket")
	// One snapshot of the reconciler's live-status map (overlaid with any
	// in-flight op) for the whole list — the workspace badge reads env_status
	// to tell a live env from a stopped one, and to show rebuilding/destroying/
	// error transitions (env_id alone can't, see run.View.EnvStatus).
	envStatus := s.EnvState.Badges()
	envDirty := s.EnvState.Dirty()
	// Scoped to what the caller sees (and project/ticket) in the store's
	// query, newest first: a list never reads a run its guard would hide.
	seen, err := s.runsSeen(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	views, err := (&run.Reader{Store: s.Store}).List(r.Context(),
		run.ListFilter{Seen: seen, ProjectID: project, TicketID: ticket})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range views {
		// Overlay may carry a provisioning/error op before env_id exists, so
		// don't gate on EnvID here.
		if st, ok := envStatus[views[i].RunID]; ok {
			views[i].EnvStatus = st
		}
		views[i].EnvDirty = envDirty[views[i].RunID]
	}
	writeJSON(w, http.StatusOK, views)
}

// runsSeen is the runs the caller's lists may hold: its own and those of
// the workshops it may read runs in (authz.Visibility).
func (s *Server) runsSeen(ctx context.Context) (run.Seen, error) {
	v, err := s.visible(ctx, authz.KindRun)
	return run.Seen{UserID: v.UserID, ProjectIDs: v.ProjectIDs}, err
}

// runDetailTail is how much of its log a run's detail carries.
const runDetailTail = 100

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v, ok := s.runView(w, r, id)
	if !ok {
		return
	}
	last, err := s.Store.Tail(r.Context(), id, runDetailTail)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if st, ok := s.EnvState.Badges()[v.RunID]; ok {
		v.EnvStatus = st
	}
	v.EnvDirty = s.EnvState.Dirty()[v.RunID]
	writeJSON(w, http.StatusOK, RunDetail{Run: v, Events: last})
}

func (s *Server) postAbort(w http.ResponseWriter, r *http.Request) {
	// The body is optional: an older client, or the terminal one, that sends
	// nothing aborts without archiving, as before. One it cannot read is a
	// 400 and aborts nothing: the abort cannot be taken back.
	var body AbortRequest
	if !readOptionalJSON(w, r, &body) {
		return
	}

	err := s.Runs.Abort(r.PathValue("id"), body.Archive)
	switch {
	case err != nil && strings.Contains(err.Error(), "not found"):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, engine.ErrRunNotActive):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

// postPause parks an active run (202); 409 when it has no live goroutine.
func (s *Server) getRunPhases(w http.ResponseWriter, r *http.Request) {
	out, err := s.Runs.RunPhases(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// postStartPhase starts a phase by hand (202); 409 when the run is not idle
// or the phase cannot start (parked, past its max, no such merge request).
// The body is optional: {subject} names the checkout whose merge request
// the phase acts on.
func (s *Server) postStartPhase(w http.ResponseWriter, r *http.Request) {
	var body StartPhaseRequest
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	err := s.Runs.StartPhase(r.PathValue("id"), r.PathValue("phase"), body.Subject)
	switch {
	case errors.Is(err, engine.ErrPhaseNotStartable):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

func (s *Server) postPause(w http.ResponseWriter, r *http.Request) {
	err := s.Runs.Pause(r.PathValue("id"))
	switch {
	case errors.Is(err, engine.ErrRunNotActive):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

// postPlay restarts a paused run (202, same id); 409 when active or not
// paused, 404 when unknown.
func (s *Server) postPlay(w http.ResponseWriter, r *http.Request) {
	err := s.Runs.Play(r.Context(), r.PathValue("id"))
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		switch {
		case strings.Contains(msg, "not found"):
			status = http.StatusNotFound
		case strings.Contains(msg, "still active"), strings.Contains(msg, "can be played"):
			status = http.StatusConflict
		}
		writeErr(w, status, msg)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) postArchive(w http.ResponseWriter, r *http.Request) {
	if err := s.Runs.Archive(r.Context(), r.PathValue("id")); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeErr(w, status, err.Error())
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// postRerun starts a terminal run over as a fresh run; 201 carries the
// new run id. 409 when the run is active/non-terminal, or another run of its
// ticket is (run_id names that one), 404 when unknown or the configuration
// named is not the run's workshop's, 403 for a secret the caller may not hand
// the flow or a flow they may not choose (the custom-start rule, held to the
// original's flow when the body names none), 400 when the re-preflight
// refuses (config drifted since the original). The optional body
// {configuration | flow, goal, attachment_ids}
// steers THIS attempt — a rerun after a failure is when a human most wants to
// give direction.
func (s *Server) postRerun(w http.ResponseWriter, r *http.Request) {
	var body RerunRequest
	if !readStartBody(w, r, &body) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	orig, ok := s.runView(w, r, id)
	if !ok {
		return
	}
	// The flow the rerun runs on: the one named, else (no configuration
	// named either) the original's, re-read by name. The custom-start rule
	// holds for it either way; in.Flow stays as the request says, so the
	// rerun keeps the original's values and skillsets.
	effective := body.Flow
	if effective == "" && body.Configuration == "" {
		effective = orig.FlowName
	}
	in, ok := s.personStart(w, r, orig.ProjectID, body.Configuration, effective)
	if !ok {
		return
	}
	in.Flow, in.Goal, in.SourceBranch, in.AttachmentIDs = body.Flow, body.Goal, body.SourceBranch, body.AttachmentIDs
	in.Params, in.MR, in.Skillsets = body.Params, body.MR, body.Skillsets
	newID, err := s.Runs.Rerun(ctx, id, in)
	var busy runBusy
	if errors.As(err, &busy) {
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: err.Error(), RunID: busy.ActiveRunID()})
		return
	}
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, engine.ErrNoConfiguration), strings.Contains(msg, "not found"):
			status = http.StatusNotFound
		case errors.Is(err, engine.ErrSecretsNotAllowed):
			status = http.StatusForbidden
		case strings.Contains(msg, "still active"), strings.Contains(msg, "only terminal"):
			status = http.StatusConflict
		}
		writeErr(w, status, msg)
		return
	}
	writeJSON(w, http.StatusCreated, RunRef{RunID: newID})
}

// postRetry re-enters the failed stage of an abandoned/failed run in its
// existing workspace ("try again") — 202, the run continues under the same
// id. 409 when active/not retryable, 404 when unknown. The run moves to its
// flow's current document only when the caller may hand it the secrets it
// reads (project:secrets on the run's workshop, or a configuration names it).
func (s *Server) postRetry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	maySecrets := false
	if _, projectID, err := s.runOwner(ctx, id); err == nil {
		maySecrets = s.mayIn(ctx, authz.ProjectSecrets, projectID)
	}
	err := s.Runs.RetryRun(ctx, id, maySecrets)
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		switch {
		case strings.Contains(msg, "not found"):
			status = http.StatusNotFound
		case strings.Contains(msg, "still active"), strings.Contains(msg, "can be retried"):
			status = http.StatusConflict
		}
		writeErr(w, status, msg)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// postRebuild recreates the run's workspace container in place (keeps the run
// + its commits, re-runs bootstrap). Blocks until done — the run page shows
// progress via the workspace-log tail and the rebuilding badge.
func (s *Server) postRebuild(w http.ResponseWriter, r *http.Request) {
	// The body is optional: a plain rebuild is the common case, and an older
	// client that sends nothing still gets one.
	var body RebuildRequest
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)

	err := s.Runs.RebuildEnv(r.Context(), r.PathValue("id"), body.NoCache)
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		switch {
		case strings.Contains(msg, "not found"):
			status = http.StatusNotFound
		case errors.Is(err, envstate.ErrInFlight), errors.Is(err, engine.ErrRunActive),
			strings.Contains(msg, "does not support"), strings.Contains(msg, "no workspace"),
			strings.Contains(msg, "no project"):
			status = http.StatusConflict
		}
		writeErr(w, status, msg)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// runRoutes is tickets' runs: create, read, stream and the lifecycle verbs.
func (s *Server) runRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/runs", ID: "listRuns", Tag: tagRuns,
			Summary: "List one's runs, newest first",
			Query: []Param{
				{Name: "project", Doc: "only runs of this project"},
				{Name: "ticket", Doc: "only runs of this ticket"},
			},
			Handler: s.listRuns, Returns: []run.View{}, Action: authz.RunRead,
			Tool: &Tool{Name: "list_runs", Doc: "Runs you can see, newest first, each with its state, ticket, flow and workshop. Narrow it with project (a workshop id) or ticket."}},
		{Method: "GET", Path: "/api/runs/{id}", ID: "getRun", Tag: tagRuns,
			Summary: "One run with the tail of its event log",
			Handler: s.getRun, Returns: RunDetail{}, Scope: ScopeRun, Action: authz.RunRead,
			Tool: &Tool{Name: "get_run", Doc: "One run: its state, stages, attempts, merge requests and the tail of its event log.", Args: map[string]string{"id": "The run's id, from list_runs."}}},
		{Method: "GET", Path: "/api/runs/{id}/wait", ID: "waitRun", Tag: tagRuns,
			Summary: "Wait for a run to change: its state, its open questions, its merge requests",
			Doc: "Answers when the run differs from seen (what an earlier answer returned; none: the run as it is now), or when timeout seconds pass (default 50, at most 55): changed says which. " +
				"A run that has ended answers at once. Pass seen back to wait for the next change without missing one between calls.",
			Query: []Param{
				{Name: "seen", Doc: "the seen an earlier answer returned"},
				{Name: "timeout", Doc: "seconds to wait, 1 to 55 (default 50)", Type: "integer"},
			},
			Handler: s.waitRun, Returns: RunWait{}, Scope: ScopeRun, Action: authz.RunRead,
			Tool: &Tool{Name: "wait_run", Doc: "Wait for a run to change, instead of polling it: its state (running, waiting for a person, done, failed), a question or gate opened for a person, a merge request opened. Answers the run and seen; pass seen back to wait for the next change. changed false: the time ran out (call again) or the run has ended.", Args: map[string]string{"id": "The run's id, from list_runs or start_run."}}},
		{Method: "GET", Path: "/api/runs/{id}/events", ID: "streamRunEvents", Tag: tagRuns,
			Summary: "Server-sent event stream of a run's events",
			Doc:     "Replays from after_seq, then streams live. The stream ends at the event that puts the run in a terminal state; a connection resuming past it stays open for what comes later (a retry, the workspace's teardown).",
			Query:   []Param{{Name: "after_seq", Doc: "resume after this sequence number", Type: "integer"}},
			Handler: s.streamEvents, Produces: "text/event-stream", Scope: ScopeRun, Action: authz.RunRead},
		{Method: "GET", Path: "/api/runs/{id}/logs/{stage}", ID: "getStageLog", Tag: tagRuns,
			Summary: "A stage's captured log (latest attempt)",
			Query:   tailQuery, Handler: s.getLog, Produces: "text/plain", Scope: ScopeRun, Action: authz.RunRead},
		{Method: "GET", Path: "/api/runs/{id}/workspace-log", ID: "getWorkspaceLog", Tag: tagWorkspace,
			Summary: "A range of the workspace's live exec log",
			Doc:     "Without from: the last n bytes. With from: up to n bytes from that offset — the end of the last read, to keep up, or a range ending at the start of what is on screen, to go back. A size below the offset kept up to means the log was replaced: read the tail again.",
			Query: []Param{
				{Name: "from", Doc: "byte offset to read from (default: the tail)", Type: "integer"},
				{Name: "n", Doc: "bytes to read (default 64 KiB, at most 8 MiB)", Type: "integer"},
			},
			Handler: s.getWorkspaceLog, Returns: WorkspaceLog{}, Scope: ScopeRun, Action: authz.RunRead},

		{Method: "POST", Path: "/api/runs/{id}/abort", ID: "abortRun", Tag: tagRuns,
			Summary: "Stop a run for good",
			Doc:     "archive archives the run too once it is abandoned, destroying its workspace; without it the workspace stays until the run is archived. The body is optional: none aborts without archiving. 400 for a body that is not one AbortRequest, and the run is not aborted.",
			Handler: s.postAbort, Body: AbortRequest{}, BodyOptional: true, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate,
			Tool: &Tool{Name: "abort_run", Doc: "Stop a run for good. It cannot be resumed; its workspace stays until it is archived, unless archive asks for that too.",
				Args: map[string]string{"id": "The run's id, from list_runs or start_run.", "archive": "Also archive the run once it is abandoned, destroying its workspace (default false)."}, Destructive: true}},
		{Method: "GET", Path: "/api/runs/{id}/phases", ID: "getRunPhases", Tag: tagRuns,
			Summary: "Every phase of the run's flow: what opens it, its runs per merge request, its live run and the signals holding for it",
			Handler: s.getRunPhases, Returns: []engine.PhaseInfo{}, Scope: ScopeRun, Action: authz.RunRead},
		{Method: "POST", Path: "/api/runs/{id}/phases/{phase}/start", ID: "startPhase", Tag: tagRuns,
			Summary: "Start a phase now, by hand",
			Doc:     "Only while the cursor is at the hub: no chain is running or parked at a wait point. The phase's signal need not hold — a person's start is its own decision — and its max still applies. Acts on the named checkout's merge request, else the run's single open one, else on none.",
			Body:    StartPhaseRequest{}, Handler: s.postStartPhase, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate},
		{Method: "POST", Path: "/api/runs/{id}/pause", ID: "pauseRun", Tag: tagRuns,
			Summary: "Park a run; nothing moves until play",
			Doc:     "Works on a run that is parked waiting for an answer too: pausing one says it must not pick up when the answer lands.",
			Handler: s.postPause, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate,
			Tool: &Tool{Name: "pause_run", Doc: "Park a run: nothing moves until resume_run. A run waiting for an answer stays parked when the answer lands.", Args: map[string]string{"id": "The run's id, from list_runs or start_run."}}},
		{Method: "POST", Path: "/api/runs/{id}/play", ID: "playRun", Tag: tagRuns,
			Summary: "Continue a paused run where it left off",
			Handler: s.postPlay, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate,
			Tool: &Tool{Name: "resume_run", Doc: "Continue a paused run where it left off.", Args: map[string]string{"id": "The run's id, from list_runs or start_run."}}},
		{Method: "POST", Path: "/api/runs/{id}/archive", ID: "archiveRun", Tag: tagRuns,
			Summary: "Archive a finished run and destroy its workspace",
			Doc: "The destroy outlives the request. One that fails is recorded on the run (env_destroy_failed, env_destroy_error) " +
				"and retried by the reaper; archiving an archived run that still has a workspace retries it now, and answers 409 with the reason when it fails again.",
			Handler: s.postArchive, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate},
		{Method: "POST", Path: "/api/runs/{id}/retry", ID: "retryRun", Tag: tagRuns,
			Summary: "Try again: re-enter the failed stage in the same workspace",
			Doc:     "The run moves to its flow's current document when that still takes its values — unless the document now reads a workshop secret the pinned one did not and the caller holds no project:secrets (and no configuration of the workshop names the flow): then it keeps its pinned one.",
			Handler: s.postRetry, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate,
			Tool: &Tool{Name: "retry_run", Doc: "Try a failed run again: it re-enters its failed stage in the same workspace, on its flow's current document when that still fits (and reads no secret you may not hand it), else the one it ran.", Args: map[string]string{"id": "The run's id, from list_runs or start_run."}}},
		{Method: "POST", Path: "/api/runs/{id}/rerun", ID: "rerunRun", Tag: tagRuns,
			Summary: "Run the ticket again as a new run in a fresh workspace",
			Doc:     "An empty body runs it as the original ran, its configuration recorded again. configuration runs that configuration of the run's workshop as it is now (another workshop's is 404); flow is a custom start, under the custom-start and secrets rules of a start; not both (400). Without either, the original's flow is held to the custom-start rule as if named (403 for a caller without project:author when no configuration names it and it is no built-in). Unknown body fields are 400.",
			Handler: s.postRerun, Body: RerunRequest{}, Returns: RunRef{}, Status: http.StatusCreated, Scope: ScopeRun, Action: authz.RunOperate},
		{Method: "POST", Path: "/api/runs/{id}/rebuild", ID: "rebuildWorkspace", Tag: tagWorkspace,
			Summary: "Recreate the run's container in place, keeping the checkout",
			Doc:     "no_cache rebuilds the image from scratch — for the staleness a cache key cannot see, like a floating base tag that moved.",
			Handler: s.postRebuild, Body: RebuildRequest{}, Status: http.StatusAccepted, Scope: ScopeRun, Action: authz.RunOperate},
	}
}

// RunWait is a run as wait_run leaves it.
type RunWait struct {
	Run run.View `json:"run"`
	// Changed: the run differs from what the caller saw. false: the time
	// ran out, or the run had ended.
	Changed bool `json:"changed"`
	// Seen is what the caller has now seen: pass it back to wait for the
	// next change.
	Seen string `json:"seen"`
}

// waitDefault and waitMax bound one wait: under the minute an MCP client
// gives a call by default, as a ping's long poll is.
const (
	waitDefault = 50 * time.Second
	waitMax     = 55 * time.Second
)

// waitKey is what a wait watches of a run: its state, the questions open
// for a person, its merge requests, a take-over.
func waitKey(v run.View) string {
	var b strings.Builder
	b.WriteString(string(v.State))
	b.WriteString("|pings=")
	b.WriteString(strings.Join(v.OpenPings, ","))
	b.WriteString("|mrs=")
	for _, m := range v.MRs {
		b.WriteString(m.URL)
		b.WriteString(",")
	}
	if v.Hold != nil {
		b.WriteString("|held")
	}
	return b.String()
}

func (s *Server) waitRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	timeout := waitDefault
	if q := r.URL.Query().Get("timeout"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || time.Duration(n)*time.Second > waitMax {
			writeErr(w, http.StatusBadRequest, "timeout is 1 to 55 seconds")
			return
		}
		timeout = time.Duration(n) * time.Second
	}
	// Where the log is before the run is read: an event landing between the
	// two is then replayed by the watch, not skipped.
	last, err := s.Store.Tail(r.Context(), id, 1)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	v, ok := s.runView(w, r, id)
	if !ok {
		return
	}
	seen := r.URL.Query().Get("seen")
	if seen == "" {
		seen = waitKey(v)
	}
	answer := func(v run.View) {
		writeJSON(w, http.StatusOK, RunWait{Run: v, Changed: waitKey(v) != seen, Seen: waitKey(v)})
	}
	if waitKey(v) != seen || v.State.Terminal() {
		answer(v)
		return
	}
	var after int64
	if len(last) > 0 {
		after = last[len(last)-1].Seq
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	evs, err := s.Store.Watch(ctx, id, after)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	reread := func() (run.View, bool) {
		nv, ok := s.runView(w, r, id)
		return nv, ok
	}
	for {
		select {
		case _, open := <-evs:
			if !open {
				// Cancelled (the time ran out, the caller left) or behind:
				// the run as it is now says which.
				if nv, ok := reread(); ok {
					answer(nv)
				}
				return
			}
			nv, ok := reread()
			if !ok {
				return
			}
			if waitKey(nv) != seen || nv.State.Terminal() {
				answer(nv)
				return
			}
		case <-s.draining():
			if nv, ok := reread(); ok {
				answer(nv)
			}
			return
		}
	}
}
