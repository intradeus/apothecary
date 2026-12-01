package main

// The folder caches: a workshop's cached folders (~/.npm, a pnpm store,
// ~/go/pkg/mod), each kept here as one archive per architecture, served to
// the project's runs on :5003 and written only by a run holding a write
// window (Routes.Write: a clean run while it provisions). The archives are
// opaque to the gateway: the sandbox's extractor is what refuses an entry
// that would land outside its folder (apothecary-shim cache restore).
//
// Each save is a new version: the upload is streamed to a temporary file,
// hashed, synced and renamed to blobs/<sha256>, then the cache's head
// (heads/<name>@<arch>.json) moves to it by compare-and-swap on the version
// the writer started from. A reader resolves the head, then opens its blob,
// so it never sees a torn archive; of two writers from the same version the
// later commit loses, which costs speed, never correctness. A cache no run
// has read for maxIdle is deleted, and so are blobs no head names and
// uploads a crashed writer left.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// cachesPort is where runs reach the folder caches (the engine's
// egressgw.CachesPort).
const cachesPort = "5003"

const (
	// cachesMaxIdle: a cache no run has read for this long is deleted.
	cachesMaxIdle = 14 * 24 * time.Hour
	// cachesStaleUpload: an upload unfinished for this long was left by a
	// writer that died.
	cachesStaleUpload = time.Hour
	// cachesFreeShare: an upload may not leave less than this share of the
	// volume free.
	cachesFreeShare = 10
)

var (
	cacheNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	cacheArchRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	versionRe   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type cacheStore struct {
	dir string
	mu  sync.Mutex
	// mayWrite names the run a request comes from, and whether it holds a
	// write window (the gateway's attribution and Routes.Write).
	mayWrite func(*http.Request) (string, bool)
	// volume is the size of the volume dir lives on (0: unknown), free its
	// free bytes now.
	volume, free func() int64
	now          func() time.Time
}

func newCacheStore(dir string, mayWrite func(*http.Request) (string, bool)) *cacheStore {
	return &cacheStore{dir: dir, mayWrite: mayWrite, now: time.Now,
		volume: func() int64 { return volumeBytes(dir) }, free: func() int64 { return freeBytes(dir) }}
}

func (s *cacheStore) blobs() string { return filepath.Join(s.dir, "blobs") }
func (s *cacheStore) heads() string { return filepath.Join(s.dir, "heads") }
func (s *cacheStore) tmp() string   { return filepath.Join(s.dir, "tmp") }

func (s *cacheStore) headPath(name, arch string) string {
	return filepath.Join(s.heads(), name+"@"+arch+".json")
}

func (s *cacheStore) blobPath(version string) string { return filepath.Join(s.blobs(), version) }

// readHead is the cache's head; ok false when there is none.
func (s *cacheStore) readHead(name, arch string) (CacheHead, bool) {
	var h CacheHead
	if err := readJSON(s.headPath(name, arch), &h); err != nil || !versionRe.MatchString(h.Version) {
		return CacheHead{}, false
	}
	return h, true
}

// handler serves the runs: GET (and HEAD) /caches/{name}?arch= reads a
// cache, PUT /caches/{name}?arch=&base= writes one.
func (s *cacheStore) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /caches/{name}", s.serveRead)
	mux.HandleFunc("PUT /caches/{name}", s.serveWrite)
	return mux
}

// nameArch reads and checks the request's cache name and architecture.
func nameArch(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	name, arch := r.PathValue("name"), r.URL.Query().Get("arch")
	if !cacheNameRe.MatchString(name) || !cacheArchRe.MatchString(arch) {
		http.Error(w, "a cache is named by a slug and an architecture (?arch=amd64)", http.StatusBadRequest)
		return "", "", false
	}
	return name, arch, true
}

func (s *cacheStore) serveRead(w http.ResponseWriter, r *http.Request) {
	name, arch, ok := nameArch(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	h, found := s.readHead(name, arch)
	var f *os.File
	if found {
		var err error
		if f, err = os.Open(s.blobPath(h.Version)); err != nil {
			found = false
			if errors.Is(err, fs.ErrNotExist) {
				// A head without its archive restores nothing, and a save
				// from none would meet it: drop it, so the miss is a real
				// one and the next clean run's save starts the cache again.
				if rerr := os.Remove(s.headPath(name, arch)); rerr == nil {
					slog.Warn("caches: the archive of a head is gone, dropped the head", "cache", name, "arch", arch, "version", h.Version)
				}
			}
		} else if r.Method == http.MethodGet {
			// Read now: the idle expiry counts from here.
			h.UsedAt = s.now().UTC()
			h.Hits++
			if err := writeAtomic(s.headPath(name, arch), h); err != nil {
				slog.Warn("caches: record a read", "cache", name, "err", err)
			}
		}
	}
	if !found && r.Method == http.MethodGet {
		s.countMiss(name)
	}
	s.mu.Unlock()
	if !found {
		http.Error(w, "no such cache", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Cache-Version", h.Version)
	w.Header().Set("X-Cache-Unpacked", strconv.FormatInt(h.Unpacked, 10))
	w.Header().Set("X-Cache-Files", strconv.FormatInt(h.Files, 10))
	w.Header().Set("X-Cache-Commit", h.Commit)
	w.Header().Set("X-Cache-Key", h.Key)
	http.ServeContent(w, r, "", h.SavedAt, f)
}

func (s *cacheStore) serveWrite(w http.ResponseWriter, r *http.Request) {
	name, arch, ok := nameArch(w, r)
	if !ok {
		return
	}
	run, may := s.mayWrite(r)
	if !may {
		slog.Info("caches: write refused", "run_id", run, "cache", name)
		http.Error(w, "only a run on a fresh checkout of the default branch writes the caches, while it provisions", http.StatusForbidden)
		return
	}
	base := r.URL.Query().Get("base")
	if base != "none" && !versionRe.MatchString(base) {
		http.Error(w, "base names the version the save started from, or none", http.StatusBadRequest)
		return
	}
	head := CacheHead{Name: name, Arch: arch, Run: run, Commit: r.Header.Get("X-Cache-Commit"), Key: r.Header.Get("X-Cache-Key")}
	var err error
	if head.Unpacked, err = strconv.ParseInt(r.Header.Get("X-Cache-Unpacked"), 10, 64); err != nil || head.Unpacked < 0 {
		http.Error(w, "X-Cache-Unpacked: the folder's size", http.StatusBadRequest)
		return
	}
	if head.Files, err = strconv.ParseInt(r.Header.Get("X-Cache-Files"), 10, 64); err != nil || head.Files < 0 {
		http.Error(w, "X-Cache-Files: the folder's file count", http.StatusBadRequest)
		return
	}
	tmp, version, size, err := s.receive(r.Body)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errCacheFull) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	defer os.Remove(tmp) // gone once renamed; left only by a refusal
	// The window again, at the commit: one that closed during the upload
	// refuses it.
	if _, may := s.mayWrite(r); !may {
		http.Error(w, "the run's write window closed during the upload", http.StatusForbidden)
		return
	}
	head.Version, head.Bytes, head.SavedAt = version, size, s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, has := s.readHead(name, arch)
	if (has && base != cur.Version) || (!has && base != "none") {
		http.Error(w, "the cache moved on since this save started from "+base, http.StatusConflict)
		return
	}
	if err := os.MkdirAll(s.blobs(), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmp, s.blobPath(version)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(s.heads(), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := writeAtomic(s.headPath(name, arch), head); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if has && cur.Version != version {
		s.dropBlobIfUnused(cur.Version)
	}
	slog.Info("caches: saved", "cache", name, "arch", arch, "run_id", run, "bytes", size, "unpacked", head.Unpacked)
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, head)
}

var errCacheFull = errors.New("the caches' volume is full")

// cachesFreeCheckEvery is how many bytes an upload writes between two
// readings of the volume's free space.
var cachesFreeCheckEvery int64 = 8 << 20

// receive streams body to a temporary file, hashing it and stopping where
// the volume would keep less than cachesFreeShare of itself free. The free
// space is read again as the upload goes, not once before it: a workshop's
// caches are saved at once, and every upload writing to the volume shows in
// each one's reading, so together they stop at the floor, not each one past
// it. It returns the file, its SHA-256 and its size; the file is synced.
func (s *cacheStore) receive(body io.Reader) (string, string, int64, error) {
	if err := os.MkdirAll(s.tmp(), 0o755); err != nil {
		return "", "", 0, err
	}
	var suffix [8]byte
	_, _ = rand.Read(suffix[:])
	tmp := filepath.Join(s.tmp(), hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", "", 0, err
	}
	var w io.Writer = f
	if total := s.volume(); total > 0 {
		w = &floorWriter{w: f, free: s.free, floor: total / 100 * cachesFreeShare}
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), body)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return "", "", 0, err
	}
	return tmp, hex.EncodeToString(h.Sum(nil)), n, nil
}

// floorWriter writes to w until a write would take the volume's free space
// (free) under floor, reading it before the first write and then every
// cachesFreeCheckEvery bytes.
type floorWriter struct {
	w           io.Writer
	free        func() int64
	floor       int64
	unchecked   int64
	checkedOnce bool
}

func (f *floorWriter) Write(p []byte) (int, error) {
	if !f.checkedOnce || f.unchecked+int64(len(p)) > cachesFreeCheckEvery {
		if f.free()-int64(len(p)) < f.floor {
			return 0, fmt.Errorf("%w: the upload would leave less than %d%% of it free", errCacheFull, cachesFreeShare)
		}
		f.checkedOnce, f.unchecked = true, 0
	}
	n, err := f.w.Write(p)
	f.unchecked += int64(n)
	return n, err
}

// dropBlobIfUnused removes a blob no head names (s.mu held).
func (s *cacheStore) dropBlobIfUnused(version string) {
	for _, h := range s.list() {
		if h.Version == version {
			return
		}
	}
	_ = os.Remove(s.blobPath(version))
}

// list is every cache's head, by name then architecture (s.mu held).
func (s *cacheStore) list() []CacheHead {
	entries, _ := os.ReadDir(s.heads())
	var out []CacheHead
	for _, e := range entries {
		base, ok := strings.CutSuffix(e.Name(), ".json")
		name, arch, found := strings.Cut(base, "@")
		if !ok || !found {
			continue
		}
		if h, ok := s.readHead(name, arch); ok {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Arch < out[j].Arch
	})
	return out
}

// List is every cache's head, the bytes the store holds and the misses.
func (s *cacheStore) List() CacheList {
	s.mu.Lock()
	defer s.mu.Unlock()
	return CacheList{Caches: s.list(), Bytes: dirSize(s.dir), Misses: s.readMisses()}
}

func (s *cacheStore) missesPath() string { return filepath.Join(s.dir, "misses.json") }

// readMisses is the misses by cache name (s.mu held).
func (s *cacheStore) readMisses() map[string]int64 {
	m := map[string]int64{}
	_ = readJSON(s.missesPath(), &m)
	return m
}

// countMiss records a read that found no version (s.mu held).
func (s *cacheStore) countMiss(name string) {
	m := s.readMisses()
	m[name]++
	if err := os.MkdirAll(s.dir, 0o755); err == nil {
		_ = writeAtomic(s.missesPath(), m)
	}
}

// Delete removes a cache, every architecture of it ("" every cache).
func (s *cacheStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.list() {
		if name != "" && h.Name != name {
			continue
		}
		if err := os.Remove(s.headPath(h.Name, h.Arch)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s.dropBlobIfUnused(h.Version)
	}
	// A cleared cache starts counting again.
	m := s.readMisses()
	for n := range m {
		if name == "" || n == name {
			delete(m, n)
		}
	}
	_ = writeAtomic(s.missesPath(), m)
	return nil
}

// sweep deletes the caches no run has read for cachesMaxIdle, the blobs no
// head names and the uploads a dead writer left.
func (s *cacheStore) sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	used := map[string]bool{}
	for _, h := range s.list() {
		last := h.UsedAt
		if last.Before(h.SavedAt) {
			last = h.SavedAt
		}
		if now.Sub(last) > cachesMaxIdle {
			_ = os.Remove(s.headPath(h.Name, h.Arch))
			slog.Info("caches: deleted, unread for 14 days", "cache", h.Name, "arch", h.Arch)
			continue
		}
		used[h.Version] = true
	}
	blobs, _ := os.ReadDir(s.blobs())
	for _, b := range blobs {
		if !used[b.Name()] {
			_ = os.Remove(filepath.Join(s.blobs(), b.Name()))
		}
	}
	uploads, _ := os.ReadDir(s.tmp())
	for _, u := range uploads {
		if info, err := u.Info(); err == nil && now.Sub(info.ModTime()) > cachesStaleUpload {
			_ = os.Remove(filepath.Join(s.tmp(), u.Name()))
		}
	}
}

// serveCaches serves the folder caches on :5003 and sweeps them every ten
// minutes, forever; run it in a goroutine.
func (g *gateway) serveCaches() {
	go func() {
		for {
			g.caches.sweep()
			time.Sleep(10 * time.Minute)
		}
	}()
	srv := &http.Server{Addr: ":" + cachesPort, Handler: g.caches.handler(), ReadHeaderTimeout: 30 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("gateway: caches", "err", err)
	}
}

// cacheWriter names the run a request comes from and whether it may write
// the caches now.
func (g *gateway) cacheWriter(r *http.Request) (string, bool) {
	run := g.attributeIP(remoteIP(r))
	return run, g.mayWrite(run)
}
