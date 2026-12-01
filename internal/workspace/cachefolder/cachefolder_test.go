package cachefolder

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	ok := map[string]Path{
		"~/.npm":                     {Home, ".npm"},
		"~/.local/share/pnpm/store/": {Home, ".local/share/pnpm/store"},
		"~/go/pkg/mod":               {Home, "go/pkg/mod"},
		"~/repository-cache":         {Home, "repository-cache"},
		"/opt/cypress-cache":         {Absolute, "/opt/cypress-cache"},
		"/usr/local/cargo/registry":  {Absolute, "/usr/local/cargo/registry"},
		"/root/.cargo/registry":      {Absolute, "/root/.cargo/registry"},
		"/home/node/.npm":            {Absolute, "/home/node/.npm"},
		"/homes/x":                   {Absolute, "/homes/x"},
		".pnpm-store":                {Checkout, ".pnpm-store"},
		"./node/.turbo/cache":        {Checkout, "node/.turbo/cache"},
		" .gitignored ":              {Checkout, ".gitignored"},
	}
	for in, want := range ok {
		got, err := Check(in)
		if err != nil || got != want {
			t.Errorf("Check(%q) = %+v %v, want %+v", in, got, err, want)
		}
	}
	refused := map[string]string{
		"":                      "empty",
		"~":                     "whole home",
		"~/":                    "whole home",
		"~bob/.npm":             "own home",
		"~/.claude":             ".claude",
		"~/.claude/projects":    ".claude",
		"~/.claude.json":        ".claude.json",
		"~/.config":             ".config/opencode",
		"~/.local":              ".local/share/opencode",
		"~/.local/share":        ".local/share/opencode",
		"~/.ssh/keys":           ".ssh",
		"~/repo":                "repo",
		"~/repos/infra/.npm":    "repos",
		"~/.":                   "not the whole",
		"~/a/../.claude":        "..",
		"/":                     "top-level",
		"/opt":                  "top-level",
		"/opt/apothecary/tools": "/opt/apothecary",
		"/apothecary/caches/x":  "/apothecary",
		"/tmp/x":                "/tmp",
		"/proc/self":            "/proc",
		"/var/lib/docker/x":     "/var/lib/docker",
		"/var/lib":              "/var/lib/docker",
		"/workspaces/app/.pnpm": "written relative",
		"/opt/../etc/x":         "..",
		"/root/.codex":          "/root/.codex",
		"/root/.config":         "/root/.config/opencode",
		"/home/vscode":          "a whole home",
		"/home/vscode/.ssh/x":   "/home/vscode/.ssh",
		"/home/node/repo":       "/home/node/repo",
		".git":                  ".git",
		".git/lfs":              ".git",
		".":                     "not the whole",
		"../elsewhere":          "..",
	}
	for in, want := range refused {
		if _, err := Check(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Check(%q) = %v, want an error naming %q", in, err, want)
		}
	}
}

func TestPathString(t *testing.T) {
	for in, want := range map[string]string{"~/.npm": "~/.npm", "/opt/x": "/opt/x", ".pnpm-store": ".pnpm-store"} {
		p, _ := Check(in)
		if p.String() != want {
			t.Errorf("%q writes as %q", in, p.String())
		}
	}
	if (Path{}).String() != "" {
		t.Error("an empty path writes as something")
	}
}

func TestCheckName(t *testing.T) {
	for _, n := range []string{"npm", "pnpm-store", "go-build", "a", "0x", strings.Repeat("a", 63)} {
		if err := CheckName(n); err != nil {
			t.Errorf("%q refused: %v", n, err)
		}
	}
	for _, n := range []string{"", "-npm", "Npm", "pnpm_store", "a/b", "a.b", strings.Repeat("a", 64)} {
		if CheckName(n) == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestCheckRows(t *testing.T) {
	got, err := CheckRows([]Row{
		{Name: "pnpm-store", Path: "~/.local/share/pnpm/store", MaxSize: "4GiB"},
		{Name: "turbo", Path: ".turbo/cache"},
		{Name: "go-mod", Path: "~/go/pkg/mod", MaxSize: "500MB"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].MaxBytes != 4<<30 || got[1].MaxBytes != DefaultMaxBytes || got[2].MaxBytes != 500e6 ||
		got[1].Path != (Path{Checkout, ".turbo/cache"}) {
		t.Errorf("rows = %+v", got)
	}
	for _, c := range []struct {
		rows []Row
		want string
	}{
		{[]Row{{Name: "Bad", Path: "~/.npm"}}, "caches[0]: name"},
		{[]Row{{Name: "a", Path: "~/.npm"}, {Name: "a", Path: "~/.yarn"}}, "already used"},
		{[]Row{{Name: "a", Path: "~/.claude"}}, "caches[0] (a)"},
		{[]Row{{Name: "a", Path: "~/.npm", MaxSize: "lots"}}, "max size"},
		{[]Row{{Name: "a", Path: "~/.cache"}, {Name: "b", Path: "~/.cache/go-build"}}, "overlap"},
		{[]Row{{Name: "a", Path: "/opt/c/x"}, {Name: "b", Path: "/opt/c"}}, "overlap"},
		{[]Row{{Name: "a", Path: ".cache"}, {Name: "b", Path: ".cache"}}, "overlap"},
	} {
		if _, err := CheckRows(c.rows); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CheckRows(%+v) = %v, want %q", c.rows, err, c.want)
		}
	}
	// The same folder written in two kinds is not known to clash here.
	if _, err := CheckRows([]Row{{Name: "a", Path: ".cache"}, {Name: "b", Path: "~/.cache"}}); err != nil {
		t.Errorf("a home and a checkout folder clash: %v", err)
	}
}

func TestParseSize(t *testing.T) {
	ok := map[string]int64{
		"":                       DefaultMaxBytes,
		"4GiB":                   4 << 30,
		"4gib":                   4 << 30,
		"4Gi":                    4 << 30,
		"500MB":                  500e6,
		"500 mb":                 500e6,
		"2G":                     2e9,
		"1048576":                1 << 20,
		"1TiB":                   1 << 40,
		"16 KiB0":                -1, // not a size
		"1.5GiB":                 -1,
		"0":                      -1,
		"1KiB":                   -1, // under 1MiB
		"2TiB":                   -1,
		"99999TiB":               -1,
		"9999999999999999999999": -1,
	}
	for in, want := range ok {
		got, err := ParseSize(in)
		if want < 0 {
			if err == nil {
				t.Errorf("ParseSize(%q) = %d, want an error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d %v, want %d", in, got, err, want)
		}
	}
}

func TestHomeClash(t *testing.T) {
	for _, c := range []struct{ abs, home, want string }{
		{"/srv/u/.ssh", "/srv/u", "~/.ssh"},
		{"/srv/u/.config", "/srv/u", "~/.config/opencode"},
		{"/srv/u", "/srv/u", "~"},
		{"/srv", "/srv/u/", "~"},
		{"/srv/u/.npm", "/srv/u", ""},
		{"/srv/uu/.ssh", "/srv/u", ""},
		{"/opt/x", "/", ""},
	} {
		if got := HomeClash(c.abs, c.home); got != c.want {
			t.Errorf("HomeClash(%q, %q) = %q, want %q", c.abs, c.home, got, c.want)
		}
	}
	if r := HomeRefused(); len(r) == 0 || &r[0] == &homeRefused[0] {
		t.Error("HomeRefused must be a copy")
	}
}
