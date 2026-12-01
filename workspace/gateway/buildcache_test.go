package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// buildCacheFront is a gateway with two runs attached (run-a at 10.90.0.2,
// run-b at 10.90.0.3), its front door before a recording registry.
func buildCacheFront(t *testing.T) (*gateway, http.Handler, *[]string) {
	t.Helper()
	g := newTestGateway(t)
	var seen []string
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" host="+r.Host)
		w.Header().Set("Location", "http://"+r.Host+"/v2/p/devcontainer/blobs/uploads/u1")
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(reg.Close)
	g.applyRoutes(Routes{
		RunSubnets: map[string]string{"run-a": "10.90.0.2/32", "run-b": "10.90.0.3/32"},
		Write:      map[string]time.Time{},
	})
	u, _ := url.Parse(reg.URL)
	return g, g.buildCacheHandler(u), &seen
}

func frontDo(h http.Handler, method, from string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://10.90.0.1:5001/v2/p/devcontainer/blobs/uploads/", strings.NewReader("layer"))
	req.RemoteAddr = from + ":40000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBuildCacheFrontLetsEveryRunRead(t *testing.T) {
	_, h, seen := buildCacheFront(t)
	for _, from := range []string{"10.90.0.2", "10.90.0.3", "192.0.2.9"} {
		for _, m := range []string{http.MethodGet, http.MethodHead} {
			if rec := frontDo(h, m, from); rec.Code != http.StatusAccepted {
				t.Errorf("%s from %s: %d, want it passed to the registry", m, from, rec.Code)
			}
		}
	}
	if len(*seen) != 6 {
		t.Errorf("the registry saw %d reads, want 6: %v", len(*seen), *seen)
	}
}

func TestBuildCacheFrontRefusesWritesWithoutAWindow(t *testing.T) {
	g, h, seen := buildCacheFront(t)
	writes := []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	for _, m := range writes {
		for _, from := range []string{"10.90.0.2", "192.0.2.9"} {
			rec := frontDo(h, m, from)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s from %s with no window: %d, want 403", m, from, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), `"code":"DENIED"`) || rec.Header().Get("Content-Type") != "application/json" {
				t.Errorf("the refusal is not a registry error: %s", rec.Body)
			}
		}
	}
	// A window that already closed is no window.
	g.applyRoutes(Routes{RunSubnets: map[string]string{"run-a": "10.90.0.2/32"},
		Write: map[string]time.Time{"run-a": time.Now().Add(-time.Second)}})
	if rec := frontDo(h, http.MethodPut, "10.90.0.2"); rec.Code != http.StatusForbidden {
		t.Errorf("a past window let a write through: %d", rec.Code)
	}
	if len(*seen) != 0 {
		t.Errorf("a refused write reached the registry: %v", *seen)
	}
}

func TestBuildCacheFrontLetsTheWindowsRunWrite(t *testing.T) {
	g, h, seen := buildCacheFront(t)
	g.applyRoutes(Routes{RunSubnets: map[string]string{"run-a": "10.90.0.2/32", "run-b": "10.90.0.3/32"},
		Write: map[string]time.Time{"run-a": time.Now().Add(time.Hour)}})
	rec := frontDo(h, http.MethodPost, "10.90.0.2")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("the window's run was refused: %d %s", rec.Code, rec.Body)
	}
	// The registry saw the client's Host, so the upload's Location sends the
	// client back to the front door, never to the loopback child.
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "http://10.90.0.1:5001/") {
		t.Errorf("Location = %q, want it on the front door", got)
	}
	if len(*seen) != 1 || !strings.HasSuffix((*seen)[0], "host=10.90.0.1:5001") {
		t.Errorf("the registry saw %v", *seen)
	}
	// Another run of the same project still may not.
	if rec := frontDo(h, http.MethodPut, "10.90.0.3"); rec.Code != http.StatusForbidden {
		t.Errorf("a run without the window wrote: %d", rec.Code)
	}
}

// closingBody is a manifest whose arrival outlasts the run's window: the
// window closes as the body is read.
type closingBody struct {
	r     *strings.Reader
	close func()
}

func (b *closingBody) Read(p []byte) (int, error) {
	if b.close != nil {
		b.close()
		b.close = nil
	}
	return b.r.Read(p)
}

func manifestPut(h http.Handler, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "http://10.90.0.1:5001/v2/p/devcontainer/manifests/image", body)
	req.RemoteAddr = "10.90.0.2:40000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The manifest is what makes a push visible, so the window is judged again
// once it has arrived whole: one that closed meanwhile refuses it.
func TestBuildCacheFrontJudgesAManifestAtItsCommit(t *testing.T) {
	g, h, seen := buildCacheFront(t)
	open := func() {
		g.applyRoutes(Routes{RunSubnets: map[string]string{"run-a": "10.90.0.2/32"},
			Write: map[string]time.Time{"run-a": time.Now().Add(time.Hour)}})
	}
	open()
	if rec := manifestPut(h, strings.NewReader(`{"manifest":1}`)); rec.Code != http.StatusAccepted {
		t.Fatalf("a manifest inside the window: %d %s", rec.Code, rec.Body)
	}
	if len(*seen) != 1 || !strings.HasPrefix((*seen)[0], "PUT /v2/p/devcontainer/manifests/image") {
		t.Fatalf("the registry saw %v", *seen)
	}
	rec := manifestPut(h, &closingBody{r: strings.NewReader(`{"manifest":2}`), close: func() {
		g.applyRoutes(Routes{RunSubnets: map[string]string{"run-a": "10.90.0.2/32"}, Write: map[string]time.Time{}})
	}})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "DENIED") {
		t.Errorf("a manifest whose window closed as it arrived: %d %s", rec.Code, rec.Body)
	}
	open()
	if rec := manifestPut(h, strings.NewReader(strings.Repeat("x", manifestMaxBytes+1))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversized manifest: %d", rec.Code)
	}
	if rec := manifestPut(h, iotest.ErrReader(errors.New("cut"))); rec.Code != http.StatusBadRequest {
		t.Errorf("a manifest cut short: %d", rec.Code)
	}
	if len(*seen) != 1 {
		t.Errorf("a refused manifest reached the registry: %v", *seen)
	}
}

func TestIsManifest(t *testing.T) {
	for p, want := range map[string]bool{
		"/v2/p/devcontainer/manifests/image":  true,
		"/v2/a/b/c/manifests/sha256:abc":      true,
		"/v2/p/devcontainer/blobs/uploads/u1": false,
		"/v2/manifests/x":                     false,
		"/v2/p/manifests/x/y":                 false,
		"/other/p/manifests/x":                false,
	} {
		if got := isManifest(p); got != want {
			t.Errorf("isManifest(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestBuildCacheFrontSaysWhenTheRegistryIsDown(t *testing.T) {
	g := newTestGateway(t)
	h := g.buildCacheHandler(&url.URL{Scheme: "http", Host: "127.0.0.1:1"})
	if rec := frontDo(h, http.MethodGet, "10.90.0.2"); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "UNAVAILABLE") {
		t.Errorf("an unreachable registry: %d %s", rec.Code, rec.Body)
	}
}

func TestRemoteIP(t *testing.T) {
	for addr, want := range map[string]string{"10.90.0.2:5": "10.90.0.2", "10.90.0.2": "10.90.0.2", "[::1]:5": "::1"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = addr
		if got := remoteIP(r); got == nil || got.String() != want {
			t.Errorf("remoteIP(%q) = %v, want %s", addr, got, want)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "nonsense"
	if remoteIP(r) != nil {
		t.Error("an unreadable address parsed")
	}
}

func TestControlOpensAndClosesARunsWriteWindow(t *testing.T) {
	g := newTestGateway(t)
	h := g.controlHandler("t")
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	if rec := do(t, h, "PUT", "/runs/run-1", "t", `{"subnet":"10.90.0.2/32","peer":{"public_key":"k","ip":"10.90.0.2"}}`); rec.Code != 204 {
		t.Fatalf("PUT /runs/run-1: %d %s", rec.Code, rec.Body)
	}
	if g.mayWrite("run-1") {
		t.Fatal("attaching a run let it write")
	}
	if rec := do(t, h, "PUT", "/runs/run-1/write", "t", `{"until":"`+until+`"}`); rec.Code != 204 {
		t.Fatalf("PUT /runs/run-1/write: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "PUT", "/runs/run-1/write", "t", `nope`); rec.Code != 400 {
		t.Errorf("a malformed window: %d, want 400", rec.Code)
	}
	if !g.mayWrite("run-1") || g.isOpen("run-1") {
		t.Fatal("the write window is not open, or it opened the run's egress")
	}
	var onDisk Routes
	if err := readJSON(g.routesPath, &onDisk); err != nil || onDisk.Write["run-1"].IsZero() {
		t.Errorf("the window is not persisted: %+v %v", onDisk, err)
	}
	if rec := do(t, h, "DELETE", "/runs/run-1/write", "t", ""); rec.Code != 204 || g.mayWrite("run-1") {
		t.Errorf("DELETE /runs/run-1/write: %d, still writes: %v", rec.Code, g.mayWrite("run-1"))
	}
	// A past deadline opens nothing; detaching drops a window.
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	_ = do(t, h, "PUT", "/runs/run-1/write", "t", `{"until":"`+past+`"}`)
	if g.mayWrite("run-1") {
		t.Error("a past deadline opened the window")
	}
	_ = do(t, h, "PUT", "/runs/run-1/write", "t", `{"until":"`+until+`"}`)
	_ = do(t, h, "DELETE", "/runs/run-1", "t", "")
	if g.mayWrite("run-1") || len(g.currentRoutes().Write) != 0 {
		t.Errorf("detaching kept the window: %+v", g.currentRoutes().Write)
	}
	if g.mayWrite("") {
		t.Error("an unattributed source may write")
	}
}

func TestWriteWindowsExpire(t *testing.T) {
	g := newTestGateway(t)
	if err := g.installPolicy(File{Mode: ModeAllow}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	rt := Routes{RunSubnets: map[string]string{"a": "10.1.0.0/24", "b": "10.2.0.0/24"},
		Write: map[string]time.Time{"a": now.Add(time.Minute), "b": now.Add(time.Hour)}}
	if err := writeAtomic(g.routesPath, rt); err != nil {
		t.Fatal(err)
	}
	g.applyRoutes(rt)
	g.expireOpen(now)
	if len(g.currentRoutes().Write) != 2 {
		t.Fatalf("a window closed early: %+v", g.currentRoutes().Write)
	}
	g.expireOpen(now.Add(2 * time.Minute))
	var onDisk Routes
	if err := readJSON(g.routesPath, &onDisk); err != nil {
		t.Fatal(err)
	}
	if _, ok := onDisk.Write["a"]; ok || len(onDisk.Write) != 1 {
		t.Errorf("expired window still persisted: %+v", onDisk.Write)
	}
	if g.mayWrite("a") || !g.mayWrite("b") {
		t.Errorf("after expiry: a may write %v, b %v", g.mayWrite("a"), g.mayWrite("b"))
	}
}

// Past its share of the volume the store is emptied and its registry
// restarted; under it, or with no cap or no known volume, it is kept.
func TestCapBuildCache(t *testing.T) {
	g := newTestGateway(t)
	g.buildCacheConfig = filepath.Join(t.TempDir(), "buildcache-config.yml")
	if err := os.WriteFile(g.buildCacheConfig, []byte("version: 0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(g.buildCacheConfig, old, old)
	blob := filepath.Join(g.buildCacheDir, "docker", "registry", "v2", "blobs", "b")
	if err := os.MkdirAll(filepath.Dir(blob), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, make([]byte, 2000), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		total int64
		pct   int
	}{{10000, 50}, {3000, 0}, {0, 50}} {
		if g.capBuildCache(c.total, c.pct) {
			t.Errorf("emptied at total %d, %d%%", c.total, c.pct)
		}
	}
	if _, err := os.Stat(blob); err != nil {
		t.Fatalf("a store under its cap lost a blob: %v", err)
	}
	if !g.capBuildCache(3000, 50) {
		t.Fatal("a store past its cap was kept")
	}
	if entries, _ := os.ReadDir(g.buildCacheDir); len(entries) != 0 {
		t.Errorf("the store still holds %v", entries)
	}
	if mt, _ := mtime(g.buildCacheConfig); !mt.After(old) {
		t.Error("the registry was not restarted (config mtime unchanged)")
	}
	// A store that cannot be emptied stays as it is, and says so.
	g.buildCacheDir = g.buildCacheConfig // a file: it cannot be read as a folder
	if g.capBuildCache(1, 50) {
		t.Error("reported a wipe that failed")
	}
	g.buildCacheDir = ""
	if g.capBuildCache(1, 50) {
		t.Error("emptied a build cache the gateway does not have")
	}
}

func TestVolumeBytes(t *testing.T) {
	if runtime.GOOS == "linux" && volumeBytes(t.TempDir()) <= 0 {
		t.Error("the temp dir's volume has no size")
	}
	if volumeBytes(filepath.Join(t.TempDir(), "absent")) != 0 {
		t.Error("a missing path has a volume")
	}
}
