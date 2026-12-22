package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/engine"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/ports/envport"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/confstore/conftest"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
)

// libraryEnv is a server whose blob directory the test knows, so it can take
// bytes away.
type libraryEnv struct {
	*env
	files *testFiles
	dir   string
}

func newLibraryEnv(t *testing.T) *libraryEnv {
	t.Helper()
	dir := t.TempDir()
	mem := filestore.NewMem()
	blobs := filestore.NewBlobs(dir)
	files := &testFiles{att: filestore.NewAttachments(mem, blobs, 1<<20, []string{"text/*"}), snaps: filestore.NewSnapshots(mem, blobs, 1<<20), mem: mem}
	x := newEnvWith(t, engine.Config{}, files.deps)
	files.serve(x)
	return &libraryEnv{env: x, files: files, dir: dir}
}

func (x *libraryEnv) blobPath(sha string) string { return filepath.Join(x.dir, "blobs", sha[:2], sha) }

var libraryT0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// put records a snapshot captured at libraryT0+at, its bytes in the blob
// store (captured under a run nobody has, which lists nowhere).
func (x *libraryEnv) put(t *testing.T, sn filestore.Snapshot, at time.Duration, data string) filestore.Snapshot {
	t.Helper()
	ctx := context.Background()
	src, err := x.files.snaps.Capture(ctx, filestore.Snapshot{RunID: "blob-source", Kind: filestore.KindLog, StageID: "x"},
		func(s string) string { return s }, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	sn.SHA256, sn.Size, sn.CreatedAt = src.SHA256, src.Size, libraryT0.Add(at)
	if sn.Mime == "" {
		sn.Mime = "text/markdown"
	}
	if err := x.files.mem.InsertSnapshot(ctx, sn); err != nil {
		t.Fatal(err)
	}
	return sn
}

func output(id, run, stage, name, typ, path string) filestore.Snapshot {
	return filestore.Snapshot{ID: id, RunID: run, Kind: filestore.KindOutput, StageID: stage, Attempt: 1, Name: name, Type: typ,
		Path: path, Filename: filepath.Base(path)}
}

// list GETs the library as hdr and answers its rows' ids, and the page.
func (x *libraryEnv) list(t *testing.T, hdr map[string]string, query string) ([]string, SnapshotPage) {
	t.Helper()
	res, data := x.do(t, "GET", "/api/snapshots?"+query, nil, hdr)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list ?%s = %d %s", query, res.StatusCode, data)
	}
	page := decode[SnapshotPage](t, data)
	got := []string{}
	for _, r := range page.Snapshots {
		got = append(got, r.ID)
	}
	return got, page
}

// seedLibrary makes two runs on the test workshop (the tester's) and one on
// bob's, each with captures; carol is a viewer of the test workshop only.
func seedLibrary(t *testing.T, x *libraryEnv) (carol map[string]string) {
	t.Helper()
	ctx := context.Background()
	x.account(t, "bob", auth.RoleMember)
	carol = x.account(t, "carol", auth.RoleMember)
	conftest.SeedProject(t, x.srv.Conf, confstore.Project{ID: "prj-b", UserID: "bob", Name: "bob's"})
	x.share(t, testProject, "carol", confstore.MemberViewer)
	for id, c := range map[string]event.RunCreated{
		"r1": {ProjectID: testProject, UserID: testUser, FlowName: "loop", TicketID: "tk1", TicketTitle: "Health", TicketSourceKey: "T-1"},
		"r2": {ProjectID: testProject, UserID: testUser, FlowName: "build", TicketID: "tk2", TicketTitle: "Docs"},
		"rb": {ProjectID: "prj-b", UserID: "bob", FlowName: "loop", TicketID: "tkb", TicketTitle: "Bob's"},
	} {
		if _, err := x.store.Append(ctx, id, &c); err != nil {
			t.Fatal(err)
		}
	}
	x.put(t, output("plan", "r1", "plan", "plan", "file", "artifacts/plan.md"), 0, "# the plan")
	verdict := output("verdict", "r1", "review", "verdict", "verdict", "artifacts/verdict.json")
	verdict.Mime = "application/json"
	x.put(t, verdict, time.Minute, `{"verdict":"APPROVE"}`)
	x.put(t, output("notes", "r2", "build", "notes", "", "artifacts/notes.md"), 2*time.Minute, "older notes, no type")
	x.put(t, output("secret", "rb", "plan", "plan", "file", "artifacts/secret.md"), 3*time.Minute, "bob's plan")
	x.put(t, filestore.Snapshot{ID: "log", RunID: "r1", Kind: filestore.KindLog, StageID: "plan", Attempt: 1, Filename: "plan.log", Mime: "text/plain"},
		4*time.Minute, "printed")
	x.put(t, filestore.Snapshot{ID: "shown", RunID: "r1", Kind: filestore.KindPingFile, StageID: "plan", PingID: "q1", Path: "artifacts/plan.md",
		Filename: "plan.md"}, 5*time.Minute, "# the plan")
	x.put(t, filestore.Snapshot{ID: "history", RunID: "r1", Kind: filestore.KindSession, StageID: "plan", Attempt: 1,
		Filename: "plan.session.jsonl", Mime: "application/x-ndjson"}, 6*time.Minute, `{"type":"header"}`+"\n")
	return carol
}

// The library lists the snapshots of every run the caller's run list holds:
// outputs by default, newest first, each with its run's ticket, workshop and
// flow; every filter narrows it, every sort orders it, a cursor pages it.
func TestSnapshotLibrary(t *testing.T) {
	x := newLibraryEnv(t)
	seedLibrary(t, x)
	x.share(t, "prj-b", testUser, confstore.MemberViewer)

	res, data := x.do(t, "GET", "/api/snapshots", nil, nil)
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil || res.StatusCode != http.StatusOK || len(envelope) != 2 ||
		envelope["snapshots"] == nil || envelope["next"] == nil {
		t.Fatalf("envelope = %d %s", res.StatusCode, data)
	}
	got, page := x.list(t, nil, "")
	if want := []string{"secret", "notes", "verdict", "plan"}; !slices.Equal(got, want) {
		t.Fatalf("default = %v, want %v", got, want)
	}
	plan := page.Snapshots[3]
	if plan.RunID != "r1" || plan.ProjectID != testProject || plan.TicketID != "tk1" || plan.TicketKey != "T-1" || plan.TicketTitle != "Health" ||
		plan.FlowName != "loop" || plan.Ext != "md" || plan.Type != "file" || plan.Name != "plan" || plan.StageID != "plan" ||
		plan.Attempt != 1 || plan.Path != "artifacts/plan.md" || !plan.Stored || plan.Size != int64(len("# the plan")) || !plan.CreatedAt.Equal(libraryT0) {
		t.Errorf("plan row = %+v", plan)
	}
	if notes := page.Snapshots[1]; notes.Type != "" {
		t.Errorf("an untyped output's type = %q, want none (unknown)", notes.Type)
	}

	for query, want := range map[string][]string{
		"project=" + testProject: {"notes", "verdict", "plan"},
		"project=prj-b":          {"secret"},
		"run=r1":                 {"verdict", "plan"},
		"ticket=tk2":             {"notes"},
		"flow=build":             {"notes"},
		"run=r1&flow=build":      {},
		"stage=review":           {"verdict"},
		"kind=log":               {"log"},
		"kind=ping_file":         {"shown"},
		"kind=session":           {"history"},
		"kind=output,log&run=r1": {"log", "verdict", "plan"},
		"kind=log,session":       {"history", "log"},
		"type=verdict":           {"verdict"},
		"type=unknown":           {"notes"},
		"type=verdict,unknown":   {"notes", "verdict"},
		"ext=json":               {"verdict"},
		"ext=.MD":                {"secret", "notes", "plan"},
		"mime=application/":      {"verdict"},
		"q=PLAN":                 {"secret", "plan"},
		"from=2026-03-04":        {"secret", "notes", "verdict", "plan"},
		"from=2026-03-05":        {},
		"to=2026-03-04":          {"secret", "notes", "verdict", "plan"},
		"to=2026-03-03":          {},
		"from=2026-03-04T05:07:07Z&to=2026-03-04T05:09:07Z": {"notes", "verdict"},
		"sort=filename":             {"notes", "plan", "secret", "verdict"},
		"sort=filename&order=desc":  {"verdict", "secret", "plan", "notes"},
		"sort=size&order=desc":      {"verdict", "notes", "secret", "plan"}, // plan and secret tie on size: id breaks it
		"sort=run":                  {"plan", "verdict", "notes", "secret"},
		"sort=created_at&order=asc": {"plan", "verdict", "notes", "secret"},
	} {
		if got, _ := x.list(t, nil, query); !slices.Equal(got, want) {
			t.Errorf("?%s = %v, want %v", query, got, want)
		}
	}

	// A cursor pages; one from another sort is refused.
	first, page := x.list(t, nil, "limit=3")
	if len(first) != 3 || page.Next == "" {
		t.Fatalf("first page = %v, next %q", first, page.Next)
	}
	rest, last := x.list(t, nil, "limit=3&cursor="+url.QueryEscape(page.Next))
	if !slices.Equal(append(first, rest...), []string{"secret", "notes", "verdict", "plan"}) || last.Next != "" {
		t.Errorf("pages = %v + %v, next %q", first, rest, last.Next)
	}
	if res, data := x.do(t, "GET", "/api/snapshots?sort=size&cursor="+url.QueryEscape(page.Next), nil, nil); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(string(data), "cursor") {
		t.Errorf("cursor under another sort = %d %s", res.StatusCode, data)
	}

	for _, query := range []string{"sort=name", "order=up", "kind=bogus", "from=yesterday", "to=29/11/2026", "limit=0",
		"limit=x", "limit=201", "cursor=!!", "ext=tar.gz"} {
		if res, data := x.do(t, "GET", "/api/snapshots?"+query, nil, nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("?%s = %d %s, want 400", query, res.StatusCode, data)
		}
	}

	// Swept bytes: the record lists, as no longer stored.
	if err := os.Remove(x.blobPath(x.shaOf(t, plan.ID))); err != nil {
		t.Fatal(err)
	}
	if _, page := x.list(t, nil, "run=r1&stage=plan"); len(page.Snapshots) != 1 || page.Snapshots[0].Stored {
		t.Errorf("swept = %+v, want listed, not stored", page.Snapshots)
	}
}

// shaOf is a snapshot's sha, from the store (a row does not carry it on the
// wire).
func (x *libraryEnv) shaOf(t *testing.T, id string) string {
	t.Helper()
	sn, err := x.files.snaps.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return sn.SHA256
}

// What a caller's run list does not hold, the library does not either: a
// viewer of one workshop sees its snapshots only, and naming another
// workshop's run lists nothing.
func TestSnapshotLibraryIsTheRunListsReach(t *testing.T) {
	x := newLibraryEnv(t)
	carol := seedLibrary(t, x)
	if got, _ := x.list(t, carol, ""); !slices.Equal(got, []string{"notes", "verdict", "plan"}) {
		t.Errorf("carol's = %v, want the test workshop's", got)
	}
	for _, q := range []string{"run=rb", "project=prj-b", "ticket=tkb"} {
		if got, _ := x.list(t, carol, q); len(got) != 0 {
			t.Errorf("carol ?%s = %v, want nothing", q, got)
		}
	}
	// Without bob's workshop shared, its owner's view stays his own.
	if got, _ := x.list(t, nil, ""); !slices.Equal(got, []string{"notes", "verdict", "plan"}) {
		t.Errorf("the tester's = %v", got)
	}
	x.share(t, "prj-b", testUser, confstore.MemberViewer)
	if got, _ := x.list(t, nil, ""); !slices.Equal(got, []string{"secret", "notes", "verdict", "plan"}) {
		t.Errorf("shared both = %v", got)
	}
}

func TestSnapshotLibraryWithNoStore(t *testing.T) {
	x := newEnv(t, engine.Config{})
	res, data := x.do(t, "GET", "/api/snapshots", nil, nil)
	if res.StatusCode != http.StatusOK || strings.TrimSpace(string(data)) != `{"snapshots":[],"next":""}` {
		t.Errorf("no store = %d %s", res.StatusCode, data)
	}
	if res, _ := x.do(t, "GET", "/api/snapshots?sort=bogus", nil, nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad sort, no store = %d", res.StatusCode)
	}
}

func TestSnapshotLibraryOutage(t *testing.T) {
	x := newLibraryEnv(t)
	seedLibrary(t, x)
	boom := context.DeadlineExceeded
	x.srv.Snapshots = filestore.NewSnapshots(failingFileDB{x.files.mem, boom}, filestore.NewBlobs(t.TempDir()), 64)
	if res, data := x.do(t, "GET", "/api/snapshots", nil, nil); res.StatusCode != http.StatusInternalServerError {
		t.Errorf("outage = %d %s", res.StatusCode, data)
	}
}

func (f failingFileDB) ListSnapshots(context.Context, filestore.SnapshotQuery) ([]filestore.Snapshot, error) {
	return nil, f.err
}

// attach POSTs snapshot ids as hdr.
func (x *libraryEnv) attach(t *testing.T, hdr map[string]string, ids ...string) (*http.Response, []byte) {
	t.Helper()
	return x.do(t, "POST", "/api/attachments/from-snapshots", FromSnapshotsRequest{SnapshotIDs: ids}, hdr)
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// A snapshot becomes an attachment of the caller's, unclaimed, sharing its
// bytes; a ticket and a run then claim it by id like an upload, and the run
// delivers it into the workspace.
func TestAttachmentsFromSnapshots(t *testing.T) {
	x := newLibraryEnv(t)
	seedLibrary(t, x)
	ctx := context.Background()
	before := countFiles(t, x.dir)
	res, data := x.attach(t, nil, "verdict", "plan", "verdict")
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("attach = %d %s", res.StatusCode, data)
	}
	got := decode[Uploaded](t, data).Attachments
	if len(got) != 2 || got[0].Filename != "verdict.json" || got[1].Filename != "plan.md" {
		t.Fatalf("attachments = %+v, want verdict then plan, once each", got)
	}
	verdict, _ := x.files.snaps.Get(ctx, "verdict")
	if a := got[0]; a.SHA256 != verdict.SHA256 || a.UserID != testUser || !a.Unclaimed() || a.Mime != "application/json" {
		t.Errorf("attachment = %+v, from %+v", a, verdict)
	}
	if n := countFiles(t, x.dir); n != before {
		t.Errorf("blob files %d → %d: the bytes were copied", before, n)
	}

	// Claimed by a ticket, then by a run started on it, like uploads.
	res, data = x.do(t, "POST", "/api/projects/"+testProject+"/tickets",
		map[string]any{"title": "From a spike", "goal": "g", "attachment_ids": []string{got[1].ID}}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("ticket = %d %s", res.StatusCode, data)
	}
	tk := decode[TicketDetail](t, data)
	if !slices.Equal(tk.AttachmentIDs, []string{got[1].ID}) {
		t.Errorf("ticket's files = %v", tk.AttachmentIDs)
	}
	res, data = x.do(t, "POST", ticketPath(testProject, tk.TicketID)+"/runs", map[string]any{"flow": "loop", "attachment_ids": []string{got[0].ID}}, nil)
	runID := startedRun(t, res, data)
	x.e.Wait(runID)
	if a, err := x.files.att.Get(ctx, got[0].ID); err != nil || a.RunID != runID {
		t.Errorf("run's file = %+v, %v", a, err)
	}
	env := envport.EnvID(run.Reduce(runLog(t, x.env, runID)).EnvID)
	for path, want := range map[string]string{
		"/apothecary/run/inbox/ticket/plan.md":      "# the plan",
		"/apothecary/run/inbox/ticket/verdict.json": `{"verdict":"APPROVE"}`,
	} {
		if data, err := x.envp.ReadFile(ctx, env, path); err != nil || string(data) != want {
			t.Errorf("%s in the workspace = %q, %v", path, data, err)
		}
	}
}

// Every id is checked before anything is made: one the caller may not read
// is not found, like one that does not exist; bytes that are gone are 410.
func TestAttachmentsFromSnapshotsRefusals(t *testing.T) {
	many := make([]string, 50_000)
	for i := range many {
		many[i] = strconv.Itoa(i)
	}
	repeats := append(slices.Repeat([]string{"plan"}, 20), "nope")
	x := newLibraryEnv(t)
	carol := seedLibrary(t, x)
	ctx := context.Background()
	for name, c := range map[string]struct {
		hdr  map[string]string
		ids  []string
		want int
	}{
		"none":                            {nil, nil, http.StatusBadRequest},
		"too many":                        {nil, []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}, http.StatusBadRequest},
		"oversized":                       {nil, many, http.StatusBadRequest},
		"unknown":                         {nil, []string{"plan", "nope"}, http.StatusNotFound},
		"unknown, after repeats":          {nil, repeats, http.StatusNotFound},
		"another workshop's":              {nil, []string{"secret"}, http.StatusNotFound},
		"another workshop's, as a viewer": {carol, []string{"secret"}, http.StatusNotFound},
	} {
		res, data := x.attach(t, c.hdr, c.ids...)
		if res.StatusCode != c.want {
			t.Errorf("%s = %d %s, want %d", name, res.StatusCode, data, c.want)
		}
		if c.want == http.StatusNotFound && (strings.Contains(string(data), "secret") || strings.Contains(string(data), "nope")) {
			t.Errorf("%s names the id: %s", name, data)
		}
	}
	if orphans, _ := x.files.mem.UnclaimedAttachmentIDsBefore(ctx, "", time.Now().Add(time.Hour)); len(orphans) != 0 {
		t.Errorf("a refused request made attachments: %v", orphans)
	}
	// A viewer reads the run, so may make an attachment of its snapshot, as
	// it may upload: the attachment is the viewer's own, unclaimed until
	// something the viewer may write claims it.
	if res, data := x.attach(t, carol, "plan"); res.StatusCode != http.StatusCreated || decode[Uploaded](t, data).Attachments[0].UserID != "carol" {
		t.Errorf("viewer = %d %s, want carol's attachment", res.StatusCode, data)
	}

	plan, _ := x.files.snaps.Get(ctx, "plan")
	if err := os.Remove(x.blobPath(plan.SHA256)); err != nil {
		t.Fatal(err)
	}
	if res, data := x.attach(t, nil, "plan"); res.StatusCode != http.StatusGone || !strings.Contains(string(data), "no longer stored") {
		t.Errorf("gone = %d %s", res.StatusCode, data)
	}
	verdict, _ := x.files.snaps.Get(ctx, "verdict")
	if err := os.WriteFile(x.blobPath(verdict.SHA256), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, data := x.attach(t, nil, "verdict"); res.StatusCode != http.StatusGone || !strings.Contains(string(data), "integrity") {
		t.Errorf("corrupt = %d %s", res.StatusCode, data)
	}

	// No store, no body.
	if res, _ := x.do(t, "POST", "/api/attachments/from-snapshots", "not an object", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad body = %d", res.StatusCode)
	}
	bare := newEnv(t, engine.Config{})
	if res, _ := bare.do(t, "POST", "/api/attachments/from-snapshots", FromSnapshotsRequest{SnapshotIDs: []string{"plan"}}, nil); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("no store = %d", res.StatusCode)
	}
}
