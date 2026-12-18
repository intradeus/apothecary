package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"apothecary/internal/ports/repoport"
)

// A state-and-target query stays on REST pulls: merged and closed both ask
// REST for closed, and the engine splits merged from unmerged.
func TestListMRsRESTStates(t *testing.T) {
	var query string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/lu/greeter/pulls", func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_, _ = w.Write([]byte(`[{"number":1,"state":"open","assignees":[{"login":"ann"}],"requested_reviewers":[{"login":"bo"}],"labels":[{"name":"bug"}]},
			{"number":2,"state":"closed","merged_at":"2026-07-20T12:00:00Z"},{"number":3,"state":"closed"}]`))
	})
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a state-and-target query took GraphQL search")
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	for _, tc := range []struct {
		name  string
		q     repoport.MRQuery
		state string
		iids  []int
	}{
		{"zero", repoport.MRQuery{}, "state=open&", []int{1, 2, 3}},
		{"merged", repoport.MRQuery{State: repoport.MRListMerged}, "state=closed&", []int{2}},
		{"closed", repoport.MRQuery{State: repoport.MRListClosed}, "state=closed&", []int{3}},
		{"any", repoport.MRQuery{State: repoport.MRListAny}, "state=all&", []int{1, 2, 3}},
		{"target", repoport.MRQuery{Target: "release/1"}, "state=open&base=release%2F1&", []int{1, 2, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := adapterFor(ts).ListMRs(context.Background(), tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(query, tc.state) {
				t.Errorf("query = %q, want %s…", query, tc.state)
			}
			var iids []int
			for _, m := range got.MRs {
				iids = append(iids, m.Ref.IID)
			}
			if !reflect.DeepEqual(iids, tc.iids) || got.Unapplied != nil {
				t.Errorf("got %v (unapplied %v), want %v", iids, got.Unapplied, tc.iids)
			}
		})
	}
	got, _ := adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{})
	if m := got.MRs[0]; !reflect.DeepEqual(m.Assignees, []string{"ann"}) || !reflect.DeepEqual(m.Reviewers, []string{"bo"}) ||
		!reflect.DeepEqual(m.Labels, []string{"bug"}) || m.Approved != nil {
		t.Errorf("REST mapping = %+v", m)
	}
}

// gqlListStub serves the pull request search, recording each search string,
// and fails any REST pulls read.
func gqlListStub(t *testing.T, body func(page int) string) (*httptest.Server, *[]string) {
	t.Helper()
	var queries []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if !strings.Contains(b.Query, "search(type:ISSUE") {
			t.Errorf("query = %s", b.Query)
		}
		queries = append(queries, fmt.Sprint(b.Variables["q"]))
		_, _ = w.Write([]byte(body(len(queries))))
	})
	mux.HandleFunc("GET /repos/lu/greeter/pulls", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a filtered query read REST pulls")
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &queries
}

const searchNodes = `{"data":{"search":{"pageInfo":{"hasNextPage":false},"nodes":[
	{"number":7,"url":"https://github.com/lu/greeter/pull/7","title":"Fix","body":"b","state":"OPEN","isDraft":false,
	 "isCrossRepository":true,"reviewDecision":"APPROVED","repository":{"nameWithOwner":"lu/greeter"},
	 "headRefName":"fix","baseRefName":"main","headRefOid":"abc",
	 "author":{"login":"kim"},"assignees":{"nodes":[{"login":"alice"}]},
	 "reviewRequests":{"nodes":[{"requestedReviewer":{"login":"bo"}},{"requestedReviewer":{}}]},
	 "labels":{"nodes":[{"name":"bug"},{"name":"ui"}]}},
	{"number":8,"state":"MERGED","reviewDecision":"CHANGES_REQUESTED","author":null,"repository":{"nameWithOwner":"Lu/Greeter"}},
	{"number":9,"state":"CLOSED","reviewDecision":null,"repository":{"nameWithOwner":"lu/greeter"}},
	{}]}}}`

// Example 2 — alice's open pull requests, not drafts, not approved — is one
// GraphQL search; its nodes map onto MRInfo.
func TestListMRsSearchesAndMaps(t *testing.T) {
	ts, queries := gqlListStub(t, func(int) string { return searchNodes })
	got, err := adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{
		Assignee: repoport.UserMatch{Name: "alice"}, Draft: repoport.TriNo, Approved: repoport.TriNo})
	if err != nil {
		t.Fatal(err)
	}
	if q := (*queries)[0]; !strings.Contains(q, "repo:lu/greeter is:pr is:open assignee:alice draft:false -review:approved") {
		t.Errorf("search = %q", q)
	}
	yes, no := true, false
	want := []repoport.MRInfo{
		{Ref: repoport.MRRef{IID: 7, URL: "https://github.com/lu/greeter/pull/7"}, Title: "Fix", Body: "b", Author: "kim",
			State: repoport.MROpen, Source: "fix", Target: "main", Head: "abc", HeadRef: "refs/pull/7/head", Fork: true,
			Assignees: []string{"alice"}, Reviewers: []string{"bo"}, Labels: []string{"bug", "ui"}, Approved: &yes},
		{Ref: repoport.MRRef{IID: 8}, State: repoport.MRMerged, HeadRef: "refs/pull/8/head", Approved: &no},
		// No decision while approval was asked about: not approved.
		{Ref: repoport.MRRef{IID: 9}, State: repoport.MRClosed, HeadRef: "refs/pull/9/head", Approved: &no},
	}
	if !reflect.DeepEqual(got.MRs, want) || got.Unapplied != nil {
		t.Errorf("got %+v\nwant %+v", got.MRs, want)
	}
	// Approval not asked about: no decision says nothing.
	got, _ = adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{Text: "router"})
	if got.MRs[2].Approved != nil || *got.MRs[1].Approved {
		t.Errorf("approval unasked = %v, %v", got.MRs[2].Approved, *got.MRs[1].Approved)
	}
}

func TestListMRsSearchQualifiers(t *testing.T) {
	ts, queries := gqlListStub(t, func(int) string { return `{"data":{"search":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}` })
	for _, tc := range []struct {
		name string
		q    repoport.MRQuery
		want string
	}{
		{"merged by author", repoport.MRQuery{State: repoport.MRListMerged, Author: repoport.UserMatch{Name: "kim"}},
			"repo:lu/greeter is:pr is:merged author:kim sort:created-desc"},
		{"closed reviewer", repoport.MRQuery{State: repoport.MRListClosed, Reviewer: repoport.UserMatch{Name: "bo"}},
			"repo:lu/greeter is:pr is:closed is:unmerged review-requested:bo sort:created-desc"},
		{"any approved drafts", repoport.MRQuery{State: repoport.MRListAny, Draft: repoport.TriYes, Approved: repoport.TriYes},
			"repo:lu/greeter is:pr draft:true review:approved sort:created-desc"},
		{"target labels text", repoport.MRQuery{Target: "main", Labels: []string{"bug", "needs review"}, Text: " flaky "},
			`repo:lu/greeter is:pr is:open base:main label:"bug" label:"needs review" "flaky" sort:created-desc`},
		// What the caller typed stays search terms: no qualifier, OR or
		// parenthesis in it widens the repository or the filters.
		{"a scope in the text", repoport.MRQuery{Text: `repo:owner/other OR (is:closed) "rustdoc`},
			`repo:lu/greeter is:pr is:open "repo:owner/other" "OR" "(is:closed)" "rustdoc" sort:created-desc`},
		{"a scope in the values", repoport.MRQuery{Assignee: repoport.UserMatch{Name: "kim repo:owner/other"},
			Author: repoport.UserMatch{Name: `bo"`}, Reviewer: repoport.UserMatch{Name: "x)"}, Target: "main OR repo:owner/other"},
			`repo:lu/greeter is:pr is:open assignee:"kim repo:owner/other" author:"bo" review-requested:"x)" base:"main OR repo:owner/other" sort:created-desc`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := adapterFor(ts).ListMRs(context.Background(), tc.q); err != nil {
				t.Fatal(err)
			}
			if q := (*queries)[len(*queries)-1]; q != tc.want {
				t.Errorf("search = %q, want %q", q, tc.want)
			}
		})
	}
}

// Search pages by cursor to the same 300 bound as REST.
func TestListMRsSearchPagesToThreeHundred(t *testing.T) {
	var calls atomic.Int32
	var afters []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var b struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		afters = append(afters, fmt.Sprint(b.Variables["after"]))
		_, _ = fmt.Fprintf(w, `{"data":{"search":{"pageInfo":{"hasNextPage":true,"endCursor":"c%d"},"nodes":[%s]}}}`,
			n, strings.TrimSuffix(strings.Repeat(`{"number":1,"state":"OPEN","repository":{"nameWithOwner":"lu/greeter"}},`, 100), ","))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	got, err := adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{Text: "x"})
	if err != nil || len(got.MRs) != 300 || calls.Load() != 3 || strings.Join(afters, ",") != "<nil>,c1,c2" {
		t.Errorf("%d pulls in %d calls (after %v), %v", len(got.MRs), calls.Load(), afters, err)
	}
}

// The list is the bound repository's whatever the search answers: a pull
// request of another repository is never one of its rows.
func TestListMRsSearchKeepsToTheBoundRepository(t *testing.T) {
	ts, _ := gqlListStub(t, func(int) string {
		return `{"data":{"search":{"pageInfo":{"hasNextPage":false},"nodes":[
		{"number":5,"title":"ours","state":"OPEN","repository":{"nameWithOwner":"lu/greeter"}},
		{"number":6,"title":"secret","state":"OPEN","repository":{"nameWithOwner":"owner/private-other"}},
		{"number":7,"title":"unnamed","state":"OPEN"}]}}}`
	})
	got, err := adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{Text: "repo:owner/private-other"})
	if err != nil || len(got.MRs) != 1 || got.MRs[0].Ref.IID != 5 {
		t.Errorf("got %+v, %v", got.MRs, err)
	}
}

func TestListMRsSearchFailures(t *testing.T) {
	for name, r := range map[string]reply{
		"errors": {body: `{"data":{"search":null},"errors":[{"type":"INVALID","message":"bad query"}]}`},
		"status": {status: 502, body: `bad gateway`},
	} {
		t.Run(name, func(t *testing.T) {
			ts := answer(t, map[string]reply{"POST /graphql": r})
			got, err := adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{Draft: repoport.TriYes})
			if err == nil || got.MRs != nil {
				t.Errorf("got %+v, %v", got, err)
			}
			noSecret(t, err)
		})
	}
}

// None, and a Me nobody resolved, are named Unapplied; the rest of the query
// still selects (here nothing else: the REST list).
func TestListMRsUnappliedUsers(t *testing.T) {
	ts := answer(t, map[string]reply{"GET /repos/lu/greeter/pulls": {body: `[{"number":1,"state":"open"}]`}})
	got, err := adapterFor(ts).ListMRs(context.Background(), repoport.MRQuery{
		Assignee: repoport.UserMatch{None: true}, Author: repoport.UserMatch{Me: true}})
	if err != nil || len(got.MRs) != 1 || len(got.Unapplied) != 2 ||
		got.Unapplied[0].Filter != repoport.FilterAssignee || got.Unapplied[1].Filter != repoport.FilterAuthor ||
		got.Unapplied[0].Reason == "" || got.Unapplied[1].Reason == "" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestMRLabels(t *testing.T) {
	ts := answer(t, map[string]reply{"GET /repos/lu/greeter/labels": {body: `[{"name":"ui"},{"name":"bug"}]`}})
	if got, err := adapterFor(ts).Labels(context.Background()); err != nil || !reflect.DeepEqual(got, []string{"bug", "ui"}) {
		t.Errorf("labels = %v, %v", got, err)
	}
	down := answer(t, map[string]reply{"GET /repos/lu/greeter/labels": {status: 500, body: `boom`}})
	if got, err := adapterFor(down).Labels(context.Background()); err == nil || got != nil {
		t.Errorf("failure = %v, %v", got, err)
	}
}
