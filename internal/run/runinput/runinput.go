// Package runinput is what starts a run: the ticket it works on and the
// per-attempt input around it. Whoever creates runs speaks it — the HTTP API,
// the automations, the engine — so it stands apart from all of them, and an
// automation needs nothing of the engine to say what it wants started.
package runinput

import (
	"errors"
	"time"

	"apothecary/internal/skills"
)

// ErrTicketElsewhere is a ticket a workshop may not run: an internal ticket
// that belongs to another workshop. What reads a ticket for a run start
// answers it (wrapped), and the start is refused.
var ErrTicketElsewhere = errors.New("the ticket belongs to another workshop")

// Ticket is the work a run does.
type Ticket struct {
	// TicketID is the parent ticket this run belongs to. When set, Branch is
	// treated as the ticket's BASE branch and the run gets its own unique
	// actual branch = base + "-" + <run-id tail>. Empty (direct/test path) =
	// legacy behavior: Branch is used verbatim / generated with the run id.
	TicketID string
	Title    string
	Goal     string
	// ChangeType is the ticket's kind of change (trackerport.ChangeType), which `run_if: run.ticket.change_type == fix` reads; "" is feat.
	ChangeType string
	// Branch is the base branch when TicketID is set, else the run's branch
	// override ("" = the default apothecary/<run-id>-<title-slug>). Names git
	// check-ref-format would refuse are rejected.
	Branch string
	// SourceBranch is the branch this run forks off from (the base of
	// `git switch -c <branch> origin/<SourceBranch>`). Per-run; "" defaults to
	// the project's default branch. Names git check-ref-format would refuse are
	// rejected.
	SourceBranch string
	// RunGoal is extra direction for THIS attempt, additive to Goal (which
	// stays the enduring spec). Rendered as its own prompt section.
	RunGoal string
	// AttachmentIDs are uploaded files attached to THIS RUN: claimed for the
	// run and delivered into its workspace.
	AttachmentIDs []string
	// TicketAttachmentIDs are the parent ticket's attachments — owned by the
	// ticket, delivered to every run of it. Snapshotted onto run_created;
	// NOT associated to this run.
	TicketAttachmentIDs []string
	// Source* snapshot the remote tracker issue the ticket stands for — the
	// ticketsource integration id, its vendor, the issue key and its page —
	// for the run page and the prompt. All empty for a ticket of the
	// internal tracker. A tracker action resolves its tracker from the
	// ticket id either way.
	SourceID   string
	SourceKind string
	SourceKey  string
	SourceURL  string
}

// TicketNow is a ticket's tracker-owned facts as an agent's prompt shows
// them, read when the prompt is built rather than when the run started: its
// key on the tracker ("" for a ticket written here), the name of its status
// ("" when the tracker could not say), its labels, and its comments, oldest first.
type TicketNow struct {
	Key      string
	Status   string
	Labels   []string
	Comments []TicketComment
}

// TicketComment is one comment on a ticket. Own is one apothecary posted to
// the internal tracker (origin apothecary); one it posted to a remote
// tracker is read back live as anybody's, and is known by its trailer.
type TicketComment struct {
	Author string
	Body   string
	At     time.Time
	Own    bool
}

// Input is the optional per-attempt input when starting a run from a
// ticket or restarting one: what to run (a configuration, or a flow by
// hand) plus this attempt's direction and attachments.
type Input struct {
	// Configuration names one of the workshop's configurations (its id):
	// the run gets its flow, its values and its skillsets as they are now.
	// "" with no Flow is the workshop's default for what the start is on;
	// naming both is refused (a configuration names its flow).
	Configuration string
	// Flow starts the run the custom way: the flow's defaults under Params,
	// the starter's Skillsets. "" = the configuration's, or on a rerun the
	// original run's flow.
	Flow string
	Goal string // extra direction for this run (a try of the ticket)
	// SourceBranch overrides the branch the restarted run forks off from;
	// "" reuses the original run's source branch.
	SourceBranch  string
	AttachmentIDs []string
	// Starter is the account starting this attempt, who need not own its
	// workshop: the files are their uploads (the Ticket's AttachmentIDs, or
	// AttachmentIDs on a rerun) — the claim binds only their unclaimed
	// uploads, never the run owner's on their behalf — and the Skillsets
	// theirs, beside the ones its configuration lists. "" (an automation)
	// is the workshop's owner.
	Starter string
	// MaySecrets: the starter holds project:secrets on the workshop. A flow
	// that reads a workshop secret runs there only when a configuration of
	// the workshop names it, or the starter may (automations start
	// configurations only).
	MaySecrets bool
	// Params are values for this attempt, laid key by key over the
	// configuration's (or, for a flow named by hand, the flow's defaults).
	// By records who created the run on run_created ("" = a person,
	// "automation" for an automation), and Automation which one (its id).
	Params     map[string]string
	By         string
	Automation string
	// MR starts the run on a merge request someone opened, for a flow with
	// operates_on: merge_request: Repo is the checkout it belongs to ("" =
	// the primary), IID its number.
	MR *MR
	// Skillsets to install into the workspace, each at a version (0 =
	// latest): the starter's own, at any version, and those the
	// configuration lists, at their latest only. nil — absent — is the
	// configuration's (on a rerun, the original run's: the starter's
	// re-pinned to their latest, anyone else's at the version the original
	// installed); an empty non-nil list is none.
	Skillsets []skills.Ref
}

// MR names a merge request to create a run on.
type MR struct {
	Repo string `json:"repo,omitempty"`
	IID  int    `json:"iid"`
}
