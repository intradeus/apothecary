package httpapi

// A project repository's merge requests as a source of runs, the way the
// tracker's issues are tickets: each open merge request with the runs that
// went through it, and a way to start a run of any flow whose runs are
// started on one (operates_on: merge_request). A merge request is no ticket
// and gets none: its runs are found by what they worked on. Which flow — a
// review, a rebase, anything — is the person's pick; nothing here knows one
// from another.

import (
	"net/http"
	"reflect"
	"strconv"
	"time"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/project/confstore"
	"apothecary/internal/run"
	"apothecary/internal/run/runinput"
	"apothecary/internal/skills"
	"apothecary/internal/workitem/mergerequest"
)

// MRRow is one merge request: what the repository host says of it, what it
// is stacked on, and the runs that went through it here.
type MRRow struct {
	MR repoport.MRInfo `json:"mr"`
	// StackedOn is the open merge request it targets the branch of: it
	// merges into that branch, not the repository's main line.
	StackedOn *repoport.MRBase `json:"stacked_on,omitempty"`
	// Runs is how many runs have it in their data — started on it, or
	// opened it — and Run the newest of them.
	Run  *MRRun `json:"run,omitempty"`
	Runs int    `json:"runs,omitempty"`
}

// MRRun is the newest run on a merge request.
type MRRun struct {
	ID        string    `json:"id"`
	State     run.State `json:"state"`
	Archived  bool      `json:"archived,omitempty"`
	Flow      string    `json:"flow"`
	CreatedAt time.Time `json:"created_at"`
}

// MRRunRequest starts a run on a merge request: of Configuration (an id of
// the workshop's), or a custom start of Flow, or — neither named — the
// workshop's default configuration for merge requests; its flow must start
// its runs on one (operates_on: merge_request). The merge request is in Repo
// ("" = the primary).
type MRRunRequest struct {
	Repo          string            `json:"repo,omitempty"`
	Configuration string            `json:"configuration,omitempty"`
	Flow          string            `json:"flow,omitempty"`
	Params        map[string]string `json:"params,omitempty"`
	// Skillsets to install (seq 0 = latest): the caller's own, or ones the
	// configuration lists. Absent = the configuration's; an empty list = none.
	Skillsets []skills.Ref `json:"skillsets,omitzero"`
}

// MRRunStarted names the run started.
type MRRunStarted struct {
	RunID string `json:"run_id"`
}

// MRListPage is a repository's merge requests matching a list's filters,
// newest first, and the filters its host could not apply: the list is what
// the others select.
type MRListPage struct {
	MRs      []MRRow              `json:"mrs"`
	Warnings []repoport.Unapplied `json:"warnings"`
}

// listProjectMRs is the merge requests of a project's repository: the
// caller's view's filters, if one is named (its repository when repo is
// absent), each replaced by its filter parameter when that is present.
// Without either, the open ones.
func (s *Server) listProjectMRs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	projectID, q := r.PathValue("id"), r.URL.Query()
	var mq repoport.MRQuery
	repo := q.Get("repo")
	if id := q.Get("view"); id != "" {
		v, ok := s.myView(w, r, id, confstore.ViewKindMergeRequests)
		if !ok {
			return
		}
		mq = v.Filters.MRs
		mq.Text = v.Filters.Text
		if !q.Has("repo") {
			repo = v.Filters.Repo
		}
	}
	p := filterParams{q: q}
	if p.mrs(&mq); p.err != nil {
		writeErr(w, http.StatusBadRequest, p.err.Error())
		return
	}
	list, err := s.MRs.ListMRs(ctx, projectID, repo, mq)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// What a row is stacked on is among the open merge requests, whatever
	// the filters kept; without them it is only not said. The zero query
	// is exactly those.
	open := list.MRs
	if !reflect.ValueOf(mq).IsZero() {
		all, _ := s.MRs.ListMRs(ctx, projectID, repo, repoport.MRQuery{})
		open = all.MRs
	}
	byKey, err := s.Runs.ItemRuns(ctx, projectID, mergerequest.Name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := MRListPage{MRs: make([]MRRow, 0, len(list.MRs)), Warnings: nonNilUnapplied(list.Unapplied)}
	for _, mr := range list.MRs {
		out.MRs = append(out.MRs, mrRow(mr, open, byKey[mergerequest.Key(repo, mr.Ref.IID)]))
	}
	writeJSON(w, http.StatusOK, out)
}

// listProjectMRLabels is the labels a project repository's merge requests
// can be filtered by; none from a host that cannot list them.
func (s *Server) listProjectMRLabels(w http.ResponseWriter, r *http.Request) {
	labels, err := s.MRs.Labels(r.Context(), r.PathValue("id"), r.URL.Query().Get("repo"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if labels == nil {
		labels = []string{}
	}
	writeJSON(w, http.StatusOK, labels)
}

// getProjectMR is one merge request, open or not, with its description:
// what a run started on it is given.
func (s *Server) getProjectMR(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	projectID, repo := r.PathValue("id"), r.URL.Query().Get("repo")
	iid, err := strconv.Atoi(r.PathValue("iid"))
	if err != nil || iid <= 0 {
		writeErr(w, http.StatusBadRequest, "iid must be a merge request number")
		return
	}
	mr, err := s.MRs.MR(ctx, projectID, repo, iid)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// What it is stacked on is among the open ones; without them it is
	// only not said.
	open, _ := s.MRs.ListMRs(ctx, projectID, repo, repoport.MRQuery{})
	runs, err := s.Runs.RunsOf(ctx, mergerequest.Ref(projectID, repo, iid))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, mrRow(mr, open.MRs, runs))
}

// mrRow is a merge request with what it is stacked on among open, and the
// newest of the runs that went through it.
func mrRow(mr repoport.MRInfo, open []repoport.MRInfo, runs []run.View) MRRow {
	row := MRRow{MR: mr, StackedOn: repoport.StackedOn(mr.Target, open), Runs: len(runs)}
	for _, v := range runs {
		if row.Run == nil || v.CreatedAt.After(row.Run.CreatedAt) {
			row.Run = &MRRun{ID: v.RunID, State: v.State, Archived: v.ArchivedAt != nil, Flow: v.FlowName, CreatedAt: v.CreatedAt}
		}
	}
	return row
}

func (s *Server) startMRRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	projectID := r.PathValue("id")
	iid, err := strconv.Atoi(r.PathValue("iid"))
	if err != nil || iid <= 0 {
		writeErr(w, http.StatusBadRequest, "iid must be a merge request number")
		return
	}
	var body MRRunRequest
	if !readStartBody(w, r, &body) {
		return
	}
	start, ok := s.personStart(w, r, projectID, body.Configuration, body.Flow)
	if !ok {
		return
	}
	mr, err := s.MRs.MR(ctx, projectID, body.Repo, iid)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := mergerequest.CheckOpen(mr); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// A second run on the merge request while one is still working on it —
	// a double click, or another flow — is refused by the engine: 409
	// naming the run.
	start.Params, start.Skillsets = body.Params, body.Skillsets
	start.MR = &runinput.MR{Repo: body.Repo, IID: iid}
	runID, err := s.Runs.CreateRunWith(ctx, mergerequest.Work(mr), body.Flow, projectID, start)
	if err != nil {
		runStartErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, MRRunStarted{RunID: runID})
}
