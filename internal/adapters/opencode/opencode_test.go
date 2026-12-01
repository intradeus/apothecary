package opencode

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
)

// opencode's ACP session modes are its agents: a stage runs as its agent.
func TestProfileSelectsTheAgentAsMode(t *testing.T) {
	p := Profile()
	if !strings.HasPrefix(p.Command, "opencode acp") || p.Mode(agentport.AgentSpec{Agent: "planner"}) != "planner" || p.Preamble != nil {
		t.Errorf("profile = %+v", p)
	}
}

func envWith(t *testing.T, files map[string]string) (*fake.EnvProvisioner, envport.EnvID) {
	t.Helper()
	envp := fake.NewEnvProvisioner()
	id, err := envp.Provision(context.Background(), envport.EnvSpec{RunID: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	for p, c := range files {
		if err := envp.WriteFile(context.Background(), id, p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return envp, id
}

// opencode reads its config and auth from $HOME. A repo-authored devcontainer
// runs the REPO's user (root, vscode, node…) — writing to a hardcoded
// /home/apothecary there left
// opencode with no provider and no agents ("agent planner not found",
// "Model not found"). Config must follow the workspace's real $HOME.
func TestConfigFollowsWorkspaceHome(t *testing.T) {
	envp, id := envWith(t, nil)
	envp.ExecFunc = func(_ *fake.Env, cmd envport.Command) (envport.ExecResult, error) {
		if strings.Contains(cmd.Script, "$HOME") {
			return envport.ExecResult{Output: "/root\n"}, nil
		}
		return envport.ExecResult{}, nil
	}
	a := New(envp, Config{})
	ctx := context.Background()
	if err := a.PrepareEnv(ctx, id, []*agentspec.Spec{{Name: "planner", Prompt: "Plan.\n"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.SeedAuthJSON(ctx, id, []byte(`{"openrouter":{"type":"api"}}`)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"/root/.config/opencode/agent/planner.md",
		"/root/.config/opencode/opencode.json",
		"/root/.local/share/opencode/auth.json",
	} {
		if _, err := envp.ReadFile(ctx, id, p); err != nil {
			t.Errorf("not written to the workspace's real home: %s (%v)", p, err)
		}
	}
}

func TestPrepareEnvGeneratesConfigs(t *testing.T) {
	envp, id := envWith(t, nil)
	// Specs arrive from the project's agent library (DESIGN3 §1), not the
	// repo — no exec involved.
	specs := []*agentspec.Spec{
		{Name: "builder", Description: "builds", ReadOnly: false, AllowBash: true, Prompt: "Build it.\n"},
		{Name: "planner", Description: "plans", ReadOnly: true, AllowBash: false, Prompt: "Plan carefully.\n",
			Outputs:     []agentspec.OutputDecl{{Name: "plan", Type: "file"}, {Name: "shots", Type: "files"}},
			OutputPaths: []string{"artifacts/plan.md", "artifacts/shots/"}},
	}
	a := New(envp, Config{})
	if err := a.PrepareEnv(context.Background(), id, specs); err != nil {
		t.Fatal(err)
	}
	// Auth material arrives via SeedAuthJSON (DESIGN2 §4: the opencode kind
	// composes it; the adapter just writes).
	if err := a.SeedAuthJSON(context.Background(), id, []byte(`{"openrouter":{"type":"api"}}`)); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	planner, err := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/agent/planner.md")
	if err != nil {
		t.Fatal(err)
	}
	// A read-only agent edits nothing but its outputs: opencode's one file
	// permission (edit, write and patch alike), denied, then allowed per
	// output path — a files output's whole directory. The last match wins.
	for _, want := range []string{"mode: primary", "bash: false", "Plan carefully.", "# ASKING THE HUMAN", "listed as ask_human_ask_human",
		"permission:\n  edit:\n    \"*\": deny\n    \"*../apothecary/run/artifacts/plan.md\": allow\n    \"*../apothecary/run/artifacts/shots/*\": allow\n---\n"} {
		if !strings.Contains(string(planner), want) {
			t.Errorf("planner.md missing %q:\n%s", want, planner)
		}
	}
	// Never per tool: in opencode, `write: true` re-allows every edit.
	front, _, _ := strings.Cut(strings.TrimPrefix(string(planner), "---\n"), "---\n")
	// The shim's server stays on: a read-only agent asks the human and reads
	// the run journal (ask_human_journal_read) like any other.
	for _, never := range []string{"edit: false", "patch:", "write:", "ask_human"} {
		if strings.Contains(front, never) {
			t.Errorf("planner.md has %q:\n%s", never, front)
		}
	}
	// A read-only agent with nothing to write (the Ask pane's) edits
	// nothing.
	if err := a.PrepareEnv(context.Background(), id, []*agentspec.Spec{{Name: "ask", ReadOnly: true, Prompt: "Answer.\n"}}); err != nil {
		t.Fatal(err)
	}
	askMD, _ := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/agent/ask.md")
	for _, want := range []string{"permission:\n  edit: deny\n", "bash: false"} {
		if !strings.Contains(string(askMD), want) {
			t.Errorf("ask.md missing %q:\n%s", want, askMD)
		}
	}
	// It answers, it does not ask: its definition denies ask_human and its
	// prompt is not told how to call it.
	if strings.Contains(string(askMD), "ASKING THE HUMAN") {
		t.Errorf("ask.md must not carry the ask_human rules:\n%s", askMD)
	}
	builder, _ := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/agent/builder.md")
	if strings.Contains(string(builder), "permission:") || !strings.Contains(string(builder), "bash: true") {
		t.Errorf("builder.md tool perms wrong:\n%s", builder)
	}

	cfgData, err := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/opencode.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCP map[string]struct {
			Type    string   `json:"type"`
			Command []string `json:"command"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatal(err)
	}
	mcp, ok := cfg.MCP["ask_human"]
	if !ok || mcp.Type != "local" ||
		!slices.Equal(mcp.Command, []string{"/opt/apothecary/shim", "ask-human"}) {
		t.Errorf("ask_human MCP registration = %+v", cfg.MCP)
	}

	auth, err := envp.ReadFile(ctx, id, "/home/apothecary/.local/share/opencode/auth.json")
	if err != nil || !strings.Contains(string(auth), "openrouter") {
		t.Errorf("auth.json = %q, %v", auth, err)
	}
}

func TestPrepareEnvZeroSpecsStillWritesConfig(t *testing.T) {
	// Zero agents is legal at the adapter level (preflight guards flows
	// that need them) — the ask_human MCP registration must exist anyway.
	envp, id := envWith(t, nil)
	a := New(envp, Config{})
	if err := a.PrepareEnv(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := envp.ReadFile(context.Background(), id, "/home/apothecary/.config/opencode/opencode.json")
	if err != nil || !strings.Contains(string(cfg), "ask_human") {
		t.Errorf("opencode.json missing ask_human MCP: %v\n%s", err, cfg)
	}
}

// A flow's MCP servers ride each stage's session, but opencode keeps them for
// the whole process: an agent that does not list a server has its tools
// turned off by prefix, so the browser one agent opened is not every agent's.
func TestAgentsTurnOffTheMCPServersTheyDoNotList(t *testing.T) {
	envp, id := envWith(t, nil)
	specs := []*agentspec.Spec{
		{Name: "shooter", Prompt: "Shoot.\n", MCP: []string{"browser"}},
		{Name: "designer", Prompt: "Design.\n", MCP: []string{"figma", "browser"}},
		{Name: "builder", Prompt: "Build.\n"},
	}
	ctx := context.Background()
	if err := New(envp, Config{}).PrepareEnv(ctx, id, specs); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		md, err := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/agent/"+name+".md")
		if err != nil {
			t.Fatal(err)
		}
		front, _, _ := strings.Cut(strings.TrimPrefix(string(md), "---\n"), "---\n")
		return front
	}
	for _, c := range []struct {
		agent    string
		off, not []string
	}{
		{"shooter", []string{`"figma_*": false`}, []string{`"browser_*"`}},
		{"designer", nil, []string{`"figma_*"`, `"browser_*"`}},
		{"builder", []string{`"browser_*": false`, `"figma_*": false`}, nil},
	} {
		front := read(c.agent)
		for _, w := range c.off {
			if !strings.Contains(front, "  "+w+"\n") {
				t.Errorf("%s does not turn off %s:\n%s", c.agent, w, front)
			}
		}
		for _, w := range c.not {
			if strings.Contains(front, w) {
				t.Errorf("%s turns off %s, which it lists:\n%s", c.agent, w, front)
			}
		}
	}
}

// Skills land in opencode's global skills directory under its config dir.
func TestInstallSkillsTargetsConfigSkillsDir(t *testing.T) {
	envp := fake.NewEnvProvisioner()
	id, _ := envp.Provision(context.Background(), envport.EnvSpec{RunID: "r"})
	a := New(envp, Config{})
	if err := a.InstallSkills(context.Background(), id, []string{"pdf"}); err != nil {
		t.Fatal(err)
	}
	calls := envp.Execs()
	last := calls[len(calls)-1].Cmd.Script
	if !strings.Contains(last, "cp -R '/apothecary/skills/pdf' '/home/apothecary/.config/opencode/skills/pdf'") {
		t.Errorf("script = %q", last)
	}
}

// A custom endpoint is a config provider on the bundled openai-compatible
// SDK, listing the models it serves; its key stays in auth.json.
func TestOpencodeJSONDeclaresCustomProviders(t *testing.T) {
	envp, id := envWith(t, nil)
	ctx := context.Background()
	if err := New(envp, Config{}).PrepareEnv(ctx, id, nil,
		CustomProvider{ID: "custom-gpu", Name: "GPU box", BaseURL: "http://10.0.0.5:11434/v1", Models: []string{"acme-mini", "acme-large:32b"}}); err != nil {
		t.Fatal(err)
	}
	raw, err := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/opencode.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Provider map[string]struct {
			NPM     string                       `json:"npm"`
			Name    string                       `json:"name"`
			Options map[string]string            `json:"options"`
			Models  map[string]map[string]string `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	p := doc.Provider["custom-gpu"]
	if p.NPM != "@ai-sdk/openai-compatible" || p.Name != "GPU box" || p.Options["baseURL"] != "http://10.0.0.5:11434/v1" ||
		len(p.Models) != 2 || p.Models["acme-large:32b"]["name"] != "acme-large:32b" || strings.Contains(string(raw), "apiKey") {
		t.Errorf("opencode.json = %s", raw)
	}

	// None: no provider section at all.
	if err := New(envp, Config{}).PrepareEnv(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	if raw, _ := envp.ReadFile(ctx, id, "/home/apothecary/.config/opencode/opencode.json"); strings.Contains(string(raw), `"provider"`) {
		t.Errorf("opencode.json with none = %s", raw)
	}
}
