package confstore

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// An automation names a configuration of its workshop and is validated the
// way a firing would be — the kind's own needs, a configuration whose flow's
// operates_on fits it — so the watcher is never the first to find a mistake.
func TestAutomationValidates(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	p := seedProject(t, svc)
	cs := seedKindConfigs(t, svc, p)
	tk, err := svc.CreateTicket(ctx, Ticket{UserID: p.UserID, ProjectID: p.ID, Title: "T"}, Change{Kind: AuthorUser})
	if err != nil {
		t.Fatal(err)
	}
	// A sibling workshop: the same owner and internal tracker.
	sib, err := svc.CreateProject(ctx, Project{Name: "sibling", RepoAccountID: p.RepoAccountID, ProvisionerID: p.ProvisionerID,
		HarnessIDs: p.HarnessIDs, Repo: RepoConfig{URL: "https://gitlab.com/g/q.git"}})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := svc.CreateTicket(ctx, Ticket{UserID: p.UserID, ProjectID: sib.ID, Title: "theirs"}, Change{Kind: AuthorUser})
	if err != nil || theirs.SourceID != tk.SourceID {
		t.Fatalf("sibling's ticket = %+v, %v", theirs, err)
	}
	for _, tc := range []struct {
		name string
		a    Automation
		want string
	}{
		{"bad schedule", Automation{Kind: AutomationCron, Schedule: "soon", TicketID: tk.ID, ConfigurationID: cs.ticket.ID}, "five fields"},
		{"enabled with no configuration", Automation{Kind: AutomationTrackerQuery, Enabled: true}, "names no configuration, so it cannot be switched on"},
		{"cron with no ticket", Automation{Kind: AutomationCron, Schedule: "0 9 * * *", ConfigurationID: cs.ticket.ID}, "needs ticket_id: the ticket each firing runs (only a flow whose runs are started on nothing"},
		{"a ticket for a flow started on nothing", Automation{Kind: AutomationCron, Schedule: "0 9 * * *", TicketID: tk.ID, ConfigurationID: cs.nothing.ID}, "takes no ticket_id"},
		{"a query for a flow started on nothing", Automation{Kind: AutomationTrackerQuery, ConfigurationID: cs.nothing.ID}, "only a cron automation starts this flow"},
		{"merge requests for a flow started on nothing", Automation{Kind: AutomationMergeRequest, ConfigurationID: cs.nothing.ID}, "starts its runs on nothing (operates_on: nothing)"},
		{"a query for a flow started on merge requests", Automation{Kind: AutomationTrackerQuery, ConfigurationID: cs.mr.ID}, `configuration "on-mr" runs flow "rev", which starts its runs on a merge request`},
		{"merge requests for a flow started on tickets", Automation{Kind: AutomationMergeRequest, ConfigurationID: cs.ticket.ID}, "starts its runs on a ticket"},
		{"a ticket of another workshop", Automation{Kind: AutomationCron, Schedule: "0 9 * * *", TicketID: theirs.ID, ConfigurationID: cs.ticket.ID}, "belongs to another workshop"},
	} {
		a := tc.a
		a.ProjectID, a.Name = p.ID, "x"
		_, err := svc.CreateAutomation(ctx, a)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrInvalid with %q", tc.name, err, tc.want)
		}
	}
	// One that names no configuration is saved off: the upgrade leaves
	// automations so, and a person chooses one later.
	off, err := svc.CreateAutomation(ctx, Automation{ProjectID: p.ID, Name: "unset", Kind: AutomationTrackerQuery})
	if err != nil || off.Enabled || off.ConfigurationID != "" {
		t.Errorf("saved off with no configuration = %+v, %v", off, err)
	}
	// A schedule alone starts a flow whose runs are started on nothing; a
	// schedule on a ticket starts one started on a ticket.
	for _, a := range []Automation{
		{ProjectID: p.ID, Name: "nightly", Kind: AutomationCron, Schedule: "0 9 * * *", ConfigurationID: cs.nothing.ID, Enabled: true},
		{ProjectID: p.ID, Name: "daily", Kind: AutomationCron, Schedule: "0 9 * * *", TicketID: tk.ID, ConfigurationID: cs.ticket.ID, Enabled: true},
		{ProjectID: p.ID, Name: "inbox", Kind: AutomationTrackerQuery, ConfigurationID: cs.ticket.ID, Enabled: true},
		{ProjectID: p.ID, Name: "reviews", Kind: AutomationMergeRequest, ConfigurationID: cs.mr.ID, Enabled: true},
	} {
		if _, err := svc.CreateAutomation(ctx, a); err != nil {
			t.Errorf("%s: %v", a.Name, err)
		}
	}
}

// Create, list (per project and enabled overall), update keeping the marks,
// mark, delete — and the project takes its automations with it.
func TestAutomationLifecycle(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	p := seedProject(t, svc)
	cs := seedKindConfigs(t, svc, p)
	tk, err := svc.CreateTicket(ctx, Ticket{UserID: p.UserID, ProjectID: p.ID, Title: "T"}, Change{Kind: AuthorUser})
	if err != nil {
		t.Fatal(err)
	}
	q, err := svc.CreateAutomation(ctx, Automation{ProjectID: p.ID, Name: " inbox ", Kind: AutomationTrackerQuery,
		Query: "assignee = me", ConfigurationID: cs.ticket.ID, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if q.ID == "" || q.Name != "inbox" || q.ConfigurationID != cs.ticket.ID || q.CreatedAt.IsZero() || q.LastPolledAt != nil {
		t.Fatalf("created = %+v", q)
	}
	c, err := svc.CreateAutomation(ctx, Automation{ProjectID: p.ID, Name: "nightly", Kind: AutomationCron,
		Schedule: "0 3 * * *", TicketID: tk.ID, ConfigurationID: cs.ticket.ID})
	if err != nil {
		t.Fatal(err)
	}
	if c.Enabled {
		t.Errorf("cron created = %+v, want disabled as given", c)
	}
	list, err := svc.ListAutomations(ctx, p.ID)
	if err != nil || len(list) != 2 || list[0].ID != q.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	enabled, err := svc.EnabledAutomations(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != q.ID {
		t.Fatalf("enabled = %+v, %v", enabled, err)
	}

	fired := time.Date(2026, 10, 23, 9, 0, 0, 0, time.UTC)
	if err := svc.MarkAutomation(ctx, q.ID, AutomationMark{PolledAt: fired, FiredAt: fired, Err: "boom"}); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.GetAutomation(ctx, q.ID)
	if got.LastFiredAt == nil || !got.LastFiredAt.Equal(fired) || got.LastError != "boom" || !got.UpdatedAt.Equal(pgTime(q.UpdatedAt)) {
		t.Errorf("marked = %+v (a mark is not an edit)", got)
	}
	if err := svc.MarkAutomation(ctx, q.ID, AutomationMark{PolledAt: fired.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _ = svc.GetAutomation(ctx, q.ID); got.LastError != "" || !got.LastFiredAt.Equal(fired) {
		t.Errorf("second mark = %+v, want the error cleared and the firing kept", got)
	}

	// An update replaces the rule and keeps the marks; the project and the
	// creation time are not the caller's to change.
	upd, err := svc.UpdateAutomation(ctx, q.ID, Automation{ProjectID: "other", Name: "inbox-2", Kind: AutomationTrackerQuery,
		ConfigurationID: cs.ticket.ID, Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if upd.ProjectID != p.ID || upd.Name != "inbox-2" || upd.Enabled || upd.LastFiredAt == nil || !upd.CreatedAt.Equal(pgTime(q.CreatedAt)) || !upd.UpdatedAt.After(q.UpdatedAt) {
		t.Errorf("updated = %+v", upd)
	}
	if _, err := svc.UpdateAutomation(ctx, q.ID, Automation{Name: "x", Kind: AutomationCron, Schedule: "nope", TicketID: tk.ID, ConfigurationID: cs.ticket.ID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad update: err = %v", err)
	}
	// The configuration an automation names cannot go from under it.
	if err := svc.DeleteConfiguration(ctx, p.ID, cs.ticket.ID); !errors.Is(err, ErrReferenced) || !strings.Contains(err.Error(), "automation inbox-2") {
		t.Errorf("delete a named configuration = %v", err)
	}
	if err := svc.DeleteAutomation(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteAutomation(ctx, c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: err = %v", err)
	}
	if err := svc.DeleteProject(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := svc.ListAutomations(ctx, p.ID); err != nil || len(list) != 0 {
		t.Errorf("automations outlived their project: %+v, %v", list, err)
	}
}
