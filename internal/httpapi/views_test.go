package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"apothecary/internal/account/auth"
	"apothecary/internal/adapters/fake"
	"apothecary/internal/adapters/github"
	"apothecary/internal/engine"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/tickets"
)

const viewsPath = "/api/me/views"

// newView saves a view as hdr's person and returns it.
func (x *env) newView(t *testing.T, hdr map[string]string, kind, name string, f confstore.ViewFilters) confstore.View {
	t.Helper()
	return decode[confstore.View](t, x.expect(t, "create "+name, hdr, "POST", viewsPath, ViewRequest{Kind: kind, Name: name, Filters: f}, http.StatusCreated))
}

// viewNames lists hdr's views at path by name.
func (x *env) viewNames(t *testing.T, hdr map[string]string, path string) []string {
	t.Helper()
	var out []string
	for _, v := range decode[[]confstore.View](t, x.expect(t, "list", hdr, "GET", path, nil, http.StatusOK)) {
		out = append(out, v.Name)
	}
	return out
}

// A person's views: saved, listed by kind in their order, reordered,
// renamed and deleted; a name is unique per kind, the kind is one of two,
// and another person's view does not exist for them.
func TestViewsCRUDOrderAndOwnership(t *testing.T) {
	x := newEnv(t, engine.Config{})
	if got := x.viewNames(t, nil, viewsPath); len(got) != 0 {
		t.Fatalf("views before any = %v", got)
	}
	mine := x.newView(t, nil, confstore.ViewKindTickets, "Mine",
		confstore.ViewFilters{Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}})
	bugs := x.newView(t, nil, confstore.ViewKindTickets, "Bugs",
		confstore.ViewFilters{Done: trackerport.DoneOpen, Tickets: trackerport.TicketFilter{Types: []string{"Bug"}}})
	x.newView(t, nil, confstore.ViewKindMergeRequests, "Review",
		confstore.ViewFilters{MRs: repoport.MRQuery{Reviewer: repoport.UserMatch{Me: true}}})
	if mine.Filters.Tickets.Assignee != (repoport.UserMatch{Me: true}) || mine.UserID != testUser {
		t.Errorf("saved = %+v", mine)
	}
	if got := x.viewNames(t, nil, viewsPath+"?kind=tickets"); !slices.Equal(got, []string{"Mine", "Bugs"}) {
		t.Errorf("tickets views = %v", got)
	}
	if got := x.viewNames(t, nil, viewsPath+"?kind=merge_requests"); !slices.Equal(got, []string{"Review"}) {
		t.Errorf("merge request views = %v", got)
	}
	if got := x.viewNames(t, nil, viewsPath); len(got) != 3 {
		t.Errorf("every view = %v", got)
	}

	x.expect(t, "a duplicate name", nil, "POST", viewsPath, ViewRequest{Kind: confstore.ViewKindTickets, Name: "Mine"}, http.StatusConflict)
	x.newView(t, nil, confstore.ViewKindMergeRequests, "Mine", confstore.ViewFilters{}) // unique per kind
	for name, body := range map[string]ViewRequest{
		"an unknown kind":          {Kind: "boards", Name: "B"},
		"no name":                  {Kind: confstore.ViewKindTickets, Name: "  "},
		"merge request filters":    {Kind: confstore.ViewKindTickets, Name: "T", Filters: confstore.ViewFilters{MRs: repoport.MRQuery{Draft: repoport.TriYes}}},
		"a done on merge requests": {Kind: confstore.ViewKindMergeRequests, Name: "M", Filters: confstore.ViewFilters{Done: trackerport.DoneOnly}},
	} {
		x.expect(t, name, nil, "POST", viewsPath, body, http.StatusBadRequest)
	}
	x.expect(t, "an unknown kind listed", nil, "GET", viewsPath+"?kind=boards", nil, http.StatusBadRequest)

	got := decode[[]confstore.View](t, x.expect(t, "reorder", nil, "PUT", viewsPath+"/order",
		ViewOrder{Kind: confstore.ViewKindTickets, IDs: []string{bugs.ID, mine.ID}}, http.StatusOK))
	if len(got) != 2 || got[0].ID != bugs.ID || got[1].ID != mine.ID {
		t.Errorf("reordered = %+v", got)
	}
	x.expect(t, "an order missing one", nil, "PUT", viewsPath+"/order", ViewOrder{Kind: confstore.ViewKindTickets, IDs: []string{bugs.ID}}, http.StatusBadRequest)

	renamed := decode[confstore.View](t, x.expect(t, "rename", nil, "PUT", viewsPath+"/"+mine.ID,
		ViewRequest{Name: "Assigned to me", Filters: mine.Filters}, http.StatusOK))
	if renamed.Name != "Assigned to me" || renamed.Kind != confstore.ViewKindTickets {
		t.Errorf("renamed = %+v", renamed)
	}
	if got := x.viewNames(t, nil, viewsPath+"?kind=tickets"); !slices.Equal(got, []string{"Bugs", "Assigned to me"}) {
		t.Errorf("after the rename = %v", got)
	}

	bob := x.account(t, "bob", auth.RoleMember)
	if got := x.viewNames(t, bob, viewsPath); len(got) != 0 {
		t.Errorf("bob sees %v", got)
	}
	x.expect(t, "bob renames it", bob, "PUT", viewsPath+"/"+bugs.ID, ViewRequest{Name: "Mine now"}, http.StatusNotFound)
	x.expect(t, "bob deletes it", bob, "DELETE", viewsPath+"/"+bugs.ID, nil, http.StatusNotFound)
	x.expect(t, "bob orders them", bob, "PUT", viewsPath+"/order",
		ViewOrder{Kind: confstore.ViewKindTickets, IDs: []string{bugs.ID, mine.ID}}, http.StatusBadRequest)

	x.expect(t, "delete", nil, "DELETE", viewsPath+"/"+bugs.ID, nil, http.StatusNoContent)
	x.expect(t, "delete again", nil, "DELETE", viewsPath+"/"+bugs.ID, nil, http.StatusNotFound)
	if got := x.viewNames(t, nil, viewsPath+"?kind=tickets"); !slices.Equal(got, []string{"Assigned to me"}) {
		t.Errorf("after the delete = %v", got)
	}
}

// searchLog records each query the tracker is asked.
type searchLog struct {
	*fake.TicketSource
	mu  sync.Mutex
	got []trackerport.SearchQuery
}

func (s *searchLog) Search(ctx context.Context, q trackerport.SearchQuery) (trackerport.SearchPage, error) {
	s.mu.Lock()
	s.got = append(s.got, q)
	s.mu.Unlock()
	return s.TicketSource.Search(ctx, q)
}

// last is the newest query, without its paging.
func (s *searchLog) last(t *testing.T) trackerport.SearchQuery {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.got) == 0 {
		t.Fatal("the tracker was not asked")
	}
	q := s.got[len(s.got)-1]
	q.Cursor, q.Limit = "", 0
	return q
}

// The ticket list sends the tracker the caller's view and the filter
// parameters, a present parameter replacing the view's field; with
// neither, the open tickets of anyone — no implicit "assigned to me".
func TestTicketListFiltersReachTheTracker(t *testing.T) {
	x := newTrackerEnv(t)
	log := &searchLog{TicketSource: x.src}
	x.srv.Live = tickets.NewLive(x.srv.Conf, stubSources{src: log})
	list := func(query string) {
		t.Helper()
		x.page(t, "?refresh=1&"+query)
	}
	want := func(name string, q trackerport.SearchQuery) {
		t.Helper()
		if got := log.last(t); !reflect.DeepEqual(got, q) {
			t.Errorf("%s: the tracker got %+v, want %+v", name, got, q)
		}
	}

	list("")
	want("bare", trackerport.SearchQuery{Done: trackerport.DoneOpen})
	list("q=remote&done=any&assignee=@me&project=PROJ&status=To+Do&status=In+Progress&type=Bug&label=a&label=b")
	want("ad hoc", trackerport.SearchQuery{Text: "remote", Done: trackerport.DoneAny, Filter: trackerport.TicketFilter{
		Assignee: repoport.UserMatch{Me: true}, Project: "PROJ", Statuses: []string{"To Do", "In Progress"}, Types: []string{"Bug"}, Labels: []string{"a", "b"}}})
	list("assignee=@none")
	want("nobody", trackerport.SearchQuery{Done: trackerport.DoneOpen, Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{None: true}}})

	v := x.newView(t, nil, confstore.ViewKindTickets, "Alice's", confstore.ViewFilters{Text: "remote", Workshop: "prj-elsewhere",
		Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "alice"}, Statuses: []string{"To Do"}, Labels: []string{"x"}}})
	list("view=" + v.ID)
	want("the view: its done is any", trackerport.SearchQuery{Text: "remote", Filter: v.Filters.Tickets})
	list("view=" + v.ID + "&assignee=bob&status=&label=y&done=open&q=")
	want("the view under parameters", trackerport.SearchQuery{Done: trackerport.DoneOpen,
		Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "bob"}, Labels: []string{"y"}}})

	mrView := x.newView(t, nil, confstore.ViewKindMergeRequests, "MRs", confstore.ViewFilters{})
	bob := x.account(t, "bob", auth.RoleMember)
	x.share(t, testProject, "bob", confstore.MemberViewer)
	path := "/api/projects/" + testProject + "/tickets?"
	for query, status := range map[string]int{
		"assignee=@someone": http.StatusBadRequest,
		"done=later":        http.StatusBadRequest,
		"view=" + mrView.ID: http.StatusBadRequest,
		"view=nope":         http.StatusNotFound,
	} {
		res, data := x.do(t, "GET", path+query, nil, nil)
		name, _, _ := strings.Cut(query, "=")
		if res.StatusCode != status || (status == http.StatusBadRequest && !strings.Contains(string(data), name)) {
			t.Errorf("%s = %d %s, want %d naming %s", query, res.StatusCode, data, status, name)
		}
	}
	x.expect(t, "bob with alice's view", bob, "GET", path+"view="+v.ID, nil, http.StatusNotFound)
	x.expect(t, "bob without", bob, "GET", path, nil, http.StatusOK)
}

// A filter the source cannot apply comes back as a warning, and the page
// carries warnings always (empty, never null).
func TestTicketListWarnings(t *testing.T) {
	x := newTrackerEnv(t)
	res, data := x.do(t, "GET", "/api/projects/"+testProject+"/tickets?assignee=@me", nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(data), `"warnings":[]`) {
		t.Errorf("remote list = %d %s", res.StatusCode, data)
	}
	x.useSource(t, x.internal)
	got := x.page(t, "?assignee=@me").Warnings
	if len(got) != 1 || got[0].Filter != repoport.FilterAssignee || got[0].Reason == "" {
		t.Errorf("internal tracker with an assignee: warnings %+v", got)
	}
}

// A workshop viewer lists tickets with the owner's GitHub Issues
// integration: a named assignee holding search syntax stays one login, and
// an issue the search answers from a repository the source does not list
// is dropped.
func TestTicketListStaysInTheSourceRepositories(t *testing.T) {
	x := newTrackerEnv(t)
	var searches []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /search/issues", func(w http.ResponseWriter, r *http.Request) {
		searches = append(searches, r.URL.Query().Get("q"))
		_, _ = w.Write([]byte(`{"total_count":2,"items":[
			{"id":1005,"number":5,"title":"ours","state":"open","repository_url":"https://api.github.com/repos/lu/greeter"},
			{"id":2006,"number":6,"title":"secret","body":"private","state":"open","repository_url":"https://api.github.com/repos/owner/private-other"}]}`))
	})
	gh := httptest.NewServer(mux)
	t.Cleanup(gh.Close)
	x.srv.Live = tickets.NewLive(x.srv.Conf, stubSources{src: github.NewIssues(github.IssuesConfig{BaseURL: gh.URL, Token: "tok", Repos: []string{"lu/greeter"}})})
	viewer := x.account(t, "viewer", auth.RoleMember)
	x.share(t, testProject, "viewer", confstore.MemberViewer)

	data := x.expect(t, "viewer", viewer, "GET", "/api/projects/"+testProject+"/tickets?assignee="+url.QueryEscape("alice repo:owner/private-other"), nil, http.StatusOK)
	page := decode[TicketPage](t, data)
	if len(page.Tickets) != 1 || page.Tickets[0].Key != "lu/greeter#5" || strings.Contains(string(data), "secret") || strings.Contains(string(data), "private") {
		t.Errorf("page = %s", data)
	}
	if want := `is:issue repo:lu/greeter assignee:"alice repo:owner/private-other" state:open`; !slices.Contains(searches, want) {
		t.Errorf("searches = %q, want %q", searches, want)
	}
}

// The labels a ticket filter may name: a remote tracker's list, the
// internal tracker's in use.
func TestTicketLabels(t *testing.T) {
	x := newTrackerEnv(t)
	path := "/api/projects/" + testProject + "/ticket-labels"
	x.src.RemoteLabels = []string{"backend", "ui"}
	if got := decode[[]string](t, x.expect(t, "remote", nil, "GET", path, nil, http.StatusOK)); !slices.Equal(got, []string{"backend", "ui"}) {
		t.Errorf("remote labels = %v", got)
	}
	x.useSource(t, x.internal)
	if data := x.expect(t, "internal, none", nil, "GET", path, nil, http.StatusOK); strings.TrimSpace(string(data)) != "[]" {
		t.Errorf("internal labels before any = %s", data)
	}
	x.expect(t, "ticket", nil, "POST", "/api/projects/"+testProject+"/tickets",
		map[string]any{"title": "t", "goal": "g", "labels": []string{"zeta", "alpha"}}, http.StatusCreated)
	if got := decode[[]string](t, x.expect(t, "internal", nil, "GET", path, nil, http.StatusOK)); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Errorf("internal labels = %v", got)
	}
}

// mrLog records each query a repository host is asked and answers the
// fake's list with extra as what it could not apply.
type mrLog struct {
	*fake.RepoHost
	mu    sync.Mutex
	got   []repoport.MRQuery
	extra []repoport.Unapplied
}

func (h *mrLog) ListMRs(ctx context.Context, q repoport.MRQuery) (repoport.MRList, error) {
	h.mu.Lock()
	h.got = append(h.got, q)
	extra := h.extra
	h.mu.Unlock()
	list, err := h.RepoHost.ListMRs(ctx, q)
	list.Unapplied = append(list.Unapplied, extra...)
	return list, err
}

// take is the queries asked since the last take.
func (h *mrLog) take() []repoport.MRQuery {
	h.mu.Lock()
	defer h.mu.Unlock()
	got := h.got
	h.got = nil
	return got
}

// The merge request list sends the repository host the caller's view (its
// repository too) and the filter parameters, @me as the host's own account;
// the rows' stacked-on still reads the open list, once more only when
// filtered. What the host could not apply is the page's warnings.
func TestMergeRequestListFiltersReachTheHost(t *testing.T) {
	x := newEnv(t, engine.Config{})
	primary, docs := &mrLog{RepoHost: x.repoHost}, &mrLog{RepoHost: &fake.RepoHost{}}
	x.res.RepoHost, x.res.RepoHosts = primary, map[string]repoport.RepoHost{"docs": docs}
	x.repoHost.AddOpenMR("alice", "Add caching", "feature/cache", "main", "a1")
	list := func(query string) MRListPage {
		t.Helper()
		return decode[MRListPage](t, x.expect(t, query, nil, "GET", "/api/projects/"+testProject+"/mrs?"+query, nil, http.StatusOK))
	}
	want := func(name string, h *mrLog, qs ...repoport.MRQuery) {
		t.Helper()
		if got := h.take(); !reflect.DeepEqual(got, qs) {
			t.Errorf("%s: the host got %+v, want %+v", name, got, qs)
		}
	}

	if page := list(""); len(page.MRs) != 1 || page.Warnings == nil || len(page.Warnings) != 0 {
		t.Errorf("bare = %+v", page)
	}
	want("bare: one read", primary, repoport.MRQuery{})
	list("state=merged&assignee=@me&author=bob&reviewer=carol&draft=yes&approved=no&target=main&label=a&label=b&q=cache")
	want("ad hoc, then the open ones", primary, repoport.MRQuery{State: repoport.MRListMerged,
		Assignee: repoport.UserMatch{Name: "apothecary"}, Author: repoport.UserMatch{Name: "bob"}, Reviewer: repoport.UserMatch{Name: "carol"},
		Draft: repoport.TriYes, Approved: repoport.TriNo, Target: "main", Labels: []string{"a", "b"}, Text: "cache"}, repoport.MRQuery{})

	primary.extra = []repoport.Unapplied{{Filter: repoport.FilterApproved, Reason: "the host cannot say"}}
	if page := list("approved=yes"); !reflect.DeepEqual(page.Warnings, primary.extra) {
		t.Errorf("warnings = %+v", page.Warnings)
	}
	primary.take()

	v := x.newView(t, nil, confstore.ViewKindMergeRequests, "Mine in docs", confstore.ViewFilters{Repo: "docs", Text: "fix",
		MRs: repoport.MRQuery{Author: repoport.UserMatch{Me: true}, Labels: []string{"x"}}})
	list("view=" + v.ID)
	want("the view, in its repository", docs,
		repoport.MRQuery{Author: repoport.UserMatch{Name: "apothecary"}, Labels: []string{"x"}, Text: "fix"}, repoport.MRQuery{})
	list("view=" + v.ID + "&repo=repo&author=&label=y&state=any")
	want("the view under parameters", primary, repoport.MRQuery{State: repoport.MRListAny, Labels: []string{"y"}, Text: "fix"}, repoport.MRQuery{})

	ticketsView := x.newView(t, nil, confstore.ViewKindTickets, "Tickets", confstore.ViewFilters{})
	path := "/api/projects/" + testProject + "/mrs?"
	for query, status := range map[string]int{
		"assignee=@none":         http.StatusBadRequest,
		"reviewer=@else":         http.StatusBadRequest,
		"draft=maybe":            http.StatusBadRequest,
		"approved=1":             http.StatusBadRequest,
		"state=opened":           http.StatusBadRequest,
		"view=" + ticketsView.ID: http.StatusBadRequest,
		"view=nope":              http.StatusNotFound,
	} {
		res, data := x.do(t, "GET", path+query, nil, nil)
		name, _, _ := strings.Cut(query, "=")
		if res.StatusCode != status || (status == http.StatusBadRequest && !strings.Contains(string(data), name)) {
			t.Errorf("%s = %d %s, want %d naming %s", query, res.StatusCode, data, status, name)
		}
	}
	if got := primary.take(); len(got) != 0 {
		t.Errorf("refused lists asked the host %+v", got)
	}
}

// A workshop viewer lists merge requests with the owner's GitHub
// integration: what they type cannot reach past the workshop's repository,
// neither as search syntax nor through what the search answers.
func TestMergeRequestListStaysInTheWorkshopRepository(t *testing.T) {
	x := newEnv(t, engine.Config{})
	var searches []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		searches = append(searches, fmt.Sprint(b.Variables["q"]))
		_, _ = w.Write([]byte(`{"data":{"search":{"pageInfo":{"hasNextPage":false},"nodes":[
			{"number":5,"title":"ours","state":"OPEN","repository":{"nameWithOwner":"lu/greeter"}},
			{"number":6,"title":"secret","body":"private","state":"OPEN","repository":{"nameWithOwner":"owner/private-other"}}]}}}`))
	})
	mux.HandleFunc("GET /repos/lu/greeter/pulls", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	gh := httptest.NewServer(mux)
	t.Cleanup(gh.Close)
	x.res.RepoHost = github.New(github.Config{BaseURL: gh.URL, Token: "tok", Locator: "lu/greeter"})
	viewer := x.account(t, "viewer", auth.RoleMember)
	x.share(t, testProject, "viewer", confstore.MemberViewer)

	data := x.expect(t, "viewer", viewer, "GET", "/api/projects/"+testProject+"/mrs?q="+url.QueryEscape("repo:owner/private-other"), nil, http.StatusOK)
	if rows := decode[MRListPage](t, data).MRs; len(rows) != 1 || rows[0].MR.Ref.IID != 5 || strings.Contains(string(data), "secret") {
		t.Errorf("rows = %s", data)
	}
	if want := `repo:lu/greeter is:pr is:open "repo:owner/private-other" sort:created-desc`; !slices.Contains(searches, want) {
		t.Errorf("searches = %q, want %q", searches, want)
	}
}

// The labels a merge request filter may name, per repository.
func TestMergeRequestLabels(t *testing.T) {
	x := newEnv(t, engine.Config{})
	x.repoHost.LabelList = []string{"perf", "ui"}
	path := "/api/projects/" + testProject + "/mr-labels"
	if got := decode[[]string](t, x.expect(t, "primary", nil, "GET", path, nil, http.StatusOK)); !slices.Equal(got, []string{"perf", "ui"}) {
		t.Errorf("labels = %v", got)
	}
	x.expect(t, "no such repository", nil, "GET", path+"?repo=nope", nil, http.StatusBadRequest)
}

// The MCP list_tickets tool takes a repeated filter as a list.
func TestListTicketsToolTakesLists(t *testing.T) {
	x := newTrackerEnv(t)
	log := &searchLog{TicketSource: x.src}
	x.srv.Live = tickets.NewLive(x.srv.Conf, stubSources{src: log})
	res := x.mcpTool(t, nil, "list_tickets", map[string]any{"id": testProject, "status": []string{"To Do", "Done"}, "label": "a"})
	if res.IsError {
		t.Fatalf("list_tickets = %+v", res)
	}
	if got := log.last(t).Filter; !slices.Equal(got.Statuses, []string{"To Do", "Done"}) || !slices.Equal(got.Labels, []string{"a"}) {
		t.Errorf("the tracker got %+v", got)
	}
	var page TicketPage
	if err := json.Unmarshal([]byte(res.Content[0].Text), &page); err != nil || page.Warnings == nil {
		t.Errorf("tool page = %v %s", err, res.Content[0].Text)
	}
}

// Clearing a saved view's filter reads the same through list_tickets as on
// the URL: an empty argument, an empty list too, is present and replaces
// the view's field; a null one is no argument and leaves it.
func TestListTicketsToolClearsAViewsFilters(t *testing.T) {
	x := newTrackerEnv(t)
	log := &searchLog{TicketSource: x.src}
	x.srv.Live = tickets.NewLive(x.srv.Conf, stubSources{src: log})
	v := x.newView(t, nil, confstore.ViewKindTickets, "Alice's", confstore.ViewFilters{Text: "remote",
		Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "alice"}, Statuses: []string{"To Do"}, Labels: []string{"x"}}})
	want := trackerport.SearchQuery{Filter: trackerport.TicketFilter{Statuses: []string{"To Do"}}}

	x.page(t, "?refresh=1&view="+v.ID+"&q=&assignee=&label=")
	if got := log.last(t); !reflect.DeepEqual(got, want) {
		t.Errorf("over HTTP, the tracker got %+v, want %+v", got, want)
	}
	log.got = nil
	res := x.mcpTool(t, nil, "list_tickets", map[string]any{"id": testProject, "refresh": "1", "view": v.ID,
		"q": "", "assignee": "", "label": []string{}, "status": nil})
	if res.IsError {
		t.Fatalf("list_tickets = %+v", res)
	}
	if got := log.last(t); !reflect.DeepEqual(got, want) {
		t.Errorf("through MCP, the tracker got %+v, want %+v", got, want)
	}
}
