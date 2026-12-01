package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testCaches is a store in a temp dir whose writer holds a window while
// *open is true.
func testCaches(t *testing.T) (*cacheStore, http.Handler, *bool) {
	t.Helper()
	open := true
	s := newCacheStore(t.TempDir(), func(*http.Request) (string, bool) { return "run-a", open })
	s.volume = func() int64 { return 0 }
	return s, s.handler(), &open
}

func put(h http.Handler, name, query, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/caches/"+name+"?"+query, strings.NewReader(body))
	for k, v := range map[string]string{"X-Cache-Unpacked": "100", "X-Cache-Files": "3", "X-Cache-Commit": "c0ffee", "X-Cache-Key": "k1"} {
		req.Header.Set(k, v)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestCachesSaveThenRead(t *testing.T) {
	s, h, _ := testCaches(t)
	if rec := get(h, http.MethodGet, "/caches/npm?arch=amd64"); rec.Code != http.StatusNotFound {
		t.Fatalf("a cache never saved: %d", rec.Code)
	}
	rec := put(h, "npm", "arch=amd64&base=none", "archive-1", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first save: %d %s", rec.Code, rec.Body)
	}
	var head CacheHead
	if err := json.Unmarshal(rec.Body.Bytes(), &head); err != nil {
		t.Fatal(err)
	}
	if head.Version != sum("archive-1") || head.Bytes != 9 || head.Unpacked != 100 || head.Files != 3 ||
		head.Commit != "c0ffee" || head.Key != "k1" || head.Run != "run-a" || head.SavedAt.IsZero() {
		t.Errorf("head = %+v", head)
	}
	before := time.Now()
	rec = get(h, http.MethodGet, "/caches/npm?arch=amd64")
	if rec.Code != http.StatusOK || rec.Body.String() != "archive-1" {
		t.Fatalf("read: %d %q", rec.Code, rec.Body)
	}
	for k, want := range map[string]string{"X-Cache-Version": head.Version, "X-Cache-Unpacked": "100", "X-Cache-Files": "3", "X-Cache-Commit": "c0ffee", "X-Cache-Key": "k1"} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got, _ := s.readHead("npm", "amd64"); got.UsedAt.Before(before.Add(-time.Second)) {
		t.Errorf("the read was not recorded: %+v", got)
	}
	// HEAD answers the headers and records nothing.
	if rec := get(h, http.MethodHead, "/caches/npm?arch=amd64"); rec.Code != http.StatusOK || rec.Header().Get("X-Cache-Version") != head.Version {
		t.Errorf("HEAD: %d %v", rec.Code, rec.Header())
	}
	// Another architecture is another cache.
	if rec := get(h, http.MethodGet, "/caches/npm?arch=arm64"); rec.Code != http.StatusNotFound {
		t.Errorf("arm64 read amd64's archive: %d", rec.Code)
	}

	// A save from the current version moves the head and drops the old blob.
	if rec := put(h, "npm", "arch=amd64&base="+head.Version, "archive-2", nil); rec.Code != http.StatusCreated {
		t.Fatalf("second save: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(s.blobPath(head.Version)); !os.IsNotExist(err) {
		t.Errorf("the old archive is still kept: %v", err)
	}
	if rec := get(h, http.MethodGet, "/caches/npm?arch=amd64"); rec.Body.String() != "archive-2" {
		t.Errorf("read after the save: %q", rec.Body)
	}
	// A save from a version the head moved past loses.
	if rec := put(h, "npm", "arch=amd64&base="+head.Version, "archive-3", nil); rec.Code != http.StatusConflict {
		t.Errorf("a stale save: %d", rec.Code)
	}
	if rec := put(h, "npm", "arch=amd64&base=none", "archive-3", nil); rec.Code != http.StatusConflict {
		t.Errorf("a save expecting no cache: %d", rec.Code)
	}
	if entries, _ := os.ReadDir(s.tmp()); len(entries) != 0 {
		t.Errorf("refused uploads left files: %v", entries)
	}
}

// A head whose archive is gone is dropped at the read that finds it so: a
// real miss, and the next save, from none, starts the cache again.
func TestCachesDropAHeadWhoseArchiveIsGone(t *testing.T) {
	s, h, _ := testCaches(t)
	if rec := put(h, "npm", "arch=amd64&base=none", "archive-1", nil); rec.Code != http.StatusCreated {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if err := os.Remove(s.blobPath(sum("archive-1"))); err != nil {
		t.Fatal(err)
	}
	if rec := get(h, http.MethodGet, "/caches/npm?arch=amd64"); rec.Code != http.StatusNotFound {
		t.Fatalf("a head with no archive: %d", rec.Code)
	}
	if _, has := s.readHead("npm", "amd64"); has {
		t.Error("the head with no archive was kept")
	}
	if rec := put(h, "npm", "arch=amd64&base=none", "archive-2", nil); rec.Code != http.StatusCreated {
		t.Errorf("a save from none after the drop: %d %s", rec.Code, rec.Body)
	}
}

func TestCachesRefuseWhatIsNotTheirs(t *testing.T) {
	_, h, open := testCaches(t)
	for _, c := range []struct {
		name, query string
		hdr         map[string]string
		want        int
	}{
		{"NPM", "arch=amd64&base=none", nil, http.StatusBadRequest},
		{"npm", "arch=AMD64&base=none", nil, http.StatusBadRequest},
		{"npm", "base=none", nil, http.StatusBadRequest},
		{"npm", "arch=amd64", nil, http.StatusBadRequest},
		{"npm", "arch=amd64&base=abc", nil, http.StatusBadRequest},
		{"npm", "arch=amd64&base=none", map[string]string{"X-Cache-Unpacked": "x"}, http.StatusBadRequest},
		{"npm", "arch=amd64&base=none", map[string]string{"X-Cache-Unpacked": "-1"}, http.StatusBadRequest},
		{"npm", "arch=amd64&base=none", map[string]string{"X-Cache-Files": ""}, http.StatusBadRequest},
	} {
		if rec := put(h, c.name, c.query, "a", c.hdr); rec.Code != c.want {
			t.Errorf("PUT %s?%s %v: %d, want %d", c.name, c.query, c.hdr, rec.Code, c.want)
		}
	}
	if rec := get(h, http.MethodGet, "/caches/Bad?arch=amd64"); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad name read: %d", rec.Code)
	}
	*open = false
	if rec := put(h, "npm", "arch=amd64&base=none", "a", nil); rec.Code != http.StatusForbidden {
		t.Errorf("a run without a window wrote: %d", rec.Code)
	}
}

// A window that closes while the archive uploads refuses the commit.
func TestCachesCheckTheWindowAgainAtTheCommit(t *testing.T) {
	calls := 0
	s := newCacheStore(t.TempDir(), func(*http.Request) (string, bool) { calls++; return "run-a", calls == 1 })
	s.volume = func() int64 { return 0 }
	if rec := put(s.handler(), "npm", "arch=amd64&base=none", "archive", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("a commit after the window closed: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.readHead("npm", "amd64"); ok {
		t.Error("the head moved")
	}
	if entries, _ := os.ReadDir(s.tmp()); len(entries) != 0 {
		t.Errorf("the upload was left: %v", entries)
	}
}

// An upload that would leave the volume less than a tenth free is refused.
func TestCachesRefuseAnUploadTheVolumeCannotHold(t *testing.T) {
	s, h, _ := testCaches(t)
	free := int64(1 << 30)
	s.free = func() int64 { return free }
	s.volume = func() int64 { return free * 10 } // a tenth of it must stay free: nothing fits
	if rec := put(h, "npm", "arch=amd64&base=none", strings.Repeat("x", 4096), nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an upload past the volume: %d %s", rec.Code, rec.Body)
	}
	s.volume = func() int64 { return free }
	if rec := put(h, "npm", "arch=amd64&base=none", "x", nil); rec.Code != http.StatusCreated {
		t.Errorf("an upload that fits: %d %s", rec.Code, rec.Body)
	}
}

// The free space is read as an upload goes: another upload filling the
// volume meanwhile stops this one at the floor.
func TestFloorWriterReadsTheFreeSpaceAsItGoes(t *testing.T) {
	old := cachesFreeCheckEvery
	cachesFreeCheckEvery = 100
	defer func() { cachesFreeCheckEvery = old }()
	free, reads := int64(1000), 0
	var buf strings.Builder
	f := &floorWriter{w: &buf, floor: 200, free: func() int64 { reads++; return free }}
	for range 2 {
		if _, err := f.Write(make([]byte, 50)); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 1 {
		t.Errorf("read the free space %d times in its first 100 bytes, want once", reads)
	}
	free = 240 // another upload took the rest
	if _, err := f.Write(make([]byte, 50)); !errors.Is(err, errCacheFull) {
		t.Errorf("a write past the floor: %v", err)
	}
	if buf.Len() != 100 {
		t.Errorf("wrote %d bytes, want 100", buf.Len())
	}
}

func TestCachesListAndDeleteThroughTheControlAPI(t *testing.T) {
	g := newTestGateway(t)
	s, h, _ := testCaches(t)
	ctl := g.controlHandler("t")
	if rec := do(t, ctl, "GET", "/caches", "t", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"caches":[]`) {
		t.Errorf("no store: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, ctl, "DELETE", "/caches", "t", ""); rec.Code != 204 {
		t.Errorf("deleting with no store: %d", rec.Code)
	}
	g.caches = s
	put(h, "npm", "arch=amd64&base=none", "shared", nil)
	put(h, "npm", "arch=arm64&base=none", "shared", nil) // the same bytes: one blob
	put(h, "go-mod", "arch=amd64&base=none", "mods", nil)
	var list CacheList
	rec := do(t, ctl, "GET", "/caches", "t", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Caches) != 3 || list.Caches[0].Name != "go-mod" || list.Caches[1].Arch != "amd64" || list.Caches[2].Arch != "arm64" || list.Bytes <= 0 {
		t.Errorf("list = %+v", list)
	}
	// One architecture's blob is kept while another's head names it.
	if err := os.Remove(s.headPath("npm", "arm64")); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.dropBlobIfUnused(sum("shared"))
	s.mu.Unlock()
	if _, err := os.Stat(s.blobPath(sum("shared"))); err != nil {
		t.Errorf("a blob a head names was dropped: %v", err)
	}
	if rec := do(t, ctl, "DELETE", "/caches/npm", "t", ""); rec.Code != 204 {
		t.Fatalf("DELETE /caches/npm: %d", rec.Code)
	}
	if _, ok := s.readHead("npm", "amd64"); ok {
		t.Error("npm survived its deletion")
	}
	if _, err := os.Stat(s.blobPath(sum("shared"))); !os.IsNotExist(err) {
		t.Error("npm's blob survived")
	}
	if _, ok := s.readHead("go-mod", "amd64"); !ok {
		t.Error("deleting npm deleted go-mod")
	}
	if rec := do(t, ctl, "DELETE", "/caches", "t", ""); rec.Code != 204 || len(s.List().Caches) != 0 {
		t.Errorf("DELETE /caches: %d, left %+v", rec.Code, s.List())
	}
	// A head that cannot be removed fails the delete.
	put(h, "npm", "arch=amd64&base=none", "again", nil)
	if err := os.Chmod(s.heads(), 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(s.heads(), 0o755)
	if os.Geteuid() != 0 {
		if rec := do(t, ctl, "DELETE", "/caches", "t", ""); rec.Code != 500 {
			t.Errorf("a failed delete: %d", rec.Code)
		}
	}
}

func TestCachesSweep(t *testing.T) {
	s, h, _ := testCaches(t)
	put(h, "old", "arch=amd64&base=none", "old", nil)
	put(h, "fresh", "arch=amd64&base=none", "fresh", nil)
	if err := os.WriteFile(s.blobPath(sum("orphan")), []byte("orphan"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(s.tmp(), 0o755)
	stale, recent := filepath.Join(s.tmp(), "stale"), filepath.Join(s.tmp(), "recent")
	for _, f := range []string{stale, recent} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(stale, long, long)
	// "old" was saved, and last read, 15 days ago; "fresh" was saved then too
	// but read yesterday.
	for name, used := range map[string]time.Time{"old": time.Now().Add(-15 * 24 * time.Hour), "fresh": time.Now().Add(-24 * time.Hour)} {
		hd, _ := s.readHead(name, "amd64")
		hd.SavedAt, hd.UsedAt = time.Now().Add(-15*24*time.Hour), used
		if err := writeAtomic(s.headPath(name, "amd64"), hd); err != nil {
			t.Fatal(err)
		}
	}
	s.sweep()
	if _, ok := s.readHead("old", "amd64"); ok {
		t.Error("a cache unread for 15 days was kept")
	}
	if _, ok := s.readHead("fresh", "amd64"); !ok {
		t.Error("a cache read yesterday was deleted")
	}
	for path, want := range map[string]bool{s.blobPath(sum("old")): false, s.blobPath(sum("orphan")): false,
		s.blobPath(sum("fresh")): true, stale: false, recent: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s kept = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

func TestCacheWriterNamesTheRun(t *testing.T) {
	g := newTestGateway(t)
	g.applyRoutes(Routes{RunSubnets: map[string]string{"run-a": "10.90.0.2/32"},
		Write: map[string]time.Time{"run-a": time.Now().Add(time.Hour)}})
	req := httptest.NewRequest(http.MethodPut, "/caches/npm", nil)
	req.RemoteAddr = "10.90.0.2:4000"
	if run, ok := g.cacheWriter(req); run != "run-a" || !ok {
		t.Errorf("cacheWriter = %q %v", run, ok)
	}
	req.RemoteAddr = "10.90.0.3:4000"
	if run, ok := g.cacheWriter(req); run != "" || ok {
		t.Errorf("an unknown source = %q %v", run, ok)
	}
}

func TestCachesSkipWhatIsNotAHead(t *testing.T) {
	s, _, _ := testCaches(t)
	_ = os.MkdirAll(s.heads(), 0o755)
	for name, body := range map[string]string{"stray.txt": "x", "noarch.json": "{}", "npm@amd64.json": `{"version":"short"}`} {
		_ = os.WriteFile(filepath.Join(s.heads(), name), []byte(body), 0o644)
	}
	if l := s.List(); len(l.Caches) != 0 {
		t.Errorf("list = %+v", l)
	}
	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/caches/npm?arch=amd64", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("a head with no valid version read: %d", rec.Code)
	}
	// A head whose blob is gone is a miss, not an error.
	s2, h2, _ := testCaches(t)
	put(h2, "npm", "arch=amd64&base=none", "a", nil)
	_ = os.Remove(s2.blobPath(sum("a")))
	if rec := get(h2, http.MethodGet, "/caches/npm?arch=amd64"); rec.Code != http.StatusNotFound {
		t.Errorf("a missing blob: %d", rec.Code)
	}
}

// Reads that found a version count as hits on it, reads that found none as
// misses of the name; a HEAD counts as neither, and a clear starts afresh.
func TestCachesCountHitsAndMisses(t *testing.T) {
	s, h, _ := testCaches(t)
	get(h, http.MethodGet, "/caches/npm?arch=amd64")
	get(h, http.MethodGet, "/caches/npm?arch=arm64")
	get(h, http.MethodHead, "/caches/npm?arch=amd64")
	put(h, "npm", "arch=amd64&base=none", "a", nil)
	get(h, http.MethodGet, "/caches/npm?arch=amd64")
	get(h, http.MethodGet, "/caches/npm?arch=amd64")
	get(h, http.MethodHead, "/caches/npm?arch=amd64")
	l := s.List()
	if len(l.Caches) != 1 || l.Caches[0].Hits != 2 || l.Misses["npm"] != 2 {
		t.Errorf("list = %+v", l)
	}
	if err := s.Delete("npm"); err != nil {
		t.Fatal(err)
	}
	if l := s.List(); len(l.Misses) != 0 {
		t.Errorf("a cleared cache kept its misses: %+v", l.Misses)
	}
}
