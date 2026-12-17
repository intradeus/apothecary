package jira

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
)

// issueBody is a v3 issue response with an ADF description and one attachment.
const issueBody = `{
  "id": "10042",
  "key": "PROJ-7",
  "fields": {
    "summary": "Add a Farewell function",
    "description": {"type":"doc","version":1,"content":[
      {"type":"paragraph","content":[{"type":"text","text":"The greeter only says hello."}]}
    ]},
    "status": {"id": "10000", "name": "To Do", "statusCategory": {"key": "new"}},
    "issuetype": {"id": "10001", "name": "Story"},
    "labels": ["greeter", "ux"],
    "assignee": {"displayName": "Dev User"},
    "updated": "2026-07-30T11:22:33.000+0200",
    "attachment": [
      {"id": 10001, "filename": "spec.md", "mimeType": "text/markdown", "size": 12,
       "content": "%s/rest/api/3/attachment/content/10001"}
    ]
  }
}`

func TestFetchMapsIssueAndAttachments(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rest/api/3/issue/PROJ-7":
			if got := r.URL.Query().Get("fields"); !strings.Contains(got, "attachment") || !strings.Contains(got, "labels") {
				t.Errorf("fetch did not request attachments and labels: fields=%q", got)
			}
			w.Write([]byte(strings.Replace(issueBody, "%s", srv.URL, 1)))
		case strings.HasPrefix(r.URL.Path, "/rest/api/3/attachment/content/"):
			if r.Header.Get("Authorization") == "" {
				t.Error("attachment download sent no credential")
			}
			w.Write([]byte("# Farewell"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Email: "you@acme.com", Token: "tok"})
	tk, err := c.Fetch(context.Background(), "PROJ-7")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Title != "Add a Farewell function" || tk.Status != "To Do" || tk.Type != "Story" || tk.Done {
		t.Errorf("mapped ticket = %+v", tk)
	}
	if tk.RemoteID != "10042" || tk.StatusID != "10000" || tk.TypeID != "10001" || !reflect.DeepEqual(tk.Labels, []string{"greeter", "ux"}) {
		t.Errorf("ids and labels = %q %q %q %q", tk.RemoteID, tk.StatusID, tk.TypeID, tk.Labels)
	}
	if tk.Body != "The greeter only says hello." {
		t.Errorf("body = %q, want the ADF rendered to markdown", tk.Body)
	}
	if tk.URL != srv.URL+"/browse/PROJ-7" {
		t.Errorf("url = %q", tk.URL)
	}
	if tk.Updated.IsZero() {
		t.Error("updated timestamp did not parse (Jira's offset has no colon)")
	}
	if len(tk.Attachments) != 1 || tk.Attachments[0].Filename != "spec.md" || tk.Attachments[0].ID != "10001" {
		t.Fatalf("attachments = %+v", tk.Attachments)
	}

	rc, err := c.OpenAttachment(context.Background(), tk.Attachments[0])
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	data, _ := io.ReadAll(rc)
	if string(data) != "# Farewell" {
		t.Errorf("attachment bytes = %q", data)
	}
}

// A tracker must not be able to aim an authenticated engine request at a host
// of its choosing: an attachment URL outside the configured site is refused.
func TestOpenAttachmentRefusesForeignHost(t *testing.T) {
	c := New(Config{BaseURL: "https://acme.atlassian.net", Email: "a@b.c", Token: "tok"})
	_, err := c.OpenAttachment(context.Background(),
		trackerport.SourceAttachment{Filename: "evil.md", URL: "https://evil.example/steal"})
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("err = %v, want a refusal naming the foreign host", err)
	}
}

// Search uses Cloud's /search/jql; a deployment that 404s it (Data Center)
// must fall back to the classic /search rather than reporting a search error.
func TestSearchFallsBackToClassicEndpoint(t *testing.T) {
	var hitNew, hitOld bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/3/search/jql":
			hitNew = true
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"errorMessages":["gone"]}`))
		case "/rest/api/3/search":
			hitOld = true
			if jql := r.URL.Query().Get("jql"); !strings.Contains(jql, `text ~ "router*"`) {
				t.Errorf("jql = %q", jql)
			}
			w.Write([]byte(`{"issues":[{"key":"PROJ-9","fields":{"summary":"Router","description":"plain text"}}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"})
	page, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "router", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !hitNew || !hitOld {
		t.Fatalf("endpoints tried: new=%v old=%v", hitNew, hitOld)
	}
	if got := page.Tickets; len(got) != 1 || got[0].Key != "PROJ-9" || got[0].Body != "plain text" {
		t.Fatalf("results = %+v", got)
	}
}

func TestSearchPostsFieldsAndLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			JQL        string   `json:"jql"`
			MaxResults int      `json:"maxResults"`
			Fields     []string `json:"fields"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.MaxResults != 5 {
			t.Errorf("maxResults = %d", body.MaxResults)
		}
		if len(body.Fields) == 0 {
			t.Error("no fields requested — /search/jql answers with ids only")
		}
		if !strings.Contains(body.JQL, `key = "PROJ-7"`) {
			t.Errorf("jql = %q, want a direct key lookup", body.JQL)
		}
		w.Write([]byte(`{"issues":[]}`))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"})
	if _, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "proj-7", Limit: 5}); err != nil {
		t.Fatal(err)
	}
}

// A bare number is what people actually type ("2624"), and Jira's own quick
// search resolves it. JQL cannot match a key by its number half, so the
// candidate key is built from the configured project filter and fetched
// directly — with no project-listing request needed.
func TestSearchByBareNumberUsesConfiguredProject(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/rest/api/3/issue/PROJ-2624":
			w.Write([]byte(`{"key":"PROJ-2624","fields":{"summary":"The one you meant"}}`))
		case "/rest/api/3/search/jql":
			w.Write([]byte(`{"issues":[{"key":"PROJ-9","fields":{"summary":"mentions 2624 in passing"}}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok", JQL: "project = PROJ"})
	page, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "2624", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Tickets; len(got) != 2 || got[0].Key != "PROJ-2624" {
		t.Fatalf("results = %+v, want the exact key first then text hits", got)
	}
	for _, p := range paths {
		if strings.Contains(p, "/project") {
			t.Errorf("listed projects despite a configured filter (%s)", p)
		}
	}
}

// With no filter configured the candidates come from the projects the account
// can see, cached after the first lookup; a project without that issue 404s
// and is simply not a hit.
func TestSearchByBareNumberProbesVisibleProjects(t *testing.T) {
	var listings int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/rest/api/3/project/search"):
			listings++
			w.Write([]byte(`{"values":[{"key":"AAA"},{"key":"BBB"}]}`))
		case r.URL.Path == "/rest/api/3/issue/BBB-2624":
			w.Write([]byte(`{"key":"BBB-2624","fields":{"summary":"found"}}`))
		case r.URL.Path == "/rest/api/3/issue/AAA-2624":
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"errorMessages":["Issue does not exist"]}`))
		case r.URL.Path == "/rest/api/3/search/jql":
			w.Write([]byte(`{"issues":[]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"})
	page, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "#2624", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Tickets; len(got) != 1 || got[0].Key != "BBB-2624" {
		t.Fatalf("results = %+v, want only the project that has it", got)
	}
	if _, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "2624", Limit: 10}); err != nil {
		t.Fatal(err)
	}
	if listings != 1 {
		t.Errorf("listed projects %d times, want a cached single lookup", listings)
	}
}

// A number that resolved must survive the text half failing — half an answer
// beats an error page.
func TestBareNumberSurvivesTextSearchFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/api/3/issue/PROJ-2624" {
			w.Write([]byte(`{"key":"PROJ-2624","fields":{"summary":"found"}}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"errorMessages":["bad JQL"]}`))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok", JQL: "project = PROJ"})
	got, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "2624", Limit: 10})
	if err != nil || len(got.Tickets) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestProjectKeysFromJQL(t *testing.T) {
	for _, tc := range []struct {
		jql  string
		want []string
	}{
		{`project = PROJ`, []string{"PROJ"}},
		{`project="proj" AND resolution = Unresolved`, []string{"PROJ"}},
		{`project in (AAA, "BBB") ORDER BY updated`, []string{"AAA", "BBB"}},
		{`assignee = currentUser()`, nil},
	} {
		got := projectKeysFromJQL(tc.jql)
		if len(got) != len(tc.want) {
			t.Errorf("projectKeysFromJQL(%q) = %v, want %v", tc.jql, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("projectKeysFromJQL(%q) = %v, want %v", tc.jql, got, tc.want)
				break
			}
		}
	}
}

func TestJQL(t *testing.T) {
	c := New(Config{JQL: "project = PROJ"})
	for _, tc := range []struct{ query, want string }{
		// No text and no filter: no assignee clause, just the scope.
		{"", `project = PROJ ORDER BY updated DESC`},
		{"PROJ-12", `(project = PROJ) AND (key = "PROJ-12") ORDER BY updated DESC`},
		{"flaky router", `(project = PROJ) AND (text ~ "flaky router*") ORDER BY updated DESC`},
		{`jql:status = Done ORDER BY created DESC`, `(project = PROJ) AND (status = Done) ORDER BY created DESC`},
		{`say "hi"`, `(project = PROJ) AND (text ~ "say \"hi\"*") ORDER BY updated DESC`},
		// Typed loosely, still an exact key lookup.
		{"proj 2624", `(project = PROJ) AND (key = "PROJ-2624") ORDER BY updated DESC`},
		{"PROJ_2624", `(project = PROJ) AND (key = "PROJ-2624") ORDER BY updated DESC`},
		{"#PROJ-2624", `(project = PROJ) AND (key = "PROJ-2624") ORDER BY updated DESC`},
	} {
		if got := c.JQL(trackerport.SearchQuery{Text: tc.query}); got != tc.want {
			t.Errorf("JQL(%q) =\n %q\nwant %q", tc.query, got, tc.want)
		}
	}
	// With no scope filter the clause stands alone, and nothing at all
	// leaves only the order.
	if got := (New(Config{})).JQL(trackerport.SearchQuery{Text: "PROJ-1"}); got != `key = "PROJ-1" ORDER BY updated DESC` {
		t.Errorf("unscoped JQL = %q", got)
	}
	if got := (New(Config{})).JQL(trackerport.SearchQuery{}); got != `ORDER BY updated DESC` {
		t.Errorf("empty JQL = %q", got)
	}
}

// The done filter is a statusCategory clause ANDed with the rest, the
// written ORDER BY (or the scope filter's) kept last.
func TestJQLDoneFilter(t *testing.T) {
	c := New(Config{JQL: "project = PROJ ORDER BY rank"})
	for _, tc := range []struct {
		query string
		done  trackerport.DoneFilter
		want  string
	}{
		{"", trackerport.DoneOpen, `(project = PROJ) AND statusCategory != Done ORDER BY rank`},
		{"router", trackerport.DoneOnly, `(project = PROJ) AND (text ~ "router*") AND statusCategory = Done ORDER BY rank`},
		{`jql:labels = x ORDER BY created`, trackerport.DoneOpen, `(project = PROJ) AND (labels = x) AND statusCategory != Done ORDER BY created`},
	} {
		if got := c.JQL(trackerport.SearchQuery{Text: tc.query, Done: tc.done}); got != tc.want {
			t.Errorf("JQL(%q, %q) =\n %q\nwant %q", tc.query, tc.done, got, tc.want)
		}
	}
	if got := New(Config{}).JQL(trackerport.SearchQuery{Done: trackerport.DoneOnly}); got != `statusCategory = Done ORDER BY updated DESC` {
		t.Errorf("unscoped = %q", got)
	}
}

// Each ticket filter is its own JQL clause, ANDed after the scope, the text
// and the done clause; every value is a quoted literal.
func TestJQLTicketFilter(t *testing.T) {
	c := New(Config{JQL: "project = PROJ"})
	plain := New(Config{})
	for _, tc := range []struct {
		name string
		c    *Client
		q    trackerport.SearchQuery
		want string
	}{
		{"me", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}},
			`assignee = currentUser() ORDER BY updated DESC`},
		{"named", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{Name: "5b10ac8d82e05b22cc7d4ef5"}}},
			`assignee = "5b10ac8d82e05b22cc7d4ef5" ORDER BY updated DESC`},
		{"unassigned", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{None: true}}},
			`assignee is EMPTY ORDER BY updated DESC`},
		{"project", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Project: "ABC"}},
			`project = "ABC" ORDER BY updated DESC`},
		{"statuses", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Statuses: []string{"To Do", "In Review"}}},
			`status in ("To Do", "In Review") ORDER BY updated DESC`},
		{"types", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Types: []string{"Bug", "Story", " "}}},
			`issuetype in ("Bug", "Story") ORDER BY updated DESC`},
		{"labels are all-of", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{Labels: []string{"ux", "", "api"}}},
			`labels = "ux" AND labels = "api" ORDER BY updated DESC`},
		{"done", plain, trackerport.SearchQuery{Done: trackerport.DoneOpen, Filter: trackerport.TicketFilter{Labels: []string{"ux"}}},
			`statusCategory != Done AND labels = "ux" ORDER BY updated DESC`},
		// The plan's Example 1: assignee me, status TODO, project ABC.
		{"example 1", c, trackerport.SearchQuery{Filter: trackerport.TicketFilter{
			Assignee: repoport.UserMatch{Me: true}, Statuses: []string{"TODO"}, Project: "ABC"}},
			`(project = PROJ) AND project = "ABC" AND assignee = currentUser() AND status in ("TODO") ORDER BY updated DESC`},
		// Written JQL is parenthesized, so its OR cannot swallow a filter.
		{"jql text", c, trackerport.SearchQuery{Text: `jql:priority = High OR labels = hot ORDER BY created`,
			Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}},
			`(project = PROJ) AND (priority = High OR labels = hot) AND assignee = currentUser() ORDER BY created`},
		{"jql text alone with a filter", plain, trackerport.SearchQuery{Text: `jql:a = 1 OR b = 2`,
			Filter: trackerport.TicketFilter{Project: "ABC"}},
			`(a = 1 OR b = 2) AND project = "ABC" ORDER BY updated DESC`},
		{"escaping", plain, trackerport.SearchQuery{Filter: trackerport.TicketFilter{
			Assignee: repoport.UserMatch{Name: `o"neil\`}, Labels: []string{`a"b`}, Statuses: []string{`x\") OR (1=1`}}},
			`assignee = "o\"neil\\" AND status in ("x\\\") OR (1=1") AND labels = "a\"b" ORDER BY updated DESC`},
	} {
		if got := tc.c.JQL(tc.q); got != tc.want {
			t.Errorf("%s: JQL =\n %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// Under a ticket filter a bare number's direct hits are re-checked through
// JQL — only Jira knows who currentUser() is — and only what it returns stays.
func TestSearchBareNumberObeysTicketFilter(t *testing.T) {
	var jqls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/3/issue/A-7":
			w.Write([]byte(`{"key":"A-7","fields":{"summary":"mine"}}`))
		case "/rest/api/3/issue/B-7":
			w.Write([]byte(`{"key":"B-7","fields":{"summary":"theirs"}}`))
		default:
			var body struct{ JQL string }
			json.NewDecoder(r.Body).Decode(&body)
			jqls = append(jqls, body.JQL)
			if strings.HasPrefix(body.JQL, `(project in (A, B)) AND (key in (`) {
				w.Write([]byte(`{"issues":[{"key":"A-7","fields":{}}]}`))
				return
			}
			w.Write([]byte(`{"issues":[]}`))
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok", JQL: "project in (A, B)"})
	page, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "7",
		Filter: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}}})
	if err != nil || len(page.Tickets) != 1 || page.Tickets[0].Key != "A-7" || page.Tickets[0].Title != "mine" {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if page.Unapplied != nil {
		t.Errorf("unapplied = %v", page.Unapplied)
	}
	if len(jqls) == 0 || jqls[0] != `(project in (A, B)) AND (key in ("A-7", "B-7")) AND assignee = currentUser() ORDER BY updated DESC` {
		t.Errorf("jqls = %q", jqls)
	}
}

// A bare number under a view's project is tried in that project, however
// long ago it was active: the recent projects are not probed. The hit is
// still re-checked through JQL with every filter, so one another filter
// excludes is no hit; a project outside the configured filter is not even
// fetched (Fetch keeps to the configured scope).
func TestSearchBareNumberUsesSelectedProject(t *testing.T) {
	var fetched, jqls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/rest/api/3/project/search"):
			w.Write([]byte(`{"values":[{"key":"A"},{"key":"B"},{"key":"C"},{"key":"D"},{"key":"E"},{"key":"F"},{"key":"G"},{"key":"H"}]}`))
		case strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/"):
			key := strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/")
			fetched = append(fetched, key)
			w.Write([]byte(`{"key":"` + key + `","fields":{"summary":"` + key + `"}}`))
		default:
			var body struct{ JQL string }
			json.NewDecoder(r.Body).Decode(&body)
			jqls = append(jqls, body.JQL)
			// ZED-12 is TODO; ZED-13 is not; nothing is in ABC.
			if strings.Contains(body.JQL, `key in ("ZED-12")`) && !strings.HasPrefix(body.JQL, "(project = ABC)") {
				w.Write([]byte(`{"issues":[{"key":"ZED-12","fields":{}}]}`))
				return
			}
			w.Write([]byte(`{"issues":[]}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	todoInZed := trackerport.TicketFilter{Project: "zed", Statuses: []string{"TODO"}}
	for _, tc := range []struct {
		name, jql, text string
		want, fetched   []string
		firstJQL        string
	}{
		{name: "#12", text: "#12", want: []string{"ZED-12"}, fetched: []string{"ZED-12"},
			firstJQL: `(key in ("ZED-12")) AND project = "zed" AND status in ("TODO") ORDER BY updated DESC`},
		{name: "excluded by status", text: "13", fetched: []string{"ZED-13"},
			firstJQL: `(key in ("ZED-13")) AND project = "zed" AND status in ("TODO") ORDER BY updated DESC`},
		{name: "outside the configured scope", jql: "project = ABC", text: "12",
			firstJQL: `(project = ABC) AND (text ~ "12*") AND project = "zed" AND status in ("TODO") ORDER BY updated DESC`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetched, jqls = nil, nil
			c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok", JQL: tc.jql})
			page, err := c.Search(ctx, trackerport.SearchQuery{Text: tc.text, Filter: todoInZed})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, tk := range page.Tickets {
				got = append(got, tk.Key)
			}
			if !reflect.DeepEqual(got, tc.want) || page.Unapplied != nil {
				t.Errorf("page = %+v, want %v", page, tc.want)
			}
			if !reflect.DeepEqual(fetched, tc.fetched) {
				t.Errorf("fetched %v, want %v", fetched, tc.fetched)
			}
			if len(jqls) == 0 || jqls[0] != tc.firstJQL {
				t.Errorf("jqls = %q, want %q first", jqls, tc.firstJQL)
			}
		})
	}
}

// Labels walks GET /label by startAt until isLast.
func TestLabelsPages(t *testing.T) {
	var starts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/2/label" {
			t.Errorf("path = %s", r.URL.Path)
		}
		starts = append(starts, r.URL.Query().Get("startAt"))
		if r.URL.Query().Get("startAt") == "0" {
			w.Write([]byte(`{"values":["api","ux"],"isLast":false}`))
			return
		}
		w.Write([]byte(`{"values":["web"],"isLast":true}`))
	}))
	defer srv.Close()
	got, err := New(Config{BaseURL: srv.URL, Token: "pat", APIVersion: "2"}).Labels(context.Background())
	if err != nil || !reflect.DeepEqual(got, []string{"api", "ux", "web"}) {
		t.Fatalf("labels = %v, %v", got, err)
	}
	if !reflect.DeepEqual(starts, []string{"0", "2"}) {
		t.Errorf("startAt = %v", starts)
	}
}

func TestLabelsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("startAt") == "0" {
			w.Write([]byte(`{"values":["api"],"isLast":false}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"errorMessages":["nope"]}`))
	}))
	defer srv.Close()
	got, err := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"}).Labels(context.Background())
	if err == nil || !strings.Contains(err.Error(), "nope") || got != nil {
		t.Errorf("labels = %v, %v; want the 403 as an error and no partial list", got, err)
	}
}

// Search pages /search/jql by nextPageToken, and maps the status category
// to Done.
func TestSearchPagesByToken(t *testing.T) {
	var tokens []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		tokens = append(tokens, body["nextPageToken"])
		if body["nextPageToken"] == nil {
			w.Write([]byte(`{"issues":[{"key":"P-1","fields":{"status":{"name":"Done","statusCategory":{"key":"done"}}}}],"nextPageToken":"tok2","isLast":false}`))
			return
		}
		w.Write([]byte(`{"issues":[{"key":"P-2","fields":{"status":{"name":"Open","statusCategory":{"key":"new"}}}}],"isLast":true}`))
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"})
	first, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "x"})
	if err != nil || len(first.Tickets) != 1 || !first.Tickets[0].Done || first.Next == "" {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "x", Cursor: first.Next})
	if err != nil || len(second.Tickets) != 1 || second.Tickets[0].Key != "P-2" || second.Tickets[0].Done || second.Next != "" {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if !reflect.DeepEqual(tokens, []any{nil, "tok2"}) {
		t.Errorf("tokens = %v", tokens)
	}
	if _, err := c.Search(context.Background(), trackerport.SearchQuery{Cursor: "nonsense"}); err == nil {
		t.Error("a cursor of no known shape was accepted")
	}
}

// On the classic /search a page is an offset: the next starts where this
// one ended, until total; a later page goes straight to the classic route.
func TestSearchPagesClassicByStartAt(t *testing.T) {
	var jqlHits int
	var starts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/3/search/jql":
			jqlHits++
			w.WriteHeader(http.StatusNotFound)
		case "/rest/api/3/search":
			q := r.URL.Query()
			starts = append(starts, q.Get("startAt"))
			if !strings.Contains(q.Get("jql"), "statusCategory != Done") || q.Get("maxResults") != "2" {
				t.Errorf("query = %v", q)
			}
			if q.Get("startAt") == "0" {
				w.Write([]byte(`{"issues":[{"key":"P-1","fields":{}},{"key":"P-2","fields":{}}],"total":3}`))
				return
			}
			w.Write([]byte(`{"issues":[{"key":"P-3","fields":{}}],"total":3}`))
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"})
	q := trackerport.SearchQuery{Text: "x", Done: trackerport.DoneOpen, Limit: 2}
	first, err := c.Search(context.Background(), q)
	if err != nil || len(first.Tickets) != 2 || first.Next == "" {
		t.Fatalf("first = %+v, %v", first, err)
	}
	q.Cursor = first.Next
	second, err := c.Search(context.Background(), q)
	if err != nil || len(second.Tickets) != 1 || second.Tickets[0].Key != "P-3" || second.Next != "" {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if jqlHits != 1 || !reflect.DeepEqual(starts, []string{"0", "2"}) {
		t.Errorf("new route hit %d times, startAt %v", jqlHits, starts)
	}
}

// A bare number's direct hits obey the done filter too.
func TestSearchBareNumberObeysDoneFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/api/3/issue/PROJ-2624" {
			w.Write([]byte(`{"key":"PROJ-2624","fields":{"status":{"statusCategory":{"key":"done"}}}}`))
			return
		}
		w.Write([]byte(`{"issues":[]}`))
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok", JQL: "project = PROJ"})
	open, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "2624", Done: trackerport.DoneOpen})
	if err != nil || len(open.Tickets) != 0 {
		t.Errorf("open = %+v, %v", open, err)
	}
	done, err := c.Search(context.Background(), trackerport.SearchQuery{Text: "2624", Done: trackerport.DoneOnly})
	if err != nil || len(done.Tickets) != 1 || !done.Tickets[0].Done {
		t.Errorf("done = %+v, %v", done, err)
	}
}

// A Cloud site with no email cannot authenticate — Cloud rejects bearer API
// tokens with the same generic 401 body a wrong password gives. Name it
// before spending a request, so "Test" explains the fix instead of echoing
// Jira's unhelpful sentence.
func TestCloudWithoutEmailFailsFast(t *testing.T) {
	var called bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	// The guard keys off the host, so point at a Cloud-looking URL.
	c := New(Config{BaseURL: "https://acme.atlassian.net", Token: "tok"})
	err := c.Test(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ACCOUNT EMAIL") {
		t.Fatalf("err = %v, want the missing-email diagnosis", err)
	}
	if called {
		t.Error("a request was sent for a credential that cannot work")
	}
	_ = srv
}

// A 401 that survives the guard carries the checklist: Jira's own body is the
// same sentence for every cause, so alone it diagnoses nothing.
func TestUnauthorizedCarriesChecklist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"errorMessages":["Client must be authenticated to access this resource"]}`))
	}))
	defer srv.Close()

	err := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"}).Test(context.Background())
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"Client must be authenticated", "check:", "SCOPES"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("401 error %q is missing %q", err, want)
		}
	}
}

// A token pasted from a browser often carries a trailing newline; it must not
// become a mystery 401.
func TestTokenIsTrimmed(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Write([]byte(`{"displayName":"Dev"}`))
	}))
	defer srv.Close()

	if err := New(Config{BaseURL: srv.URL, Email: " a@b.c ", Token: "tok\n"}).Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("a@b.c:tok"))
	if auth != want {
		t.Errorf("Authorization = %q, want the trimmed pair", auth)
	}
}

func TestErrorsCarryJiraMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"errorMessages":["Client must be authenticated"]}`))
	}))
	defer srv.Close()

	err := New(Config{BaseURL: srv.URL, Email: "a@b.c", Token: "tok"}).Test(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Client must be authenticated") {
		t.Fatalf("err = %v, want Jira's own message", err)
	}
}
