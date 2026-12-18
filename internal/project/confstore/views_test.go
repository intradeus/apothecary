package confstore

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
)

// A view is refused before it is stored when its kind, name or filters do
// not make sense together: a filter of the other page, a match an MR host
// cannot run, a value outside its set.
func TestViewValidates(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	tk, mr := ViewKindTickets, ViewKindMergeRequests
	for _, tc := range []struct {
		name string
		v    View
	}{
		{"unknown kind", View{Kind: "runs", Name: "x"}},
		{"no kind", View{Name: "x"}},
		{"blank name", View{Kind: tk, Name: "  "}},
		{"name too long", View{Kind: tk, Name: strings.Repeat("é", maxViewName+1)}},
		{"tickets view with a repo", View{Kind: tk, Name: "x", Filters: ViewFilters{Repo: "repo"}}},
		{"tickets view with an MR field", View{Kind: tk, Name: "x", Filters: ViewFilters{MRs: repoport.MRQuery{Draft: repoport.TriYes}}}},
		{"MR view with done", View{Kind: mr, Name: "x", Filters: ViewFilters{Done: trackerport.DoneOpen}}},
		{"MR view with a ticket field", View{Kind: mr, Name: "x", Filters: ViewFilters{Tickets: trackerport.TicketFilter{Labels: []string{"a"}}}}},
		{"bad done", View{Kind: tk, Name: "x", Filters: ViewFilters{Done: "maybe"}}},
		{"bad state", View{Kind: mr, Name: "x", Filters: ViewFilters{MRs: repoport.MRQuery{State: "draft"}}}},
		{"bad tri", View{Kind: mr, Name: "x", Filters: ViewFilters{MRs: repoport.MRQuery{Approved: "true"}}}},
		{"none on an MR match", View{Kind: mr, Name: "x", Filters: ViewFilters{MRs: repoport.MRQuery{Reviewer: repoport.UserMatch{None: true}}}}},
		{"two of me, none, name", View{Kind: tk, Name: "x", Filters: ViewFilters{Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true, Name: "kim"}}}}},
		{"MR text outside the view's", View{Kind: mr, Name: "x", Filters: ViewFilters{MRs: repoport.MRQuery{Text: "fix"}}}},
	} {
		if _, err := svc.CreateView(ctx, "u1", tc.v); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", tc.name, err)
		}
	}
	if list, _ := svc.ListViews(ctx, "u1", ""); len(list) != 0 {
		t.Errorf("stored %d refused views", len(list))
	}
	if _, err := svc.ListViews(ctx, "u1", "runs"); !errors.Is(err, ErrInvalid) {
		t.Errorf("list of an unknown kind: %v", err)
	}
	if _, err := svc.ReorderViews(ctx, "u1", "runs", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("reorder of an unknown kind: %v", err)
	}
}

// What is saved is trimmed: the name, each value, lists without blanks or
// repeats; an update keeps the kind and checks the filters against it.
func TestViewNormalizes(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	v, err := svc.CreateView(ctx, "u1", View{Kind: ViewKindTickets, Name: "  Mine ", Filters: ViewFilters{
		Text: " crash ", Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: " kim "},
			Labels: []string{" ui", "", "ui", "p1 "}}}})
	if err != nil {
		t.Fatal(err)
	}
	want := ViewFilters{Text: "crash", Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "kim"}, Labels: []string{"ui", "p1"}}}
	if v.Name != "Mine" || !reflect.DeepEqual(v.Filters, want) || v.UserID != "u1" || v.ID == "" {
		t.Errorf("created %+v", v)
	}
	if _, err := svc.UpdateView(ctx, "u1", v.ID, "Mine", ViewFilters{Repo: "repo"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an MR filter on a tickets view: %v", err)
	}
	if _, err := svc.UpdateView(ctx, "u2", v.ID, "Theirs", ViewFilters{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("another person's: %v", err)
	}
	up, err := svc.UpdateView(ctx, "u1", v.ID, " Renamed ", ViewFilters{Done: trackerport.DoneOnly})
	if err != nil {
		t.Fatal(err)
	}
	if up.Name != "Renamed" || up.Kind != ViewKindTickets || up.Filters.Done != trackerport.DoneOnly || up.Filters.Text != "" {
		t.Errorf("updated %+v", up)
	}
}
