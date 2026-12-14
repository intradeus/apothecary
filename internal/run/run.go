// Package run holds the run lifecycle (DESIGN.md §2) and the runs read-model
// projection (§6): a pure reduction over a run's events, rebuildable at any
// time (apothecaryd rebuild-projections) and reused by crash recovery.
package run

import (
	"context"
	"time"

	"apothecary/internal/run/event"
)

type State string

const (
	Pending        State = "pending"
	Provisioning   State = "provisioning"
	Running        State = "running"
	WaitingOnHuman State = "waiting_on_human"
	// InReview: a run between phases, its merge requests open — the
	// reviewers have it, and watchers start when their signals hold.
	// Non-terminal; the run ends from its merge requests.
	InReview State = "in_review"
	// Paused is non-terminal but NOT auto-recovered on boot: the user
	// pressed pause; only run_unpaused (play) or an abort moves it on.
	Paused    State = "paused"
	Completed State = "completed"
	Abandoned State = "abandoned"
	Failed    State = "failed"
)

// Terminal reports whether the state is an outcome: the run has ended and
// only archiving (View.ArchivedAt, a flag beside the state) is left to it.
func (s State) Terminal() bool {
	return s == Completed || s == Abandoned || s == Failed
}

// View is the runs read-model row (§6): a projection, updated in the same
// transaction as each append in the Postgres store.
type View struct {
	RunID     string `json:"run_id"`
	ProjectID string `json:"project_id,omitempty"` // DESIGN2 §6.3; "" on pre-v2 runs
	// UserID is the owner (from run_created): whose list the run is on, and
	// who may act on it. A projected column, for the per-user list.
	UserID      string `json:"user_id,omitempty"`
	TicketID    string `json:"ticket_id,omitempty"` // parent ticket; "" on pre-ticket/direct runs
	State       State  `json:"state"`
	TicketTitle string `json:"ticket_title"`
	TicketGoal  string `json:"-"` // not a read-model column; carried for prompt assembly on recovery
	// TicketChangeType is the ticket's kind of change (trackerport.ChangeType) as
	// the run started; "" on runs older than change types.
	TicketChangeType string `json:"ticket_change_type,omitempty"`
	// RunGoal is this attempt's extra direction (additive to TicketGoal).
	RunGoal string `json:"run_goal,omitempty"`
	// TicketAttachmentIDs are the parent ticket's attachments, snapshotted at
	// run start; carried for prompt assembly + delivery (not a column).
	TicketAttachmentIDs []string `json:"-"`
	// TicketKey/TicketURL name the remote tracker issue the ticket stands for
	// ("PROJ-123" and its page), for the run page; empty on a ticket of the
	// internal tracker. TicketSourceID/Kind are that issue's integration and
	// vendor — engine-side only, like TicketGoal.
	TicketKey        string `json:"ticket_key,omitempty"`
	TicketURL        string `json:"ticket_url,omitempty"`
	TicketSourceID   string `json:"-"`
	TicketSourceKind string `json:"-"`
	FlowName         string `json:"flow_name"`
	FlowHash         string `json:"flow_hash"`
	CurrentStage     string `json:"current_stage,omitempty"`
	Branch           string `json:"branch,omitempty"`        // the run's actual git branch (from RunCreated)
	BranchBase       string `json:"branch_base,omitempty"`   // branch stem before the per-run suffix
	SourceBranch     string `json:"source_branch,omitempty"` // branch this run forks off from (origin/<SourceBranch>)
	// Params are the parameter values the run runs with and StartedBy who
	// created it (both from run_created).
	Params    map[string]string `json:"params,omitempty"`
	StartedBy string            `json:"started_by,omitempty"`
	// AutomationID is the automation that created the run ("" = none did).
	AutomationID string `json:"automation_id,omitempty"`
	// Skillsets are the skillset versions the run installs (run_created).
	// In the view JSON so the skill library can tell a pinned skillset from
	// a deletable one.
	Skillsets []event.SkillsetPin `json:"skillsets,omitempty"`
	// Configuration is the workshop configuration the run was started with
	// (run_created); nil for a flow named by hand.
	Configuration *event.RunConfiguration `json:"configuration,omitempty"`
	MRURL         string                  `json:"mr_url,omitempty"`
	// MRs are every merge request the run opened (a multi-repo run has one
	// per changed repo), in creation order;
	// MRURL is the first. Checkouts are the run's repositories. Neither is a
	// read-model column: they are reduced from events on the detail path.
	MRs       []MRView         `json:"mrs,omitempty"`
	Checkouts []event.Checkout `json:"checkouts,omitempty"`
	// Adopted is the merge request the run was created on, if it was.
	Adopted *event.AdoptedMR `json:"adopted,omitempty"`
	// Phase is the phase in progress — or the last one, while Idle — and
	// PhaseSubject the checkout it acts on ("" for a main chain started on
	// a ticket). Not
	// read-model columns.
	Phase        string `json:"phase,omitempty"`
	PhaseSubject string `json:"phase_subject,omitempty"`
	Idle         bool   `json:"idle,omitempty"`
	// OpenPings are the pings raised and not yet answered: what keeps an
	// idle run reading waiting_on_human when a phase run is parked on a
	// decision while another phase ran.
	OpenPings []string `json:"open_pings,omitempty"`
	EnvID     string   `json:"env_id,omitempty"`
	// EnvStatus is the reconciled LIVE container status (running/starting/
	// stopped/absent/broken — up but refusing exec, a rebuild replaces it —
	// or unknown when the probe failed) — NOT a projected column and never set by Apply. The
	// read path fills it from the engine's reconciler so the workspace badge
	// can tell a live env from one stopped/removed out-of-band; empty means
	// "not reconciled" and the UI falls back to the env_id liveness guess.
	EnvStatus string `json:"env_status,omitempty"`
	// EnvDirty: the workspace's devcontainer configuration changed since its
	// container was built (a rebuild would pick it up). Like EnvStatus, live
	// state from the reconciler, never a projected column.
	EnvDirty bool `json:"env_dirty,omitempty"`
	// Hold is the take-over in force: a human holds the running agent's
	// session (hold_taken without its hold_released). What it has banked so
	// far is every parked leg's spend; the live leg lands with the release.
	Hold *HoldView `json:"hold,omitempty"`
	// Dormant: the run has no loop goroutine and none is owed to it until
	// something wakes it (play, or the answer it is waiting for). NOT a
	// projected column — recovery, pause/play and the answer path all derive
	// it by folding events, and nothing outside the engine needs it.
	//
	// Orthogonal to State on purpose: a run parked on a human reads
	// waiting_on_human AND is dormant, which is what lets the engine free its
	// concurrency slot without the UI claiming someone paused it.
	Dormant bool `json:"-"`
	// Rebuilding: an env_rebuild_started with no completion or failure after
	// it. Only ever true between the two halves of one RebuildEnv call — or
	// when the process died in between, which is what recovery closes.
	Rebuilding bool `json:"-"`
	// ProvisionFailed: the run ended on env_failed — its workspace never came
	// up (or never came back). Retry provisions it again (event.RunRetried
	// Provision).
	ProvisionFailed bool `json:"provision_failed,omitempty"`
	// CapacityWait is why the run waits for capacity — no machine had room
	// for its sandbox; the scheduler's words — since CapacityWaitSince
	// (event.EnvCapacityWait). The run stays provisioning and holds no
	// concurrency slot; its sandbox coming up, its provisioning failing, a
	// pause or its end clear both.
	CapacityWait      string     `json:"capacity_wait,omitempty"`
	CapacityWaitSince *time.Time `json:"capacity_wait_since,omitempty"`
	// EnvDestroyError: the last destroy of EnvID failed with this (an
	// env_destroy_failed no env_destroyed has followed). The environment is
	// still there: it counts against the cap, and the reaper retries it.
	EnvDestroyError string `json:"env_destroy_error,omitempty"`
	// ArchivedAt: when the run was archived (event.RunArchived) — its
	// workspace destroyed and the run moved out of the way. A flag beside
	// State, which keeps the outcome; nil while the run is not archived.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	// PauseReason/PauseNote say why a paused run is paused (event.RunPaused):
	// "user" for the button, "budget" when the engine stopped it at the
	// flow's budget, with the line that tripped. Cleared by play.
	PauseReason string    `json:"pause_reason,omitempty"`
	PauseNote   string    `json:"pause_note,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Facts are the run's analytics (where its time went, what it spent),
	// folded beside the view. In the view JSON so they round-trip through
	// runs.view and an incremental fold picks up where the last left off.
	Facts Facts `json:"facts"`
}

// HoldView is a take-over as the run page and the runs list show it.
type HoldView struct {
	StageID  string    `json:"stage_id"`
	Attempt  int       `json:"attempt,omitempty"`
	UserID   string    `json:"user_id,omitempty"`
	Since    time.Time `json:"since"`
	Turns    int       `json:"turns,omitempty"`
	Messages int       `json:"messages,omitempty"`
	CostUSD  float64   `json:"cost_usd,omitempty"`
}

// MRView is one merge request as the run page shows it.
type MRView struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Target string `json:"target,omitempty"`
	URL    string `json:"url"`
	IID    int    `json:"iid"`
	// Author is set on a merge request someone else opened, which the run
	// was created on.
	Author string `json:"author,omitempty"`
}

// Reduce projects a run's ordered event slice into its read-model row.
func Reduce(events []event.Event) View {
	var v View
	for i := range events {
		Apply(&v, &events[i])
	}
	return v
}

// Apply folds one event into the view (exported so the Postgres store can
// update the projection incrementally in the append transaction).
func Apply(v *View, e *event.Event) {
	if v.RunID == "" {
		v.RunID = e.RunID
	}
	if e.Payload == nil || !housekeeping[e.Payload.EventType()] {
		v.UpdatedAt = e.TS
	}
	v.Facts.accrue(v, e)
	switch p := e.Payload.(type) {
	case *event.RunCreated:
		v.State = Pending
		v.ProjectID = p.ProjectID
		v.UserID = p.UserID
		v.TicketID = p.TicketID
		v.TicketTitle = p.TicketTitle
		v.TicketGoal = p.TicketGoal
		v.TicketChangeType = p.TicketChangeType
		v.RunGoal = p.RunGoal
		v.TicketAttachmentIDs = p.TicketAttachmentIDs
		v.TicketSourceID = p.TicketSourceID
		v.TicketSourceKind = p.TicketSourceKind
		v.TicketKey = p.TicketSourceKey
		v.TicketURL = p.TicketSourceURL
		v.FlowName = p.FlowName
		v.FlowHash = p.FlowHash
		v.Branch = p.Branch
		v.BranchBase = p.BranchBase
		v.SourceBranch = p.SourceBranch
		v.Params = p.Params
		v.StartedBy = p.By
		v.AutomationID = p.Automation
		if len(p.Skillsets) > 0 {
			v.Skillsets = append([]event.SkillsetPin(nil), p.Skillsets...)
		}
		if p.Configuration != nil {
			c := *p.Configuration
			v.Configuration = &c
		}
		if len(p.Checkouts) > 0 {
			v.Checkouts = append([]event.Checkout(nil), p.Checkouts...)
		} else {
			v.Checkouts = []event.Checkout{{Name: event.PrimaryCheckoutName, Dir: event.PrimaryCheckoutDir,
				URL: p.RepoURL, Branch: p.Branch, Source: p.SourceBranch, Primary: true}}
		}
		// A run created on someone's merge request has it from the start.
		if m := p.MR; m != nil {
			v.Adopted = m
			for _, co := range v.Checkouts {
				if co.Name == m.Repo {
					v.MRs = append(v.MRs, MRView{Repo: m.Repo, Branch: co.Branch, Target: co.Source, URL: m.URL, IID: m.IID, Author: m.Author})
				}
			}
			if len(v.MRs) > 0 {
				v.MRURL = v.MRs[0].URL
			}
		}
		v.CreatedAt = e.TS
	case *event.EnvRequested:
		v.State = Provisioning
	case *event.EnvReady:
		v.State = Running
		v.EnvID = p.EnvID
		v.ProvisionFailed = false
		v.EnvDestroyError = ""
		v.clearCapacityWait()
	case *event.EnvFailed:
		v.State = Failed
		v.ProvisionFailed = true
		if p.EnvID != "" {
			v.EnvID = p.EnvID
		}
		v.clearCapacityWait()
	case *event.EnvCapacityWait:
		// A run waiting for capacity is provisioning, whatever it read
		// before: a run played back after a pause re-enters its wait as
		// running (its env_requested is on the log already). The wait
		// began at the first; a changed message keeps it.
		v.State = Provisioning
		v.CapacityWait = p.Message
		if v.CapacityWaitSince == nil {
			ts := e.TS
			v.CapacityWaitSince = &ts
		}
	case *event.StageStarted:
		v.CurrentStage = p.StageID
		// A stage that runs before any workspace exists (a remote tracker
		// action first in the flow) is still the run working: pending means
		// "queued, never started", and recovery would re-queue it as such.
		if v.State == Pending {
			v.State = Running
		}
	case *event.PingRaised:
		v.State = WaitingOnHuman
		v.OpenPings = append(v.OpenPings, p.PingID)
	case *event.PingAnswered:
		for i, id := range v.OpenPings {
			if id == p.PingID {
				v.OpenPings = append(v.OpenPings[:i], v.OpenPings[i+1:]...)
				break
			}
		}
		// An answer puts a run back to work — unless it has no loop to put
		// back: a parked run keeps waiting until something wakes it, and a
		// run a human paused keeps its pause. Claiming "running" for either
		// would be the projection inventing activity that is not happening.
		switch {
		case v.Dormant:
		case v.Idle:
			// A phase confirmation answered between phases: back to review
			// (an approval's phase_started moves it on).
			v.State = InReview
		default:
			v.State = Running
		}
	case *event.MRCreated:
		repo := p.Repo
		if repo == "" {
			repo = event.PrimaryCheckoutName
		}
		replaced := false
		for i := range v.MRs {
			if v.MRs[i].Repo == repo && v.MRs[i].Branch == p.Branch {
				v.MRs[i] = MRView{Repo: repo, Branch: p.Branch, Target: p.Target, URL: p.MRURL, IID: p.MRIID}
				replaced = true
			}
		}
		if !replaced {
			v.MRs = append(v.MRs, MRView{Repo: repo, Branch: p.Branch, Target: p.Target, URL: p.MRURL, IID: p.MRIID})
		}
		v.MRURL = v.MRs[0].URL
	case *event.PhaseStarted:
		v.Phase, v.PhaseSubject, v.Idle = p.Phase, p.Subject, false
		if v.State == InReview || v.State == WaitingOnHuman {
			v.State = Running
		}
	case *event.PhaseCompleted:
		v.Idle = true
		switch {
		case len(v.OpenPings) > 0:
			v.State = WaitingOnHuman // a decision still open (a parked gate)
		case len(v.MRs) > 0:
			v.State = InReview
		}
	case *event.PhaseParked:
		// Parked at a wait point: idle for every other phase; waiting on a
		// person when a decision is open, in review when a merge request
		// is what it waits on.
		v.Idle = true
		switch {
		case len(v.OpenPings) > 0:
			v.State = WaitingOnHuman
		case len(v.MRs) > 0 && v.State == Running:
			v.State = InReview
		}
	case *event.PhaseResumed:
		v.Phase, v.PhaseSubject, v.Idle = p.Phase, p.Subject, false
		if v.State == InReview || v.State == WaitingOnHuman {
			v.State = Running
		}
	case *event.PhaseDeclined:
		if v.Idle && v.State == WaitingOnHuman {
			v.State = InReview
		}
	case *event.RunCompleted:
		v.State = Completed
		v.Hold = nil
		v.clearCapacityWait()
	case *event.RunAbandoned:
		v.State = Abandoned
		v.Hold = nil
		v.clearCapacityWait()
	case *event.RunFailed:
		v.State = Failed
		v.Hold = nil
		v.clearCapacityWait()
	case *event.RunArchived:
		// Archiving is cleanup, not an outcome: State keeps how the run
		// ended. The first archive is when it was archived; a retry of the
		// destroy re-archives without moving it.
		if v.ArchivedAt == nil {
			ts := e.TS
			v.ArchivedAt = &ts
		}
		v.Hold = nil
	case *event.RunRetried:
		// Back to work: re-entering StageID in the same workspace. The env
		// persisted (abandoned/failed runs are never reaped).
		v.State = Running
		v.ProvisionFailed = false
		if p.StageID != "" { // a provisioning retry may have no stage yet
			v.CurrentStage = p.StageID
		}
		// "Try again" re-pins the run to the flow version resume saw, so an
		// edit made to fix the failure actually takes effect (PLAN5 M19).
		if p.FlowHash != "" {
			v.FlowHash = p.FlowHash
		}
	case *event.StagePaused:
		// An attempt parking on an open question and picking up again. State
		// is driven by the ping events that bracket it (ping_raised →
		// waiting_on_human, ping_answered → running), so touching it here
		// would only fight them: a pause recorded after its answer already
		// landed would drag a running run back to waiting.
		//
		// A park on the holder of a take-over has no ping: the state is set
		// here, and its leg's spend is banked on the hold.
		if p.Reason == event.PauseHeld {
			v.State = WaitingOnHuman
			if v.Hold != nil && p.Hold != nil {
				v.Hold.Turns += p.Hold.Turns
				v.Hold.Messages += p.Hold.Messages
				if p.Hold.Usage != nil {
					v.Hold.CostUSD += p.Hold.Usage.CostUSD
				}
			}
		}
	case *event.StageResumed:
		if p.Reason == event.ResumeMessage || p.Reason == event.ResumeReleased {
			v.State = Running
		}
	case *event.HoldTaken:
		v.Hold = &HoldView{StageID: p.StageID, Attempt: p.Attempt, UserID: p.UserID, Since: e.TS}
	case *event.HoldReleased:
		v.Hold = nil
	case *event.RunPaused:
		// Both flavours park the loop; only the user's reads as paused. The
		// engine's own parking leaves the state the ping events set
		// (waiting_on_human) — see event.RunPaused.
		v.Dormant = true
		v.clearCapacityWait()
		if p.Reason != event.PauseWaiting {
			v.State = Paused
			v.PauseReason, v.PauseNote = p.Reason, p.Note
			if v.PauseReason == "" {
				v.PauseReason = event.PauseUser
			}
		}
		if p.StageID != "" {
			v.CurrentStage = p.StageID
		}
	case *event.RunUnpaused:
		// Play: the loop restarts and re-enters where the stage events left
		// off (crash-recovery path). A re-armed gate raises no new ping, so
		// the event itself says whether the run is back to waiting.
		v.Dormant = false
		if v.PauseReason == event.PauseBudget {
			// Play past the budget: another budget's worth, counted from here.
			v.Facts.BudgetCostBase, v.Facts.BudgetTurnsBase = v.Facts.CostUSD, v.Facts.Turns
		}
		v.PauseReason, v.PauseNote = "", ""
		if p.Waiting {
			v.State = WaitingOnHuman
		} else {
			v.State = Running
		}
	case *event.EnvDestroyed:
		v.EnvID = ""
		v.EnvDestroyError = ""
	case *event.EnvDestroyFailed:
		v.EnvDestroyError = p.Error
	case *event.EnvRebuildStarted:
		// Rebuild recreates the container in place — orthogonal to lifecycle,
		// so State and EnvID are untouched (a completed run stays completed).
		// The UpdatedAt bump above IS wanted: it resets the reaper's
		// destroy-completed window so a just-rebuilt env isn't reaped at once.
		v.Rebuilding = true
	case *event.EnvRebuildCompleted, *event.EnvRebuildFailed:
		v.Rebuilding = false
	}
	v.Facts.observe(v, e)
}

func (v *View) clearCapacityWait() { v.CapacityWait, v.CapacityWaitSince = "", nil }

// housekeeping are the events that do not move a run's UpdatedAt: a
// sandbox stopped when idle and started again is no change to the run, and
// the reaper's window for a completed run counts from its last one.
var housekeeping = map[event.Type]bool{event.TypeEnvSlept: true, event.TypeEnvWoke: true}

// ViewSource is an OPTIONAL event.Store capability: the runs read-model as
// rows, every run in one query. The engine's pollers, boot recovery and the
// list endpoint prefer it to reducing every run's log on each pass; a store
// without it (the in-memory one) is reduced instead, which is also what the
// projection is checked against.
type ViewSource interface {
	RunViews(ctx context.Context) ([]View, error)
}

// ViewLookup is the OPTIONAL single-run companion of ViewSource: one run's
// row, for the request paths that need one run's owner and state without
// reducing its log (the API's ownership check on every run route).
type ViewLookup interface {
	RunView(ctx context.Context, runID string) (View, bool, error)
}

// EnvLookup is the OPTIONAL lookup of the live run behind a workspace: the
// SSH door names a workspace (its env id) and needs the run it belongs to,
// without scanning every view. A store without it is scanned.
type EnvLookup interface {
	RunByEnv(ctx context.Context, envID string) (View, bool, error)
}
