package confstore

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
)

// What a view lists: a workshop's tickets or its merge requests.
const (
	ViewKindTickets       = "tickets"
	ViewKindMergeRequests = "merge_requests"
)

// maxViewName bounds a view's name, in runes: it is a tab label.
const maxViewName = 80

// View is a person's saved filter over the tickets or the merge requests
// page. Views belong to one person, like flows (see
// docs/notes/2026-12-03-flows-belong-to-a-person.md): another person's view
// is ErrNotFound, never forbidden. Position orders a person's views of one
// kind.
type View struct {
	ID        string      `json:"id"`
	UserID    string      `json:"user_id"`
	Kind      string      `json:"kind"`
	Name      string      `json:"name"`
	Position  int         `json:"position"`
	Filters   ViewFilters `json:"filters"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// ViewFilters is what a view narrows its list by. Every field is optional
// and they combine with AND. Stored as jsonb and never queried in SQL: the
// tracker or the repository host applies it.
type ViewFilters struct {
	Workshop string                   `json:"workshop,omitempty"` // a workshop (project) id; "" = the page's picker
	Repo     string                   `json:"repo,omitempty"`     // merge_requests only: checkout name ("repo" = primary); "" = every repository
	Text     string                   `json:"text,omitempty"`     // free text, either kind
	Done     trackerport.DoneFilter   `json:"done,omitempty"`     // tickets only; "" = any
	Tickets  trackerport.TicketFilter `json:"tickets,omitzero"`   // tickets only
	MRs      repoport.MRQuery         `json:"mrs,omitzero"`       // merge_requests only; its Text must be "" (Text is the view's)
}

// ListViews is a person's views of kind ("" = both kinds), by kind then
// position.
func (s *Service) ListViews(ctx context.Context, userID, kind string) ([]View, error) {
	if kind != "" && !validViewKind(kind) {
		return nil, invalidf("view kind %q: want %s or %s", kind, ViewKindTickets, ViewKindMergeRequests)
	}
	return s.db.ListViews(ctx, userID, kind)
}

// GetView is one of a person's views; another person's is ErrNotFound.
func (s *Service) GetView(ctx context.Context, userID, id string) (View, error) {
	return s.db.GetView(ctx, userID, id)
}

// CreateView saves a new view of v.Kind named v.Name, last of its kind. A
// name the person already gave a view of that kind is ErrConflict.
func (s *Service) CreateView(ctx context.Context, userID string, v View) (View, error) {
	if !validViewKind(v.Kind) {
		return View{}, invalidf("view kind %q: want %s or %s", v.Kind, ViewKindTickets, ViewKindMergeRequests)
	}
	name, err := viewName(v.Name)
	if err != nil {
		return View{}, err
	}
	f, err := normalizeViewFilters(v.Kind, v.Filters)
	if err != nil {
		return View{}, err
	}
	now := s.now().UTC()
	out := View{ID: s.newID(), UserID: userID, Kind: v.Kind, Name: name, Filters: f, CreatedAt: now, UpdatedAt: now}
	return s.db.CreateView(ctx, out)
}

// UpdateView renames a view and replaces its filters; its kind and place
// stay.
func (s *Service) UpdateView(ctx context.Context, userID, id, name string, f ViewFilters) (View, error) {
	cur, err := s.db.GetView(ctx, userID, id)
	if err != nil {
		return View{}, err
	}
	if cur.Name, err = viewName(name); err != nil {
		return View{}, err
	}
	if cur.Filters, err = normalizeViewFilters(cur.Kind, f); err != nil {
		return View{}, err
	}
	cur.UpdatedAt = s.now().UTC()
	if err := s.db.UpdateView(ctx, cur); err != nil {
		return View{}, err
	}
	return cur, nil
}

// ReorderViews puts a person's views of kind in the order of ids, which
// must name exactly those views (else ErrInvalid), and returns them.
func (s *Service) ReorderViews(ctx context.Context, userID, kind string, ids []string) ([]View, error) {
	if !validViewKind(kind) {
		return nil, invalidf("view kind %q: want %s or %s", kind, ViewKindTickets, ViewKindMergeRequests)
	}
	if err := s.db.ReorderViews(ctx, userID, kind, ids, s.now().UTC()); err != nil {
		return nil, err
	}
	return s.db.ListViews(ctx, userID, kind)
}

// DeleteView removes one of a person's views; the rest keep their order.
func (s *Service) DeleteView(ctx context.Context, userID, id string) error {
	return s.db.DeleteView(ctx, userID, id)
}

func validViewKind(k string) bool { return k == ViewKindTickets || k == ViewKindMergeRequests }

func viewName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		return "", invalidf("view name: required")
	case n > maxViewName:
		return "", invalidf("view name: at most %d characters", maxViewName)
	}
	return name, nil
}

// normalizeViewFilters trims f and checks it fits a view of kind: a tickets
// view carries no merge request fields and the other way round.
func normalizeViewFilters(kind string, f ViewFilters) (ViewFilters, error) {
	f.Workshop, f.Repo, f.Text = strings.TrimSpace(f.Workshop), strings.TrimSpace(f.Repo), strings.TrimSpace(f.Text)
	tk := &f.Tickets
	tk.Project = strings.TrimSpace(tk.Project)
	tk.Statuses, tk.Types, tk.Labels = cleanList(tk.Statuses), cleanList(tk.Types), cleanList(tk.Labels)
	mr := &f.MRs
	mr.Target, mr.Text = strings.TrimSpace(mr.Target), strings.TrimSpace(mr.Text)
	mr.Labels = cleanList(mr.Labels)
	for _, u := range []*repoport.UserMatch{&tk.Assignee, &mr.Assignee, &mr.Author, &mr.Reviewer} {
		u.Name = strings.TrimSpace(u.Name)
		n := 0
		for _, set := range []bool{u.Me, u.None, u.Name != ""} {
			if set {
				n++
			}
		}
		if n > 1 {
			return f, invalidf("view filters: a person match is one of me, none or a name")
		}
	}
	switch f.Done {
	case trackerport.DoneAny, trackerport.DoneOpen, trackerport.DoneOnly:
	default:
		return f, invalidf("view filters: done %q: want open or done", f.Done)
	}
	switch mr.State {
	case repoport.MRListOpen, repoport.MRListMerged, repoport.MRListClosed, repoport.MRListAny:
	default:
		return f, invalidf("view filters: state %q: want merged, closed or any", mr.State)
	}
	for _, t := range []repoport.Tri{mr.Draft, mr.Approved} {
		if t != repoport.TriAny && t != repoport.TriYes && t != repoport.TriNo {
			return f, invalidf("view filters: %q: want yes or no", t)
		}
	}
	if mr.Assignee.None || mr.Author.None || mr.Reviewer.None {
		return f, invalidf("view filters: a merge request match cannot be none")
	}
	if mr.Text != "" {
		return f, invalidf("view filters: merge request text belongs in the view's text")
	}
	switch kind {
	case ViewKindTickets:
		if f.Repo != "" || !reflect.ValueOf(f.MRs).IsZero() {
			return f, invalidf("view filters: a tickets view has no merge request filters")
		}
	case ViewKindMergeRequests:
		if f.Done != trackerport.DoneAny || !reflect.ValueOf(f.Tickets).IsZero() {
			return f, invalidf("view filters: a merge requests view has no ticket filters")
		}
	}
	return f, nil
}

// cleanList trims each value and drops the empty and repeated ones; none
// is nil.
func cleanList(in []string) []string {
	var out []string
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
