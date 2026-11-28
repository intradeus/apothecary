package customdef

import (
	"strings"
	"testing"

	"apothecary/internal/ports/envport"
)

const full = `version: 1

# Comments are fine.
on_sandbox_start:
  as_root: |
    apt-get update
    apt-get install -y jq

on_workspace_create:
  as_user: |
    npm ci
`

func TestParse(t *testing.T) {
	got, err := Parse(full)
	if err != nil {
		t.Fatal(err)
	}
	want := envport.CustomWorkspace{OnSandboxStart: "apt-get update\napt-get install -y jq\n", OnWorkspaceCreate: "npm ci\n"}
	if got != want {
		t.Errorf("got %+v", got)
	}
	// Either moment may be left out, or left empty.
	for _, doc := range []string{"version: 1\n", "version: 1\non_sandbox_start:\n", "version: 1\non_workspace_create:\n  as_user:\n",
		"version: 1\non_sandbox_start: {as_root: 'apk add jq'}\n"} {
		if _, err := Parse(doc); err != nil {
			t.Errorf("%q: %v", doc, err)
		}
	}
}

// Every refusal names what is wrong and where.
func TestParseRefusals(t *testing.T) {
	for _, c := range []struct{ doc, want string }{
		{"", "the document is empty"},
		{"  \n", "the document is empty"},
		{"# only a comment\n", "the document is empty"},
		{"version: [1\n", "not YAML"},
		{"version: 1\n---\nversion: 1\n", "line 2: one document only"},
		{"- version: 1\n", "line 1: the document is a set of keys"},
		{"on_sandbox_start:\n  as_root: x\n", "line 1: version is missing"},
		{"version: 2\n", "line 1: version: 2 is not one this engine reads"},
		{"version: one\n", "version: one is not one"},
		{"version: 1\nversion: 1\n", "line 2: version is given twice"},
		{"version: 1\nsetup: x\n", `line 2: unknown key "setup" (the keys are version, on_sandbox_start, on_workspace_create)`},
		{"version: 1\non_sandbox_start: apt-get install jq\n", "line 2: on_sandbox_start holds as_root: its script"},
		{"version: 1\non_sandbox_start:\n  as_user: x\n", "line 3: on_sandbox_start takes as_root only: a script as the user runs when the workspace is made: on_workspace_create.as_user"},
		{"version: 1\non_workspace_create:\n  as_root: x\n", "line 3: on_workspace_create takes as_user only: root runs only at the sandbox's start"},
		{"version: 1\non_workspace_create:\n  as_user: x\n  as_user: y\n", "line 4: on_workspace_create.as_user is given twice"},
		{"version: 1\non_workspace_create:\n  shell: zsh\n", `line 3: unknown key "shell" under on_workspace_create (it takes as_user)`},
		{"version: 1\non_sandbox_start:\n  as_root: [a, b]\n", "line 3: on_sandbox_start.as_root is a script"},
		{"version: 1\non_sandbox_start:\n  as_root: 42\n", "line 3: on_sandbox_start.as_root is a script"},
		{"version: 1\non_sandbox_start:\n  as_root: " + strings.Repeat("x", MaxScript+1) + "\n", "at most 65536"},
	} {
		if _, err := Parse(c.doc); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%.60q: err = %v, want %q", c.doc, err, c.want)
		}
	}
}
