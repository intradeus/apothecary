package gitlab

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
)

const uploadSecret = "0123456789abcdef0123456789abcdef"

const glIssueBody = `{"id":905,"iid":5,"project_id":42,"title":"Flaky router test",
	"description":"It fails **sometimes**.\n\n![trace](/uploads/` + uploadSecret + `/trace%20one.png) and [again](/uploads/` + uploadSecret + `/trace%20one.png)",
	"web_url":"https://gitlab.example.com/lu/greeter/-/issues/5","state":"opened","issue_type":"issue",
	"updated_at":"2026-07-30T11:22:33.000Z","references":{"full":"lu/greeter#5"},
	"assignee":{"username":"lu"},"assignees":[{"username":"lu"}],"labels":["bug"],"milestone":{"id":2,"title":"v1"}}`

func glIssuesStub(t *testing.T) (*httptest.Server, map[string][]map[string]any, *[]url.Values) {
	t.Helper()
	writes := map[string][]map[string]any{}
	var queries []url.Values
	mux := http.NewServeMux()
	record := func(w http.ResponseWriter, r *http.Request, status int, resp string) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		k := r.Method + " " + r.PathValue("project") + " " + r.PathValue("rest")
		writes[k] = append(writes[k], body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}
	mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "tok" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"username":"lu"}`))
	})
	list := func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		_, _ = w.Write([]byte(`[` + glIssueBody + `]`))
	}
	mux.HandleFunc("GET /api/v4/projects/{project}/issues", list)
	mux.HandleFunc("GET /api/v4/groups/{group}/issues", list)
	mux.HandleFunc("GET /api/v4/issues", list)
	mux.HandleFunc("GET /api/v4/projects/{project}/issues/{iid}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("project") != "lu/greeter" || r.PathValue("iid") != "5" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(glIssueBody))
	})
	mux.HandleFunc("PUT /api/v4/projects/{project}/issues/{rest}", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, 200, glIssueBody)
	})
	mux.HandleFunc("POST /api/v4/projects/{project}/issues/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, 201, `{"id":1}`)
	})
	mux.HandleFunc("GET /api/v4/projects/{project}/issues/5/notes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"body":"first"},{"body":"closed","system":true},
			{"body":"Merge request: feat/x: https://gitlab.example.com/lu/greeter/-/merge_requests/7\n\n<!-- apothecary link=https://gitlab.example.com/lu/greeter/-/merge_requests/7 -->"}]`))
	})
	mux.HandleFunc("GET /api/v4/projects/{project}/milestones", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":2,"title":"v1"},{"id":3,"title":"v2"}]`))
	})
	mux.HandleFunc("GET /api/v4/users", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("username") == "lu" {
			_, _ = w.Write([]byte(`[{"id":11}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("POST /api/v4/projects/42/uploads", func(w http.ResponseWriter, _ *http.Request) {
		writes["POST 42 uploads"] = append(writes["POST 42 uploads"], nil)
		_, _ = w.Write([]byte(`{"url":"/uploads/` + uploadSecret + `/home.png","markdown":"![home](/uploads/` + uploadSecret + `/home.png)"}`))
	})
	mux.HandleFunc("GET /api/v4/projects/42/uploads/{secret}/{file}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "tok" || r.PathValue("file") != "trace one.png" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte("png-bytes"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, writes, &queries
}

func TestGitLabIssuesSearchAndFetch(t *testing.T) {
	srv, _, queries := glIssuesStub(t)
	s := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok", Projects: []string{"lu/greeter"}, Groups: []string{"lu"}})
	ctx := context.Background()

	if err := s.Test(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.Search(ctx, trackerport.SearchQuery{Text: "router ~bug is:open assignee:@me", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// The same issue found through the project and its group is listed once.
	if len(got.Tickets) != 1 || got.Tickets[0].Key != "lu/greeter#5" || got.Tickets[0].Assignee != "lu" || got.Tickets[0].Status != "opened" || got.Tickets[0].Done {
		t.Errorf("search = %+v", got)
	}
	if len(*queries) != 2 {
		t.Fatalf("want one call per scope, got %d", len(*queries))
	}
	q := (*queries)[0]
	if q.Get("search") != "router" || q.Get("labels") != "bug" || q.Get("state") != "opened" || q.Get("scope") != "assigned_to_me" {
		t.Errorf("query = %v", q)
	}
	if _, err := s.Search(ctx, trackerport.SearchQuery{Done: trackerport.DoneOpen, Limit: 10}); err != nil {
		t.Fatal(err)
	}
	// Empty text has no implicit "assigned to me" any more.
	if q := (*queries)[2]; q.Get("scope") != "all" || q.Get("state") != "opened" || q.Has("search") {
		t.Errorf("empty query = %v", q)
	}
	// A key looks the issue up directly; a bare number uses the one project.
	byKey, err := s.Search(ctx, trackerport.SearchQuery{Text: "#5", Limit: 10})
	if err != nil || len(byKey.Tickets) != 1 || byKey.Tickets[0].Key != "lu/greeter#5" {
		t.Errorf("search by key = %+v, %v", byKey, err)
	}
	// ...and the done filter holds for it: issue 5 is open.
	if closed, err := s.Search(ctx, trackerport.SearchQuery{Text: "#5", Done: trackerport.DoneOnly}); err != nil || len(closed.Tickets) != 0 {
		t.Errorf("closed by key = %+v, %v", closed, err)
	}
	if len(*queries) != 4 {
		t.Errorf("a key search still hit the list endpoint: %v", *queries)
	}
	// No scope configured: the token's own issues list.
	if _, err := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok"}).Search(ctx, trackerport.SearchQuery{Text: "x", Limit: 10}); err != nil {
		t.Fatal(err)
	}

	tk, err := s.Fetch(ctx, "lu/greeter#5")
	if err != nil {
		t.Fatal(err)
	}
	if tk.URL != "https://gitlab.example.com/lu/greeter/-/issues/5" || tk.Updated.IsZero() || tk.Type != "Issue" || tk.TypeID != "issue" {
		t.Errorf("fetch = %+v", tk)
	}
	if tk.RemoteID != "905" || tk.StatusID != "opened" || strings.Join(tk.Labels, ",") != "bug" {
		t.Errorf("ids and labels = %q %q %q", tk.RemoteID, tk.StatusID, tk.Labels)
	}
	if _, err := s.Fetch(ctx, "lu/greeter#404"); !errors.Is(err, trackerport.ErrTicketNotFound) {
		t.Errorf("a missing issue = %v, want ErrTicketNotFound", err)
	}
	// Upload links become absolute, and each file is listed once.
	if !strings.Contains(tk.Body, "]("+srv.URL+"/-/project/42/uploads/"+uploadSecret+"/trace%20one.png)") {
		t.Errorf("body = %q", tk.Body)
	}
	if len(tk.Attachments) != 1 || tk.Attachments[0].Filename != "trace one.png" {
		t.Fatalf("attachments = %+v", tk.Attachments)
	}
	rc, err := s.OpenAttachment(ctx, tk.Attachments[0])
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	if string(data) != "png-bytes" {
		t.Errorf("attachment = %q", data)
	}
	if _, err := s.OpenAttachment(ctx, trackerport.SourceAttachment{Filename: "x", URL: "https://evil.example/x"}); err == nil {
		t.Error("an attachment on another host was opened with the token")
	}
	if _, err := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok"}).Fetch(ctx, "#5"); err == nil {
		t.Error("a bare number with no configured project was accepted")
	}
	// A bare number is an issue IID here: a stable id (905, issue 5's)
	// handed to Fetch would read an unrelated issue, so the adapter offers no
	// fetch by it and a live read never retries a missing key that way.
	if _, ok := any(s).(trackerport.TicketByRemoteID); ok {
		t.Error("GitLab Issues claims a fetch by stable id")
	}
}

func TestGitLabIssuesTransition(t *testing.T) {
	srv, writes, _ := glIssuesStub(t)
	s := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	if err := s.Transition(ctx, "lu/greeter#5", "closed"); err != nil {
		t.Fatal(err)
	}
	puts := writes["PUT lu/greeter 5"]
	if len(puts) != 1 || puts[0]["state_event"] != "close" {
		t.Errorf("puts = %+v", puts)
	}
	// The stub's issue reads opened, so "opened" (and "open") are already there.
	if err := s.Transition(ctx, "lu/greeter#5", "opened"); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(ctx, "lu/greeter#5", "Open"); err != nil {
		t.Fatal(err)
	}
	if len(writes["PUT lu/greeter 5"]) != 1 {
		t.Error("an already-opened issue was updated")
	}
	var unreachable *trackerport.ErrStatusUnreachable
	if err := s.Transition(ctx, "lu/greeter#5", "In Progress"); !errors.As(err, &unreachable) || strings.Join(unreachable.Reachable, ",") != "opened,closed" {
		t.Errorf("err = %v", err)
	}
}

func TestGitLabIssuesFieldsAndLink(t *testing.T) {
	srv, writes, _ := glIssuesStub(t)
	s := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	if err := s.SetFields(ctx, "lu/greeter#5", map[string]string{"labels": "bug, needs-review", "milestone": "V2", "assignees": "@lu"}); err != nil {
		t.Fatal(err)
	}
	p := writes["PUT lu/greeter 5"][0]
	if p["labels"] != "bug,needs-review" || p["milestone_id"] != float64(3) {
		t.Errorf("update = %v", p)
	}
	if ids, _ := p["assignee_ids"].([]any); len(ids) != 1 || ids[0] != float64(11) {
		t.Errorf("assignee_ids = %v", p["assignee_ids"])
	}
	var unsupported *trackerport.ErrFieldUnsupported
	if err := s.SetFields(ctx, "lu/greeter#5", map[string]string{"Feature flags": "x"}); !errors.As(err, &unsupported) || len(unsupported.Supported) != 3 {
		t.Errorf("custom field: err = %v", err)
	}
	var unknown *trackerport.ErrFieldUnknown
	if err := s.SetFields(ctx, "lu/greeter#5", map[string]string{"milestone": "v9"}); !errors.As(err, &unknown) {
		t.Errorf("unknown milestone: err = %v", err)
	}
	if err := s.SetFields(ctx, "lu/greeter#5", map[string]string{"assignees": "nobody"}); !errors.As(err, &unknown) {
		t.Errorf("unknown user: err = %v", err)
	}
	cur, err := s.Fields(ctx, "lu/greeter#5", []string{"labels", "milestone", "assignees"})
	if err != nil {
		t.Fatal(err)
	}
	if cur["labels"] != "bug" || cur["milestone"] != "v1" || cur["assignees"] != "lu" {
		t.Errorf("fields = %v", cur)
	}

	comments, err := s.ListComments(ctx, "lu/greeter#5")
	if err != nil || len(comments) != 2 || comments[0].Body != "first" {
		t.Errorf("comments = %+v (system notes must be dropped), %v", comments, err)
	}
	// The link already posted (its marker is in the notes) is not posted again.
	mr7 := "https://gitlab.example.com/lu/greeter/-/merge_requests/7"
	if err := s.AddLink(ctx, "lu/greeter#5", trackerport.TicketLink{Title: "Merge request: feat/x", URL: mr7}); err != nil {
		t.Fatal(err)
	}
	if len(writes["POST lu/greeter 5/notes"]) != 0 {
		t.Error("an already-linked merge request was posted again")
	}
	mr8 := "https://gitlab.example.com/lu/greeter/-/merge_requests/8"
	if err := s.AddLink(ctx, "lu/greeter#5", trackerport.TicketLink{Title: "Merge request: feat/y", URL: mr8}); err != nil {
		t.Fatal(err)
	}
	posts := writes["POST lu/greeter 5/notes"]
	if len(posts) != 1 || !strings.Contains(posts[0]["body"].(string), linkMarker(mr8)) {
		t.Errorf("link note = %+v", posts)
	}
}

// A note's attachment goes up to the issue's own project.
func TestGitLabIssuesAttachUploadsToTheIssueProject(t *testing.T) {
	srv, writes, _ := glIssuesStub(t)
	s := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok"})
	att, err := s.Attach(context.Background(), "lu/greeter#5", "home.png", "image/png", []byte("x"))
	if err != nil || len(writes["POST 42 uploads"]) != 1 || att.URL != srv.URL+"/-/project/42/uploads/"+uploadSecret+"/home.png" {
		t.Fatalf("att %+v err %v", att, err)
	}
}

// An issue's status list is opened/closed; its types are the work item
// types the issues API serves, a type GitLab added since read as itself.
func TestGitLabIssuesMetadata(t *testing.T) {
	s := NewIssues(IssuesConfig{BaseURL: "https://gitlab.example.com", Token: "tok"})
	ctx := context.Background()
	statuses, err := s.Statuses(ctx)
	if err != nil || len(statuses) != 2 || statuses[0] != (trackerport.RemoteStatus{ID: "opened", Name: "Open", Category: trackerport.CategoryNew}) ||
		statuses[1] != (trackerport.RemoteStatus{ID: "closed", Name: "Closed", Category: trackerport.CategoryDone}) {
		t.Errorf("statuses = %+v, %v", statuses, err)
	}
	types, err := s.Types(ctx)
	if err != nil || len(types) != 4 || types[0] != (trackerport.RemoteType{ID: "issue", Name: "Issue"}) || types[1].ID != "incident" {
		t.Errorf("types = %+v, %v", types, err)
	}
	types[0].Name = "changed"
	if again, _ := s.Types(ctx); again[0].Name != "Issue" {
		t.Error("Types shares storage")
	}
	if got := issueTypeOf("key_result"); got != (trackerport.RemoteType{ID: "key_result", Name: "key_result"}) {
		t.Errorf("unknown type = %+v", got)
	}
}

// Search pages a scope by page number while it serves full pages; the done
// filter is the state, overriding one typed in the search box, and a closed
// issue is Done.
func TestGitLabIssuesSearchPagesAndFiltersDone(t *testing.T) {
	var queries []url.Values
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/{project}/issues", func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`[{"id":13,"iid":3,"state":"closed","references":{"full":"lu/greeter#3"}}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"id":11,"iid":1,"state":"closed","references":{"full":"lu/greeter#1"}},{"id":12,"iid":2,"state":"closed","references":{"full":"lu/greeter#2"}}]`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"lu/greeter"}})
	ctx := context.Background()

	q := trackerport.SearchQuery{Text: "router is:open", Done: trackerport.DoneOnly, Limit: 2}
	first, err := s.Search(ctx, q)
	if err != nil || len(first.Tickets) != 2 || !first.Tickets[0].Done || first.Next == "" {
		t.Fatalf("first = %+v, %v", first, err)
	}
	q.Cursor = first.Next
	second, err := s.Search(ctx, q)
	if err != nil || len(second.Tickets) != 1 || second.Tickets[0].Key != "lu/greeter#3" || second.Next != "" {
		t.Fatalf("second = %+v, %v", second, err)
	}
	for i, v := range queries {
		if v.Get("state") != "closed" || v.Get("per_page") != "2" || v.Get("page") != strconv.Itoa(i+1) {
			t.Errorf("query %d = %v", i, v)
		}
	}
	for _, bad := range []string{"-1", "e30", base64.RawURLEncoding.EncodeToString([]byte(`{"at":[0,0]}`))} {
		if _, err := s.Search(ctx, trackerport.SearchQuery{Cursor: bad}); err == nil {
			t.Errorf("cursor %q was accepted", bad)
		}
	}
}

// Over a project and a group holding it, a page holds at most the limit and
// an issue listed through one scope is not listed again through the other —
// on the same page, or on a later one when its copy is on another page of
// the other scope's list.
func TestGitLabIssuesSearchMergesOverlappingScopes(t *testing.T) {
	row := func(iid int, month int) string {
		return fmt.Sprintf(`{"id":%d,"iid":%d,"updated_at":"2026-%02d-01T00:00:00Z","references":{"full":"g/p#%d"}}`, 100+iid, iid, month, iid)
	}
	lists := map[string][]string{
		"/api/v4/projects/g%2Fp/issues": {row(4, 4), row(2, 2)},
		"/api/v4/groups/g/issues":       {row(2, 2), row(1, 1)},
	}
	var calls []string
	serve := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		per, _ := strconv.Atoi(q.Get("per_page"))
		page, _ := strconv.Atoi(q.Get("page"))
		calls = append(calls, r.URL.EscapedPath()+" "+q.Get("page"))
		all := lists[r.URL.EscapedPath()]
		from, to := min((page-1)*per, len(all)), min(page*per, len(all))
		_, _ = w.Write([]byte("[" + strings.Join(all[from:to], ",") + "]"))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/{project}/issues", serve)
	mux.HandleFunc("GET /api/v4/groups/{group}/issues", serve)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"g/p"}, Groups: []string{"g"}})
	ctx := context.Background()

	var pages [][]string
	q := trackerport.SearchQuery{Text: "x", Limit: 2}
	for range 4 {
		got, err := s.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, it := range got.Tickets {
			keys = append(keys, it.Key)
		}
		pages = append(pages, keys)
		if got.Next == "" {
			break
		}
		q.Cursor = got.Next
	}
	// g/p#2 ends page 1 through the project; its copy heads the group's
	// list, which page 2 reads from its start.
	if want := [][]string{{"g/p#4", "g/p#2"}, {"g/p#1"}}; !reflect.DeepEqual(pages, want) {
		t.Errorf("pages = %v, want %v (calls %v)", pages, want, calls)
	}
}

// filterServer answers every issues list from one fixed list, narrowed to
// its issue_type when the query names one, paged by per_page/page, and
// records the queries.
func filterServer(t *testing.T, rows []string) (*httptest.Server, *[]url.Values) {
	var queries []url.Values
	serve := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		queries = append(queries, q)
		list := rows
		if typ := q.Get("issue_type"); typ != "" {
			list = nil
			for _, row := range rows {
				var it struct {
					IssueType string `json:"issue_type"`
				}
				_ = json.Unmarshal([]byte(row), &it)
				if it.IssueType == typ {
					list = append(list, row)
				}
			}
		}
		per, _ := strconv.Atoi(q.Get("per_page"))
		page, _ := strconv.Atoi(q.Get("page"))
		from, to := min((page-1)*per, len(list)), min(page*per, len(list))
		_, _ = w.Write([]byte("[" + strings.Join(list[from:to], ",") + "]"))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/{project}/issues", serve)
	mux.HandleFunc("GET /api/v4/groups/{group}/issues", serve)
	mux.HandleFunc("GET /api/v4/issues", serve)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &queries
}

func TestGitLabIssuesSearchFilterParams(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		f    trackerport.TicketFilter
		done trackerport.DoneFilter
		want url.Values // beyond order_by/sort/per_page/page
	}{
		{"none", trackerport.TicketFilter{}, trackerport.DoneAny, url.Values{"scope": {"all"}}},
		{"me", trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}, trackerport.DoneAny, url.Values{"scope": {"assigned_to_me"}}},
		{"name", trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "lu"}}, trackerport.DoneAny, url.Values{"scope": {"all"}, "assignee_username": {"lu"}}},
		{"unassigned", trackerport.TicketFilter{Assignee: repoport.UserMatch{None: true}}, trackerport.DoneAny, url.Values{"scope": {"all"}, "assignee_id": {"None"}}},
		{"labels", trackerport.TicketFilter{Labels: []string{"bug", "p1"}}, trackerport.DoneAny, url.Values{"scope": {"all"}, "labels": {"bug,p1"}}},
		{"one status", trackerport.TicketFilter{Statuses: []string{"Closed"}}, trackerport.DoneAny, url.Values{"scope": {"all"}, "state": {"closed"}}},
		{"both statuses", trackerport.TicketFilter{Statuses: []string{"Open", "Closed"}}, trackerport.DoneOpen, url.Values{"scope": {"all"}, "state": {"opened"}}},
		{"one type", trackerport.TicketFilter{Types: []string{"Incident"}}, trackerport.DoneAny, url.Values{"scope": {"all"}, "issue_type": {"incident"}}},
		// issue_type takes one value: one list per type, the first incident's.
		{"two types", trackerport.TicketFilter{Types: []string{"Incident", "Task"}}, trackerport.DoneAny, url.Values{"scope": {"all"}, "issue_type": {"incident"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, queries := filterServer(t, nil)
			// No scope configured: the global endpoint, which needs scope=all.
			s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok"})
			if _, err := s.Search(ctx, trackerport.SearchQuery{Filter: tc.f, Done: tc.done, Limit: 5}); err != nil {
				t.Fatal(err)
			}
			got := (*queries)[0]
			for _, k := range []string{"order_by", "sort", "per_page", "page"} {
				got.Del(k)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("query = %v, want %v", got, tc.want)
			}
		})
	}
	// A status contradicting the done filter matches nothing, without a call.
	ts, queries := filterServer(t, nil)
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok"})
	got, err := s.Search(ctx, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Statuses: []string{"Closed"}}, Done: trackerport.DoneOpen})
	if err != nil || len(got.Tickets) != 0 || len(*queries) != 0 {
		t.Errorf("contradiction = %+v, %v, %d calls", got, err, len(*queries))
	}
}

// A key looked up directly passes the same filter as a listed issue: *me*
// is the token's user, matched against every assignee, never skipped.
func TestGitLabIssuesSearchKeyHonoursTheFilter(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, me string
		f        trackerport.TicketFilter
		found    bool
	}{
		{"me, assigned", "lu", trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}, true},
		{"me, a co-assignee", "kim", trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}, true},
		{"me, not assigned", "someone-else", trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}, false},
		{"named", "x", trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "@KIM"}}, true},
		{"another name", "x", trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "jo"}}, false},
		{"unassigned", "x", trackerport.TicketFilter{Assignee: repoport.UserMatch{None: true}}, false},
		{"label", "x", trackerport.TicketFilter{Labels: []string{"bug"}}, true},
		{"missing label", "x", trackerport.TicketFilter{Labels: []string{"bug", "p1"}}, false},
		{"status", "x", trackerport.TicketFilter{Statuses: []string{"Open"}}, true},
		{"other status", "x", trackerport.TicketFilter{Statuses: []string{"Closed"}}, false},
		{"type", "x", trackerport.TicketFilter{Types: []string{"Issue"}}, true},
		{"other type", "x", trackerport.TicketFilter{Types: []string{"Task"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			whoami := 0
			mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, _ *http.Request) {
				whoami++
				_, _ = fmt.Fprintf(w, `{"username":%q}`, tc.me)
			})
			mux.HandleFunc("GET /api/v4/projects/{project}/issues/5", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"iid":5,"state":"opened","issue_type":"issue","labels":["bug"],"references":{"full":"lu/greeter#5"},
					"assignee":{"username":"lu"},"assignees":[{"username":"lu"},{"username":"kim"}]}`))
			})
			listed := 0
			mux.HandleFunc("GET /api/v4/projects/{project}/issues", func(w http.ResponseWriter, _ *http.Request) {
				listed++
				_, _ = w.Write([]byte(`[]`))
			})
			ts := httptest.NewServer(mux)
			defer ts.Close()
			s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"lu/greeter"}})
			got, err := s.Search(ctx, trackerport.SearchQuery{Text: "lu/greeter#5", Filter: tc.f})
			if err != nil {
				t.Fatal(err)
			}
			if found := len(got.Tickets) == 1; found != tc.found || listed != 0 {
				t.Errorf("found = %v (listed %d), want %v", found, listed, tc.found)
			}
			if wantWhoami := tc.f.Assignee.Me; (whoami > 0) != wantWhoami {
				t.Errorf("whoami called %d times", whoami)
			}
		})
	}
	// *me* unresolved is an error, never an unfiltered hit.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	mux.HandleFunc("GET /api/v4/projects/{project}/issues/5", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"iid":5,"state":"opened","references":{"full":"lu/greeter#5"},"assignee":{"username":"x"}}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"lu/greeter"}})
	if got, err := s.Search(ctx, trackerport.SearchQuery{Text: "#5", Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}}); err == nil || len(got.Tickets) != 0 {
		t.Errorf("unresolved me = %+v, %v", got, err)
	}
}

// A status or type GitLab does not have is named unapplied, on the list
// and on a key alike; what it does have in the same selection still holds.
func TestGitLabIssuesSearchUnknownStatusesAndTypes(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		f         trackerport.TicketFilter
		want      url.Values // the list's state and issue_type
		unapplied []string
		keyFound  bool // issue 5: opened, an issue
	}{
		{"unknown status", trackerport.TicketFilter{Statuses: []string{"TODO"}}, url.Values{}, []string{repoport.FilterStatus}, true},
		{"known and unknown status", trackerport.TicketFilter{Statuses: []string{"TODO", "Closed"}}, url.Values{"state": {"closed"}}, []string{repoport.FilterStatus}, false},
		{"unknown type", trackerport.TicketFilter{Types: []string{"Bug"}}, url.Values{}, []string{repoport.FilterType}, true},
		{"known and unknown type", trackerport.TicketFilter{Types: []string{"Bug", "Task"}}, url.Values{"issue_type": {"task"}}, []string{repoport.FilterType}, false},
		{"both unknown", trackerport.TicketFilter{Statuses: []string{"TODO"}, Types: []string{"Bug"}}, url.Values{}, []string{repoport.FilterStatus, repoport.FilterType}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, queries := glIssuesStub(t)
			s := NewIssues(IssuesConfig{BaseURL: srv.URL, Token: "tok", Projects: []string{"lu/greeter"}})
			unapplied := func(page trackerport.SearchPage) []string {
				var names []string
				for _, u := range page.Unapplied {
					if u.Reason == "" {
						t.Errorf("%s has no reason", u.Filter)
					}
					names = append(names, u.Filter)
				}
				return names
			}
			list, err := s.Search(ctx, trackerport.SearchQuery{Filter: tc.f})
			if err != nil {
				t.Fatal(err)
			}
			got := url.Values{}
			for _, k := range []string{"state", "issue_type"} {
				if v := (*queries)[0].Get(k); v != "" {
					got.Set(k, v)
				}
			}
			if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(unapplied(list), tc.unapplied) {
				t.Errorf("list: query %v, unapplied %+v", got, list.Unapplied)
			}
			key, err := s.Search(ctx, trackerport.SearchQuery{Text: "#5", Filter: tc.f})
			if err != nil {
				t.Fatal(err)
			}
			if found := len(key.Tickets) == 1; found != tc.keyFound || !reflect.DeepEqual(unapplied(key), tc.unapplied) {
				t.Errorf("key: found %v, unapplied %+v", found, key.Unapplied)
			}
		})
	}
}

// Several types are one host-filtered list each, merged newest first: the
// pages hold every matching row once, in order, and each page reads at most
// a page of each list.
func TestGitLabIssuesSearchTypesAreOneListEach(t *testing.T) {
	row := func(iid int, typ string) string {
		return fmt.Sprintf(`{"id":%d,"iid":%d,"issue_type":%q,"updated_at":"2026-01-%02dT00:00:00Z","references":{"full":"g/p#%d"}}`, 100+iid, iid, typ, 30-iid, iid)
	}
	ts, queries := filterServer(t, []string{row(1, "issue"), row(2, "task"), row(3, "issue"), row(4, "incident"), row(5, "issue"), row(6, "task"), row(7, "issue")})
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"g/p"}})
	q := trackerport.SearchQuery{Filter: trackerport.TicketFilter{Types: []string{"Task", "Incident"}}, Limit: 2}
	var pages [][]string
	for range 5 {
		*queries = nil
		got, err := s.Search(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, it := range got.Tickets {
			keys = append(keys, it.Key)
		}
		pages = append(pages, keys)
		var types []string
		for _, query := range *queries {
			types = append(types, query.Get("issue_type"))
		}
		if len(types) > 2 || slices.Contains(types, "") {
			t.Errorf("page %d read %v", len(pages), types)
		}
		if got.Next == "" {
			break
		}
		q.Cursor = got.Next
	}
	if want := [][]string{{"g/p#2", "g/p#4"}, {"g/p#6"}}; !reflect.DeepEqual(pages, want) {
		t.Errorf("pages = %v, want %v", pages, want)
	}
}

// A type no issue has costs a call per list, not a walk through the source.
func TestGitLabIssuesSearchSparseTypesReadOnePageEach(t *testing.T) {
	rows := make([]string, 5000)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"id":%d,"iid":%d,"issue_type":"issue","updated_at":"2026-01-01T00:00:00Z","references":{"full":"g/p#%d"}}`, i+1, i+1, i+1)
	}
	ts, queries := filterServer(t, rows)
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"g/p"}})
	got, err := s.Search(context.Background(), trackerport.SearchQuery{Filter: trackerport.TicketFilter{Types: []string{"Task", "Incident"}}, Limit: 25})
	if err != nil || len(got.Tickets) != 0 || got.Next != "" || len(*queries) != 2 {
		t.Errorf("got %+v, %v in %d calls", got, err, len(*queries))
	}
}

func TestGitLabIssuesSearchProject(t *testing.T) {
	ctx := context.Background()
	var paths []string
	mux := http.NewServeMux()
	record := func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		_, _ = w.Write([]byte(`[]`))
	}
	mux.HandleFunc("GET /api/v4/projects/{project}/issues", record)
	mux.HandleFunc("GET /api/v4/groups/{group}/issues", record)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"a/one"}, Groups: []string{"g"}})
	for _, tc := range []struct {
		project   string
		paths     []string
		unapplied bool
	}{
		{"a/one", []string{"/api/v4/projects/a%2Fone/issues"}, false},
		{"g/sub/two", []string{"/api/v4/projects/g%2Fsub%2Ftwo/issues"}, false},
		{"other/x", []string{"/api/v4/projects/a%2Fone/issues", "/api/v4/groups/g/issues"}, true},
	} {
		paths = nil
		got, err := s.Search(ctx, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Project: tc.project}, Limit: 5})
		if err != nil || !reflect.DeepEqual(paths, tc.paths) {
			t.Errorf("%s: paths = %v, %v", tc.project, paths, err)
		}
		if un := len(got.Unapplied) == 1 && got.Unapplied[0].Filter == repoport.FilterProject; un != tc.unapplied || !tc.unapplied && got.Unapplied != nil {
			t.Errorf("%s: unapplied = %+v", tc.project, got.Unapplied)
		}
	}
}

// A key searched within a project filter is looked up in that project: a
// short key is the filter's project's issue, a key of another project
// matches nothing, and a project outside the source is named unapplied.
func TestGitLabIssuesSearchKeyWithinTheProject(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, text, project string
		got                 []string // the issues looked up
		found, unapplied    bool
	}{
		{"its project's key", "gitlab-org/cli#8884", "gitlab-org/cli", []string{"/api/v4/projects/gitlab-org%2Fcli/issues/8884"}, true, false},
		{"case and .git", "GitLab-Org/CLI#8884", "gitlab-org/cli.git", []string{"/api/v4/projects/GitLab-Org%2FCLI/issues/8884"}, true, false},
		{"short key", "#8884", "gitlab-org/cli", []string{"/api/v4/projects/gitlab-org%2Fcli/issues/8884"}, true, false},
		{"bare number", "8884", "g/sub", []string{"/api/v4/projects/g%2Fsub/issues/8884"}, true, false},
		{"another project's key", "g/sub#8884", "gitlab-org/cli", nil, false, false},
		{"a project outside the source", "gitlab-org/cli#8884", "other/x", []string{"/api/v4/projects/gitlab-org%2Fcli/issues/8884"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			listed := 0
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v4/projects/{project}/issues/{iid}", func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.URL.EscapedPath())
				_, _ = fmt.Fprintf(w, `{"iid":8884,"state":"opened","references":{"full":"%s#8884"}}`, r.PathValue("project"))
			})
			mux.HandleFunc("GET /api/v4/projects/{project}/issues", func(w http.ResponseWriter, _ *http.Request) {
				listed++
				_, _ = w.Write([]byte(`[]`))
			})
			ts := httptest.NewServer(mux)
			defer ts.Close()
			s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"gitlab-org/cli"}, Groups: []string{"g"}})
			page, err := s.Search(ctx, trackerport.SearchQuery{Text: tc.text, Filter: trackerport.TicketFilter{Project: tc.project}})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.got) || (len(page.Tickets) == 1) != tc.found || listed != 0 {
				t.Errorf("looked up %v, found %d, listed %d", got, len(page.Tickets), listed)
			}
			if un := len(page.Unapplied) == 1 && page.Unapplied[0].Filter == repoport.FilterProject; un != tc.unapplied || !tc.unapplied && page.Unapplied != nil {
				t.Errorf("unapplied = %+v", page.Unapplied)
			}
		})
	}
}

func TestGitLabIssuesLabels(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/a%2Fone/labels", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"p1"},{"name":"bug"}]`))
	})
	mux.HandleFunc("GET /api/v4/groups/g/labels", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"bug"},{"name":"area"}]`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	s := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Projects: []string{"a/one"}, Groups: []string{"g"}})
	got, err := s.Labels(context.Background())
	if err != nil || !reflect.DeepEqual(got, []string{"area", "bug", "p1"}) {
		t.Errorf("labels = %v, %v", got, err)
	}
	if got, err := NewIssues(IssuesConfig{BaseURL: ts.URL, Token: "tok", Groups: []string{"missing"}}).Labels(context.Background()); err == nil || got != nil {
		t.Errorf("failure = %v, %v", got, err)
	}
}
