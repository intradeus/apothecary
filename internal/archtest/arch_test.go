// Package archtest enforces the backend's import graph: the rules below say
// which packages may depend on which, so a shortcut import (an extracted
// service reaching back into the engine, an adapter imported from the domain)
// is caught at the commit that adds it rather than in review.
//
// Only imports inside the module are constrained. The standard library and
// third-party modules are allowed everywhere; test files are not checked.
package archtest

import (
	"errors"
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const module = "apothecary"

// rule constrains the packages whose path starts with pkg (a path relative to
// the module root; a trailing "/" means "strictly below"). Each list holds
// path prefixes in the same form.
type rule struct {
	pkg string
	// mayImport, when non-nil, is the complete allow-list of in-module imports.
	mayImport []string
	// denyImport lists in-module imports the package must never have.
	denyImport []string
	// importedOnlyBy, when non-nil, lists the only packages allowed to import it.
	importedOnlyBy []string
}

// outerLayers are the packages a domain-level package never reaches for: the
// driving adapter, the stores, the composition of adapters, the adapters.
var outerLayers = []string{
	"internal/engine",
	"internal/httpapi",
	"internal/project/confstore",
	"internal/project/kinds",
	"internal/adapters/",
}

var rules = []rule{
	{pkg: "internal/ports", mayImport: []string{}},
	// The capability ports: envport is the root every other builds on.
	{pkg: "internal/ports/envport", mayImport: []string{}},
	{pkg: "internal/ports/agentport", mayImport: []string{"internal/ports/envport"}},
	{pkg: "internal/ports/egressport", mayImport: []string{"internal/ports/envport"}},
	{pkg: "internal/ports/repoport", mayImport: []string{}},
	{pkg: "internal/ports/trackerport", mayImport: []string{"internal/ports/repoport"}},
	{pkg: "internal/ports/browserport", mayImport: []string{}},
	{pkg: "internal/ports/notifyport", mayImport: []string{}},
	{pkg: "internal/adapters/", importedOnlyBy: []string{"internal/project/kinds", "internal/adapters/", "cmd/"}},
	{pkg: "internal/adapters/pgstore", importedOnlyBy: []string{"cmd/"}},
	{pkg: "internal/engine", importedOnlyBy: []string{"cmd/", "internal/httpapi"}},
	{pkg: "internal/project/integrations", importedOnlyBy: []string{"cmd/"}},
	{pkg: "internal/run/runinput", mayImport: []string{"internal/skills"}},
	// The authorizer is policies over facts: it knows the accounts it
	// decides for and nothing of the stores, which feed it through Facts.
	{pkg: "internal/account/authz", mayImport: []string{"internal/account/auth"}},
	{pkg: "internal/run/event", denyImport: outerLayers},
	// The naming standard stands alone: anything may read a reference.
	{pkg: "internal/run/ref", mayImport: []string{}},
	{pkg: "internal/run", denyImport: outerLayers},
	// Run analytics stands alone: the query compiler and its catalog know
	// only SQL over the fact tables, never the domain that writes them.
	{pkg: "internal/analytics", mayImport: []string{}},
	// The assistant is a conversation over ports: the pod (assistantport),
	// the harness and the workshops through interfaces of its own.
	{pkg: "internal/assistant", denyImport: outerLayers},
	{pkg: "internal/ports/assistantport", mayImport: []string{}},
	// Notices are a domain of their own: they reach channels only through the port.
	{pkg: "internal/notices", mayImport: []string{"internal/ports/notifyport"}},
	// The language stands alone, but for the run directory's folder names:
	// a flow output is always a run file (D3 of the run-directory plan).
	{pkg: "internal/flow", mayImport: []string{"internal/flow/", "internal/workspace/rundir"}},
	{pkg: "internal/flow/", mayImport: []string{"internal/flow", "internal/flow/", "internal/workspace/rundir"}},
	// Building blocks with no domain knowledge.
	{pkg: "internal/platform/", mayImport: []string{"internal/platform/"}},
	// The terminal client speaks to the engine over its API and nothing
	// else: it imports nothing of the engine, nothing of the engine imports
	// it, and its binary is only its wiring.
	{pkg: "internal/client/", mayImport: []string{"internal/client/", "internal/platform/"},
		importedOnlyBy: []string{"internal/client/", "cmd/apothecary"}},
	{pkg: "cmd/apothecary", mayImport: []string{"internal/client/"}},
	{pkg: "internal/workspace/wsname", mayImport: []string{"internal/run"}},
	// The run directory's path and its two spellings, logical and physical:
	// a leaf anything may read.
	{pkg: "internal/workspace/rundir", mayImport: []string{}},
	// A workshop's cached folders (`name:path` rows) and their guards: a
	// leaf the store, the resolver and the workspace adapter read.
	{pkg: "internal/workspace/cachefolder", mayImport: []string{}},
	// The git steps a checkout is set up with, shared by the provisioners
	// (before the devcontainer build) and bootstrap (inside the workspace).
	{pkg: "internal/workspace/checkout", mayImport: []string{"internal/platform/shell"}},
	// A workshop's custom workspace document: read by the store when it is
	// saved and by the resolver; it knows the port's type and nothing else.
	{pkg: "internal/workspace/customdef", mayImport: []string{"internal/ports/envport"}},
	{pkg: "internal/workspace/bootstrap", mayImport: []string{
		"internal/flow/agentspec", "internal/run/event", "internal/ports/", "internal/platform/shell", "internal/skills",
		"internal/workspace/checkout", "internal/workspace/rundir",
	}},
	{pkg: "internal/engine/modelcheck", mayImport: []string{"internal/flow", "internal/ports/", "internal/project/resolution"}},
	{pkg: "internal/engine/redact", mayImport: []string{"internal/project/resolution"}},
	{pkg: "internal/engine/mrs", mayImport: []string{"internal/run/event", "internal/ports/", "internal/project/resolution", "internal/run"}},
	{pkg: "internal/workspace/resources", mayImport: []string{"internal/ports/", "internal/project/resolution", "internal/run", "internal/workspace/wsname", "internal/platform/logs"}},
	{pkg: "internal/workspace/envstate", mayImport: []string{"internal/ports/", "internal/project/resolution", "internal/run", "internal/platform/logs"}},
	{pkg: "internal/workspace/wsinfo", mayImport: []string{
		"internal/workspace/envstate", "internal/run/event", "internal/ports/", "internal/project/resolution", "internal/run",
		"internal/platform/shell", "internal/workspace/sidecar", "internal/workspace/wsname",
	}},
	{pkg: "internal/workspace/envcheck", mayImport: []string{
		"internal/flow/agentspec", "internal/workspace/bootstrap", "internal/flow", "internal/engine/modelcheck",
		"internal/ports/", "internal/project/resolution", "internal/platform/shell", "internal/workspace/wsname",
		"internal/workspace/rundir",
	}},
	{pkg: "internal/engine/egress", mayImport: []string{"internal/ports/", "internal/project/resolution", "internal/run", "internal/workspace/wsname"}},
	{pkg: "internal/engine/ask", mayImport: []string{
		"internal/flow/agentspec", "internal/flow", "internal/engine/modelcheck", "internal/ports/",
		"internal/engine/redact", "internal/project/resolution", "internal/run", "internal/run/event", "internal/platform/logs",
		"internal/workspace/rundir",
	}},
	{pkg: "internal/engine/authsink", mayImport: []string{"internal/ports/", "internal/engine/redact", "internal/project/resolution", "internal/run", "internal/platform/logs"}},
	{pkg: "internal/workspace/runports", mayImport: []string{"internal/run/event", "internal/workspace/portrelay", "internal/ports/", "internal/project/resolution", "internal/run", "internal/platform/logs"}},
	{pkg: "internal/engine/browsermcp", mayImport: []string{"internal/ports/", "internal/project/resolution", "internal/run"}},
	{pkg: "internal/workspace/services", mayImport: []string{
		"internal/run/event", "internal/ports/", "internal/project/resolution", "internal/run",
		"internal/platform/shell", "internal/workspace/sidecar", "internal/workspace/wsinfo", "internal/platform/logs",
	}},
	{pkg: "internal/run/runcore", mayImport: []string{
		"internal/flow/actionspec", "internal/flow/agentspec", "internal/run/event", "internal/flow",
		"internal/flow/reviewfile", "internal/run", "internal/run/ref", "internal/flow/signalspec", "internal/ports/",
	}},
	// Work items: the contract every kind meets, the kinds, and the one
	// list that registers them. The contract names no kind; a kind knows
	// only the contract and what it reads (its port, the run's view).
	{pkg: "internal/workitem", mayImport: []string{
		"internal/project/resolution", "internal/run", "internal/run/event", "internal/run/runinput",
	}},
	{pkg: "internal/workitem/ticket", mayImport: []string{
		"internal/workitem", "internal/ports/trackerport", "internal/run", "internal/run/runinput",
		"internal/workspace/checkout", "internal/workspace/wsname",
	}},
	{pkg: "internal/workitem/mergerequest", mayImport: []string{
		"internal/workitem", "internal/ports/repoport", "internal/run", "internal/run/event", "internal/run/runinput",
		"internal/workspace/checkout",
	}},
	{pkg: "internal/workitem/items", mayImport: []string{"internal/workitem", "internal/workitem/"}},
	{pkg: "internal/project/resolution", mayImport: []string{
		"internal/flow/actionspec", "internal/flow/agentspec", "internal/run/event", "internal/flow",
		"internal/run", "internal/flow/signalspec", "internal/ports/",
	}},
	{pkg: "internal/project/branchname", mayImport: []string{"internal/workspace/checkout"}},
}

// matches reports whether path is the package prefix names: "a/b" matches
// a/b only, "a/b/" matches every package strictly below a/b.
func matches(path, prefix string) bool {
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix
}

func matchesAny(path string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return matches(path, p) })
}

// packages maps every package under internal/ and cmd/ (module-relative
// path) to its in-module, non-test imports (module-relative too).
func packages(t *testing.T) map[string][]string {
	t.Helper()
	root := moduleRoot(t)
	out := map[string][]string{}
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(dir string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				return nil
			}
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			pkg, err := build.Default.ImportDir(dir, 0)
			if _, ok := errors.AsType[*build.NoGoError](err); ok {
				return nil
			}
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, dir)
			if err != nil {
				return err
			}
			var imports []string
			for _, imp := range pkg.Imports {
				if after, ok := strings.CutPrefix(imp, module+"/"); ok {
					imports = append(imports, after)
				}
			}
			out[filepath.ToSlash(rel)] = imports
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's directory")
		}
		dir = parent
	}
}

func TestImportGraph(t *testing.T) {
	pkgs := packages(t)
	for _, r := range rules {
		found := false
		for path, imports := range pkgs {
			if !matches(path, r.pkg) {
				continue
			}
			found = true
			for _, imp := range imports {
				if r.mayImport != nil && !matchesAny(imp, r.mayImport) {
					t.Errorf("%s imports %s; it may import only %v", path, imp, r.mayImport)
				}
				if matchesAny(imp, r.denyImport) {
					t.Errorf("%s imports %s, which it must never import", path, imp)
				}
			}
		}
		if !found {
			t.Errorf("rule for %s matches no package; fix or remove the rule", r.pkg)
		}
		if r.importedOnlyBy == nil {
			continue
		}
		for path, imports := range pkgs {
			if matches(path, r.pkg) || matchesAny(path, r.importedOnlyBy) {
				continue
			}
			for _, imp := range imports {
				if matches(imp, r.pkg) {
					t.Errorf("%s imports %s; only %v may", path, imp, r.importedOnlyBy)
				}
			}
		}
	}
}

// TestRunCoreReadsNoClock: the interpreter's core is a pure function of the
// run's events — a time it needs comes from an event or a parameter, so
// replay and the live loop see the same one.
func TestRunCoreReadsNoClock(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "internal", "run", "runcore")
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"time.Now(", "time.Since(", "time.Until("} {
			if strings.Contains(string(src), call) {
				t.Errorf("%s calls %s; runcore takes its times from events or parameters", filepath.Base(f), call)
			}
		}
	}
}
