// Package cachefolder reads a workshop's cached folders: rows `name:path`,
// like a named Docker volume, each with a maximum size. The name keys the
// cache on the project's gateway; the path is where the folder appears in
// the workspace, in one of three forms:
//
//	~/.npm             in the remote user's home, resolved once the user is known
//	/opt/cypress-cache that absolute path
//	.pnpm-store        inside the primary checkout (git must ignore it)
//
// The guards here run when the workshop is saved and again in the sandbox:
// no folder of Apothecary's own (the run directory, the checkouts, the
// shim), none of a harness's (its login, its transcripts), none a whole
// system tree. A leaf: the store, the resolver and the workspace adapter
// read it.
package cachefolder

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Dir is where restored folders live in every workspace: a folder on the
// run's volume, mounted (devcontainer) or linked (custom) here, one
// sub-folder per cache name. A path outside the checkout is a link onto
// Dir/<name>.
const Dir = "/apothecary/caches"

// DefaultMaxBytes is a cache's maximum size when the row names none.
const DefaultMaxBytes int64 = 4 << 30

// Kind says where a path lives.
type Kind int

const (
	// Home is a path under the remote user's home (~/...).
	Home Kind = iota + 1
	// Absolute is an absolute path.
	Absolute
	// Checkout is a path inside the primary checkout.
	Checkout
)

// Path is a checked path: its kind and its cleaned form (for Home and
// Checkout, relative: ".npm", ".pnpm-store"; for Absolute, "/opt/x").
type Path struct {
	Kind Kind
	Rel  string
}

// String writes the path as a row does.
func (p Path) String() string {
	switch p.Kind {
	case Home:
		return "~/" + p.Rel
	case Checkout:
		return p.Rel
	}
	return p.Rel
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// CheckName refuses a name that is not a slug: what keys the cache on the
// gateway and names its folder.
func CheckName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("name %q must be lowercase letters, digits and -, starting with a letter or digit, at most 63 long", name)
	}
	return nil
}

// homeRefused are home folders a cache never holds: a harness's home (its
// login, its session transcripts, which carry ticket text), the links onto
// the checkouts, and the user's own secrets. A path inside one, or holding
// one, is refused.
var homeRefused = []string{
	"repo", "repos",
	".claude", ".claude.json", ".codex", ".omp", ".agents",
	".config/opencode", ".local/share/opencode",
	".ssh", ".gnupg", ".netrc", ".git-credentials", ".docker",
}

// HomeRefused is homeRefused, for the sandbox's own check of an absolute
// path against the remote user's home.
func HomeRefused() []string { return append([]string(nil), homeRefused...) }

// absoluteRefused are trees a cache never holds: Apothecary's own, the
// kernel's, the inner docker daemon's, the devcontainers' checkouts (a path
// in the checkout is written relative).
var absoluteRefused = []string{
	"/apothecary", "/opt/apothecary", "/tmp", "/proc", "/sys", "/dev", "/run",
	"/var/lib/docker", "/var/run", "/workspaces",
}

// checkoutRefused are checkout folders a cache never holds.
var checkoutRefused = []string{".git"}

// Check reads one path as a row writes it.
func Check(p string) (Path, error) {
	p = strings.TrimSpace(p)
	switch {
	case p == "":
		return Path{}, errors.New("the path is empty")
	case p == "~" || p == "~/":
		return Path{}, errors.New("~ is the whole home: name a folder in it")
	case strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "~/"):
		return Path{}, fmt.Errorf("%q: only the workspace user's own home (~/) is known", p)
	case strings.HasPrefix(p, "~/"):
		rel, err := relative(strings.TrimPrefix(p, "~/"))
		if err != nil {
			return Path{}, fmt.Errorf("%q: %w", p, err)
		}
		if r := clash(rel, homeRefused); r != "" {
			return Path{}, fmt.Errorf("%q: ~/%s is Apothecary's or holds secrets, never a cache", p, r)
		}
		return Path{Kind: Home, Rel: rel}, nil
	case strings.HasPrefix(p, "/"):
		if hasDotDot(p) {
			return Path{}, fmt.Errorf("%q: no .. in a path", p)
		}
		c := path.Clean(p)
		if strings.Count(c, "/") < 2 {
			return Path{}, fmt.Errorf("%q: a whole top-level folder is never a cache: name a folder in it", p)
		}
		if r := clash(c, absoluteRefused); r != "" {
			return Path{}, fmt.Errorf("%q: %s is never a cache%s", p, r, workspacesHint(r))
		}
		if home, ok := aHome(c); ok {
			switch r := HomeClash(c, home); r {
			case "":
			case "~":
				return Path{}, fmt.Errorf("%q: a whole home is never a cache: name a folder in it", p)
			default:
				return Path{}, fmt.Errorf("%q: %s%s is Apothecary's or holds secrets, never a cache", p, home, strings.TrimPrefix(r, "~"))
			}
		}
		return Path{Kind: Absolute, Rel: c}, nil
	default:
		rel, err := relative(p)
		if err != nil {
			return Path{}, fmt.Errorf("%q: %w", p, err)
		}
		if r := clash(rel, checkoutRefused); r != "" {
			return Path{}, fmt.Errorf("%q: the checkout's %s is never a cache", p, r)
		}
		return Path{Kind: Checkout, Rel: rel}, nil
	}
}

// aHome is the usual home (/root, /home/<user>) an absolute path is in:
// the remote user is not known when the workshop is saved, and
// /home/node/.ssh is as much ~/.ssh as the row that says so. The sandbox
// checks a path against the remote user's own home again, wherever it is
// (the workspace adapter's cache_home_clash).
func aHome(c string) (string, bool) {
	parts := strings.SplitN(strings.TrimPrefix(c, "/"), "/", 3)
	switch {
	case parts[0] == "root":
		return "/root", true
	case parts[0] == "home" && len(parts) >= 2:
		return "/home/" + parts[1], true
	}
	return "", false
}

// HomeClash returns what an absolute path abs clashes with in the home
// home: the home itself, a path holding it, or one of the home folders a
// cache never holds (written ~/x); "" when none.
func HomeClash(abs, home string) string {
	home = path.Clean(home)
	if home == "/" || home == "." {
		return ""
	}
	if within(abs, home) && abs != home {
		if r := clash(strings.TrimPrefix(abs, home+"/"), homeRefused); r != "" {
			return "~/" + r
		}
		return ""
	}
	if within(home, abs) {
		return "~"
	}
	return ""
}

func workspacesHint(r string) string {
	if r == "/workspaces" {
		return " (a folder in the checkout is written relative to it: .pnpm-store)"
	}
	return ""
}

// relative cleans a relative path, refusing .. and the folder itself.
func relative(p string) (string, error) {
	if hasDotDot(p) {
		return "", errors.New("no .. in a path")
	}
	c := path.Clean(p)
	if c == "." || c == "" {
		return "", errors.New("name a folder, not the whole of it")
	}
	return c, nil
}

func hasDotDot(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// clash returns the first refused path that p is, is inside, or holds.
func clash(p string, refused []string) string {
	for _, r := range refused {
		if within(p, r) || within(r, p) {
			return r
		}
	}
	return ""
}

// within reports whether p is base or inside it.
func within(p, base string) bool {
	return p == base || strings.HasPrefix(p, strings.TrimSuffix(base, "/")+"/")
}

// Row is one cached folder as a workshop stores it.
type Row struct {
	Name, Path, MaxSize string
}

// Folder is one checked row.
type Folder struct {
	Name     string
	Path     Path
	MaxBytes int64
}

// CheckRows checks a workshop's whole list: each row, names unique, and no
// path the same as or inside another of its kind.
func CheckRows(rows []Row) ([]Folder, error) {
	out := make([]Folder, 0, len(rows))
	names := map[string]bool{}
	for i, r := range rows {
		if err := CheckName(r.Name); err != nil {
			return nil, fmt.Errorf("caches[%d]: %w", i, err)
		}
		if names[r.Name] {
			return nil, fmt.Errorf("caches[%d]: the name %q is already used", i, r.Name)
		}
		names[r.Name] = true
		p, err := Check(r.Path)
		if err != nil {
			return nil, fmt.Errorf("caches[%d] (%s): %w", i, r.Name, err)
		}
		max, err := ParseSize(r.MaxSize)
		if err != nil {
			return nil, fmt.Errorf("caches[%d] (%s): max size: %w", i, r.Name, err)
		}
		for _, o := range out {
			if o.Path.Kind == p.Kind && (within(p.Rel, o.Path.Rel) || within(o.Path.Rel, p.Rel)) {
				return nil, fmt.Errorf("caches[%d] (%s): %s and %s (%s) overlap: one folder, one cache", i, r.Name, p, o.Path, o.Name)
			}
		}
		out = append(out, Folder{Name: r.Name, Path: p, MaxBytes: max})
	}
	return out, nil
}

// Size bounds: a cache smaller than MinBytes is not worth an archive, one
// larger than MaxBytes would not fit any sandbox's volume.
const (
	MinBytes int64 = 1 << 20
	MaxBytes int64 = 1 << 40
)

var sizeRe = regexp.MustCompile(`^(\d+)\s*([kmgt]i?)?b?$`)

// ParseSize reads a size: plain bytes, or a number with K, M, G or T
// (powers of 1000) or KiB, MiB, GiB or TiB (powers of 1024), case and a
// trailing B optional. "" is DefaultMaxBytes.
func ParseSize(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return DefaultMaxBytes, nil
	}
	m := sizeRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%q is not a size (4GiB, 500MB, 2G)", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a size: %w", s, err)
	}
	unit := map[string]int64{"": 1, "k": 1e3, "m": 1e6, "g": 1e9, "t": 1e12,
		"ki": 1 << 10, "mi": 1 << 20, "gi": 1 << 30, "ti": 1 << 40}[m[2]]
	if n > MaxBytes/unit {
		return 0, fmt.Errorf("%q is more than 1TiB", s)
	}
	n *= unit
	if n < MinBytes {
		return 0, fmt.Errorf("%q is less than 1MiB", s)
	}
	if n > MaxBytes {
		return 0, fmt.Errorf("%q is more than 1TiB", s)
	}
	return n, nil
}
