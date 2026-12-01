package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
)

var workshopCaches = []envport.CacheFolder{
	{Name: "npm", Path: "~/.npm", MaxBytes: 1 << 30},
	{Name: "turbo", Path: ".turbo/cache", MaxBytes: 1 << 30},
}

// argAfter is the value that follows flag in args.
func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// A clean run's first provision restores each cached folder before the
// build, makes an empty one for a miss, and once setup is done saves each
// back from the version it restored.
func TestACleanRunRestoresThenSavesTheCaches(t *testing.T) {
	var restores, saves [][]string
	a, r := armedAdapter(t, sameTrees,
		rule{match: "check-ignore -q -- .turbo/cache"},
		rule{match: " cache restore ", fn: func(args []string, _ []byte) *response {
			restores = append(restores, args)
			if strings.HasSuffix(argAfter(args, "--url"), "/caches/npm") {
				return &response{stdout: `{"version":"v1","commit":"c0","bytes":2048,"unpacked":4096,"files":3,"seconds":1}` + "\n"}
			}
			return &response{code: cacheExitMiss, stderr: "cache: no such cache yet\n"}
		}},
		rule{match: " cache save ", fn: func(args []string, _ []byte) *response {
			saves = append(saves, args)
			return &response{stdout: `{"version":"v2","bytes":1024,"unpacked":4096,"files":3,"seconds":2}` + "\n"}
		}})
	a.host.(*testHost).fresh = true
	withGateway(t, a)
	spec := cleanSpec
	spec.Caches = workshopCaches
	if _, err := a.Provision(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	folder, src := a.folderFor("w"), a.srcDir("w")
	if len(restores) != 2 || len(saves) != 2 {
		t.Fatalf("restores %v, saves %v", restores, saves)
	}
	into := map[string]string{}
	for _, args := range restores {
		into[filepath.Base(argAfter(args, "--url"))] = argAfter(args, "--into")
		if args[0] != "cache" || !strings.HasPrefix(argAfter(args, "--url"), "http://10.77.0.2:5003/caches/") {
			t.Errorf("restore = %v", args)
		}
	}
	if into["npm"] != filepath.Join(folder, "caches", "npm") || into["turbo"] != filepath.Join(src, ".turbo", "cache") {
		t.Errorf("restored into %v", into)
	}
	// The miss outside the checkout still gets its folder, for setup to fill.
	if mk := r.lines()[r.index("mkdir -p "+filepath.Join(folder, "caches", "npm"))]; mk == "" {
		t.Error("no folder made for the caches outside the checkout")
	}
	from := map[string][]string{}
	for _, args := range saves {
		from[filepath.Base(argAfter(args, "--url"))] = args
	}
	if got := from["npm"]; argAfter(got, "--base") != "v1" || argAfter(got, "--commit") != "c1" || argAfter(got, "--max") != "1073741824" ||
		argAfter(got, "--from") != filepath.Join(folder, "caches", "npm") {
		t.Errorf("npm save = %v", got)
	}
	if got := from["turbo"]; argAfter(got, "--base") != "none" || argAfter(got, "--from") != filepath.Join(src, ".turbo", "cache") {
		t.Errorf("turbo save = %v", got)
	}
	// The build mounts the caches' folder; the saves come after setup.
	up := r.lines()[r.index("up --workspace-folder")]
	if !strings.Contains(up, "--mount type=bind,source="+filepath.Join(folder, "caches")+",target=/apothecary/caches") {
		t.Errorf("up does not mount the caches:\n%s", up)
	}
	if r.index(" cache restore ") > r.index("up --workspace-folder") || r.index(" cache save ") < r.index("up --workspace-folder") {
		t.Error("restore after the build, or save before it")
	}
	// rootInit links ~/.npm onto its folder; the checkout's needs none.
	init := r.lines()[r.index("cache_link")]
	if !strings.Contains(init, `cache_link "$H"/'.npm' '/apothecary/caches/npm'`) || strings.Contains(init, "turbo") {
		t.Errorf("rootInit's links:\n%s", init)
	}
	log := provisionLog(t, a)
	for _, want := range []string{"→ cache npm: restored 2.0 KiB (4.0 KiB unpacked, 3 files) in 1s", "→ cache turbo: a miss (none saved yet)",
		"→ cache npm: saved 1.0 KiB (4.0 KiB unpacked, 3 files) in 2s", "→ cache turbo: saved"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
}

// A run that is not clean restores and saves nothing back; a run that is
// not on its first provision restores nothing either: its folders are kept.
func TestRestoresAndSavesFollowTheRun(t *testing.T) {
	t.Run("fresh, not clean", func(t *testing.T) {
		a, r := armedAdapter(t, rule{match: "rev-parse HEAD HEAD^{tree}", resp: response{stdout: "c1\nt1\nt2\n"}},
			rule{match: "check-ignore"}, rule{match: " cache restore ", resp: response{code: cacheExitMiss}})
		a.host.(*testHost).fresh = true
		withGateway(t, a)
		spec := cleanSpec
		spec.Caches = workshopCaches
		if _, err := a.Provision(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		if !r.saw(" cache restore ") || r.saw(" cache save ") {
			t.Errorf("calls = %v", r.lines())
		}
	})
	t.Run("kept", func(t *testing.T) {
		a, r := armedAdapter(t, sameTrees)
		withGateway(t, a)
		spec := cleanSpec
		spec.Caches = workshopCaches
		if _, err := a.Provision(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		if r.saw(" cache restore ") || r.saw(" cache save ") {
			t.Errorf("a kept run moved its caches: %v", r.lines())
		}
	})
}

// What each restore and save may answer, as the log says it.
func TestCacheOutcomes(t *testing.T) {
	ctx := context.Background()
	p := prep{src: "/src", shimDir: "/run/shim", cachesDir: "/run/caches", gwIP: "10.0.0.2", commit: "c1", fresh: true}
	npm := envport.CacheFolder{Name: "npm", Path: "~/.npm", MaxBytes: 1 << 20}
	for _, c := range []struct {
		rules []rule
		want  string
	}{
		{[]rule{{match: " cache restore ", resp: response{code: cacheExitNoRoom, stderr: "cache: 9 bytes unpacked would leave less than 25% of the volume free\n"}}},
			"a miss (9 bytes unpacked would leave less than 25% of the volume free): the run's volume is too small for it"},
		{[]rule{{match: " cache restore ", resp: response{code: cacheExitThere}}}, "kept (its folder already holds files)"},
		{[]rule{{match: " cache restore ", resp: response{code: 1, stderr: "cache: boom\n"}}}, "a miss (boom)"},
		{[]rule{{match: " cache restore ", resp: response{code: cacheExitBroken, stdout: `{"version":"v0"}`, stderr: "cache: the archive was refused\n"}}},
			"a miss (the archive was refused): a clean run's save replaces it"},
		{[]rule{{match: " cache restore ", resp: response{code: cacheExitBroken, stderr: "cache: the archive was refused\n"}}}, "a miss (the archive was refused)\n"},
		{[]rule{spawnFail(" cache restore ")}, "a miss ("},
	} {
		r := &ruleRunner{rules: c.rules}
		a := newTestAdapter(t, r)
		var log strings.Builder
		a.restoreCaches(ctx, "w", p, []envport.CacheFolder{npm}, func(f string, args ...any) { fmt.Fprintf(&log, f, args...) })
		if !strings.Contains(log.String(), "→ cache npm: "+c.want) {
			t.Errorf("log = %q, want %q", log.String(), c.want)
		}
	}
	// A folder in the checkout that git does not ignore is left out.
	r := &ruleRunner{rules: []rule{fail("check-ignore", 1, "")}}
	a := newTestAdapter(t, r)
	var log strings.Builder
	a.restoreCaches(ctx, "w", p, []envport.CacheFolder{{Name: "t", Path: "node_modules/.cache", MaxBytes: 1 << 20}},
		func(f string, args ...any) { fmt.Fprintf(&log, f, args...) })
	if !strings.Contains(log.String(), "left out: node_modules/.cache is in the checkout and git does not ignore it") || r.saw(" cache restore ") {
		t.Errorf("an unignored folder: %q %v", log.String(), r.lines())
	}
	// A row that no longer reads is left out, and said so.
	log.Reset()
	a.restoreCaches(ctx, "w", p, []envport.CacheFolder{{Name: "c", Path: "~/.claude"}}, func(f string, args ...any) { fmt.Fprintf(&log, f, args...) })
	if !strings.Contains(log.String(), "→ cache c: left out (") {
		t.Errorf("a refused row: %q", log.String())
	}

	npmFolder := cacheFolders([]envport.CacheFolder{npm}, func(string, ...any) {})[0]
	npmKey := cacheSetupKey(envport.EnvSpec{Project: "P1"}, p, npmFolder)
	restored := map[string]restoredCache{"npm": {ok: true, version: "v1", commit: "c0"}}
	for _, c := range []struct {
		rules   []rule
		r       map[string]restoredCache
		want    string
		cleared bool
	}{
		{nil, map[string]restoredCache{"npm": {ok: true, version: "v1", commit: "c1", key: npmKey}}, "not saved (saved from this commit and setup already)", false},
		// The same commit, another setup (a changed row, definition or image): saved again.
		{[]rule{{match: " cache save ", resp: response{stdout: `{"bytes":1}`}}}, map[string]restoredCache{"npm": {ok: true, version: "v1", commit: "c1", key: "other"}}, "saved", false},
		{[]rule{{match: " cache save ", resp: response{code: cacheExitTooBig, stderr: "cache: /x holds 9 bytes, more than its 1\n"}}}, restored,
			"reset (/x holds 9 bytes, more than its 1): the next clean run starts it afresh", true},
		{[]rule{{match: " cache save ", resp: response{code: cacheExitNothing}}}, restored, "not saved (its folder holds no file)", false},
		{[]rule{{match: " cache save ", resp: response{code: cacheExitConflict}}}, restored, "not saved (another run saved it meanwhile)", false},
		{[]rule{{match: " cache save ", resp: response{code: cacheExitRefused, stderr: "cache: the gateway refused the write: closed\n"}}}, restored,
			"not saved (the gateway refused the write: closed)", false},
		{[]rule{{match: " cache save ", resp: response{code: 1, stderr: "cache: boom\n"}}}, restored, "not saved (boom)", false},
		{[]rule{spawnFail(" cache save ")}, restored, "not saved (", false},
	} {
		r := &ruleRunner{rules: c.rules}
		a := newTestAdapter(t, r)
		g := withGateway(t, a)
		var log strings.Builder
		a.saveCaches(ctx, "w", envport.EnvSpec{Project: "P1"}, p, []envport.CacheFolder{npm}, c.r, func(f string, args ...any) { fmt.Fprintf(&log, f, args...) })
		if !strings.Contains(log.String(), "→ cache npm: "+c.want) {
			t.Errorf("log = %q, want %q", log.String(), c.want)
		}
		if (len(g.clearedCaches) == 1) != c.cleared {
			t.Errorf("cleared = %v, want %v", g.clearedCaches, c.cleared)
		}
	}
	// A broken version is replaced: the save starts from it.
	r = &ruleRunner{rules: []rule{{match: " cache save ", resp: response{stdout: `{"bytes":1}`}}}}
	a = newTestAdapter(t, r)
	withGateway(t, a)
	a.saveCaches(ctx, "w", envport.EnvSpec{Project: "P1"}, p, []envport.CacheFolder{npm}, map[string]restoredCache{"npm": {broken: true, version: "v0"}}, func(string, ...any) {})
	if line := r.lines()[r.index(" cache save ")]; !strings.Contains(line, "--base v0") || !strings.Contains(line, "--key "+npmKey) {
		t.Errorf("the save of a broken version: %s", line)
	}
	// A cache whose restore was skipped is not saved: its base is unknown.
	r = &ruleRunner{}
	a = newTestAdapter(t, r)
	withGateway(t, a)
	a.saveCaches(ctx, "w", envport.EnvSpec{Project: "P1"}, p, []envport.CacheFolder{npm}, map[string]restoredCache{}, func(string, ...any) {})
	if r.saw(" cache save ") {
		t.Error("saved a cache whose restore was skipped")
	}
	// No gateway: nothing either way.
	r = &ruleRunner{}
	a = newTestAdapter(t, r)
	if got := a.restoreCaches(ctx, "w", prep{fresh: true}, []envport.CacheFolder{npm}, func(string, ...any) {}); len(got) != 0 || len(r.lines()) != 0 {
		t.Errorf("restored without a gateway: %v", r.lines())
	}
	a.saveCaches(ctx, "w", envport.EnvSpec{Project: "P1"}, p, []envport.CacheFolder{npm}, restored, func(string, ...any) {})
	if len(r.lines()) != 0 {
		t.Errorf("saved without a gateway: %v", r.lines())
	}
}

// The link script, under a real shell: a restored folder is linked from
// its path, what the image held there moved in without overwriting it,
// missing parents made, a link elsewhere replaced, a file left alone, and
// a cache with no folder (a workspace made before the caches) not linked.
func TestCacheLinksScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	me, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Skip("no id")
	}
	user := strings.TrimSpace(string(me))
	tmp := t.TempDir()
	home, dir := filepath.Join(tmp, "home"), filepath.Join(tmp, "caches")
	for _, d := range []string{filepath.Join(home, ".npm"), filepath.Join(dir, "npm"), filepath.Join(dir, "pnpm"), filepath.Join(dir, "yarn"), filepath.Join(dir, "file")} {
		must(t, os.MkdirAll(d, 0o755))
	}
	must(t, os.WriteFile(filepath.Join(home, ".npm", "from-image"), []byte("image"), 0o644))
	must(t, os.WriteFile(filepath.Join(home, ".npm", "both"), []byte("image"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "npm", "both"), []byte("restored"), 0o644))
	must(t, os.Symlink("/elsewhere", filepath.Join(home, ".yarn")))
	must(t, os.WriteFile(filepath.Join(home, ".a-file"), []byte("x"), 0o644))
	caches := []envport.CacheFolder{
		{Name: "npm", Path: "~/.npm"}, {Name: "pnpm", Path: "~/.local/share/pnpm/store"}, {Name: "yarn", Path: "~/.yarn"},
		{Name: "file", Path: "~/.a-file"}, {Name: "gone", Path: "~/.gone"}, {Name: "turbo", Path: ".turbo"},
	}
	script := "set -e\nH=" + shell.Quote(home) + "\n" + cacheLinksScript(user, dir, caches)
	out, err := exec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for link, want := range map[string]string{".npm": "npm", ".local/share/pnpm/store": "pnpm", ".yarn": "yarn"} {
		if got, err := os.Readlink(filepath.Join(home, link)); err != nil || got != filepath.Join(dir, want) {
			t.Errorf("~/%s -> %q %v", link, got, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "npm", "both")); string(b) != "restored" {
		t.Errorf("the image's file overwrote the restored one: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "npm", "from-image")); string(b) != "image" {
		t.Errorf("the image's file was not moved in: %q", b)
	}
	if info, err := os.Lstat(filepath.Join(home, ".a-file")); err != nil || !info.Mode().IsRegular() || !strings.Contains(string(out), ".a-file is not a folder") {
		t.Errorf("a file at the path: %v %v %s", info, err, out)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gone")); !os.IsNotExist(err) {
		t.Error("a cache with no folder was linked")
	}
	// Run again (a wake): nothing changes.
	if out, err := exec.Command("bash", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("again: %v: %s", err, out)
	}
	if got, _ := os.Readlink(filepath.Join(home, ".npm")); got != filepath.Join(dir, "npm") {
		t.Errorf("after a second run ~/.npm -> %q", got)
	}
	// Absolute paths are linked as written; a list with no folder outside
	// the checkout writes nothing.
	if s := cacheLinksScript("node", "/apothecary/caches", []envport.CacheFolder{{Name: "cy", Path: "/opt/cypress"}}); !strings.Contains(s, "else cache_link '/opt/cypress' '/apothecary/caches/cy'; fi") ||
		!strings.Contains(s, `chown -R -h 'node': "$d."`) {
		t.Errorf("absolute:\n%s", s)
	}
	if s := cacheLinksScript("root", "/apothecary/caches", []envport.CacheFolder{{Name: "cy", Path: "/opt/cypress"}}); strings.Contains(s, "stat -c") {
		t.Errorf("root's folders are walked:\n%s", s)
	}
	if s := cacheLinksScript("node", "/apothecary/caches", []envport.CacheFolder{{Name: "t", Path: ".turbo"}, {Name: "x", Path: "~/.claude"}}); s != "" {
		t.Errorf("no link to make, yet:\n%s", s)
	}
}

// An absolute path is checked in the sandbox against the remote user's own
// home, wherever it is: the home, what holds it, and its refused folders
// are left out, as ~/... rows are when the workshop is saved.
func TestCacheHomeClash(t *testing.T) {
	for p, want := range map[string]bool{
		"/srv/u":                  true,
		"/srv":                    true,
		"/srv/u/.ssh":             true,
		"/srv/u/.ssh/keys":        true,
		"/srv/u/.config":          true, // holds ~/.config/opencode
		"/srv/u/.config/opencode": true,
		"/srv/u/repo":             true,
		"/srv/u/.npm":             false,
		"/srv/u/.config/pnpm":     false,
		"/srv/uu/.ssh":            false,
		"/opt/cypress":            false,
	} {
		script := "H=/srv/u\n" + cacheHomeClashFunc() + "cache_home_clash " + shell.Quote(p)
		err := exec.Command("bash", "-c", script).Run()
		if got := err == nil; got != want {
			t.Errorf("cache_home_clash %s = %v, want %v (%v)", p, got, want, err)
		}
	}
	s := cacheLinksScript("node", "/apothecary/caches", []envport.CacheFolder{{Name: "cy", Path: "/opt/cypress"}})
	if !strings.Contains(s, "if cache_home_clash '/opt/cypress'; then") {
		t.Errorf("an absolute path is linked unchecked:\n%s", s)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 5 << 30: "5.0 GiB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

// A run whose flow says `cache: false` uses no cache at all: nothing
// restored or saved, no write window, a build that reads no build cache.
func TestAFlowWithoutCachesUsesNone(t *testing.T) {
	a, r := armedAdapter(t, sameTrees, rule{match: "check-ignore"})
	a.host.(*testHost).fresh = true
	g := withGateway(t, a)
	spec := cleanSpec
	spec.Caches, spec.CachesOff = workshopCaches, true
	if _, err := a.Provision(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	up := r.lines()[r.index("up --workspace-folder")]
	if strings.Contains(up, "--cache-from") || strings.Contains(up, "--cache-to") || r.saw(" cache restore ") ||
		r.saw(" cache save ") || r.saw("cache_link") || r.saw("push ") {
		t.Errorf("a run without caches used them:\n%v", r.lines())
	}
	if len(g.writes) != 0 {
		t.Errorf("write windows = %v", g.writes)
	}
	if log := provisionLog(t, a); !strings.Contains(log, "→ caches: off for this run (its flow says cache: false)") {
		t.Errorf("the log does not say so:\n%s", log)
	}
}

// The setup key moves with what a cache's contents come from, besides the
// commit.
func TestCacheSetupKey(t *testing.T) {
	c := cacheFolders([]envport.CacheFolder{{Name: "npm", Path: "~/.npm", MaxBytes: 1 << 20}}, func(string, ...any) {})[0]
	spec, p := envport.EnvSpec{Definition: "custom", Custom: envport.CustomWorkspace{OnWorkspaceCreate: "npm ci"}}, prep{sandboxImage: "img:1"}
	base := cacheSetupKey(spec, p, c)
	if len(base) != 24 || cacheSetupKey(spec, p, c) != base {
		t.Fatalf("key %q is not stable", base)
	}
	moved := map[string]string{}
	s2 := spec
	s2.Custom.OnWorkspaceCreate = "pnpm i"
	moved["the setup script"] = cacheSetupKey(s2, p, c)
	moved["the image"] = cacheSetupKey(spec, prep{sandboxImage: "img:2"}, c)
	c2 := c
	c2.MaxBytes = 1 << 10
	moved["the maximum"] = cacheSetupKey(spec, p, c2)
	c3 := c
	c3.Path.Rel = ".cache/npm"
	moved["the path"] = cacheSetupKey(spec, p, c3)
	for what, k := range moved {
		if k == base {
			t.Errorf("changing %s kept the key", what)
		}
	}
}
