package workspace

// A workshop's cached folders (docs/plans/cross-run-caches-plan.md, Phase 3).
//
// On a run's first provision (a fresh checkout), before the workspace is
// set up, each folder is restored from the project's gateway: a folder
// outside the checkout into caches/<name> on the run's volume, beside the
// checkout and the run directory, which the workspace sees at
// cachefolder.Dir (mounted in a devcontainer, linked in a custom
// workspace); a folder inside the checkout right there. Once the remote
// user is known, rootInit makes each outside path a link onto its folder,
// moving in what the image held there, and hands the folders to the user.
// After setup, a clean run (its write window open) saves each folder back,
// unless the cache was saved from this very commit already. Any failure is
// a miss or an unsaved cache, never a failed provision: a cache only ever
// buys speed.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/cachefolder"
)

// cachesFolder is the folder caches' folder in the run folder.
const cachesFolder = "caches"

// The shim's `cache` exit codes (workspace/shim/cache.go).
const (
	cacheExitMiss     = 3
	cacheExitTooBig   = 4
	cacheExitNoRoom   = 5
	cacheExitThere    = 6
	cacheExitNothing  = 7
	cacheExitConflict = 8
	cacheExitRefused  = 9
)

// cacheSummary is what the shim prints once a restore or a save is done.
type cacheSummary struct {
	Version  string  `json:"version"`
	Commit   string  `json:"commit"`
	Bytes    int64   `json:"bytes"`
	Unpacked int64   `json:"unpacked"`
	Files    int64   `json:"files"`
	Seconds  float64 `json:"seconds"`
}

// restoredCache is what a restore found: the version it unpacked and the
// commit that version was saved from. ok is false for a miss or a skip, and
// then a save starts from no version (miss) or does not happen (skip).
type restoredCache struct {
	ok, miss        bool
	version, commit string
}

// cacheFolders checks the spec's rows again (they were checked when the
// workshop was saved): one that no longer reads is left out, and said so.
func cacheFolders(caches []envport.CacheFolder, plog func(string, ...any)) []cachefolder.Folder {
	var out []cachefolder.Folder
	for _, c := range caches {
		p, err := cachefolder.Check(c.Path)
		if err == nil {
			err = cachefolder.CheckName(c.Name)
		}
		if err != nil {
			plog("→ cache %s: left out (%v)\n", c.Name, err)
			continue
		}
		out = append(out, cachefolder.Folder{Name: c.Name, Path: p, MaxBytes: c.MaxBytes})
	}
	return out
}

// cacheDir is where a cache's folder is in the sandbox: on the run's
// volume, or inside the checkout.
func cacheDir(p prep, c cachefolder.Folder) string {
	if c.Path.Kind == cachefolder.Checkout {
		return filepath.Join(p.src, filepath.FromSlash(c.Path.Rel))
	}
	return filepath.Join(p.cachesDir, c.Name)
}

// shimIn is the seeded shim as the sandbox runs it.
func shimIn(p prep) string { return filepath.Join(p.shimDir, "shim") }

// forEachCache runs do for every cache at once and logs what each says, in
// the workshop's order.
func forEachCache(caches []cachefolder.Folder, plog func(string, ...any), do func(cachefolder.Folder) string) {
	lines := make([]string, len(caches))
	var wg sync.WaitGroup
	for i, c := range caches {
		wg.Go(func() { lines[i] = do(c) })
	}
	wg.Wait()
	for i, c := range caches {
		if lines[i] != "" {
			plog("→ cache %s: %s\n", c.Name, lines[i])
		}
	}
}

// restoreCaches restores the workshop's folders on a run's first provision,
// and makes an empty folder for each one outside the checkout that missed,
// for setup to fill and a clean run to save. It returns what each restore
// found.
func (a *Adapter) restoreCaches(ctx context.Context, name string, p prep, caches []envport.CacheFolder, plog func(string, ...any)) map[string]restoredCache {
	out := map[string]restoredCache{}
	if len(caches) == 0 || p.gwIP == "" || !p.fresh {
		return out
	}
	folders := cacheFolders(caches, plog)
	var mu sync.Mutex
	forEachCache(folders, plog, func(c cachefolder.Folder) string {
		r, line := a.restoreCache(ctx, name, p, c)
		mu.Lock()
		out[c.Name] = r
		mu.Unlock()
		return line
	})
	var outside []string
	for _, c := range folders {
		if c.Path.Kind != cachefolder.Checkout {
			outside = append(outside, cacheDir(p, c))
		}
	}
	if len(outside) > 0 {
		if _, stderr, code, err := a.host.runInner(ctx, name, "mkdir", append([]string{"-p"}, outside...), nil, nil); err != nil || code != 0 {
			plog("→ caches: could not make their folders (%s); setup runs without them\n", strings.TrimSpace(shell.Tail(string(stderr)+errText(err), 200)))
		}
	}
	return out
}

// restoreCache restores one folder and says how it went.
func (a *Adapter) restoreCache(ctx context.Context, name string, p prep, c cachefolder.Folder) (restoredCache, string) {
	dir := cacheDir(p, c)
	if c.Path.Kind == cachefolder.Checkout {
		// Inside the checkout only where git ignores it: the agent's next
		// `git add -A` would commit it otherwise.
		_, _, code, err := a.host.runInner(ctx, name, "git", []string{"-C", p.src, "check-ignore", "-q", "--", c.Path.Rel}, nil, nil)
		if err != nil || code != 0 {
			return restoredCache{}, "left out: " + c.Path.Rel + " is in the checkout and git does not ignore it (add it to .gitignore)"
		}
	}
	out, stderr, code, err := a.host.runInner(ctx, name, shimIn(p), []string{"cache", "restore",
		"--url", egressgw.CachesURL(p.gwIP) + "/caches/" + c.Name, "--into", dir}, nil, nil)
	why := strings.TrimSpace(strings.TrimPrefix(shell.Tail(string(stderr)+errText(err), 300), "cache: "))
	switch {
	case err != nil:
		return restoredCache{}, "a miss (" + why + ")"
	case code == 0:
		var s cacheSummary
		_ = json.Unmarshal(out, &s)
		return restoredCache{ok: true, version: s.Version, commit: s.Commit},
			fmt.Sprintf("restored %s (%s unpacked, %d files) in %.0fs", humanBytes(s.Bytes), humanBytes(s.Unpacked), s.Files, s.Seconds)
	case code == cacheExitMiss:
		return restoredCache{miss: true}, "a miss (none saved yet)"
	case code == cacheExitNoRoom:
		return restoredCache{}, "a miss (" + why + "): the run's volume is too small for it"
	case code == cacheExitThere:
		return restoredCache{}, "kept (its folder already holds files)"
	}
	return restoredCache{}, "a miss (" + why + ")"
}

// saveCaches saves the workshop's folders once a clean run's setup is done,
// inside its write window. A cache restored from this commit's save is
// left as it is; one that grew past its maximum is reset, so the next clean
// run starts it afresh.
func (a *Adapter) saveCaches(ctx context.Context, name, project string, p prep, caches []envport.CacheFolder, restored map[string]restoredCache, plog func(string, ...any)) {
	if len(caches) == 0 || p.gwIP == "" || a.gw == nil {
		return
	}
	forEachCache(cacheFolders(caches, func(string, ...any) {}), plog, func(c cachefolder.Folder) string {
		r := restored[c.Name]
		base := "none"
		switch {
		case r.ok && r.commit != "" && r.commit == p.commit:
			return "not saved (saved from this commit already)"
		case r.ok:
			base = r.version
		case !r.miss:
			return "" // left out, or restored nothing to save from
		}
		out, stderr, code, err := a.host.runInner(ctx, name, shimIn(p), []string{"cache", "save",
			"--url", egressgw.CachesURL(p.gwIP) + "/caches/" + c.Name, "--from", cacheDir(p, c),
			"--base", base, "--commit", p.commit, "--max", fmt.Sprint(c.MaxBytes)}, nil, nil)
		why := strings.TrimSpace(strings.TrimPrefix(shell.Tail(string(stderr)+errText(err), 300), "cache: "))
		switch {
		case err != nil:
			return "not saved (" + why + ")"
		case code == 0:
			var s cacheSummary
			_ = json.Unmarshal(out, &s)
			return fmt.Sprintf("saved %s (%s unpacked, %d files) in %.0fs", humanBytes(s.Bytes), humanBytes(s.Unpacked), s.Files, s.Seconds)
		case code == cacheExitTooBig:
			if err := a.gw.ClearCache(ctx, project, c.Name); err != nil {
				return "not saved (" + why + "), and it could not be reset: " + err.Error()
			}
			return "reset (" + why + "): the next clean run starts it afresh"
		case code == cacheExitNothing:
			return "not saved (its folder holds no file)"
		case code == cacheExitConflict:
			return "not saved (another run saved it meanwhile)"
		case code == cacheExitRefused:
			return "not saved (" + why + ")"
		}
		return "not saved (" + why + ")"
	})
}

// cacheLinksScript makes each cached path outside the checkout a link onto
// its folder under dir (cachefolder.Dir), for user (H: their home, set before),
// and hands the folders to them. Only a folder that exists is linked: a
// workspace made before the caches, or whose restore made none, keeps its
// paths as they are. What a real folder at the path holds (the image's) is
// moved in, without overwriting what was restored; a file at the path is
// left alone and said so. Missing parents are made as the user's.
func cacheLinksScript(user, dir string, caches []envport.CacheFolder) string {
	var b strings.Builder
	n := 0
	for _, c := range caches {
		p, err := cachefolder.Check(c.Path)
		if err != nil || cachefolder.CheckName(c.Name) != nil || p.Kind == cachefolder.Checkout {
			continue
		}
		if n == 0 {
			fmt.Fprintf(&b, `cache_link() {
  [ -d "$2" ] || return 0
  if [ -L "$1" ]; then ln -sfn "$2" "$1"; chown -h %[1]s "$1"; return 0; fi
  if [ -d "$1" ]; then cp -an "$1"/. "$2"/ && rm -rf "$1"
  elif [ -e "$1" ]; then echo "workspace init: $1 is not a folder: its cache is left out" >&2; return 0
  fi
  top="$1"; while [ ! -e "$(dirname "$top")" ]; do top="$(dirname "$top")"; done
  mkdir -p "$(dirname "$1")"
  [ "$top" = "$1" ] || chown -R -h %[1]s: "$top"
  ln -s "$2" "$1"; chown -h %[1]s: "$1"
}
`, shell.Quote(user))
		}
		n++
		target := shell.Quote(dir + "/" + c.Name)
		if p.Kind == cachefolder.Home {
			fmt.Fprintf(&b, "cache_link \"$H\"/%s %s\n", shell.Quote(p.Rel), target)
		} else {
			fmt.Fprintf(&b, "cache_link %s %s\n", shell.Quote(p.Rel), target)
		}
	}
	if n > 0 && user != "root" {
		// Restored as root: the user's once, a folder already theirs is not
		// walked again (a wake).
		fmt.Fprintf(&b, `u="$(id -u %[1]s)"
for d in %[2]s/*/; do
  [ -d "$d" ] || continue
  [ "$(stat -c %%u "$d")" = "$u" ] || chown -R -h %[1]s: "$d."
done
`, shell.Quote(user), shell.Quote(dir))
	}
	return b.String()
}

// humanBytes writes n bytes for a person.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
