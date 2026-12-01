package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeCaches is a gateway's caches endpoint in a map: PUT stores the body,
// GET serves it; status, when set, answers every request.
type fakeCaches struct {
	blobs  map[string][]byte
	hdr    http.Header
	status int
	query  string
}

func (f *fakeCaches) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.query = r.URL.RawQuery
		if f.status != 0 {
			http.Error(w, "nope", f.status)
			return
		}
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			f.blobs[r.URL.Path], f.hdr = b, r.Header.Clone()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"version":"v1","bytes":` + strconv.Itoa(len(b)) + `}`))
		case http.MethodGet:
			b, ok := f.blobs[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-Cache-Version", "v1")
			w.Header().Set("X-Cache-Unpacked", "12")
			w.Header().Set("X-Cache-Key", "k1")
			_, _ = w.Write(b)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCacheSaveThenRestore(t *testing.T) {
	src := t.TempDir()
	mtime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	must(t, os.MkdirAll(filepath.Join(src, "mod", "pkg@v1"), 0o755))
	must(t, os.WriteFile(filepath.Join(src, "mod", "pkg@v1", "a.go"), []byte("package a\n"), 0o444))
	must(t, os.Chtimes(filepath.Join(src, "mod", "pkg@v1", "a.go"), mtime, mtime))
	must(t, os.Symlink("pkg@v1/a.go", filepath.Join(src, "mod", "latest")))
	// Links out of the folder are left out: a restore would refuse them.
	must(t, os.Symlink("/etc/hostname", filepath.Join(src, "mod", "abs")))
	must(t, os.Symlink("../../elsewhere", filepath.Join(src, "mod", "out")))
	must(t, os.WriteFile(filepath.Join(src, "top"), []byte("xy"), 0o640))
	must(t, os.Chmod(filepath.Join(src, "mod", "pkg@v1"), 0o555)) // a module cache's folders are read-only
	t.Cleanup(func() { os.Chmod(filepath.Join(src, "mod", "pkg@v1"), 0o755) })

	f := &fakeCaches{blobs: map[string][]byte{}}
	srv := f.serve(t)
	sum, err := cacheSave(cacheClient(), srv.URL+"/caches/go-mod", src, "none", "c0ffee", "k1", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Files != 2 || sum.Unpacked != 12 || sum.Version != "v1" || sum.Bytes == 0 {
		t.Errorf("save = %+v", sum)
	}
	if f.query != "arch="+runtime.GOARCH+"&base=none" || f.hdr.Get("X-Cache-Commit") != "c0ffee" || f.hdr.Get("X-Cache-Key") != "k1" ||
		f.hdr.Get("X-Cache-Unpacked") != "12" || f.hdr.Get("X-Cache-Files") != "2" {
		t.Errorf("upload: %s %v", f.query, f.hdr)
	}

	into := filepath.Join(t.TempDir(), "go-mod")
	got, err := cacheRestore(cacheClient(), srv.URL+"/caches/go-mod", into, 25)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(into, "mod", "pkg@v1"), 0o755) })
	if got.Files != 2 || got.Version != "v1" || got.Unpacked != 12 || got.Key != "k1" {
		t.Errorf("restore = %+v", got)
	}
	a := filepath.Join(into, "mod", "pkg@v1", "a.go")
	if b, err := os.ReadFile(a); err != nil || string(b) != "package a\n" {
		t.Errorf("a.go = %q %v", b, err)
	}
	if info, _ := os.Stat(a); info.Mode().Perm() != 0o444 || !info.ModTime().Equal(mtime) {
		t.Errorf("a.go mode %v time %v, want 0444 %v", info.Mode().Perm(), info.ModTime(), mtime)
	}
	if info, _ := os.Stat(filepath.Join(into, "mod", "pkg@v1")); info.Mode().Perm() != 0o555 {
		t.Errorf("the read-only folder came back %v", info.Mode().Perm())
	}
	if target, err := os.Readlink(filepath.Join(into, "mod", "latest")); err != nil || target != "pkg@v1/a.go" {
		t.Errorf("the link came back as %q %v", target, err)
	}
	for _, l := range []string{"abs", "out"} {
		if _, err := os.Lstat(filepath.Join(into, "mod", l)); !os.IsNotExist(err) {
			t.Errorf("the link out of the folder %s was saved", l)
		}
	}
	if info, _ := os.Stat(filepath.Join(into, "top")); info.Mode().Perm() != 0o640 {
		t.Errorf("top = %v", info.Mode().Perm())
	}
	// A folder already holding files is kept as it is.
	if _, err := cacheRestore(cacheClient(), srv.URL+"/caches/go-mod", into, 25); exitCode(err) != cacheExitThere {
		t.Errorf("restoring over files = %v", err)
	}
}

func TestCacheRestoreMissesAndRefusals(t *testing.T) {
	f := &fakeCaches{blobs: map[string][]byte{}}
	srv := f.serve(t)
	into := filepath.Join(t.TempDir(), "x")
	if _, err := cacheRestore(cacheClient(), srv.URL+"/caches/none", into, 25); exitCode(err) != cacheExitMiss {
		t.Errorf("a miss = %v", err)
	}
	f.status = http.StatusInternalServerError
	if _, err := cacheRestore(cacheClient(), srv.URL+"/caches/none", into, 25); err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "500") {
		t.Errorf("a gateway error = %v", err)
	}
	f.status = 0
	if _, err := cacheRestore(cacheClient(), "", into, 25); err == nil {
		t.Error("no URL")
	}
	if _, err := cacheRestore(cacheClient(), "http://127.0.0.1:1/caches/x", into, 25); err == nil {
		t.Error("an unreachable gateway restored")
	}
	// No room: the volume says only 10 bytes are free.
	f.blobs["/caches/big"] = tarball(t, entry{name: "f", body: "123456789012"})
	old := volumeStat
	volumeStat = func(string) (int64, int64) { return 100, 10 }
	t.Cleanup(func() { volumeStat = old })
	if _, err := cacheRestore(cacheClient(), srv.URL+"/caches/big", into, 25); exitCode(err) != cacheExitNoRoom {
		t.Errorf("a cache that does not fit = %v", err)
	}
	if _, err := os.Stat(into); !os.IsNotExist(err) {
		t.Error("the folder was left")
	}
	volumeStat = old

	hostile := map[string][]entry{
		"an absolute name":       {{name: "/etc/x", body: "x"}},
		"a name with ..":         {{name: "a/../../x", body: "x"}},
		"a link to an absolute":  {{name: "l", link: "/etc/passwd", typ: tar.TypeSymlink}},
		"a link that climbs out": {{name: "d/l", link: "../../x", typ: tar.TypeSymlink}},
		"an empty link":          {{name: "l", link: "", typ: tar.TypeSymlink}},
		"a hard link out":        {{name: "h", link: "../x", typ: tar.TypeLink}},
		"a device":               {{name: "dev", typ: tar.TypeChar}},
		"a FIFO":                 {{name: "fifo", typ: tar.TypeFifo}},
		"a setuid file":          {{name: "s", body: "x", mode: 0o4755}},
		"a setgid folder":        {{name: "d/", typ: tar.TypeDir, mode: 0o2755}},
		"a file through a link":  {{name: "l", link: "sub", typ: tar.TypeSymlink}, {name: "sub/../../x", body: "x"}},
		"a file twice":           {{name: "f", body: "x"}, {name: "f", body: "y"}},
	}
	for what, entries := range hostile {
		f.blobs["/caches/h"] = tarball(t, entries...)
		dir := filepath.Join(t.TempDir(), "h")
		sum, err := cacheRestore(cacheClient(), srv.URL+"/caches/h", dir, 25)
		if exitCode(err) != cacheExitBroken || !strings.Contains(err.Error(), "refused") || sum.Version != "v1" {
			t.Errorf("%s: %+v %v, want it refused as broken, naming its version", what, sum, err)
		}
		if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
			t.Errorf("%s: the folder was left", what)
		}
	}
	// Not gzip at all.
	f.blobs["/caches/junk"] = []byte("not an archive")
	if _, err := cacheRestore(cacheClient(), srv.URL+"/caches/junk", filepath.Join(t.TempDir(), "j"), 25); exitCode(err) != cacheExitBroken {
		t.Errorf("junk = %v, want it broken", err)
	}
	// A hard link and a root entry inside are fine.
	f.blobs["/caches/ok"] = tarball(t, entry{name: "./", typ: tar.TypeDir, mode: 0o755},
		entry{name: "f", body: "x"}, entry{name: "g", link: "f", typ: tar.TypeLink})
	if sum, err := cacheRestore(cacheClient(), srv.URL+"/caches/ok", filepath.Join(t.TempDir(), "ok"), 25); err != nil || sum.Files != 2 {
		t.Errorf("a hard link inside = %+v %v", sum, err)
	}
}

func TestCacheSaveOutcomes(t *testing.T) {
	f := &fakeCaches{blobs: map[string][]byte{}}
	srv := f.serve(t)
	empty := t.TempDir()
	if _, err := cacheSave(cacheClient(), srv.URL+"/caches/x", empty, "none", "", "", 1<<20); exitCode(err) != cacheExitNothing {
		t.Errorf("an empty folder = %v", err)
	}
	if _, err := cacheSave(cacheClient(), srv.URL+"/caches/x", filepath.Join(empty, "absent"), "none", "", "", 1<<20); exitCode(err) != cacheExitNothing {
		t.Errorf("a missing folder = %v", err)
	}
	if _, err := cacheSave(cacheClient(), "", empty, "none", "", "", 1); err == nil {
		t.Error("no URL")
	}
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "f"), bytes.Repeat([]byte("x"), 100), 0o644))
	if _, err := cacheSave(cacheClient(), srv.URL+"/caches/x", dir, "none", "", "", 99); exitCode(err) != cacheExitTooBig {
		t.Errorf("a folder past its max = %v", err)
	}
	for status, want := range map[int]int{http.StatusConflict: cacheExitConflict, http.StatusForbidden: cacheExitRefused, http.StatusInsufficientStorage: 1} {
		f.status = status
		if _, err := cacheSave(cacheClient(), srv.URL+"/caches/x", dir, "none", "", "", 1<<20); exitCode(err) != want {
			t.Errorf("an answer %d = %v, want exit %d", status, err, want)
		}
	}
	f.status = 0
	if _, err := cacheSave(cacheClient(), "http://127.0.0.1:1/caches/x", dir, "none", "", "", 1<<20); err == nil {
		t.Error("an unreachable gateway saved")
	}
	if _, err := cacheSave(cacheClient(), "http://bad host/caches/x", dir, "none", "", "", 1<<20); err == nil {
		t.Error("a bad URL saved")
	}
	// A socket in the folder is left out, not an error.
	sock := filepath.Join(dir, "s.sock")
	if l, err := net.Listen("unix", sock); err == nil {
		defer l.Close()
		if _, err := cacheSave(cacheClient(), srv.URL+"/caches/x", dir, "none", "", "", 1<<20); err != nil {
			t.Errorf("a folder with a socket = %v", err)
		}
	}
}

func TestArchiveRefusesAFileThatChanged(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("O_NOFOLLOW is Linux's here")
	}
	dir := t.TempDir()
	must(t, os.Symlink("/etc/hostname", filepath.Join(dir, "l")))
	if f, err := openNoFollow(filepath.Join(dir, "l")); err == nil {
		f.Close()
		t.Error("a link was opened")
	}
	if err := archive(failingWriter{}, dir); err == nil {
		t.Error("a failing writer archived")
	}
	if err := archive(io.Discard, filepath.Join(dir, "absent")); err == nil {
		t.Error("a missing folder archived")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestArchURLAndEntryNames(t *testing.T) {
	if got := archURL("http://g/caches/x", "base=none"); got != "http://g/caches/x?arch="+runtime.GOARCH+"&base=none" {
		t.Errorf("archURL = %q", got)
	}
	for n, ok := range map[string]bool{"a/b": true, "./a": true, "a/../b": false, "/a": false, "..": false} {
		if _, err := entryName(n); (err == nil) != ok {
			t.Errorf("entryName(%q) = %v", n, err)
		}
	}
	if total, free := statVolume(t.TempDir()); runtime.GOOS == "linux" && (total <= 0 || free <= 0) {
		t.Errorf("statVolume = %d %d", total, free)
	}
	if total, _ := statVolume("/no/such/path"); total != 0 {
		t.Error("a missing path has a volume")
	}
}

type entry struct {
	name, body, link string
	typ              byte
	mode             int64
}

func tarball(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		h := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: typ, Mode: mode, Size: int64(len(e.body)), ModTime: time.Now()}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		must(t, tw.WriteHeader(h))
		if typ == tar.TypeReg {
			_, _ = tw.Write([]byte(e.body))
		}
	}
	must(t, tw.Close())
	must(t, zw.Close())
	return buf.Bytes()
}

func exitCode(err error) int {
	var ce *cacheError
	if errors.As(err, &ce) {
		return ce.code
	}
	if err != nil {
		return 1
	}
	return 0
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
