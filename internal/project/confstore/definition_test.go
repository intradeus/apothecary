package confstore

import (
	"strings"
	"testing"
)

func TestValidateDefinition(t *testing.T) {
	doc := "version: 1\non_sandbox_start:\n  as_root: apt-get install -y jq\n"
	for _, c := range []struct {
		w       WorkspaceConfig
		want    string // "" accepted
		storeAs string
	}{
		{WorkspaceConfig{}, "", ""},
		{WorkspaceConfig{Definition: "devcontainer", Custom: "not even yaml: ["}, "", ""},
		{WorkspaceConfig{Definition: "custom", Custom: doc}, "", "custom"},
		{WorkspaceConfig{Definition: "nix"}, `workspace.definition: unknown workspace definition "nix"`, ""},
		{WorkspaceConfig{Definition: "custom"}, "workspace.custom: the document is empty", ""},
		{WorkspaceConfig{Definition: "custom", Custom: "version: 1\non_workspace_create:\n  as_root: x\n"}, "workspace.custom: line 3: on_workspace_create takes as_user only", ""},
	} {
		w := c.w
		err := validateDefinition(&w)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%+v: %v", c.w, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%+v: err = %v, want %q", c.w, err, c.want)
		case c.want == "" && w.Definition != c.storeAs:
			t.Errorf("%+v stored as %q", c.w, w.Definition)
		}
		if c.want == "" && w.Custom != c.w.Custom {
			t.Errorf("the document was not kept as written: %q", w.Custom)
		}
	}
}
