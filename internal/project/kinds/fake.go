package kinds

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/flow/reviewfile"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
)

// Fake kinds back `serve -dev` and tests: the whole config plane works against
// them with no provisioner/harness/repository host. The fake harness honors §3.2
// output contracts by parsing the prompt's OUTPUT CONTRACT section (moved here
// from the v1 devAdapters in cmd/apothecaryd).

// RegisterFakes registers one "fake" kind per port.
func RegisterFakes(r *Registry) {
	r.RegisterRepoHost(FakeRepoHost{})
	r.RegisterProvisioner(FakeProvisioner{})
	r.RegisterHarness(FakeHarness{})
	r.RegisterTicketSource(FakeTicketSource{})
}

// --- RepoHost ---------------------------------------------------------------

type FakeRepoHost struct{}

func (FakeRepoHost) Descriptor() Descriptor {
	return Descriptor{Port: "repository", Kind: "fake", Label: "Fake repositories (dev)"}
}

type fakeAccount struct{}

func (fakeAccount) Test(context.Context) error { return nil }
func (fakeAccount) ListRepos(context.Context) ([]RepoInfo, error) {
	return []RepoInfo{{Name: "dev/fake-repo", URL: "https://git.local/dev/fake-repo.git", Locator: "1", DefaultBranch: "main"}}, nil
}
func (fakeAccount) ListBranches(context.Context, string) ([]BranchInfo, error) {
	return []BranchInfo{{Name: "main", Default: true}, {Name: "develop"}}, nil
}
func (fakeAccount) GitCredential() (string, string) { return "", "" }
func (fakeAccount) GitIdentity() (string, string)   { return "", "" }
func (fakeAccount) EgressDomains() []string         { return nil }

func (FakeRepoHost) Account(Config) (RepoAccount, error) { return fakeAccount{}, nil }

// fakeRepoHosts keeps one fake repository host per repository locator for the
// life of the process, so what a run opens on it is still there when the next
// resolution asks — the way a real repository host would remember it.
var fakeRepoHosts sync.Map // locator -> *fake.RepoHost

func (FakeRepoHost) RepoHost(_ Config, repo repoport.RepoRef) (repoport.RepoHost, error) {
	return FakeRepoHostOf(repo.Locator), nil
}

// devRepoLocator is the locator of the one repository fakeAccount lists.
const devRepoLocator = "1"

// FakeRepoHostOf is the fake repository host of a repository locator (tests
// script merge requests on it). The dev repository's host starts with a few
// merge requests from other people (devMRs); Reset forgets them.
func FakeRepoHostOf(locator string) *fake.RepoHost {
	if f, ok := fakeRepoHosts.Load(locator); ok {
		return f.(*fake.RepoHost)
	}
	h := &fake.RepoHost{}
	if locator == devRepoLocator {
		h.MRs = devMRs()
	}
	f, _ := fakeRepoHosts.LoadOrStore(locator, h)
	return f.(*fake.RepoHost)
}

// devMRs are the dev repository's seeded merge requests, iids 1–5 (a run's
// own merge request is numbered after them): assigned to the integration
// (whoami, "apothecary") or not, draft or not, approved or not, labelled —
// so a view like "to review: assigned to me, not draft, not approved" picks
// a proper subset (!1 and !5).
func devMRs() []*fake.MR {
	const me = "apothecary"
	mr := func(iid int, author, title, branch string) *fake.MR {
		return &fake.MR{Ref: repoport.MRRef{IID: iid, URL: fmt.Sprintf("https://gitlab.local/mr/%d", iid)},
			Author: author, Title: title, Branch: branch, Target: "main", State: repoport.MROpen, HeadSHA: fmt.Sprintf("dev%d", iid)}
	}
	m1 := mr(1, "alice", "Add a Spanish greeting", "feature/es")
	m1.Assignees, m1.Reviewers, m1.Labels = []string{me}, []string{me}, []string{"greeter", "i18n"}
	m2 := mr(2, "bob", "WIP: greeter benchmarks", "feature/bench")
	m2.Assignees, m2.Draft, m2.Labels = []string{me}, true, []string{"perf"}
	m3 := mr(3, "carol", "Fix the README typo", "fix/readme")
	m3.Assignees, m3.ApprovedBy, m3.Labels = []string{me}, []string{"dave"}, []string{"docs"}
	m4 := mr(4, "dave", "Bump the CI image", "chore/ci")
	m4.Assignees, m4.Reviewers, m4.Labels = []string{"carol"}, []string{me}, []string{"ci"}
	m5 := mr(5, "erin", "Trim names before greeting", "fix/trim")
	m5.Assignees, m5.Labels = []string{me, "erin"}, []string{"greeter", "bug"}
	return []*fake.MR{m1, m2, m3, m4, m5}
}

// --- provisioner ------------------------------------------------------------

type FakeProvisioner struct{}

func (FakeProvisioner) Descriptor() Descriptor {
	return Descriptor{Port: "provisioner", Kind: "fake", Label: "Fake workspaces (dev)"}
}

type fakeProvisioner struct{ *fake.EnvProvisioner }

func (fakeProvisioner) Test(context.Context) error { return nil }
func (fakeProvisioner) Close()                     {}

func (FakeProvisioner) New(Config, ProvisionerDeps) (Provisioner, error) {
	return fakeProvisioner{fake.NewEnvProvisioner()}, nil
}

// SampleResources gives a dev workspace numbers to graph: synthetic, steady
// per workspace, drifting with time (envport.ResourceSampler).
func (fakeProvisioner) SampleResources(_ context.Context, env envport.EnvID) (envport.ResourceSample, error) {
	return syntheticSample(env, time.Now()), nil
}

// fakeCPUs / fakeMemLimit are the dev workspace's host: 4 cores, 8 GiB.
const (
	fakeCPUs     = 4
	fakeMemLimit = 8 << 30
)

// syntheticSample is a plausible reading of env at now: each workspace has
// its own load (seeded by its id) that swings slowly, never past the host's
// cores or memory. Net counters only grow.
func syntheticSample(env envport.EnvID, now time.Time) envport.ResourceSample {
	h := fnv.New32a()
	_, _ = h.Write([]byte(env))
	seed := float64(h.Sum32()%1000) / 1000 // 0 ≤ seed < 1, steady per workspace
	t := float64(now.UnixMilli()) / 1000
	swing := func(period, phase float64) float64 { // 0..1
		return (math.Sin(2*math.Pi*(t/period+phase)) + 1) / 2
	}
	cpu := fakeCPUs * 100 * (0.05 + 0.6*seed*swing(47, seed) + 0.3*swing(13, 2*seed))
	mem := fakeMemLimit * (0.1 + 0.5*seed + 0.3*swing(90, seed))
	secs := now.Unix() % 86400
	return envport.ResourceSample{
		CPUPerc: math.Min(cpu, fakeCPUs*100), CPUs: fakeCPUs,
		MemUsed: int64(math.Min(mem, fakeMemLimit-1)), MemLimit: fakeMemLimit,
		NetRx: secs * int64(2048+4096*seed), NetTx: secs * int64(512+1024*seed),
		PIDs: 20 + int(120*seed*swing(31, seed)),
	}
}

// --- ticket source ----------------------------------------------------------

type FakeTicketSource struct{}

func (FakeTicketSource) Descriptor() Descriptor {
	return Descriptor{Port: "ticketsource", Kind: "fake", Label: "Fake tracker (dev)"}
}

// devTrackerUser is who the dev fake tracker is: its "assigned to me".
const devTrackerUser = "Dev User"

// New serves a small fixed corpus so a workshop's live list (search → open,
// attachments included — the status and type ids match the status list
// below and fake.DefaultTypes) and a flow's tracker actions are exercisable
// in -dev with no Jira. The tickets spread over two projects (ABC, OPS),
// assignees (devTrackerUser, someone else, nobody), statuses (TODO among
// them), types and labels, so a saved view like "my TODO in ABC" picks a
// proper subset.
func (FakeTicketSource) New(Config) (trackerport.TicketSource, error) {
	updated := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	return &fake.TicketSource{
		User: devTrackerUser,
		Tickets: []trackerport.SourceTicket{
			{
				RemoteID: "1001", Key: "DEV-1", Title: "Add a Farewell function",
				Body:   "The greeter only says hello.\n\n- [ ] add `Farewell(name string) string`\n- [ ] cover it in the tests",
				URL:    "https://tracker.local/browse/DEV-1",
				Status: "To Do", StatusID: "1", Type: "Story", TypeID: "10", Assignee: devTrackerUser,
				Labels:  []string{"greeter"},
				Updated: updated(2 * time.Hour),
				Attachments: []trackerport.SourceAttachment{
					{ID: "att-1", Filename: "spec.md", Mime: "text/markdown", Size: 42, URL: "https://tracker.local/att/1"},
				},
			},
			{
				RemoteID: "1002", Key: "DEV-2", Title: "Flaky test in the router suite",
				Body:   "`TestRoutes/redirect` fails about one run in five on CI.",
				URL:    "https://tracker.local/browse/DEV-2",
				Status: "In Progress", StatusID: "2", Type: "Bug", TypeID: "11", Assignee: devTrackerUser,
				Labels:  []string{"ci", "flaky"},
				Updated: updated(30 * time.Minute),
			},
			{
				RemoteID: "1003", Key: "ABC-1", Title: "Greet in French",
				Body:   "Add `GreetFR(name)` returning \"Bonjour, <name>!\".",
				URL:    "https://tracker.local/browse/ABC-1",
				Status: "TODO", StatusID: "5", Type: "Story", TypeID: "10", Assignee: devTrackerUser,
				Labels:  []string{"greeter", "i18n"},
				Updated: updated(3 * time.Hour),
			},
			{
				RemoteID: "1004", Key: "ABC-2", Title: "Trim the name before greeting",
				Body:   "`Greet(\"  Ann \")` keeps the spaces.",
				URL:    "https://tracker.local/browse/ABC-2",
				Status: "TODO", StatusID: "5", Type: "Bug", TypeID: "11", Assignee: devTrackerUser,
				Labels:  []string{"greeter"},
				Updated: updated(5 * time.Hour),
			},
			{
				RemoteID: "1005", Key: "ABC-3", Title: "Document the greeter package",
				Body:   "A package doc comment with an example.",
				URL:    "https://tracker.local/browse/ABC-3",
				Status: "TODO", StatusID: "5", Type: "Task", TypeID: "12", Assignee: "Alice Martin",
				Labels:  []string{"docs"},
				Updated: updated(26 * time.Hour),
			},
			{
				RemoteID: "1006", Key: "ABC-4", Title: "Greet with an exclamation option",
				Body:   "Let callers drop the trailing \"!\".",
				URL:    "https://tracker.local/browse/ABC-4",
				Status: "In Review", StatusID: "3", Type: "Story", TypeID: "10", Assignee: devTrackerUser,
				Labels:  []string{"greeter"},
				Updated: updated(50 * time.Hour),
			},
			{
				RemoteID: "1007", Key: "OPS-1", Title: "Rotate the CI deploy key",
				Body:   "Quarterly rotation.",
				URL:    "https://tracker.local/browse/OPS-1",
				Status: "TODO", StatusID: "5", Type: "Task", TypeID: "12",
				Labels:  []string{"ci", "security"},
				Updated: updated(72 * time.Hour),
			},
			{
				RemoteID: "1008", Key: "OPS-2", Title: "Upgrade the build image",
				Body:   "Move CI to the current Go release.",
				URL:    "https://tracker.local/browse/OPS-2",
				Status: "Done", StatusID: "4", Type: "Task", TypeID: "12", Assignee: devTrackerUser,
				Labels:  []string{"ci"},
				Updated: updated(240 * time.Hour),
			},
		},
		Blobs: map[string][]byte{
			"att-1": []byte("# Farewell\n\nMirror Greet: `Farewell(name) => \"Goodbye, <name>!\"`.\n"),
		},
		// The stock workflow plus a TODO column, so the editor offers it.
		RemoteStatuses: append(slices.Clone(fake.DefaultStatuses),
			trackerport.RemoteStatus{ID: "5", Name: "TODO", Category: trackerport.CategoryNew}),
		// A small board, so a flow's tracker actions have somewhere to move
		// the issue: To Do/TODO → In Progress → In Review → Done (and back).
		Reachable: map[string][]string{
			"To Do":       {"In Progress"},
			"TODO":        {"In Progress"},
			"In Progress": {"In Review", "To Do"},
			"In Review":   {"Done", "In Progress"},
			"Done":        {"To Do"},
		},
	}, nil
}

var _ TicketSourceKind = FakeTicketSource{}

// --- harness ----------------------------------------------------------------

type FakeHarness struct{}

func (FakeHarness) Descriptor() Descriptor {
	return Descriptor{Port: "harness", Kind: "fake", Label: "Fake harness (dev)", Fields: []Field{
		{Name: "demo", Label: "Demo pacing", Placeholder: "on",
			Help: `"on" acts each turn out slowly — tool calls and subagents over about 30 s — so the war room has a crew to show, and a take-over has a turn to stop.`},
	}}
}

// demoBeat spaces a demo turn's steps: ten beats, about 30 s in all.
const demoBeat = 3 * time.Second

func (FakeHarness) New(cfg Config, envp envport.EnvProvisioner) (Harness, error) {
	if cfg.Str("demo", "") == "on" {
		return &fakeHarness{runner: newFakeRunner(envp, true, demoBeat)}, nil
	}
	return &fakeHarness{runner: newFakeRunner(envp, false, 200*time.Millisecond)}, nil // a little realism
}

// newFakeRunner is the dev fake's agent: one turn (acted out, with demo),
// then a held session served as a real runner does, then the declared
// outputs. beat paces the turns.
func newFakeRunner(envp envport.EnvProvisioner, demo bool, beat time.Duration) *fake.AgentRunner {
	runner := &fake.AgentRunner{}
	runner.RunFunc = func(ctx context.Context, call fake.RunCall) (agentport.AgentResult, error) {
		if demo {
			if err := demoTurn(ctx, call.In.Events, call.In.Inbox, beat); err != nil {
				return agentport.AgentResult{}, err
			}
		} else {
			select {
			case <-time.After(beat):
			case <-ctx.Done():
				return agentport.AgentResult{}, ctx.Err()
			}
		}
		replies, err := serveHeld(ctx, call.In, beat)
		if err != nil {
			return agentport.AgentResult{}, err
		}
		// An output with a shape contract gets a document that holds it —
		// a verdict, an empty review, a reply per thread, a commit message —
		// in the format its path says; every other declared file a stub.
		for _, out := range declaredOutputs(call.In.Prompt) {
			content, err := stubOutput(out, call)
			if err != nil {
				return agentport.AgentResult{}, err
			}
			if err := envp.WriteFile(ctx, call.Env, out.path, content, 0o644); err != nil {
				return agentport.AgentResult{}, err
			}
		}
		return agentport.AgentResult{TurnsUsed: 3 + replies, Usage: agentport.Usage{InputTokens: 1000, OutputTokens: 200, CostUSD: 0.01}}, nil
	}
	return runner
}

// demoTurn acts out an agent's turn for the dev war room: a few ordinary
// tools, one subagent and then a batch of two (the shapes the engine's crew
// board recognises), a beat apart; the turn's end takes the last tool still
// in flight with it. No session: the fake has none to resume. ctx ending
// stops it; a forced take-over (inbox, nil-safe) ends the turn at once,
// cancelled, and the invocation carries on.
func demoTurn(ctx context.Context, emit func(agentport.AgentEvent), inbox agentport.Inbox, beat time.Duration) error {
	if emit == nil {
		emit = func(agentport.AgentEvent) {}
	}
	var wake <-chan struct{}
	if inbox != nil {
		wake = inbox.Wake()
	}
	tool := func(id, title, kind, status, input string) agentport.AgentEvent {
		return agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: "demo", Tool: &agentport.AgentTool{ID: id, Title: title,
			Kind: kind, Status: status, Input: input}}
	}
	emit(agentport.AgentEvent{Kind: agentport.AgentEvTurnStart, Turn: "demo"})
	for _, ev := range []agentport.AgentEvent{
		tool("read", "Read AGENTS.md", "read", "in_progress", `{"path":"AGENTS.md"}`),
		tool("read", "", "", "completed", ""),
		tool("scout", "Map the codebase", "other", "in_progress", `{"agent":"explore","task":"Map the codebase","solutionSpace":"read-only"}`),
		tool("edit", "Edit main.go", "edit", "in_progress", `{"path":"main.go"}`),
		tool("edit", "", "", "completed", ""),
		tool("pair", "Build and test in parallel", "other", "in_progress",
			`{"context":"demo","tasks":[{"name":"Build","task":"build it","solutionSpace":"one fix"},{"name":"Test","task":"test it","solutionSpace":"one fix"}]}`),
		tool("scout", "", "", "completed", ""),
		tool("pair", "", "", "completed", ""),
		tool("test", "go test ./...", "execute", "in_progress", `{"command":"go test ./..."}`),
		{Kind: agentport.AgentEvTurnEnd, Turn: "demo"},
	} {
		next := time.NewTimer(beat)
		for waiting := true; waiting; {
			select {
			case <-next.C:
				waiting = false
			case <-wake:
				if inbox.StopTurn("demo") {
					next.Stop()
					emit(agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: "demo", StopReason: "cancelled"})
					return nil
				}
			case <-ctx.Done():
				next.Stop()
				return ctx.Err()
			}
		}
		emit(ev)
	}
	return nil
}

// serveHeld serves a held session by the Inbox contract, as the ACP runner
// does: what is queued is delivered, and while a human holds the session and
// nothing is queued it waits for their next word. Each batch — the release's
// handback included — gets a short reply turn of its own. It returns the
// reply turns once nobody holds the session and nothing is queued.
func serveHeld(ctx context.Context, in agentport.AgentInput, beat time.Duration) (int, error) {
	if in.Inbox == nil {
		return 0, nil
	}
	emit := in.Events
	if emit == nil {
		emit = func(agentport.AgentEvent) {}
	}
	for turns := 0; ; {
		msgs := in.Inbox.Take()
		for len(msgs) == 0 {
			if !in.Inbox.Held() {
				// One last look: a release queues the handback and lets go
				// in the same breath.
				if msgs = in.Inbox.Take(); len(msgs) == 0 {
					return turns, nil
				}
				break
			}
			select {
			case <-in.Inbox.Wake():
			case <-ctx.Done():
				return turns, ctx.Err()
			}
			msgs = in.Inbox.Take()
		}
		turns++
		id := fmt.Sprintf("reply-%d", turns)
		emit(agentport.AgentEvent{Kind: agentport.AgentEvUserMessage, Messages: msgs})
		emit(agentport.AgentEvent{Kind: agentport.AgentEvTurnStart, Turn: id})
		select {
		case <-time.After(beat):
		case <-ctx.Done():
			return turns, ctx.Err()
		}
		// Echo the first line of the last message, briefly.
		said := msgs[len(msgs)-1].Text
		first, _, cut := strings.Cut(said, "\n")
		if r := []rune(first); cut || len(r) > 80 {
			said = strings.TrimSpace(string(r[:min(len(r), 80)])) + "…"
		}
		emit(agentport.AgentEvent{Kind: agentport.AgentEvMessage, Turn: id, Text: "(fake agent) Received: " + said})
		emit(agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: id, StopReason: "end_turn",
			Usage: &agentport.Usage{InputTokens: 100, OutputTokens: 20, CostUSD: 0.001}})
	}
}

type fakeHarness struct{ runner *fake.AgentRunner }

func (h *fakeHarness) Run(ctx context.Context, env envport.EnvID, spec agentport.AgentSpec, in agentport.AgentInput) (agentport.AgentResult, error) {
	return h.runner.Run(ctx, env, spec, in)
}

func (h *fakeHarness) Resume(ctx context.Context, env envport.EnvID, s agentport.SessionID, in agentport.AgentInput) (agentport.AgentResult, error) {
	return h.runner.Resume(ctx, env, s, in)
}

func (h *fakeHarness) MuteSession(ctx context.Context, env envport.EnvID, s agentport.SessionID) error {
	return h.runner.MuteSession(ctx, env, s)
}

func (h *fakeHarness) Test(context.Context) error                                  { return nil }
func (h *fakeHarness) EnvVars() map[string]string                                  { return nil }
func (h *fakeHarness) Binary() string                                              { return "true" }
func (h *fakeHarness) EgressDomains() []string                                     { return nil }
func (h *fakeHarness) SeedAuth(context.Context, envport.EnvID, func(string)) error { return nil }
func (h *fakeHarness) Prepare(_ context.Context, _ envport.EnvID, specs []*agentspec.Spec) error {
	h.runner.RecordPrepare(specs)
	return nil
}

func (h *fakeHarness) InstallSkills(_ context.Context, _ envport.EnvID, names []string) error {
	h.runner.RecordInstallSkills(names)
	return nil
}

// AcceptsAnyModel: the fake runs any model string; its Models are examples.
func (h *fakeHarness) AcceptsAnyModel() bool { return true }

func (h *fakeHarness) Models(context.Context) ([]ModelInfo, error) {
	return []ModelInfo{
		{ID: "fake/fast-1", Name: "Fake · Fast 1"},
		{ID: "fake/smart-1", Name: "Fake · Smart 1"},
	}, nil
}

// declaredOutput is one file the OUTPUT CONTRACT names: its path and, for a
// structured one, its type.
type declaredOutput struct{ path, typ string }

// declaredOutputs extracts the files an agent must write, parsed from the
// "# OUTPUT CONTRACT" bullet list (FLOWLANG §4). Each bullet is "- <path>"
// optionally followed by " — <name> (<type>): <desc>" — the type only for a
// structured file, so the dev fake writes one that holds its shape wherever
// a stage binds it, never a hardcoded path. Empty when the stage declares no
// file outputs.
func declaredOutputs(prompt string) []declaredOutput {
	// The contract's head line (where the files go) ends at its newline.
	_, rest, ok := strings.Cut(prompt, "you MUST write these files")
	if ok {
		_, rest, ok = strings.Cut(rest, "\n")
	}
	if !ok {
		return nil
	}
	var outs []declaredOutput
	for line := range strings.SplitSeq(rest, "\n") {
		if !strings.HasPrefix(line, "- ") {
			break // the bullet list ends at the first non-bullet line
		}
		// The path is the first whitespace-delimited token after "- "; the
		// type the parenthesised word after the role.
		path, after, _ := strings.Cut(strings.TrimPrefix(line, "- "), " ")
		if path == "" {
			continue
		}
		out := declaredOutput{path: path}
		if _, paren, ok := strings.Cut(after, " ("); ok {
			if typ, _, ok := strings.Cut(paren, ")"); ok && agentspec.IsStructuredType(typ) {
				out.typ = typ
			}
		}
		outs = append(outs, out)
	}
	return outs
}

// stubOutput is what the dev fake writes for one declared output: a
// document holding the type's shape, in the format the path says.
func stubOutput(out declaredOutput, call fake.RunCall) ([]byte, error) {
	switch out.typ {
	case agentspec.TypeVerdict:
		return reviewfile.Encode(out.path, map[string]any{"verdict": "APPROVE", "comments": []string{}})
	case agentspec.TypeReviewThreads:
		return reviewfile.Encode(out.path, reviewfile.Review{}) // nothing to note
	case agentspec.TypeReviewReplies:
		// One reply per thread of the mr_threads input the prompt inlines —
		// the contract says every thread is answered.
		replies := []reviewfile.Reply{}
		for _, id := range promptThreadIDs(call.In.Prompt) {
			replies = append(replies, reviewfile.Reply{Thread: id, Did: reviewfile.DidAnswered, Reply: "Dev stub reply."})
		}
		return reviewfile.Encode(out.path, replies)
	case agentspec.TypeCommitMessage:
		return reviewfile.Encode(out.path, map[string]any{"subject": "dev stub: " + call.Spec.Agent})
	case agentspec.TypeJournalNotes:
		// Nothing to note: the key, with an empty list.
		return reviewfile.Encode(out.path, map[string]any{"notes": []any{}})
	}
	return []byte(fmt.Sprintf("# Dev stub: %s\n\nWritten by the dev-mode agent %q.\n", out.path, call.Spec.Agent)), nil
}

// promptThreadIDs reads the thread ids of every mr_threads file a prompt
// inlines: each "# INPUT: … (file: <path>.yaml)" section is tried as one.
func promptThreadIDs(prompt string) []string {
	var ids []string
	sections := strings.Split(prompt, "\n# ")
	for _, sec := range sections {
		head, body, ok := strings.Cut(sec, "\n")
		head = strings.TrimPrefix(head, "# ") // the first section has no newline before it
		if !ok || !strings.HasPrefix(head, "INPUT: ") {
			continue
		}
		_, path, ok := strings.Cut(head, "(file: ")
		if !ok {
			continue
		}
		path = strings.TrimSuffix(path, ")")
		if th, err := reviewfile.ParseThreads(path, []byte(body)); err == nil {
			ids = append(ids, th.IDs()...)
		}
	}
	return ids
}
