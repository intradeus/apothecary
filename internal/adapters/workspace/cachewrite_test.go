package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/ports/envport"
)

// Only a run whose first provision cloned the default branch's tree is
// clean; every other answer says why not.
func TestCleanCheckout(t *testing.T) {
	ctx := context.Background()
	spec := envport.EnvSpec{DefaultBranch: "main"}
	cases := []struct {
		name           string
		rules          []rule
		spec           envport.EnvSpec
		rebuild, fresh bool
		clean          bool
		why            string
	}{
		{"the default branch's tree", []rule{sameTrees}, spec, false, true, true, ""},
		{"a rebuild", []rule{sameTrees}, spec, true, true, false, "a rebuild keeps the run's checkout"},
		{"a kept checkout", []rule{sameTrees}, spec, false, false, false, "its checkout was kept from an earlier provision"},
		{"no default branch", []rule{sameTrees}, envport.EnvSpec{}, false, true, false, "no default branch is named"},
		{"another tree", []rule{{match: "rev-parse HEAD HEAD^{tree}", resp: response{stdout: "c1\nt1\nt2\n"}}}, spec, false, true, false,
			"its tree is not origin/main's"},
		{"a short answer", []rule{{match: "rev-parse HEAD HEAD^{tree}", resp: response{stdout: "c1\nt1\n"}}}, spec, false, true, false,
			"its tree is not origin/main's"},
		{"no such branch", []rule{fail("rev-parse HEAD HEAD^{tree}", 128, "fatal: ambiguous argument")}, spec, false, true, false,
			"its tree could not be compared with origin/main's: fatal: ambiguous argument"},
		{"git does not start", []rule{spawnFail("rev-parse HEAD HEAD^{tree}")}, spec, false, true, false,
			"its tree could not be compared with origin/main's"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &ruleRunner{rules: c.rules}
			a := newTestAdapter(t, r)
			clean, why, commit := a.cleanCheckout(ctx, "w", "/src", c.spec, c.rebuild, c.fresh)
			if clean != c.clean || !strings.HasPrefix(why, c.why) {
				t.Errorf("clean = %v (%q), want %v (%q)", clean, why, c.clean, c.why)
			}
			if (commit == "c1") != c.clean {
				t.Errorf("commit = %q for a run clean = %v", commit, c.clean)
			}
			// Nothing is compared once a run is ruled out on what is known.
			if (c.rebuild || !c.fresh || c.spec.DefaultBranch == "") && r.saw("rev-parse") {
				t.Error("compared trees for a run already ruled out")
			}
		})
	}
}

// provisionLog is the run's provisioning log.
func provisionLog(t *testing.T, a *Adapter) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(a.folderFor("w"), "exec.log"))
	return string(b)
}

var cleanSpec = envport.EnvSpec{Name: "w", RepoURL: "https://git.test/r.git", Project: "P1", DefaultBranch: "main"}

// A run that is not clean imports the build cache and exports nothing: no
// --cache-to, no push, no write window. The log says why.
func TestARunThatIsNotCleanOnlyReadsTheBuildCache(t *testing.T) {
	a, r := armedAdapter(t, rule{match: "--format {{.Config.Image}}", resp: response{stdout: "img:built\n"}}, sameTrees)
	g := withGateway(t, a) // fresh is false: the checkout was kept
	if _, err := a.Provision(context.Background(), cleanSpec); err != nil {
		t.Fatal(err)
	}
	up := r.lines()[r.index("up --workspace-folder")]
	if !strings.Contains(up, "--cache-from type=registry,ref="+egressgw.BuildCacheImageRef("10.77.0.2", "P1")) {
		t.Errorf("the run does not read the cache:\n%s", up)
	}
	if strings.Contains(up, "--cache-to") || r.saw("push ") || r.saw("rev-parse") {
		t.Errorf("a run that is not clean exported, pushed or compared:\n%v", r.lines())
	}
	if len(g.writes) != 0 {
		t.Errorf("write windows = %v, want none", g.writes)
	}
	if log := provisionLog(t, a); !strings.Contains(log, "caches: this run reads the project's caches and saves none (its checkout was kept from an earlier provision)") {
		t.Errorf("the log does not say why:\n%s", log)
	}
}

// A clean run whose window the gateway will not open saves nothing either:
// the gateway would refuse its push.
func TestACleanRunWithoutItsWindowSavesNothing(t *testing.T) {
	a, r := armedAdapter(t, rule{match: "--format {{.Config.Image}}", resp: response{stdout: "img:built\n"}}, sameTrees)
	a.host.(*testHost).fresh = true
	g := withGateway(t, a)
	g.writeErr = true
	if _, err := a.Provision(context.Background(), cleanSpec); err != nil {
		t.Fatal(err)
	}
	if up := r.lines()[r.index("up --workspace-folder")]; strings.Contains(up, "--cache-to") || r.saw("push ") {
		t.Errorf("exported or pushed without a window:\n%v", r.lines())
	}
	if log := provisionLog(t, a); !strings.Contains(log, "the gateway did not open its write window") {
		t.Errorf("the log does not say why:\n%s", log)
	}
}

// A window that will not close fails the provision: left open, it would let
// the agent push until its deadline.
func TestAWriteWindowThatWillNotCloseFailsTheProvision(t *testing.T) {
	tries, backoff := closeWriteTries, closeWriteBackoff
	closeWriteTries, closeWriteBackoff = 2, 0
	t.Cleanup(func() { closeWriteTries, closeWriteBackoff = tries, backoff })
	a, _ := armedAdapter(t, rule{match: "--format {{.Config.Image}}", resp: response{stdout: "img:built\n"}}, sameTrees)
	a.host.(*testHost).fresh = true
	g := withGateway(t, a)
	g.closeWriteErr = true
	_, err := a.Provision(context.Background(), cleanSpec)
	if err == nil || !strings.Contains(err.Error(), "the build cache's write window would not close") {
		t.Fatalf("err = %v", err)
	}
	if log := provisionLog(t, a); !strings.Contains(log, "=== provisioning failed after ") {
		t.Errorf("the log does not end on the failure:\n%s", log)
	}
	// A provision that failed anyway keeps its own error.
	a2, _ := armedAdapter(t, sameTrees, fail("up --workspace-folder", 1, "build broke"))
	a2.host.(*testHost).fresh = true
	g2 := withGateway(t, a2)
	g2.closeWriteErr = true
	if _, err := a2.Provision(context.Background(), cleanSpec); err == nil || !strings.Contains(err.Error(), "build broke") {
		t.Errorf("err = %v, want the build's", err)
	}
}

// Closing gives up when its context ends between tries.
func TestCloseCacheWriteStopsWithItsContext(t *testing.T) {
	tries, backoff := closeWriteTries, closeWriteBackoff
	closeWriteTries, closeWriteBackoff = 5, 0
	t.Cleanup(func() { closeWriteTries, closeWriteBackoff = tries, backoff })
	a, _ := armedAdapter(t)
	g := withGateway(t, a)
	g.closeWriteErr = true
	if err := a.closeCacheWrite(context.Background(), "P1", "w"); err == nil {
		t.Error("a stuck window closed")
	}
}

// The build's output passes through untouched while its cached steps are
// counted, a mark split across writes included, none counted twice.
func TestCachedStepsCountsWhatTheCacheSaved(t *testing.T) {
	var out strings.Builder
	c := &cachedSteps{w: &out}
	for _, chunk := range []string{"#5 CACH", "ED\n#6 CACHED\n#7 DONE", " 0.1s\n#8 CACHED", "\n"} {
		if n, err := c.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("write %q: %d %v", chunk, n, err)
		}
	}
	if c.n != 3 || out.String() != "#5 CACHED\n#6 CACHED\n#7 DONE 0.1s\n#8 CACHED\n" {
		t.Errorf("counted %d, passed on %q", c.n, out.String())
	}
	nowhere := &cachedSteps{}
	if n, err := nowhere.Write([]byte("#1 CACHED\n")); err != nil || n != 10 || nowhere.n != 1 {
		t.Errorf("with no writer: %d %v, counted %d", n, err, nowhere.n)
	}
}

func TestUIDImage(t *testing.T) {
	for image, want := range map[string]bool{
		"vsc-repo-816fc349-uid":             true,
		"vsc-repo-816fc349-uid:latest":      true,
		"localhost:5001/x/vsc-repo-abc-uid": true,
		"repo_devcontainer-app":             false,
		"vsc-repo2-2346661144":              false,
		"10.90.0.1:5001/p/devcontainer:uid": false,
		"debian:bookworm-slim":              false,
	} {
		if got := uidImage(image); got != want {
			t.Errorf("uidImage(%q) = %v, want %v", image, got, want)
		}
	}
}
