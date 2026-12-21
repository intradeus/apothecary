package confstore

// Automations: the ways a run begins without a person pressing Start (flow
// v4). An automation belongs to a project and names one of its
// configurations — whose flow's operates_on fits it — and nothing else,
// plus how it fires:
//
//   - tracker_query polls its workshop's ticket source (Project.TicketSourceID)
//     with a query ("assigned to the factory"), records every issue it finds
//     — once — and starts a run for each;
//   - cron fires on a schedule (five-field cron, UTC) for one ticket, a new
//     run each time;
//   - merge_request watches a repository's open merge requests and starts a
//     run on each one someone else opened — once — of a flow whose runs are
//     started on one (operates_on: merge_request), each with a ticket of its
//     own.
//
// The flow is untouched by any of this: an automation is a rule outside the
// run that starts one, the way a person would. One that names no
// configuration is off, and cannot be switched on.

import (
	"context"
	"errors"
	"strings"
	"time"

	"apothecary/internal/flow"
	"apothecary/internal/project/schedule"
)

const (
	AutomationTrackerQuery = "tracker_query"
	AutomationCron         = "cron"
	AutomationMergeRequest = "merge_request"
)

// AutomationKinds lists the kinds, for messages and the API.
var AutomationKinds = []string{AutomationTrackerQuery, AutomationCron, AutomationMergeRequest}

type Automation struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	// tracker_query: the query the workshop's ticket source is asked (empty =
	// the source's tickets assigned to its integration's account).
	Query string `json:"query,omitempty"`
	// cron: the five-field schedule (UTC) and the ticket each firing runs
	// ("" for a flow whose runs are started on nothing).
	Schedule string `json:"schedule,omitempty"`
	TicketID string `json:"ticket_id,omitempty"`
	// merge_request: the repository watched ("" = the project's primary, else
	// an extra repository's name).
	Repo string `json:"repo,omitempty"`
	// What a firing creates: a run of this configuration of the project
	// ("" = none: the automation is off).
	ConfigurationID string `json:"configuration_id,omitempty"`
	Enabled         bool   `json:"enabled"`
	// What the watcher last did with it.
	LastPolledAt *time.Time `json:"last_polled_at,omitempty"`
	LastFiredAt  *time.Time `json:"last_fired_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// AutomationMark is what a watcher pass records: a zero time leaves that
// stamp as it was; Err is always applied ("" clears the last error).
type AutomationMark struct {
	PolledAt time.Time
	FiredAt  time.Time
	Err      string
}

func (s *Service) CreateAutomation(ctx context.Context, a Automation) (Automation, error) {
	if err := s.validateAutomation(ctx, &a); err != nil {
		return Automation{}, err
	}
	a.ID = s.newID()
	a.CreatedAt = s.now().UTC()
	a.UpdatedAt = a.CreatedAt
	a.LastPolledAt, a.LastFiredAt, a.LastError = nil, nil, ""
	if err := s.db.UpsertAutomation(ctx, a); err != nil {
		return Automation{}, err
	}
	return a, nil
}

// UpdateAutomation replaces the rule and keeps the watcher's marks. A
// changed schedule counts from now: the last firing stays, so a slot that
// already passed is not fired again.
func (s *Service) UpdateAutomation(ctx context.Context, id string, upd Automation) (Automation, error) {
	cur, err := s.db.GetAutomation(ctx, id)
	if err != nil {
		return Automation{}, err
	}
	upd.ID, upd.ProjectID, upd.CreatedAt = cur.ID, cur.ProjectID, cur.CreatedAt
	upd.LastPolledAt, upd.LastFiredAt, upd.LastError = cur.LastPolledAt, cur.LastFiredAt, cur.LastError
	if err := s.validateAutomation(ctx, &upd); err != nil {
		return Automation{}, err
	}
	upd.UpdatedAt = s.now().UTC()
	if err := s.db.UpsertAutomation(ctx, upd); err != nil {
		return Automation{}, err
	}
	return upd, nil
}

func (s *Service) GetAutomation(ctx context.Context, id string) (Automation, error) {
	return s.db.GetAutomation(ctx, id)
}

// ListAutomations lists a project's automations, or every project's when
// projectID is empty.
func (s *Service) ListAutomations(ctx context.Context, projectID string) ([]Automation, error) {
	return s.db.ListAutomations(ctx, projectID)
}

// EnabledAutomations is what a watcher pass walks: every enabled automation
// of every project.
func (s *Service) EnabledAutomations(ctx context.Context) ([]Automation, error) {
	all, err := s.db.ListAutomations(ctx, "")
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, a := range all {
		if a.Enabled {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *Service) DeleteAutomation(ctx context.Context, id string) error {
	return s.db.DeleteAutomation(ctx, id)
}

// MarkAutomation records a watcher pass without touching the rule.
func (s *Service) MarkAutomation(ctx context.Context, id string, m AutomationMark) error {
	a, err := s.db.GetAutomation(ctx, id)
	if err != nil {
		return err
	}
	if !m.PolledAt.IsZero() {
		t := m.PolledAt.UTC()
		a.LastPolledAt = &t
	}
	if !m.FiredAt.IsZero() {
		t := m.FiredAt.UTC()
		a.LastFiredAt = &t
	}
	a.LastError = m.Err
	return s.db.UpsertAutomation(ctx, a)
}

// validateAutomation: the kind and what it needs, the project, a
// configuration of it whose flow's operates_on fits the kind — checked the
// way a run would check it, so a firing is never the first to find out. One
// with no configuration is saved off.
func (s *Service) validateAutomation(ctx context.Context, a *Automation) error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return invalidf("automation needs a name")
	}
	p, err := s.db.GetProject(ctx, a.ProjectID)
	if err != nil {
		return err
	}
	a.Query = strings.TrimSpace(a.Query)
	a.Schedule, a.TicketID = strings.TrimSpace(a.Schedule), strings.TrimSpace(a.TicketID)
	a.Repo = strings.TrimSpace(a.Repo)
	if a.Repo != "" && a.Kind != AutomationMergeRequest {
		return invalidf("only a merge-request automation (merge_request) watches a repository")
	}
	switch a.Kind {
	case AutomationTrackerQuery:
		if a.Schedule != "" || a.TicketID != "" {
			return invalidf("a tracker_query automation takes no schedule or ticket_id")
		}
	case AutomationCron:
		if _, err := schedule.Parse(a.Schedule); err != nil {
			return invalidf("%v", err)
		}
		// Whether it needs a ticket is the flow's to say (below): one whose
		// runs are started on nothing takes none.
		if a.TicketID != "" {
			t, err := s.db.GetTicket(ctx, a.TicketID)
			if err != nil {
				return err
			}
			// A pinned ticket is the workshop's: its owner's, from its
			// source, and an internal one made in it.
			if !sameOwner(t.UserID, p.UserID) || t.SourceID != p.TicketSourceID {
				return invalidf("ticket %s is not one of this workshop's ticket source", a.TicketID)
			}
			if t.Internal() && t.ProjectID != a.ProjectID {
				return invalidf("ticket %s belongs to another workshop", a.TicketID)
			}
		}
		if a.Query != "" {
			return invalidf("a cron automation takes no query")
		}
	case AutomationMergeRequest:
		if a.Query != "" || a.Schedule != "" || a.TicketID != "" {
			return invalidf("a merge-request automation (merge_request) takes only a repo (\"\" = the primary)")
		}
		if a.Repo == "repo" {
			a.Repo = ""
		}
		if a.Repo != "" {
			known := false
			for _, r := range p.Repos {
				known = known || r.Name == a.Repo
			}
			if !known {
				return invalidf("the project has no repository %q", a.Repo)
			}
		}
	default:
		return invalidf("kind %q is not one of %s", a.Kind, strings.Join(AutomationKinds, ", "))
	}
	a.ConfigurationID = strings.TrimSpace(a.ConfigurationID)
	if a.ConfigurationID == "" {
		if a.Enabled {
			return invalidf("automation %q names no configuration, so it cannot be switched on: choose one", a.Name)
		}
		return nil
	}
	c, err := s.db.GetConfiguration(ctx, a.ConfigurationID)
	if errors.Is(err, ErrNotFound) || (err == nil && c.ProjectID != a.ProjectID) {
		return invalidf("configuration %s is not one of this workshop's", a.ConfigurationID)
	}
	if err != nil {
		return err
	}
	f, err := s.ParsedFlow(ctx, a.ProjectID, c.FlowName)
	switch {
	case errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid):
		return invalidf("configuration %q: flow %q: %v", c.Name, c.FlowName, err)
	case err != nil:
		return err
	}
	return AutomationFits(a, c.Name, f)
}

// AutomationFits: the configuration's flow must be started on what the
// automation finds — a merge request (merge_request), or a ticket — or on
// nothing, which only a schedule starts: each firing is a run of its own,
// with no ticket. A flow can change after the automation was saved, so a
// firing checks it again.
func AutomationFits(a *Automation, config string, f *flow.Flow) error {
	switch onMR := a.Kind == AutomationMergeRequest; {
	case f.OperatesOnNothing() && a.Kind != AutomationCron:
		return invalidf("configuration %q runs flow %q, which starts its runs on nothing (operates_on: %s): a %s automation starts runs on what it finds — only a cron automation starts this flow", config, f.Name, flow.OperatesOnNothing, a.Kind)
	case f.OperatesOnNothing() && a.TicketID != "":
		return invalidf("configuration %q runs flow %q, which starts its runs on nothing (operates_on: %s): a cron automation of it takes no ticket_id", config, f.Name, flow.OperatesOnNothing)
	case a.Kind == AutomationCron && !f.OperatesOnNothing() && a.TicketID == "":
		return invalidf("a cron automation needs ticket_id: the ticket each firing runs (only a flow whose runs are started on nothing, operates_on: %s, takes none)", flow.OperatesOnNothing)
	case onMR && !f.OperatesOnMR():
		return invalidf("configuration %q runs flow %q, which starts its runs on a ticket (operates_on: %s): a merge_request automation starts flows whose runs are started on a merge request", config, f.Name, flow.OperatesOnTicket)
	case !onMR && f.OperatesOnMR():
		return invalidf("configuration %q runs flow %q, which starts its runs on a merge request (operates_on: %s): a %s automation starts flows whose runs are started on a ticket", config, f.Name, flow.OperatesOnMR, a.Kind)
	}
	return nil
}
