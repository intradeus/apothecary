package fake

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/notifyport"
	"apothecary/internal/ports/repoport"
)

func TestEnvLifecycleAndFiles(t *testing.T) {
	ctx := context.Background()
	p := NewEnvProvisioner()

	id, err := p.Provision(ctx, envport.EnvSpec{RunID: "r1", RepoURL: "u", Branch: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := p.Status(ctx, id); st != envport.EnvRunning {
		t.Errorf("status = %s", st)
	}

	if err := p.WriteFile(ctx, id, "/apothecary/run/artifacts/plan.md", []byte("plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := p.ReadFile(ctx, id, "/apothecary/run/artifacts/plan.md")
	if err != nil || string(data) != "plan" {
		t.Errorf("read = %q, %v", data, err)
	}
	if _, err := p.ReadFile(ctx, id, "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file err = %v, want fs.ErrNotExist", err)
	}

	res, err := p.Exec(ctx, id, envport.Command{Script: "make test"})
	if err != nil || res.ExitCode != 0 {
		t.Errorf("exec = %+v, %v", res, err)
	}
	if len(p.ExecCalls) != 1 || p.ExecCalls[0].Cmd.Script != "make test" {
		t.Errorf("exec calls = %+v", p.ExecCalls)
	}

	if err := p.Destroy(ctx, id); err != nil {
		t.Fatal(err)
	}
	if st, _ := p.Status(ctx, id); st != envport.EnvAbsent {
		t.Errorf("status after destroy = %s", st)
	}
}

// A run file named by a relative path is refused, so a caller that forgot
// the run directory fails its test; a folder the repository declares is
// the checkout's own. The engine's guarded remove deletes like a bare one.
func TestRunFilesAreNeverRelative(t *testing.T) {
	ctx := context.Background()
	p := NewEnvProvisioner()
	id, _ := p.Provision(ctx, envport.EnvSpec{})
	for _, path := range []string{"artifacts/plan.md", "./artifacts/plan.md", "inbox/ticket/a.png", ".apothecary/journal/run.md", ".apothecary/attachments/a", ".apothecary/manual/qa.md"} {
		if err := p.WriteFile(ctx, id, path, nil, 0o644); err == nil {
			t.Errorf("write %s was let through", path)
		}
		if _, err := p.ReadFile(ctx, id, path); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("read %s = %v, want a refusal", path, err)
		}
		if _, err := p.ListFiles(ctx, id, path); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("list %s = %v, want a refusal", path, err)
		}
	}
	for _, path := range []string{".apothecary/config.yaml", "docs/artifacts/a.md", "artifactsx/a"} {
		if err := p.WriteFile(ctx, id, path, nil, 0o644); err != nil {
			t.Errorf("write %s: %v", path, err)
		}
	}
	if _, err := p.Exec(ctx, id, envport.Command{Script: "rm -rf -- .apothecary/journal"}); err == nil {
		t.Error("a script naming an old folder was let through")
	}
	p.RepoDirs = []string{"artifacts"}
	if err := p.WriteFile(ctx, id, "artifacts/fixture.json", []byte("{}"), 0o644); err != nil {
		t.Errorf("a declared repository folder: %v", err)
	}

	for _, f := range []string{"/apothecary/run/artifacts/a.md", "/apothecary/run/artifacts/it's.md", "/apothecary/run/artifacts/shots/1.png", "/apothecary/run/artifacts/keep.md"} {
		if err := p.WriteFile(ctx, id, f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := "__root=$(cd /apothecary/run 2>/dev/null && pwd -P) || exit 0\nfor __p in '/apothecary/run/artifacts/a.md' '/apothecary/run/artifacts/it'\\''s.md'; do\n  rm -f -- \"$__p\"\ndone\n"
	if _, err := p.Exec(ctx, id, envport.Command{Script: script}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, id, envport.Command{Script: "for __p in '/apothecary/run/artifacts/shots'; do\n  rm -rf -- \"$__p\" && mkdir -p -- \"$__p\"\ndone\n"}); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]bool{"/apothecary/run/artifacts/a.md": false, "/apothecary/run/artifacts/it's.md": false,
		"/apothecary/run/artifacts/shots/1.png": false, "/apothecary/run/artifacts/keep.md": true} {
		if _, err := p.ReadFile(ctx, id, f); (err == nil) != want {
			t.Errorf("%s there = %v, want %v", f, err == nil, want)
		}
	}
}

func TestProvisionErrsScriptRetries(t *testing.T) {
	p := NewEnvProvisioner()
	p.ProvisionErrs = []error{errors.New("transient")}
	if _, err := p.Provision(context.Background(), envport.EnvSpec{}); err == nil {
		t.Fatal("first provision should fail")
	}
	if _, err := p.Provision(context.Background(), envport.EnvSpec{}); err != nil {
		t.Fatalf("second provision should succeed: %v", err)
	}
}

func TestAgentRunnerScripting(t *testing.T) {
	ctx := context.Background()
	r := &AgentRunner{}

	res, err := r.Run(ctx, "env-1", agentport.AgentSpec{Agent: "planner"}, agentport.AgentInput{Prompt: "p"})
	if err != nil || res.Session == "" || res.TurnsUsed != 1 {
		t.Errorf("default run = %+v, %v", res, err)
	}

	r.RunFunc = func(_ context.Context, call RunCall) (agentport.AgentResult, error) {
		return agentport.AgentResult{
			Output:    "reviewed",
			TurnsUsed: 5,
			Usage:     agentport.Usage{CostUSD: 0.25},
		}, nil
	}
	res, _ = r.Run(ctx, "env-1", agentport.AgentSpec{Agent: "reviewer"}, agentport.AgentInput{})
	if res.Output != "reviewed" || res.TurnsUsed != 5 || res.Session == "" {
		t.Errorf("scripted run = %+v", res)
	}

	res, err = r.Resume(ctx, "env-1", res.Session, agentport.AgentInput{Prompt: "answer"})
	if err != nil || res.Session == "" {
		t.Errorf("resume = %+v, %v", res, err)
	}
	if len(r.RunCalls) != 2 || len(r.ResumeCalls) != 1 {
		t.Errorf("calls: %d runs, %d resumes", len(r.RunCalls), len(r.ResumeCalls))
	}
}

func TestRepoHost(t *testing.T) {
	ctx := context.Background()
	f := &RepoHost{}

	if err := f.CheckAccess(ctx, repoport.RepoRef{}); err != nil {
		t.Fatal(err)
	}
	ok, _ := f.FileExists(ctx, repoport.RepoRef{}, "AGENTS.md")
	if !ok {
		t.Error("files exist by default")
	}
	f.MissingFiles = map[string]bool{".apothecary/agents/": true}
	ok, _ = f.FileExists(ctx, repoport.RepoRef{}, ".apothecary/agents/")
	if ok {
		t.Error("missing file reported present")
	}

	ref, err := f.CreateDraftMR(ctx, repoport.RepoRef{}, "apothecary/x", "", "Title", "body")
	if err != nil || ref.IID != 1 || ref.URL == "" {
		t.Fatalf("create MR = %+v, %v", ref, err)
	}
	if st, _ := f.MRStatus(ctx, ref); st.State != repoport.MROpen {
		t.Errorf("state = %s", st.State)
	}
	f.SetMRState(ref.IID, repoport.MRMerged)
	if st, _ := f.MRStatus(ctx, ref); st.State != repoport.MRMerged {
		t.Errorf("state after merge = %s", st.State)
	}
}

func TestChannelNeverFailsSilently(t *testing.T) {
	c := &Channel{}
	if err := c.Send(context.Background(), notifyport.Notification{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if got := c.Sent(); len(got) != 1 || got[0].Title != "t" {
		t.Errorf("sent = %+v", got)
	}
	c.Err = errors.New("matrix down")
	if err := c.Send(context.Background(), notifyport.Notification{}); err == nil {
		t.Error("scripted error not returned")
	}
}
