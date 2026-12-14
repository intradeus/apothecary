package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"apothecary/internal/ports/repoport"
)

// glStub fakes the few v4 endpoints the adapter touches.
func glStub(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/7", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "project")
		if r.Header.Get("PRIVATE-TOKEN") != "tok" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"id":7,"permissions":{"project_access":{"access_level":40},"group_access":null}}`))
	})
	mux.HandleFunc("HEAD /api/v4/projects/7/repository/files/{path}", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "file:"+r.PathValue("path")+"?"+r.URL.RawQuery)
		if strings.Contains(r.PathValue("path"), "AGENTS.md") {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(404)
	})
	mux.HandleFunc("GET /api/v4/projects/7/repository/tree", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "tree:"+r.URL.Query().Get("path"))
		if r.URL.Query().Get("path") == ".apothecary/agents" {
			_, _ = w.Write([]byte(`[{"name":"planner.yaml"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("POST /api/v4/projects/7/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		data, _ := json.Marshal(body)
		calls = append(calls, "mr:"+string(data))
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"iid":3,"web_url":"http://gl.local/root/greeter/-/merge_requests/3"}`))
	})
	mux.HandleFunc("GET /api/v4/projects/7/merge_requests/3", func(w http.ResponseWriter, _ *http.Request) {
		calls = append(calls, "mrstate")
		_, _ = w.Write([]byte(`{"iid":3,"state":"merged"}`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &calls
}

func testAdapter(ts *httptest.Server) (*Adapter, repoport.RepoRef) {
	return New(Config{BaseURL: ts.URL, Token: "tok", ProjectID: 7}),
		repoport.RepoRef{Locator: "7", DefaultBranch: "main"}
}

func TestCheckAccess(t *testing.T) {
	ts, _ := glStub(t)
	a, repo := testAdapter(ts)
	if err := a.CheckAccess(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	bad := New(Config{BaseURL: ts.URL, Token: "wrong", ProjectID: 7})
	if err := bad.CheckAccess(context.Background(), repo); err == nil {
		t.Error("bad token must fail access check")
	}
	none := New(Config{BaseURL: ts.URL, ProjectID: 7})
	if err := none.CheckAccess(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "no token") {
		t.Errorf("missing token err = %v", err)
	}
}

func TestCheckAccessInsufficientLevel(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/7", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":7,"permissions":{"project_access":{"access_level":20}}}`)) // Reporter
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	a := New(Config{BaseURL: ts.URL, Token: "tok", ProjectID: 7})
	err := a.CheckAccess(context.Background(), repoport.RepoRef{Locator: "7"})
	if err == nil || !strings.Contains(err.Error(), "Developer") {
		t.Errorf("err = %v, want access-level refusal", err)
	}
}

func TestFileExistsFileAndDirectory(t *testing.T) {
	ts, calls := glStub(t)
	a, repo := testAdapter(ts)
	ctx := context.Background()

	ok, err := a.FileExists(ctx, repo, "AGENTS.md")
	if err != nil || !ok {
		t.Errorf("AGENTS.md = %v, %v", ok, err)
	}
	ok, err = a.FileExists(ctx, repo, "MISSING.md")
	if err != nil || ok {
		t.Errorf("MISSING.md = %v, %v", ok, err)
	}
	// Trailing slash routes to the tree endpoint (directories).
	ok, err = a.FileExists(ctx, repo, ".apothecary/agents/")
	if err != nil || !ok {
		t.Errorf(".apothecary/agents/ = %v, %v", ok, err)
	}
	ok, _ = a.FileExists(ctx, repo, "empty-dir/")
	if ok {
		t.Error("empty dir must report false")
	}
	joined := strings.Join(*calls, " ")
	if !strings.Contains(joined, "tree:.apothecary/agents") {
		t.Errorf("directory check should use tree endpoint: %v", *calls)
	}
	if !strings.Contains(joined, "ref=main") {
		t.Errorf("file check must pin the default branch ref: %v", *calls)
	}
}

func TestCreateDraftMRPrefixesTitle(t *testing.T) {
	ts, calls := glStub(t)
	a, repo := testAdapter(ts)
	ref, err := a.CreateDraftMR(context.Background(), repo, "apothecary/x-add-login", "", "Add login", "body text")
	if err != nil {
		t.Fatal(err)
	}
	if ref.IID != 3 || !strings.Contains(ref.URL, "/merge_requests/3") {
		t.Errorf("ref = %+v", ref)
	}
	var mrCall string
	for _, c := range *calls {
		if strings.HasPrefix(c, "mr:") {
			mrCall = c
		}
	}
	for _, want := range []string{`"title":"Draft: Add login"`, `"source_branch":"apothecary/x-add-login"`, `"target_branch":"main"`, `"description":"body text"`} {
		if !strings.Contains(mrCall, want) {
			t.Errorf("MR payload missing %s: %s", want, mrCall)
		}
	}
}

func TestCreateDraftMRReturnsExistingOnConflict(t *testing.T) {
	var listQuery string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v4/projects/7/merge_requests", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"message":["Another open merge request already exists for this source branch: !9"]}`))
	})
	mux.HandleFunc("GET /api/v4/projects/7/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		listQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`[{"iid":9,"web_url":"http://gl.local/root/greeter/-/merge_requests/9"}]`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	a, repo := testAdapter(ts)

	ref, err := a.CreateDraftMR(context.Background(), repo, "apothecary/x-add-login", "", "Add login", "body")
	if err != nil {
		t.Fatalf("conflict must not error: %v", err)
	}
	if ref.IID != 9 || !strings.Contains(ref.URL, "/merge_requests/9") {
		t.Errorf("ref = %+v, want existing MR 9", ref)
	}
	for _, want := range []string{"state=opened", "source_branch=apothecary%2Fx-add-login", "target_branch=main"} {
		if !strings.Contains(listQuery, want) {
			t.Errorf("lookup query %q missing %s", listQuery, want)
		}
	}
}

func TestMRStateMapping(t *testing.T) {
	ts, _ := glStub(t)
	a, _ := testAdapter(ts)
	st, err := a.MRStatus(context.Background(), repoport.MRRef{IID: 3})
	if err != nil || st.State != repoport.MRMerged {
		t.Errorf("state = %v, %v", st, err)
	}
}

func TestMRStatusMergeability(t *testing.T) {
	for _, tc := range []struct {
		detailed  string
		conflicts bool
		want      repoport.Mergeable
	}{
		{"mergeable", false, repoport.MergeClean},
		{"conflict", true, repoport.MergeConflicts},
		{"broken_status", true, repoport.MergeConflicts},
		{"checking", true, repoport.MergeUnknown}, // stale until checked
		{"unchecked", false, repoport.MergeUnknown},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"state":"opened","has_conflicts":%v,"detailed_merge_status":%q,"sha":"abc","target_branch":"main"}`, tc.conflicts, tc.detailed)
		})
		mux.HandleFunc("GET /api/v4/projects/7/repository/branches/main", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"commit":{"id":"t1"}}`))
		})
		ts := httptest.NewServer(mux)
		a, _ := testAdapter(ts)
		st, err := a.MRStatus(context.Background(), repoport.MRRef{IID: 4})
		ts.Close()
		if err != nil || st.Mergeable != tc.want || st.HeadSHA != "abc" || st.Target != "main" || st.State != repoport.MROpen {
			t.Errorf("%s/%v: status = %+v, %v; want %s", tc.detailed, tc.conflicts, st, err, tc.want)
		}
		if (tc.want == repoport.MergeConflicts) != (st.TargetSHA == "t1") {
			t.Errorf("%s: target sha %q is fetched only on conflicts", tc.detailed, st.TargetSHA)
		}
	}
}

func TestMRThreadsRepliesAndResolve(t *testing.T) {
	var replied, resolved string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4/discussions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[
		 {"id":"d1","notes":[
		   {"id":1,"body":"rename this","system":false,"author":{"username":"rev"},"created_at":"2026-10-18T10:00:00Z","resolvable":true,"resolved":false,
		    "position":{"new_path":"a.go","new_line":12}},
		   {"id":2,"body":"done <!-- apothecary run=r1 thread=d1 -->","author":{"username":"bot"},"created_at":"2026-10-18T11:00:00Z","resolvable":true,"resolved":false}]},
		 {"id":"d2","notes":[{"id":3,"body":"added 1 commit","system":true,"created_at":"2026-10-18T10:00:00Z"}]},
		 {"id":"d3","notes":[{"id":4,"body":"looks good overall","author":{"username":"rev"},"created_at":"2026-10-18T09:00:00Z","resolvable":false}]},
		 {"id":"d4","notes":[{"id":5,"body":"fixed","author":{"username":"rev"},"created_at":"2026-10-18T09:00:00Z","resolvable":true,"resolved":true}]}
		]`))
	})
	mux.HandleFunc("POST /api/v4/projects/7/merge_requests/4/discussions/d1/notes", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		replied = b["body"]
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("PUT /api/v4/projects/7/merge_requests/4/discussions/d1", func(w http.ResponseWriter, r *http.Request) {
		resolved = r.URL.Query().Get("resolved")
		_, _ = w.Write([]byte(`{}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	a, _ := testAdapter(ts)
	ctx := context.Background()
	th, err := a.MRThreads(ctx, repoport.MRRef{IID: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(th) != 3 {
		t.Fatalf("threads = %+v, want 3 (system-only discussion dropped)", th)
	}
	if th[0].ID != "d1" || th[0].Path != "a.go" || th[0].Line != 12 || th[0].Resolved || len(th[0].Comments) != 2 || th[0].Comments[0].Author != "rev" {
		t.Errorf("thread d1 = %+v", th[0])
	}
	if th[1].Resolved || th[2].ID != "d4" || !th[2].Resolved {
		t.Errorf("resolution: general comment %+v, resolved %+v", th[1], th[2])
	}
	if err := a.ReplyThread(ctx, repoport.MRRef{IID: 4}, "d1", "ok"); err != nil || replied != "ok" {
		t.Errorf("reply = %q, %v", replied, err)
	}
	if err := a.ResolveThread(ctx, repoport.MRRef{IID: 4}, "d1"); err != nil || resolved != "true" {
		t.Errorf("resolve = %q, %v", resolved, err)
	}
}

func TestAccountListBranches(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/7/repository/branches", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "tok" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`[{"name":"main","default":true},{"name":"develop","default":false}]`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	acc := NewAccount(ts.URL, "tok")
	branches, err := acc.ListBranches(context.Background(), "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 2 || branches[0].Name != "main" || !branches[0].Default || branches[1].Name != "develop" {
		t.Errorf("branches = %+v", branches)
	}
}

func TestMRStatusMergeableNowAndDraft(t *testing.T) {
	for _, tc := range []struct {
		body       string
		now, draft bool
	}{
		{`{"state":"opened","detailed_merge_status":"mergeable","sha":"abc","target_branch":"main"}`, true, false},
		{`{"state":"opened","detailed_merge_status":"not_approved","sha":"abc","target_branch":"main"}`, false, false},
		{`{"state":"opened","detailed_merge_status":"draft_status","draft":true,"sha":"abc","target_branch":"main"}`, false, true},
		{`{"state":"merged","detailed_merge_status":"mergeable","sha":"abc","target_branch":"main"}`, false, false},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) })
		ts := httptest.NewServer(mux)
		a, _ := testAdapter(ts)
		st, err := a.MRStatus(context.Background(), repoport.MRRef{IID: 4})
		ts.Close()
		if err != nil || st.MergeableNow != tc.now || st.Draft != tc.draft {
			t.Errorf("%s: now %v draft %v, %v", tc.body, st.MergeableNow, st.Draft, err)
		}
	}
}

// The head pipeline is the head's CI; a failed one names its failed jobs
// (allowed failures aside), an older commit's is not the head's yet.
func TestMRChecks(t *testing.T) {
	for _, tc := range []struct {
		name, mr string
		state    repoport.CheckState
		items    []string
	}{
		{"none", `{"head_pipeline":null}`, repoport.ChecksNone, nil},
		{"running", `{"head_pipeline":{"id":9,"sha":"h1","status":"running","web_url":"https://gl/p/9"}}`, repoport.CheckPending, []string{"pipeline"}},
		{"passed", `{"head_pipeline":{"id":9,"sha":"h1","status":"success"}}`, repoport.CheckSuccess, []string{"pipeline"}},
		{"stale", `{"head_pipeline":{"id":8,"sha":"h0","status":"success"}}`, repoport.CheckPending, []string{"pipeline"}},
		{"failed", `{"head_pipeline":{"id":9,"sha":"h1","status":"failed"}}`, repoport.CheckFailure, []string{"rspec"}},
		{"manual", `{"head_pipeline":{"id":9,"sha":"h1","status":"manual"}}`, repoport.ChecksNone, []string{"pipeline"}},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.mr)) })
		mux.HandleFunc("GET /api/v4/projects/7/pipelines/9/jobs", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"name":"rspec","web_url":"https://gl/j/1"},{"name":"flaky","allow_failure":true}]`))
		})
		ts := httptest.NewServer(mux)
		a, _ := testAdapter(ts)
		c, err := a.MRChecks(context.Background(), repoport.MRRef{IID: 4}, "h1")
		ts.Close()
		var names []string
		for _, it := range c.Items {
			names = append(names, it.Name)
		}
		if err != nil || c.State != tc.state || strings.Join(names, ",") != strings.Join(tc.items, ",") {
			t.Errorf("%s: %+v, %v", tc.name, c, err)
		}
	}
}

// What failed in head's pipeline: each failed job (not one allowed to fail)
// with its stage and the project's CI file; a stale or passing pipeline has
// no failures.
func TestCIFailures(t *testing.T) {
	for _, tc := range []struct {
		name, mr, project string
		want              []repoport.CIFailure
	}{
		{"failed", `{"head_pipeline":{"id":9,"sha":"h1","status":"failed","web_url":"https://gl/p/9"}}`, `{"ci_config_path":""}`,
			[]repoport.CIFailure{{Name: "rspec", URL: "https://gl/j/1", File: ".gitlab-ci.yml", Job: "rspec", Stage: "test", Summary: "script failure"}}},
		{"own ci file", `{"head_pipeline":{"id":9,"sha":"h1","status":"failed"}}`, `{"ci_config_path":"ci/main.yml"}`,
			[]repoport.CIFailure{{Name: "rspec", URL: "https://gl/j/1", File: "ci/main.yml", Job: "rspec", Stage: "test", Summary: "script failure"}}},
		{"stale", `{"head_pipeline":{"id":8,"sha":"h0","status":"failed"}}`, `{}`, nil},
		{"passed", `{"head_pipeline":{"id":9,"sha":"h1","status":"success"}}`, `{}`, nil},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.mr)) })
		mux.HandleFunc("GET /api/v4/projects/7", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.project)) })
		mux.HandleFunc("GET /api/v4/projects/7/pipelines/9/jobs", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"name":"rspec","stage":"test","web_url":"https://gl/j/1","failure_reason":"script_failure"},{"name":"flaky","allow_failure":true}]`))
		})
		ts := httptest.NewServer(mux)
		a, _ := testAdapter(ts)
		got, err := a.CIFailures(context.Background(), repoport.MRRef{IID: 4}, "h1")
		ts.Close()
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
	}
}

// A project without approval rules reports approved with nobody's approval:
// that is not one.
func TestMRApproval(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"approved":true,"approved_by":[]}`, false},
		{`{"approved":true,"approved_by":[{"user":{"username":"rev"}}]}`, true},
		{`{"approved":false,"approved_by":[{"user":{"username":"rev"}}]}`, false},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4/approvals", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) })
		ts := httptest.NewServer(mux)
		a, _ := testAdapter(ts)
		ap, err := a.MRApproval(context.Background(), repoport.MRRef{IID: 4})
		ts.Close()
		if err != nil || ap.Approved != tc.ok {
			t.Errorf("%s: %+v, %v", tc.body, ap, err)
		}
	}
}

// GitLab squashes per merge and removes the branch on request; a rebase is
// the project's merge method, not a per-merge choice, so it is refused.
func TestMergeMR(t *testing.T) {
	var body map[string]any
	code := 0
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v4/projects/7/merge_requests/4/merge", func(w http.ResponseWriter, r *http.Request) {
		if code != 0 {
			w.WriteHeader(code)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"state":"merged"}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	a, _ := testAdapter(ts)
	ctx := context.Background()
	if err := a.MergeMR(ctx, repoport.MRRef{IID: 4}, repoport.MergeOptions{Method: repoport.MergeMethodSquash, Head: "h1", DeleteBranch: true}); err != nil {
		t.Fatal(err)
	}
	if body["squash"] != true || body["sha"] != "h1" || body["should_remove_source_branch"] != true {
		t.Errorf("merge body = %v", body)
	}
	var refused *repoport.ErrMergeRefused
	if err := a.MergeMR(ctx, repoport.MRRef{IID: 4}, repoport.MergeOptions{Method: repoport.MergeMethodRebase}); !errors.As(err, &refused) {
		t.Errorf("rebase: err = %v", err)
	}
	for _, c := range []int{405, 406, 409} {
		code = c
		if err := a.MergeMR(ctx, repoport.MRRef{IID: 4}, repoport.MergeOptions{}); !errors.As(err, &refused) {
			t.Errorf("%d: err = %v, want a refusal", c, err)
		}
	}
}

// Each note is a discussion on its line (an unchanged line needs its old
// number too), one outside the change a discussion of its own quoting its
// place, and a part already on the merge request is not posted again.
func TestPostReview(t *testing.T) {
	var discussions []map[string]any
	var notes []string
	existing := `[]`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4/discussions", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(existing))
	})
	mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"diff_refs":{"base_sha":"b","head_sha":"h","start_sha":"s"}}`))
	})
	mux.HandleFunc("GET /api/v4/projects/7/merge_requests/4/diffs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"old_path":"a.go","new_path":"a.go","diff":"@@ -1,2 +1,3 @@\n package a\n+func x() {}\n ok"}]`))
	})
	mux.HandleFunc("POST /api/v4/projects/7/merge_requests/4/discussions", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		discussions = append(discussions, b)
		_, _ = w.Write([]byte(`{"id":"d1"}`))
	})
	mux.HandleFunc("POST /api/v4/projects/7/merge_requests/4/notes", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		notes = append(notes, b["body"].(string))
		_, _ = w.Write([]byte(`{"id":1}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	a, _ := testAdapter(ts)
	rev := repoport.Review{ID: "run/p-1/post", Notes: []repoport.ReviewNote{
		{Path: "a.go", Line: 2, Body: "added line"}, {Path: "a.go", Line: 3, Body: "context line"}, {Path: "a.go", Line: 90, Body: "elsewhere"}}}
	res, err := a.PostReview(context.Background(), repoport.MRRef{IID: 4}, rev)
	if err != nil || res.Inline != 2 || res.Folded != 1 || len(discussions) != 3 || len(notes) != 0 {
		t.Fatalf("res %+v err %v discussions %d notes %d", res, err, len(discussions), len(notes))
	}
	p0, p1 := discussions[0]["position"].(map[string]any), discussions[1]["position"].(map[string]any)
	if p0["new_line"] != float64(2) || p0["old_line"] != nil || p1["new_line"] != float64(3) || p1["old_line"] != float64(2) || p0["head_sha"] != "h" {
		t.Errorf("positions = %v / %v", p0, p1)
	}
	outside, _ := discussions[2]["body"].(string)
	if discussions[2]["position"] != nil || outside != "`a.go:90` — elsewhere\n\n"+repoport.NoteMarker(rev.ID, 2, "") {
		t.Errorf("outside the change = %v", discussions[2])
	}
	// A retry after the first note landed: only the rest is posted.
	enc := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	first := `{"id":1,"body":` + enc("added line\n\n"+repoport.ReviewMarker(rev.ID, "note-0")) + `,"author":{"username":"bot"}}`
	existing = `[{"id":"d1","notes":[` + first + `]}]`
	discussions = nil
	res, err = a.PostReview(context.Background(), repoport.MRRef{IID: 4}, rev)
	if err != nil || res.Already || len(discussions) != 2 {
		t.Errorf("retry: res %+v err %v discussions %d", res, err, len(discussions))
	}
	// Everything there, the unanchored one included: nothing posted.
	existing = `[{"id":"d1","notes":[` + first + `]},{"id":"d2","notes":[{"id":2,"body":` + enc("x\n\n"+repoport.NoteMarker(rev.ID, 1, "")) +
		`}]},{"id":"d3","notes":[{"id":3,"body":` + enc(outside) + `}]}]`
	discussions = nil
	res, err = a.PostReview(context.Background(), repoport.MRRef{IID: 4}, rev)
	if err != nil || !res.Already || res.Inline != 2 || res.Folded != 1 || len(discussions) != 0 || len(notes) != 0 {
		t.Errorf("all there: res %+v err %v discussions %d notes %d", res, err, len(discussions), len(notes))
	}
}

// An upload is a multipart "file" to the project; the body links it by the
// project-relative url GitLab's renderer resolves, and URL is absolute — from
// full_path when GitLab gives one, else built from the project id.
func TestUploadAttachment(t *testing.T) {
	for _, tc := range []struct{ name, resp, wantURL string }{
		{"full_path", `{"url":"/uploads/abc/home.png","full_path":"/-/project/7/uploads/abc/home.png","markdown":"![home](/uploads/abc/home.png)"}`, "/-/project/7/uploads/abc/home.png"},
		{"older GitLab", `{"url":"/uploads/abc/home.png","markdown":"![home](/uploads/abc/home.png)"}`, "/-/project/7/uploads/abc/home.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []byte
			var ct, token string
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/v4/projects/7/uploads", func(w http.ResponseWriter, r *http.Request) {
				token = r.Header.Get("PRIVATE-TOKEN")
				f, h, err := r.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				got, _ = io.ReadAll(f)
				ct = h.Filename + " " + h.Header.Get("Content-Type")
				w.WriteHeader(201)
				_, _ = w.Write([]byte(tc.resp))
			})
			ts := httptest.NewServer(mux)
			defer ts.Close()
			a, repo := testAdapter(ts)
			att, err := a.UploadAttachment(context.Background(), repo, "home.png", "image/png", []byte("\x89PNG"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "\x89PNG" || ct != "home.png image/png" || token != "tok" {
				t.Errorf("sent %q as %q with token %q", got, ct, token)
			}
			want := repoport.Attachment{URL: ts.URL + tc.wantURL, Link: "/uploads/abc/home.png", Markdown: "![home](/uploads/abc/home.png)"}
			if att != want {
				t.Errorf("attachment = %+v, want %+v", att, want)
			}
		})
	}
}

// Labels are added, keeping the merge request's others.
func TestAddMRLabels(t *testing.T) {
	var got map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v4/projects/7/merge_requests/4", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	a, _ := testAdapter(ts)
	if err := a.AddMRLabels(context.Background(), repoport.MRRef{IID: 4}, []string{"apothecary", "bot"}); err != nil {
		t.Fatal(err)
	}
	if got["add_labels"] != "apothecary,bot" {
		t.Errorf("sent %v", got)
	}
}

// A branch's page is GitLab's web_url; a branch not pushed is ok=false, not
// an error.
func TestBranchURL(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/7/repository/branches/{branch}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("branch") != "fix/dev-2-y" {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"404 Branch Not Found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"fix/dev-2-y","web_url":"http://gl.local/root/greeter/-/tree/fix/dev-2-y"}`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	a, repo := testAdapter(ts)
	ctx := context.Background()
	if u, ok, err := a.BranchURL(ctx, repo, "fix/dev-2-y"); err != nil || !ok || u != "http://gl.local/root/greeter/-/tree/fix/dev-2-y" {
		t.Errorf("pushed = %q, %v, %v", u, ok, err)
	}
	if u, ok, err := a.BranchURL(ctx, repo, "fix/nope"); err != nil || ok || u != "" {
		t.Errorf("unpushed = %q, %v, %v", u, ok, err)
	}
}
