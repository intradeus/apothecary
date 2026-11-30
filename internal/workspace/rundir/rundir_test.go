package rundir

import "testing"

func TestPhysicalAndLogical(t *testing.T) {
	if got := Physical("artifacts/plan.md"); got != "/apothecary/run/artifacts/plan.md" {
		t.Fatalf("Physical = %q", got)
	}
	if got := Physical("./artifacts/plan.md"); got != "/apothecary/run/artifacts/plan.md" {
		t.Fatalf("Physical(./) = %q", got)
	}
	for in, want := range map[string]string{
		"/apothecary/run/artifacts/plan.md":         "artifacts/plan.md",
		"/apothecary/run/artifacts/shots/../a.png":  "artifacts/a.png",
		"/apothecary/run//inbox/ticket/x.png":       "inbox/ticket/x.png",
		"/apothecary/run/journal/review#5.md":       "journal/review#5.md",
		"/apothecary/run/artifacts/plan.md/":        "artifacts/plan.md",
		"/apothecary/run/./artifacts/./plan.md":     "artifacts/plan.md",
		"/apothecary/run/artifacts/../inbox/ask/a":  "inbox/ask/a",
		"/apothecary/run/artifacts/x/../../briefs/": "briefs",
	} {
		got, ok := Logical(in)
		if !ok || got != want {
			t.Errorf("Logical(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"/apothecary/run", "/apothecary/run/", "/apothecary/run/../run.env",
		"/apothecary/run/artifacts/../../run.env", "/apothecary/runner/x", "artifacts/plan.md",
		"/etc/passwd", "",
	} {
		if got, ok := Logical(in); ok {
			t.Errorf("Logical(%q) = %q, want refused", in, got)
		}
	}
}

func TestIsRunRef(t *testing.T) {
	for in, want := range map[string]bool{
		"artifacts/plan.md":   true,
		"./artifacts/plan.md": true,
		"artifacts":           true,
		"inbox/ticket/a.png":  true,
		"journal/run.md":      false,
		"briefs/qa.md":        false,
		"docs/design.md":      false,
		"artifactsx/a":        false,
		"src/artifacts/a":     false,
	} {
		if got := IsRunRef(in); got != want {
			t.Errorf("IsRunRef(%q) = %v, want %v", in, got, want)
		}
	}
}
