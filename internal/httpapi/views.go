package httpapi

// A person's saved views: named, ordered filters over the tickets page or
// the merge requests page, each a sub-tab there and addressable as ?view=.
// They are the caller's own (confstore keeps them per person): another
// person's view is 404, never 403. The lists read a view's filters, or the
// same filters as query parameters (filterParams), and send them to the
// tracker or the repository host; what an integration cannot apply comes
// back as the page's warnings.

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/project/confstore"
)

// ViewRequest creates a view (Kind, Name, Filters), or edits one (Name and
// Filters: a view keeps its kind).
type ViewRequest struct {
	// Kind is tickets or merge_requests.
	Kind    string                `json:"kind,omitempty"`
	Name    string                `json:"name"`
	Filters confstore.ViewFilters `json:"filters"`
}

// ViewOrder puts the caller's views of Kind in the order of IDs, which
// names every one of them.
type ViewOrder struct {
	Kind string   `json:"kind"`
	IDs  []string `json:"ids"`
}

func (s *Server) listMyViews(w http.ResponseWriter, r *http.Request) {
	vs, err := s.Conf.ListViews(r.Context(), auth.UserID(r.Context()), r.URL.Query().Get("kind"))
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilViews(vs))
}

func (s *Server) createMyView(w http.ResponseWriter, r *http.Request) {
	var body ViewRequest
	if !readJSON(w, r, &body) {
		return
	}
	v, err := s.Conf.CreateView(r.Context(), auth.UserID(r.Context()),
		confstore.View{Kind: body.Kind, Name: body.Name, Filters: body.Filters})
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) updateMyView(w http.ResponseWriter, r *http.Request) {
	var body ViewRequest
	if !readJSON(w, r, &body) {
		return
	}
	v, err := s.Conf.UpdateView(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), body.Name, body.Filters)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) reorderMyViews(w http.ResponseWriter, r *http.Request) {
	var body ViewOrder
	if !readJSON(w, r, &body) {
		return
	}
	vs, err := s.Conf.ReorderViews(r.Context(), auth.UserID(r.Context()), body.Kind, body.IDs)
	if err != nil {
		confErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilViews(vs))
}

func (s *Server) deleteMyView(w http.ResponseWriter, r *http.Request) {
	if err := s.Conf.DeleteView(r.Context(), auth.UserID(r.Context()), r.PathValue("id")); err != nil {
		confErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func nonNilViews(vs []confstore.View) []confstore.View {
	if vs == nil {
		return []confstore.View{}
	}
	return vs
}

// myView is the list's ?view=: one of the caller's views, of kind. Another
// person's (or none by that id) is 404, one of the other kind 400.
func (s *Server) myView(w http.ResponseWriter, r *http.Request, id, kind string) (confstore.View, bool) {
	v, err := s.Conf.GetView(r.Context(), auth.UserID(r.Context()), id)
	if err != nil {
		confErr(w, err)
		return v, false
	}
	if v.Kind != kind {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("view %q lists %s, not %s", v.Name, v.Kind, kind))
		return v, false
	}
	return v, true
}

// --- filter parameters --------------------------------------------------------

// filterParams reads a list's filter query parameters over a view's
// filters: a parameter that is present replaces that field of the view,
// its empty value meaning anyone/any; an absent one leaves the view's. The
// first bad value is err, naming its parameter (a 400).
type filterParams struct {
	q   url.Values
	err error
}

func (p *filterParams) has(name string) bool {
	_, ok := p.q[name]
	return ok
}

func (p *filterParams) fail(name, value, want string) {
	if p.err == nil {
		p.err = fmt.Errorf("%s %q: %s", name, value, want)
	}
}

// text replaces *v with the parameter's value.
func (p *filterParams) text(name string, v *string) {
	if p.has(name) {
		*v = strings.TrimSpace(p.q.Get(name))
	}
}

// list replaces *v with the parameter's values: it repeats, one value each
// (trimmed, the empty ones dropped).
func (p *filterParams) list(name string, v *[]string) {
	if !p.has(name) {
		return
	}
	var out []string
	for _, s := range p.q[name] {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	*v = out
}

// user replaces *v with a person: @me (whoever the integration is), @none
// (nobody, where none is true) or a username; "" is anyone.
func (p *filterParams) user(name string, none bool, v *repoport.UserMatch) {
	if !p.has(name) {
		return
	}
	raw := p.q.Get(name)
	m := repoport.ParseUserMatch(raw)
	want := "@me or a username"
	if none {
		want = "@me, @none or a username"
	}
	if (m.None && !none) || strings.HasPrefix(m.Name, "@") {
		p.fail(name, raw, want)
		return
	}
	*v = m
}

// tri replaces *v with yes or no; "" is either.
func (p *filterParams) tri(name string, v *repoport.Tri) {
	if !p.has(name) {
		return
	}
	switch t := repoport.Tri(p.q.Get(name)); t {
	case repoport.TriAny, repoport.TriYes, repoport.TriNo:
		*v = t
	default:
		p.fail(name, string(t), "yes or no")
	}
}

// done replaces *v: open (also ""), done or any.
func (p *filterParams) done(v *trackerport.DoneFilter) {
	if !p.has(repoport.FilterDone) {
		return
	}
	switch raw := p.q.Get(repoport.FilterDone); raw {
	case "", "open":
		*v = trackerport.DoneOpen
	case "done":
		*v = trackerport.DoneOnly
	case "any":
		*v = trackerport.DoneAny
	default:
		p.fail(repoport.FilterDone, raw, "open, done or any")
	}
}

// state replaces *v: open (also ""), merged, closed or any.
func (p *filterParams) state(v *repoport.MRStateFilter) {
	if !p.has(repoport.FilterState) {
		return
	}
	switch raw := p.q.Get(repoport.FilterState); raw {
	case "", "open":
		*v = repoport.MRListOpen
	case string(repoport.MRListMerged), string(repoport.MRListClosed), string(repoport.MRListAny):
		*v = repoport.MRStateFilter(raw)
	default:
		p.fail(repoport.FilterState, raw, "open, merged, closed or any")
	}
}

// tickets applies the ticket list's parameters to its query.
func (p *filterParams) tickets(sq *trackerport.SearchQuery) {
	p.text(repoport.FilterText, &sq.Text)
	p.done(&sq.Done)
	p.user(repoport.FilterAssignee, true, &sq.Filter.Assignee)
	p.text(repoport.FilterProject, &sq.Filter.Project)
	p.list(repoport.FilterStatus, &sq.Filter.Statuses)
	p.list(repoport.FilterType, &sq.Filter.Types)
	p.list(repoport.FilterLabel, &sq.Filter.Labels)
}

// mrs applies the merge request list's parameters to its query.
func (p *filterParams) mrs(mq *repoport.MRQuery) {
	p.text(repoport.FilterText, &mq.Text)
	p.state(&mq.State)
	p.user(repoport.FilterAssignee, false, &mq.Assignee)
	p.user(repoport.FilterAuthor, false, &mq.Author)
	p.user(repoport.FilterReviewer, false, &mq.Reviewer)
	p.tri(repoport.FilterDraft, &mq.Draft)
	p.tri(repoport.FilterApproved, &mq.Approved)
	p.text(repoport.FilterTarget, &mq.Target)
	p.list(repoport.FilterLabel, &mq.Labels)
}

// nonNilUnapplied is the page's warnings, never null.
func nonNilUnapplied(u []repoport.Unapplied) []repoport.Unapplied {
	if u == nil {
		return []repoport.Unapplied{}
	}
	return u
}

// The list parameters both lists read, for the route table.
var (
	viewParam = Param{Name: "view", Doc: "one of the caller's saved views of this list (GET /api/me/views): its filters, which the other parameters override; another person's is 404, one of the other list 400"}
	textParam = Param{Name: repoport.FilterText, Doc: "free text (present: replaces the view's)"}
	// labelParam repeats: every label must be on the item.
	labelParam = Param{Name: repoport.FilterLabel, Doc: "a label; repeat for more, every one must be on it (present: replaces the view's)", Repeated: true}
)

// userParamDoc documents a person parameter.
func userParamDoc(who string, none bool) string {
	if none {
		return who + ": @me (the integration's own account), @none, or a username; empty = anyone (present: replaces the view's)"
	}
	return who + ": @me (the integration's own account) or a username; empty = anyone (present: replaces the view's)"
}

// viewRoutes is the caller's saved views.
func (s *Server) viewRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/me/views", ID: "listMyViews", Tag: tagAuth,
			Summary: "One's saved views of the tickets and merge requests pages, by kind then in their order",
			Query:   []Param{{Name: "kind", Doc: "tickets or merge_requests; absent = both", Enum: []string{confstore.ViewKindTickets, confstore.ViewKindMergeRequests}}},
			Handler: s.listMyViews, Returns: []confstore.View{}, Enabled: haveConf, Action: authz.AccountRead},
		{Method: "POST", Path: "/api/me/views", ID: "createMyView", Tag: tagAuth,
			Summary: "Save a view, last of its kind",
			Doc: "kind is tickets or merge_requests; the name (at most 80 characters) is unique among one's views of that kind (409). " +
				"Filters combine with AND, each optional: a tickets view takes text, done and tickets; a merge requests view text, repo and mrs; a field of the other kind is 400. " +
				"workshop is the page's workshop the view opens on; the list it reads is still the one of the workshop it is opened in.",
			Handler: s.createMyView, Body: ViewRequest{}, Returns: confstore.View{}, Status: http.StatusCreated, Enabled: haveConf, Action: authz.AccountManage},
		{Method: "PUT", Path: "/api/me/views/order", ID: "reorderMyViews", Tag: tagAuth,
			Summary: "Put one's views of a kind in order",
			Doc:     "ids names every one of one's views of kind, each once (else 400). Answers them in their new order.",
			Handler: s.reorderMyViews, Body: ViewOrder{}, Returns: []confstore.View{}, Enabled: haveConf, Action: authz.AccountManage},
		{Method: "PUT", Path: "/api/me/views/{id}", ID: "updateMyView", Tag: tagAuth,
			Summary: "Rename a view and replace its filters",
			Doc:     "Its kind and place stay (a kind in the body is ignored). Another person's view is 404.",
			Handler: s.updateMyView, Body: ViewRequest{}, Returns: confstore.View{}, Enabled: haveConf, Action: authz.AccountManage},
		{Method: "DELETE", Path: "/api/me/views/{id}", ID: "deleteMyView", Tag: tagAuth,
			Summary: "Delete a view; the rest keep their order",
			Doc:     "Another person's view is 404.",
			Handler: s.deleteMyView, Status: http.StatusNoContent, Enabled: haveConf, Action: authz.AccountManage},
	}
}
