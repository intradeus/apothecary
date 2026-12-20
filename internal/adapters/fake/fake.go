// Package fake provides in-memory implementations of the four domain ports
// (DESIGN.md §4). They are the test substrate for every §16 scenario: tests
// script behavior through function hooks and inspect recorded calls. The
// zero-value hooks succeed blandly.
package fake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"apothecary/internal/flow/agentspec"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/notifyport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/workspace/rundir"
)

// --- EnvProvisioner ---------------------------------------------------------

type Env struct {
	ID     envport.EnvID
	Spec   envport.EnvSpec
	Status envport.EnvStatus
	Files  map[string][]byte
	// Modes holds the permission bits WriteTree recorded per path (WriteFile
	// records none: callers assert on Files alone there).
	Modes map[string]fs.FileMode
	// execLog is the live transcript (envport.ExecLogTailer): header + output
	// per Exec.
	execLog []byte
}

type ExecCall struct {
	Env envport.EnvID
	Cmd envport.Command
}

type EnvProvisioner struct {
	mu     sync.Mutex
	nextID int
	envs   map[envport.EnvID]*Env

	// ProvisionErrs fails the first len(ProvisionErrs) Provision calls in
	// order (nil entries succeed) — for testing the 1-retry rule.
	ProvisionErrs []error
	provisions    int
	// LeaveOnFailure makes a failing Provision — a no room included —
	// leave a half-built workspace behind and return its id with the
	// error, as a real provisioner does once it created a sandbox.
	LeaveOnFailure bool
	// Capacity, when set, is how many workspaces may run at once: past it,
	// Provision finds no room (envport.ErrNoCapacity), until one is
	// destroyed or put to sleep. NeverFits: no machine could ever hold one.
	Capacity  int
	NeverFits bool
	asked     []string
	// ExecFunc scripts command execution; nil means exit 0, empty output.
	// It runs with the env's lock NOT held; use the env's Files freely —
	// fakes are single-writer like the engine.
	ExecFunc func(env *Env, cmd envport.Command) (envport.ExecResult, error)

	ExecCalls []ExecCall
	Destroyed []envport.EnvID
	// Trees records WriteTree calls in order (env, dir, file count).
	Trees []TreeCall

	// Allowed records AllowEgress calls per env; Rules records SetEgressRule
	// calls ("host=allow|deny"); Denied seeds EgressDenials — for the run-page
	// egress endpoint tests (egressport.EgressController).
	Allowed map[envport.EnvID][]string
	Rules   map[envport.EnvID][]string
	Denied  map[envport.EnvID][]egressport.EgressDenial
	// Dirty seeds ConfigDirty (envport.WorkspaceDirtyChecker): which envs
	// report build inputs newer than their container.
	Dirty map[envport.EnvID]bool
	// SSHDial scripts the sidecar's SSH server (envport.WorkspaceSSH): what a
	// dial of an env's ssh.sock connects to. nil = the workspace serves no
	// ssh.
	SSHDial func(env envport.EnvID) (net.Conn, error)
	// Stop-on-idle (envport.EnvSleeper): CannotSleep is CanSleep's answer,
	// SleepErr Sleep's; Slept records the envs put to sleep, Woken those a
	// Provision of their spec woke (same id, files kept).
	CannotSleep error
	SleepErr    error
	WakeErr     error // a Provision that would wake a sleeping workspace fails so
	Slept       []envport.EnvID
	Woken       []envport.EnvID
	// WokenSpecs are the specs those wakes were given, in order.
	WokenSpecs []envport.EnvSpec
	// SleepHook and WakeHook, when set, run as a Sleep, or a Provision that
	// wakes, begins (no lock held): where a test puts what happens while a
	// sandbox is being stopped or started.
	SleepHook func(id envport.EnvID)
	WakeHook  func(id envport.EnvID)
	// ReadErr, when set, is asked before every ReadFile and ListFiles: a
	// non-nil error is returned instead (a workspace that does not answer).
	// Set it before the run starts.
	ReadErr func(path string) error
	// RepoDirs are folders the repository itself has (artifacts/, say, read
	// through repo:): a relative path in one is a file of the checkout, and
	// not refused (refuseRunFile).
	RepoDirs []string
}

// runFolders are where a run's files are never found by a relative path:
// the run directory's folders (a run file lives under rundir.Dir), and the
// checkout's old folders, which nothing writes any more.
var runFolders = []string{rundir.Artifacts + "/", rundir.Inbox + "/", ".apothecary/attachments/", ".apothecary/journal/", ".apothecary/manual/"}

// refuseRunFile refuses a relative path in a run folder, so a caller that
// forgot to hand the port the physical path (rundir.Physical) fails its
// test rather than reading the checkout. A folder the repository declares
// (RepoDirs) is the checkout's own.
func (p *EnvProvisioner) refuseRunFile(path string) error {
	if strings.HasPrefix(path, "/") {
		return nil
	}
	rel := strings.TrimPrefix(path, "./") + "/"
	for _, d := range p.RepoDirs {
		if strings.HasPrefix(rel, strings.TrimSuffix(d, "/")+"/") {
			return nil
		}
	}
	for _, f := range runFolders {
		if strings.HasPrefix(rel, f) {
			return fmt.Errorf("fake workspace: %q is a run file named by a relative path, which is the checkout's: a run file lives under %s", path, rundir.Dir)
		}
	}
	return nil
}

func (p *EnvProvisioner) CanSleep(envport.Runtime) error { return p.CannotSleep }

func (p *EnvProvisioner) Sleep(_ context.Context, id envport.EnvID) error {
	if p.SleepHook != nil {
		p.SleepHook(id)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.SleepErr != nil {
		return p.SleepErr
	}
	e, ok := p.envs[id]
	if !ok {
		return fmt.Errorf("sleep %s: no such workspace", id)
	}
	e.Status = envport.EnvAsleep
	p.Slept = append(p.Slept, id)
	return nil
}

var _ envport.EnvSleeper = (*EnvProvisioner)(nil)

// SSH implements envport.WorkspaceSSH over the SSHDial hook.
func (f *EnvProvisioner) SSH(_ context.Context, env envport.EnvID) (envport.PortConn, error) {
	if f.SSHDial == nil {
		return nil, fmt.Errorf("env %s: the fake workspace serves no ssh", env)
	}
	return sshPortConn{env: env, dial: f.SSHDial}, nil
}

type sshPortConn struct {
	env  envport.EnvID
	dial func(env envport.EnvID) (net.Conn, error)
}

func (c sshPortConn) Dial(context.Context) (net.Conn, error) { return c.dial(c.env) }
func (c sshPortConn) Close() error                           { return nil }

var _ envport.WorkspaceSSH = (*EnvProvisioner)(nil)

// ConfigDirty implements envport.WorkspaceDirtyChecker from the Dirty seed.
func (p *EnvProvisioner) ConfigDirty(_ context.Context, id envport.EnvID) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Dirty[id], nil
}

func NewEnvProvisioner() *EnvProvisioner {
	return &EnvProvisioner{envs: map[envport.EnvID]*Env{}}
}

func (p *EnvProvisioner) Provision(_ context.Context, spec envport.EnvSpec) (envport.EnvID, error) {
	if p.WakeHook != nil {
		p.mu.Lock()
		var asleep envport.EnvID
		for id, e := range p.envs {
			if spec.Name != "" && e.Spec.Name == spec.Name && e.Status == envport.EnvAsleep {
				asleep = id
			}
		}
		p.mu.Unlock()
		if asleep != "" {
			p.WakeHook(asleep)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, spec.RunID)
	if p.provisions < len(p.ProvisionErrs) {
		err := p.ProvisionErrs[p.provisions]
		p.provisions++
		if err != nil {
			if !p.LeaveOnFailure {
				return "", err
			}
			return p.leaveLocked(spec), err
		}
	} else {
		p.provisions++
	}
	// A sleeping workspace of the same name wakes: same id, files kept.
	for id, e := range p.envs {
		if spec.Name != "" && e.Spec.Name == spec.Name && e.Status == envport.EnvAsleep {
			if p.WakeErr != nil {
				return "", p.WakeErr
			}
			e.Status = envport.EnvRunning
			p.Woken = append(p.Woken, id)
			p.WokenSpecs = append(p.WokenSpecs, spec)
			return id, nil
		}
	}
	if p.NeverFits {
		return "", &envport.ErrNoCapacity{Never: true, Message: "no node can hold 64 CPU / 256 GiB; the largest holds 8 CPU / 32 GiB"}
	}
	if p.Capacity > 0 {
		running := 0
		for _, e := range p.envs {
			if e.Status == envport.EnvRunning {
				running++
			}
		}
		if running >= p.Capacity {
			err := &envport.ErrNoCapacity{Message: fmt.Sprintf("0/1 nodes are available: 1 Insufficient cpu (%d sandboxes up).", running)}
			if p.LeaveOnFailure {
				return p.leaveLocked(spec), err
			}
			return "", err
		}
	}
	p.nextID++
	id := envport.EnvID(fmt.Sprintf("env-%d", p.nextID))
	p.envs[id] = &Env{ID: id, Spec: spec, Status: envport.EnvRunning, Files: map[string][]byte{}}
	return id, nil
}

// leaveLocked is the half-built workspace a failing Provision leaves, as a
// real provisioner leaves one: one per spec name, reused by the next
// attempt.
func (p *EnvProvisioner) leaveLocked(spec envport.EnvSpec) envport.EnvID {
	id := envport.EnvID("left-" + spec.Name)
	if p.envs[id] == nil {
		p.envs[id] = &Env{ID: id, Spec: spec, Status: envport.EnvStopped, Files: map[string][]byte{}}
	}
	return id
}

// SetCapacity changes Capacity while runs provision.
func (p *EnvProvisioner) SetCapacity(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Capacity = n
}

// Asked is the run id of every Provision call so far, in order.
func (p *EnvProvisioner) Asked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

// Env returns the fake environment for direct inspection/seeding in tests.
func (p *EnvProvisioner) Env(id envport.EnvID) *Env {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.envs[id]
}

func (p *EnvProvisioner) get(id envport.EnvID) (*Env, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.envs[id]
	if !ok {
		return nil, fmt.Errorf("env %s: %w", id, fs.ErrNotExist)
	}
	return e, nil
}

// Execs is a copy of the exec log, safe to read while runs execute.
func (p *EnvProvisioner) Execs() []ExecCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ExecCall(nil), p.ExecCalls...)
}

func (p *EnvProvisioner) Exec(_ context.Context, id envport.EnvID, cmd envport.Command) (envport.ExecResult, error) {
	e, err := p.get(id)
	if err != nil {
		return envport.ExecResult{}, err
	}
	p.mu.Lock()
	p.ExecCalls = append(p.ExecCalls, ExecCall{Env: id, Cmd: cmd})
	fn := p.ExecFunc
	if !cmd.NoLog {
		e.execLog = append(e.execLog, []byte("--- [dir="+cmd.Dir+"]\n"+cmd.Script+"\n")...)
	}
	p.mu.Unlock()
	// `rm -f` really removes from the env's Files, so a test about deleting
	// something (the engine's terminal credential scrub) can assert the file is
	// gone rather than that a string was sent; `rm -rf` removes a directory's
	// files too (a files output cleared before an attempt). Everything else
	// stays a no-op.
	for _, old := range runFolders[2:] {
		if strings.Contains(cmd.Script, strings.TrimSuffix(old, "/")) {
			return envport.ExecResult{}, fmt.Errorf("fake workspace: the script names %s, which nothing uses any more: %s", old, cmd.Script)
		}
	}
	paths, recursive, ok := parseRemove(cmd.Script)
	if !ok {
		paths, recursive, ok = parseGuardedRemove(cmd.Script)
	}
	if ok {
		p.mu.Lock()
		for _, path := range paths {
			delete(e.Files, path)
			if recursive {
				dir := strings.TrimSuffix(path, "/") + "/"
				for f := range e.Files {
					if strings.HasPrefix(f, dir) {
						delete(e.Files, f)
					}
				}
			}
		}
		p.mu.Unlock()
		return envport.ExecResult{ExitCode: 0}, nil
	}
	if fn == nil {
		return envport.ExecResult{ExitCode: 0}, nil
	}
	res, err := fn(e, cmd)
	if err == nil && res.Output != "" && !cmd.NoLog {
		out := res.Output
		if cmd.Scrub != nil {
			out = cmd.Scrub(out)
		}
		p.mu.Lock()
		e.execLog = append(e.execLog, []byte(out+"\n")...)
		p.mu.Unlock()
	}
	return res, err
}

// parseRemove recognizes a bare `rm -f a b c` (or `rm -rf …`, recursive)
// script and returns its operands with any shell quoting stripped; whatever
// follows a `&&` is ignored. Anything more complex is not a remove as far as
// the fake is concerned.
func parseRemove(script string) (paths []string, recursive, ok bool) {
	fields := strings.Fields(strings.TrimSpace(script))
	if len(fields) < 3 || fields[0] != "rm" || (fields[1] != "-f" && fields[1] != "-rf") {
		return nil, false, false
	}
	out := make([]string, 0, len(fields)-2)
	for _, f := range fields[2:] {
		if f == "&&" {
			break
		}
		out = append(out, strings.ReplaceAll(strings.Trim(f, "'"), `'\''`, "'"))
	}
	return out, fields[1] == "-rf", true
}

// parseGuardedRemove recognizes the engine's guarded remove — a `for __p in
// 'a' 'b'; do … rm -f -- "$__p" …` loop over paths in the run directory
// (engine.runDirGuard) — and returns its paths, unquoted; `rm -rf` is
// recursive. The fake has no links, so the guard always passes.
func parseGuardedRemove(script string) (paths []string, recursive, ok bool) {
	_, rest, found := strings.Cut(script, "for __p in ")
	if !found {
		return nil, false, false
	}
	list, body, found := strings.Cut(rest, "; do")
	if !found {
		return nil, false, false
	}
	switch {
	case strings.Contains(body, `rm -rf -- "$__p"`):
		recursive = true
	case strings.Contains(body, `rm -f -- "$__p"`):
	default:
		return nil, false, false
	}
	for _, f := range strings.Fields(list) {
		paths = append(paths, strings.ReplaceAll(strings.Trim(f, "'"), `'\''`, "'"))
	}
	return paths, recursive, true
}

// ReadExecLog implements the optional envport.ExecLogTailer capability.
func (p *EnvProvisioner) ReadExecLog(_ context.Context, id envport.EnvID, from, n int64) (envport.ExecLogChunk, error) {
	e, err := p.get(id)
	if err != nil {
		return envport.ExecLogChunk{}, err
	}
	p.mu.Lock()
	log := append([]byte(nil), e.execLog...)
	p.mu.Unlock()
	return envport.ReadExecLogRange(bytes.NewReader(log), int64(len(log)), from, n)
}

func (p *EnvProvisioner) ReadFile(_ context.Context, id envport.EnvID, path string) ([]byte, error) {
	e, err := p.get(id)
	if err != nil {
		return nil, err
	}
	if err := p.refuseRunFile(path); err != nil {
		return nil, err
	}
	if p.ReadErr != nil {
		if err := p.ReadErr(path); err != nil {
			return nil, err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	data, ok := e.Files[path]
	if !ok {
		return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	return append([]byte(nil), data...), nil
}

// ListFiles lists the Files under dir; a directory with none is not there
// (the fake keeps files, not directories).
func (p *EnvProvisioner) ListFiles(_ context.Context, id envport.EnvID, dir string) ([]envport.FileEntry, error) {
	e, err := p.get(id)
	if err != nil {
		return nil, err
	}
	if err := p.refuseRunFile(dir); err != nil {
		return nil, err
	}
	if p.ReadErr != nil {
		if err := p.ReadErr(dir); err != nil {
			return nil, err
		}
	}
	prefix := strings.TrimSuffix(dir, "/") + "/"
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []envport.FileEntry
	for path, data := range e.Files {
		if strings.HasPrefix(path, prefix) {
			out = append(out, envport.FileEntry{Path: path, Size: int64(len(data))})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: %w", dir, fs.ErrNotExist)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	if len(out) > envport.ListFilesLimit {
		out = out[:envport.ListFilesLimit]
	}
	return out, nil
}

func (p *EnvProvisioner) WriteFile(_ context.Context, id envport.EnvID, path string, data []byte, _ fs.FileMode) error {
	e, err := p.get(id)
	if err != nil {
		return err
	}
	if err := p.refuseRunFile(path); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e.Files[path] = append([]byte(nil), data...)
	return nil
}

func (p *EnvProvisioner) Status(_ context.Context, id envport.EnvID) (envport.EnvStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.envs[id]
	if !ok {
		return envport.EnvAbsent, nil
	}
	return e.Status, nil
}

func (p *EnvProvisioner) Destroy(_ context.Context, id envport.EnvID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.envs, id)
	p.Destroyed = append(p.Destroyed, id)
	return nil
}

// --- EgressController (in-memory, for the allow/denials endpoint tests) ------

// Allowed records AllowEgress calls per env; Denied seeds EgressDenials.
func (p *EnvProvisioner) EgressDenials(_ context.Context, id envport.EnvID) []egressport.EgressDenial {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]egressport.EgressDenial(nil), p.Denied[id]...)
}

func (p *EnvProvisioner) AllowEgress(_ context.Context, id envport.EnvID, host string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Allowed == nil {
		p.Allowed = map[envport.EnvID][]string{}
	}
	p.Allowed[id] = append(p.Allowed[id], host)
	return nil
}

// Rules records SetEgressRule calls per env as "host=allow|deny".
func (p *EnvProvisioner) SetEgressRule(_ context.Context, id envport.EnvID, host string, allow bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Rules == nil {
		p.Rules = map[envport.EnvID][]string{}
	}
	verb := "deny"
	if allow {
		verb = "allow"
	}
	p.Rules[id] = append(p.Rules[id], host+"="+verb)
	return nil
}

// EgressPolicy derives the effective policy from the recorded calls, the way
// the real gateway folds them into its policy file: allow-mode, Allowed seeds
// the allowlist, then Rules replay in order (allow → unblock + allowlist,
// deny → block + drop from the allowlist).
func (p *EnvProvisioner) EgressPolicy(_ context.Context, id envport.EnvID) (egressport.EgressPolicy, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pol := egressport.EgressPolicy{Mode: "allow", Domains: append([]string(nil), p.Allowed[id]...)}
	for _, r := range p.Rules[id] {
		host, verb, _ := strings.Cut(r, "=")
		if verb == "allow" {
			pol.BlockedDomains = withoutStr(pol.BlockedDomains, host)
			if !containsStr(pol.Domains, host) {
				pol.Domains = append(pol.Domains, host)
			}
		} else {
			pol.Domains = withoutStr(pol.Domains, host)
			if !containsStr(pol.BlockedDomains, host) {
				pol.BlockedDomains = append(pol.BlockedDomains, host)
			}
		}
	}
	return pol, nil
}

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func withoutStr(xs []string, x string) []string {
	out := xs[:0:0]
	for _, v := range xs {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

var _ egressport.EgressController = (*EnvProvisioner)(nil)

// --- AgentRunner ------------------------------------------------------------

type RunCall struct {
	Env  envport.EnvID
	Spec agentport.AgentSpec
	In   agentport.AgentInput
}

type ResumeCall struct {
	Env     envport.EnvID
	Session agentport.SessionID
	Reply   string
	In      agentport.AgentInput
}

type MuteCall struct {
	Env     envport.EnvID
	Session agentport.SessionID
}

type AgentRunner struct {
	mu sync.Mutex
	// RunFunc scripts agent execution; nil returns a bland success
	// (1 turn, session "sess-<n>"). ctx is the engine's stage context —
	// honor cancellation to emulate a real harness being killed.
	RunFunc    func(ctx context.Context, call RunCall) (agentport.AgentResult, error)
	ResumeFunc func(ctx context.Context, call ResumeCall) (agentport.AgentResult, error)

	RunCalls    []RunCall
	ResumeCalls []ResumeCall
	// PreparedSpecs records the agent specs each Prepare call received
	// (DESIGN3 §1: proves the DB→harness path without a real adapter).
	PreparedSpecs [][]*agentspec.Spec
	// InstalledSkills records the skill names each InstallSkills call
	// received (TODO 38: proves the pins reach every harness).
	InstalledSkills [][]string
	// MuteCalls records each MuteSession, in order; MuteErr, when set, is
	// what MuteSession answers (and nothing is muted). muted is the set of
	// sessions muted now: Resume lifts its session's, as the port says.
	MuteCalls []MuteCall
	MuteErr   error
	muted     map[agentport.SessionID]bool
	sessions  int
}

// MuteSession mutes s until it is next resumed (agentport.SessionMuter).
func (r *AgentRunner) MuteSession(_ context.Context, env envport.EnvID, s agentport.SessionID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.MuteCalls = append(r.MuteCalls, MuteCall{Env: env, Session: s})
	if r.MuteErr != nil {
		return r.MuteErr
	}
	if r.muted == nil {
		r.muted = map[agentport.SessionID]bool{}
	}
	r.muted[s] = true
	return nil
}

// Muted reports whether s is muted now.
func (r *AgentRunner) Muted(s agentport.SessionID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.muted[s]
}

// SnapshotMuteCalls returns a locked copy of MuteCalls.
func (r *AgentRunner) SnapshotMuteCalls() []MuteCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]MuteCall(nil), r.MuteCalls...)
}

// RecordInstallSkills stores one InstallSkills call's names (used by the
// fake harness kind).
func (r *AgentRunner) RecordInstallSkills(names []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.InstalledSkills = append(r.InstalledSkills, append([]string(nil), names...))
}

// RecordPrepare stores one Prepare call's specs (used by the fake harness
// kind).
func (r *AgentRunner) RecordPrepare(specs []*agentspec.Spec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.PreparedSpecs = append(r.PreparedSpecs, specs)
}

// SnapshotPreparedSpecs returns a locked copy.
func (r *AgentRunner) SnapshotPreparedSpecs() [][]*agentspec.Spec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]*agentspec.Spec(nil), r.PreparedSpecs...)
}

// SnapshotRunCalls returns a locked copy — use instead of reading RunCalls
// directly while agents may still be running.
func (r *AgentRunner) SnapshotRunCalls() []RunCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]RunCall(nil), r.RunCalls...)
}

// TakesHarnessOptions: the fake applies any harness options — it records
// them on RunCall.In / ResumeCall.In for tests to assert.
func (r *AgentRunner) TakesHarnessOptions() bool { return true }

func (r *AgentRunner) Run(ctx context.Context, env envport.EnvID, spec agentport.AgentSpec, in agentport.AgentInput) (agentport.AgentResult, error) {
	r.mu.Lock()
	call := RunCall{Env: env, Spec: spec, In: in}
	r.RunCalls = append(r.RunCalls, call)
	r.sessions++
	session := agentport.SessionID(fmt.Sprintf("sess-%d", r.sessions))
	fn := r.RunFunc
	r.mu.Unlock()
	if fn == nil {
		return agentport.AgentResult{Session: session, TurnsUsed: 1}, nil
	}
	res, err := fn(ctx, call)
	if err == nil && res.Session == "" {
		res.Session = session
	}
	return res, err
}

func (r *AgentRunner) Resume(ctx context.Context, env envport.EnvID, s agentport.SessionID, in agentport.AgentInput) (agentport.AgentResult, error) {
	r.mu.Lock()
	call := ResumeCall{Env: env, Session: s, Reply: in.Prompt, In: in}
	r.ResumeCalls = append(r.ResumeCalls, call)
	wasMuted := r.muted[s]
	delete(r.muted, s)
	fn, run := r.ResumeFunc, r.RunFunc
	if fn == nil && in.Attempt != nil {
		// A new attempt is scripted, and counted, like the first one; only
		// the session differs.
		call := RunCall{Env: env, Spec: *in.Attempt, In: in}
		r.RunCalls = append(r.RunCalls, call)
		r.mu.Unlock()
		if run == nil {
			return agentport.AgentResult{Session: s, TurnsUsed: 1}, nil
		}
		res, err := run(ctx, call)
		if err == nil {
			res.Session = s
		}
		return res, err
	}
	r.mu.Unlock()
	if fn == nil {
		return agentport.AgentResult{Session: s, TurnsUsed: 1}, nil
	}
	res, err := fn(ctx, call)
	if errors.Is(err, agentport.ErrSessionGone) && wasMuted {
		// Its setup failed before it was driven: still muted, as the port says.
		r.mu.Lock()
		r.muted[s] = true
		r.mu.Unlock()
	}
	if err == nil && res.Session == "" {
		res.Session = s
	}
	return res, err
}

// --- RepoHost ---------------------------------------------------------------

type MR struct {
	Ref    repoport.MRRef
	Repo   repoport.RepoRef
	Branch string
	Target string
	Title  string
	Body   string
	State  repoport.MRState
	// Mergeable / HeadSHA are what MRStatus reports (default clean, "").
	Mergeable repoport.Mergeable
	HeadSHA   string
	TargetSHA string
	// MergeableNow and Draft are MRStatus's repository host verdict; Checks
	// what MRChecks reports for the head; ApprovedBy who approved
	// (MRApproval).
	MergeableNow bool
	Draft        bool
	Checks       []repoport.Check
	ApprovedBy   []string
	// CIFailures, when set, is what CIFailures details for the head.
	CIFailures []repoport.CIFailure
	// Labels are what AddMRLabels added.
	Labels []string
	// MergedWith is the method MergeMR merged with, BranchDeleted whether it
	// removed the branch; MergeRefusal, when set, refuses every merge.
	MergedWith    string
	BranchDeleted bool
	MergeRefusal  string
	// Author is who opened it ("" = the integration itself); Fork marks a
	// merge request from another repository.
	Author string
	Fork   bool
	// Assignees / Reviewers are who the merge request is assigned to and
	// who is asked to review it.
	Assignees []string
	Reviewers []string
	// DiffLines, when set, are the lines of each file a review note may go
	// on (nil: any line); Reviews what PostReview posted.
	DiffLines map[string][]int
	Reviews   []repoport.Review
	// Threads are the review threads MRThreads reports; replies and
	// resolutions land here.
	Threads []repoport.ReviewThread
}

type RepoHost struct {
	mu sync.Mutex
	// AccessErr fails CheckAccess when set.
	AccessErr error
	// MissingFiles marks paths FileExists reports false for (default: all exist).
	MissingFiles map[string]bool
	// LabelErr fails AddMRLabels when set.
	LabelErr error
	// CreateErr fails CreateDraftMR when set.
	CreateErr error
	// MRStateErr fails MRState when set (signal poll failure paths).
	MRStateErr error
	// FindErr fails FindMR when set (reconciliation failure paths).
	FindErr error
	// Unpushed makes BranchURL report every branch as not on the host
	// (default: every branch is there); BranchErr fails it.
	Unpushed  bool
	BranchErr error
	// ThreadsErr / ReplyErr fail MRThreads / ReplyThread when set.
	ThreadsErr error
	ReplyErr   error
	// ReplyFailAfter, when > 0, fails every ReplyThread call after that many
	// successful ones (a crash in the middle of posting replies).
	ReplyFailAfter int
	replies        int

	MRs    []*MR
	nextID int
	// ChecksCalls counts MRChecks calls (the engine fetches checks only when
	// a flow reads them).
	ChecksCalls int
	// NewHead is the head commit a newly created merge request reports.
	NewHead string
	// User is who Whoami says the integration is (default "apothecary").
	User string
	// Uploads are the files UploadAttachment hosted, in order; UploadErr
	// fails it when set.
	Uploads   []Upload
	UploadErr error
	// LabelList is the list LabelLister serves (nil = the labels on MRs).
	LabelList []string
}

// Upload is one file a fake repository host or tracker was given to host.
type Upload struct {
	Repo        repoport.RepoRef // repository host uploads
	Key         string           // tracker uploads: the issue
	Name        string
	ContentType string
	Data        []byte
	URL         string
}

// UploadAttachment hosts the file at a deterministic URL: the upload's
// ordinal and its name.
func (f *RepoHost) UploadAttachment(_ context.Context, repo repoport.RepoRef, name, contentType string, data []byte) (repoport.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.UploadErr != nil {
		return repoport.Attachment{}, f.UploadErr
	}
	url := fmt.Sprintf("https://gitlab.local/uploads/%d/%s", len(f.Uploads)+1, name)
	f.Uploads = append(f.Uploads, Upload{Repo: repo, Name: name, ContentType: contentType, Data: append([]byte(nil), data...), URL: url})
	md := "[" + name + "](" + url + ")"
	if strings.HasPrefix(contentType, "image/") {
		md = "!" + md
	}
	return repoport.Attachment{URL: url, Markdown: md}, nil
}

// SnapshotUploads returns a locked copy of the uploads so far.
func (f *RepoHost) SnapshotUploads() []Upload {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Upload(nil), f.Uploads...)
}

// Reset forgets every merge request and scripted failure (test control, for
// a repository host shared across tests).
func (f *RepoHost) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.MRs, f.nextID, f.ChecksCalls, f.NewHead, f.User, f.Uploads = nil, 0, 0, "", "", nil
	f.AccessErr, f.CreateErr, f.MRStateErr, f.FindErr, f.ThreadsErr, f.ReplyErr, f.UploadErr = nil, nil, nil, nil, nil, nil, nil
	f.LabelErr, f.BranchErr, f.Unpushed, f.MissingFiles = nil, nil, false, nil
	f.ReplyFailAfter, f.replies = 0, 0
}

// AddOpenMR scripts a merge request someone else opened (test control): it
// gets the next iid, a head and a fetchable ref.
func (f *RepoHost) AddOpenMR(author, title, source, target, head string) repoport.MRRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	ref := f.newRef()
	f.MRs = append(f.MRs, &MR{Ref: ref, Branch: source, Target: target, Title: title, Author: author, State: repoport.MROpen, HeadSHA: head})
	return ref
}

// newRef numbers a new merge request after every one it holds (MRs may be
// seeded directly); the caller holds mu.
func (f *RepoHost) newRef() repoport.MRRef {
	for _, m := range f.MRs {
		f.nextID = max(f.nextID, m.Ref.IID)
	}
	f.nextID++
	return repoport.MRRef{IID: f.nextID, URL: fmt.Sprintf("https://gitlab.local/mr/%d", f.nextID)}
}

func (f *RepoHost) info(m *MR) repoport.MRInfo {
	author := m.Author
	if author == "" {
		author = f.whoami()
	}
	approved := len(m.ApprovedBy) > 0
	return repoport.MRInfo{Ref: m.Ref, Title: m.Title, Body: m.Body, Author: author, State: m.State, Draft: m.Draft,
		Source: m.Branch, Target: m.Target, Head: m.HeadSHA, HeadRef: fmt.Sprintf("refs/merge-requests/%d/head", m.Ref.IID), Fork: m.Fork,
		Assignees: slices.Clone(m.Assignees), Reviewers: slices.Clone(m.Reviewers), Labels: slices.Clone(m.Labels), Approved: &approved}
}

func (f *RepoHost) whoami() string {
	if f.User == "" {
		return "apothecary"
	}
	return f.User
}

func (f *RepoHost) GetMR(_ context.Context, iid int) (repoport.MRInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return repoport.MRInfo{}, f.MRStateErr
	}
	m := f.mr(iid)
	if m == nil {
		return repoport.MRInfo{}, fmt.Errorf("mr !%d not found", iid)
	}
	return f.info(m), nil
}

// ListMRs applies every MRQuery field (AND), newest first. A Me match is
// whoami() (the engine resolves it before an adapter sees it); a None
// match is Unapplied, as on the real hosts.
func (f *RepoHost) ListMRs(_ context.Context, q repoport.MRQuery) (repoport.MRList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return repoport.MRList{}, f.MRStateErr
	}
	var list repoport.MRList
	for _, u := range []struct {
		name string
		m    repoport.UserMatch
	}{{repoport.FilterAssignee, q.Assignee}, {repoport.FilterAuthor, q.Author}, {repoport.FilterReviewer, q.Reviewer}} {
		if u.m.None {
			list.Unapplied = append(list.Unapplied, repoport.Unapplied{Filter: u.name, Reason: "a merge request list cannot ask for nobody"})
		}
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	for i := len(f.MRs) - 1; i >= 0; i-- {
		m := f.MRs[i]
		info := f.info(m)
		switch {
		case !mrState(q.State, m.State),
			!f.user(q.Assignee, info.Assignees),
			!f.user(q.Author, []string{info.Author}),
			!f.user(q.Reviewer, info.Reviewers),
			q.Draft == repoport.TriYes && !m.Draft, q.Draft == repoport.TriNo && m.Draft,
			q.Approved == repoport.TriYes && len(m.ApprovedBy) == 0, q.Approved == repoport.TriNo && len(m.ApprovedBy) > 0,
			q.Target != "" && m.Target != q.Target,
			!hasAllFold(m.Labels, q.Labels),
			text != "" && !strings.Contains(strings.ToLower(m.Title+" "+m.Body), text):
			continue
		}
		list.MRs = append(list.MRs, info)
	}
	return list, nil
}

func mrState(want repoport.MRStateFilter, s repoport.MRState) bool {
	switch want {
	case repoport.MRListAny:
		return true
	case repoport.MRListMerged:
		return s == repoport.MRMerged
	case repoport.MRListClosed:
		return s == repoport.MRClosed
	default:
		return s == repoport.MROpen
	}
}

// user: m matches one of who (zero m matches anything; None is reported
// Unapplied, not filtered); the caller holds mu.
func (f *RepoHost) user(m repoport.UserMatch, who []string) bool {
	switch {
	case m.Me:
		return anyFold(who, f.whoami())
	case m.Name != "":
		return anyFold(who, m.Name)
	}
	return true
}

// Labels serves LabelList, else the distinct labels on its merge requests
// (sorted).
func (f *RepoHost) Labels(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.LabelList != nil {
		return slices.Clone(f.LabelList), nil
	}
	var out []string
	for _, m := range f.MRs {
		out = append(out, m.Labels...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (f *RepoHost) Whoami(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.whoami(), nil
}

func (f *RepoHost) CheckAccess(_ context.Context, _ repoport.RepoRef) error {
	return f.AccessErr
}

func (f *RepoHost) FileExists(_ context.Context, _ repoport.RepoRef, path string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.MissingFiles[path], nil
}

func (f *RepoHost) CreateDraftMR(_ context.Context, repo repoport.RepoRef, branch, target, title, body string) (repoport.MRRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CreateErr != nil {
		return repoport.MRRef{}, f.CreateErr
	}
	if target == "" {
		target = repo.DefaultBranch
	}
	ref := f.newRef()
	f.MRs = append(f.MRs, &MR{Ref: ref, Repo: repo, Branch: branch, Target: target, Title: title, Body: body, State: repoport.MROpen, HeadSHA: f.NewHead})
	return ref, nil
}

// AddMRLabels adds the labels the merge request does not have yet;
// LabelErr fails it.
func (f *RepoHost) AddMRLabels(_ context.Context, mr repoport.MRRef, labels []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.LabelErr != nil {
		return f.LabelErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return fmt.Errorf("mr !%d not found", mr.IID)
	}
	for _, l := range labels {
		if !slices.Contains(m.Labels, l) {
			m.Labels = append(m.Labels, l)
		}
	}
	return nil
}

// FindMR reports the open MR for a branch, as the reconciliation path needs
// after a crash between creating one and recording it.
func (f *RepoHost) FindMR(_ context.Context, repo repoport.RepoRef, branch, target string) (repoport.MRRef, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FindErr != nil {
		return repoport.MRRef{}, false, f.FindErr
	}
	if target == "" {
		target = repo.DefaultBranch
	}
	for _, mr := range f.MRs {
		if mr.Branch == branch && mr.State == repoport.MROpen && (mr.Target == target || mr.Target == "") {
			return mr.Ref, true, nil
		}
	}
	return repoport.MRRef{}, false, nil
}

// BranchURL is the branch's page at a deterministic URL, unless Unpushed.
func (f *RepoHost) BranchURL(_ context.Context, _ repoport.RepoRef, branch string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.BranchErr != nil {
		return "", false, f.BranchErr
	}
	if f.Unpushed {
		return "", false, nil
	}
	return "https://gitlab.local/tree/" + branch, true, nil
}

// SnapshotMRs returns a locked copy of the merge requests opened so far.
func (f *RepoHost) SnapshotMRs() []MR {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]MR, 0, len(f.MRs))
	for _, mr := range f.MRs {
		out = append(out, *mr)
	}
	return out
}

func (f *RepoHost) mr(iid int) *MR {
	for _, m := range f.MRs {
		if m.Ref.IID == iid {
			return m
		}
	}
	return nil
}

func (f *RepoHost) MRStatus(_ context.Context, mr repoport.MRRef) (repoport.MRStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return repoport.MRStatus{}, f.MRStateErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return repoport.MRStatus{}, fmt.Errorf("mr !%d not found", mr.IID)
	}
	mg := m.Mergeable
	if mg == "" {
		mg = repoport.MergeClean
	}
	st := repoport.MRStatus{State: m.State, Mergeable: mg, HeadSHA: m.HeadSHA, Target: m.Target,
		MergeableNow: m.MergeableNow && m.State == repoport.MROpen, Draft: m.Draft}
	if mg == repoport.MergeConflicts {
		st.TargetSHA = m.TargetSHA
	}
	return st, nil
}

func (f *RepoHost) MRChecks(_ context.Context, mr repoport.MRRef, head string) (repoport.Checks, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return repoport.Checks{}, f.MRStateErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return repoport.Checks{}, fmt.Errorf("mr !%d not found", mr.IID)
	}
	out := repoport.Checks{Head: head, Items: append([]repoport.Check(nil), m.Checks...)}
	out.State = repoport.AggregateChecks(out.Items)
	f.ChecksCalls++
	return out, nil
}

// CIFailures is what Failures holds for the merge request — the failed
// checks' details a test sets — or, without it, its failed Checks by name.
func (f *RepoHost) CIFailures(_ context.Context, mr repoport.MRRef, _ string) ([]repoport.CIFailure, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return nil, f.MRStateErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return nil, fmt.Errorf("mr !%d not found", mr.IID)
	}
	if m.CIFailures != nil {
		return append([]repoport.CIFailure(nil), m.CIFailures...), nil
	}
	var out []repoport.CIFailure
	for _, c := range m.Checks {
		if c.State == repoport.CheckFailure {
			out = append(out, repoport.CIFailure{Name: c.Name, URL: c.URL})
		}
	}
	return out, nil
}

// MergeMR merges unless refused, a draft, or the head moved past the pin.
func (f *RepoHost) MergeMR(_ context.Context, mr repoport.MRRef, opts repoport.MergeOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return f.MRStateErr
	}
	m := f.mr(mr.IID)
	switch {
	case m == nil:
		return fmt.Errorf("mr !%d not found", mr.IID)
	case m.MergeRefusal != "":
		return &repoport.ErrMergeRefused{Reason: m.MergeRefusal}
	case m.State != repoport.MROpen:
		return &repoport.ErrMergeRefused{Reason: "it is " + string(m.State)}
	case m.Draft:
		return &repoport.ErrMergeRefused{Reason: "it is a draft"}
	case opts.Head != "" && opts.Head != m.HeadSHA:
		return &repoport.ErrMergeRefused{Reason: "its head moved since " + opts.Head}
	}
	m.State, m.MergedWith, m.BranchDeleted = repoport.MRMerged, opts.Method, opts.DeleteBranch
	return nil
}

// PostReview records the review, its notes split by DiffLines, once per ID.
// As on a real host, a note posted on its line becomes a thread the next
// MRThreads lists, opened by the factory (its body carries the note's
// marker): what a re-review reads before it writes. A note off the diff is a
// thread of its own, unanchored, its place quoted — as on GitLab.
func (f *RepoHost) PostReview(_ context.Context, mr repoport.MRRef, rev repoport.Review) (repoport.ReviewPosted, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ReplyErr != nil {
		return repoport.ReviewPosted{}, f.ReplyErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return repoport.ReviewPosted{}, fmt.Errorf("mr !%d not found", mr.IID)
	}
	for _, r := range m.Reviews {
		if r.ID == rev.ID {
			return repoport.ReviewPosted{Already: true}, nil
		}
	}
	var out repoport.ReviewPosted
	now := time.Now()
	for i, n := range rev.Notes {
		th := repoport.ReviewThread{ID: fmt.Sprintf("n%d", len(m.Threads)+1)}
		body := repoport.PlacedNote(n)
		if lines, ok := m.DiffLines[n.Path]; m.DiffLines == nil || (ok && slices.Contains(lines, n.Line)) {
			out.Inline++
			th.Path, th.Line, body = n.Path, n.Line, strings.TrimSpace(n.Body)
		} else {
			out.Folded++
		}
		th.Comments = []repoport.ReviewComment{{ID: th.ID + "-0", Author: "factory", Body: body + "\n\n" + repoport.NoteMarker(rev.ID, i, n.Kind), CreatedAt: now}}
		m.Threads = append(m.Threads, th)
	}
	m.Reviews = append(m.Reviews, rev)
	return out, nil
}

func (f *RepoHost) MRApproval(_ context.Context, mr repoport.MRRef) (repoport.Approval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MRStateErr != nil {
		return repoport.Approval{}, f.MRStateErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return repoport.Approval{}, fmt.Errorf("mr !%d not found", mr.IID)
	}
	return repoport.Approval{Approved: len(m.ApprovedBy) > 0, By: append([]string(nil), m.ApprovedBy...)}, nil
}

func (f *RepoHost) MRThreads(_ context.Context, mr repoport.MRRef) ([]repoport.ReviewThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ThreadsErr != nil {
		return nil, f.ThreadsErr
	}
	m := f.mr(mr.IID)
	if m == nil {
		return nil, fmt.Errorf("mr !%d not found", mr.IID)
	}
	out := make([]repoport.ReviewThread, len(m.Threads))
	for i, t := range m.Threads {
		t.Comments = append([]repoport.ReviewComment(nil), t.Comments...)
		out[i] = t
	}
	return out, nil
}

func (f *RepoHost) ReplyThread(_ context.Context, mr repoport.MRRef, threadID, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ReplyErr != nil {
		return f.ReplyErr
	}
	if f.ReplyFailAfter > 0 && f.replies >= f.ReplyFailAfter {
		return fmt.Errorf("repository unavailable")
	}
	m := f.mr(mr.IID)
	if m == nil {
		return fmt.Errorf("mr !%d not found", mr.IID)
	}
	for i := range m.Threads {
		if m.Threads[i].ID == threadID {
			f.replies++
			m.Threads[i].Comments = append(m.Threads[i].Comments, repoport.ReviewComment{
				ID: fmt.Sprintf("r%d", f.replies), Author: "factory", Body: body, CreatedAt: time.Now()})
			return nil
		}
	}
	return fmt.Errorf("thread %s not found", threadID)
}

func (f *RepoHost) ResolveThread(_ context.Context, mr repoport.MRRef, threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mr(mr.IID)
	if m == nil {
		return fmt.Errorf("mr !%d not found", mr.IID)
	}
	for i := range m.Threads {
		if m.Threads[i].ID == threadID {
			m.Threads[i].Resolved = true
			return nil
		}
	}
	return fmt.Errorf("thread %s not found", threadID)
}

// SetMergeable scripts what MRStatus reports about merging (test control).
func (f *RepoHost) SetMergeable(iid int, mg repoport.Mergeable, headSHA string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.Mergeable, m.HeadSHA = mg, headSHA
	}
}

// SetHead scripts the merge request's head commit (someone pushed).
func (f *RepoHost) SetHead(iid int, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.HeadSHA = sha
	}
}

// SetChecks scripts the CI checks MRChecks reports.
func (f *RepoHost) SetChecks(iid int, checks ...repoport.Check) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.Checks = checks
	}
}

// SetCIFailures scripts what CIFailures details for the merge request.
func (f *RepoHost) SetCIFailures(iid int, failures ...repoport.CIFailure) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.CIFailures = failures
	}
}

// SetMergeableNow scripts the repository host's "it can be merged now" verdict.
func (f *RepoHost) SetMergeableNow(iid int, now bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.MergeableNow = now
	}
}

// SetMergeRefusal scripts a reason MergeMR declines with ("" merges).
func (f *RepoHost) SetMergeRefusal(iid int, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.MergeRefusal = reason
	}
}

// SetApprovedBy scripts who approved the merge request (none: unapproved).
func (f *RepoHost) SetApprovedBy(iid int, who ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.ApprovedBy = who
	}
}

// SetTargetSHA scripts the target branch tip reported with a conflict.
func (f *RepoHost) SetTargetSHA(iid int, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.mr(iid); m != nil {
		m.TargetSHA = sha
	}
}

// AddComment adds a reviewer comment to a thread, creating the thread when
// it does not exist (test control).
func (f *RepoHost) AddComment(iid int, threadID, path, author, body string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mr(iid)
	if m == nil {
		return
	}
	c := repoport.ReviewComment{ID: fmt.Sprintf("%s-%d", threadID, at.UnixNano()), Author: author, Body: body, CreatedAt: at}
	for i := range m.Threads {
		if m.Threads[i].ID == threadID {
			m.Threads[i].Comments = append(m.Threads[i].Comments, c)
			m.Threads[i].Resolved = false
			return
		}
	}
	m.Threads = append(m.Threads, repoport.ReviewThread{ID: threadID, Path: path, Line: 1, Comments: []repoport.ReviewComment{c}})
}

// SnapshotThreads returns a copy of an MR's threads (assertions).
func (f *RepoHost) SnapshotThreads(iid int) []repoport.ReviewThread {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mr(iid)
	if m == nil {
		return nil
	}
	out := make([]repoport.ReviewThread, len(m.Threads))
	for i, t := range m.Threads {
		t.Comments = append([]repoport.ReviewComment(nil), t.Comments...)
		out[i] = t
	}
	return out
}

// SetMRStateErr injects/clears an MRState failure while the engine is
// polling (race-safe test control).
func (f *RepoHost) SetMRStateErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.MRStateErr = err
}

// SetMRState transitions an MR (test control, e.g. simulating a merge for
// signal polling).
func (f *RepoHost) SetMRState(iid int, s repoport.MRState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.MRs {
		if m.Ref.IID == iid {
			m.State = s
		}
	}
}

// --- NotificationChannel ----------------------------------------------------

type Channel struct {
	mu   sync.Mutex
	Err  error // returned by Send when set (must never fail the run)
	sent []notifyport.Notification
}

func (c *Channel) Send(_ context.Context, n notifyport.Notification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Err != nil {
		return c.Err
	}
	c.sent = append(c.sent, n)
	return nil
}

func (c *Channel) Sent() []notifyport.Notification {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]notifyport.Notification(nil), c.sent...)
}

// --- TicketSource -----------------------------------------------------------

// TicketSource is an in-memory tracker: Tickets is the whole corpus, searched
// by a case-insensitive substring of key/title/body (paged by an offset
// cursor, filtered by done: a ticket whose status is in a done category, or
// that says Done itself) and fetched by key or RemoteID. Attachment bytes
// come from Blobs, keyed by attachment id.
//
// It also implements the write side (trackerport.TicketWriter), so engine scenarios
// can script a flow's tracker actions: Reachable says which statuses a
// Transition may reach from each one (nil = any), KnownFields which field
// names exist (nil = any), and every write lands in FieldValues/Posted/Linked
// and is logged to Calls ("transition DEV-1 In Progress") for assertions.
// Thread is each ticket's comment list as ListComments serves it — seed it
// with a human's comments; Comment appends there (and to Posted).
// RemoteStatuses/RemoteTypes are the lists TicketMetadata serves (nil =
// DefaultStatuses/DefaultTypes); a Transition to a listed status's name also
// sets the ticket's StatusID. Search applies every TicketFilter field (see
// matches). WriteErr fails every write when set; Err fails everything.
type TicketSource struct {
	mu      sync.Mutex
	Tickets []trackerport.SourceTicket
	Blobs   map[string][]byte
	Err     error // returned by every method when set

	Reachable      map[string][]string
	RemoteStatuses []trackerport.RemoteStatus
	RemoteTypes    []trackerport.RemoteType
	KnownFields    []string
	FieldValues    map[string]map[string]string
	Posted         map[string][]string
	Thread         map[string][]trackerport.Comment
	Linked         map[string][]trackerport.TicketLink
	Calls          []string
	WriteErr       error
	// Attached are the files Attach hosted, in order.
	Attached []Upload
	// User is who the integration is: an Assignee Me filter matches it.
	User string
	// RemoteLabels is the list TicketLabels serves (nil = the labels on
	// Tickets).
	RemoteLabels []string

	commentSeq int
}

// DefaultStatuses is the fake's stock status list (RemoteStatuses nil): a
// stock Jira software workflow, with no "blocked" column.
var DefaultStatuses = []trackerport.RemoteStatus{
	{ID: "1", Name: "To Do", Category: trackerport.CategoryNew},
	{ID: "2", Name: "In Progress", Category: trackerport.CategoryIndeterminate},
	{ID: "3", Name: "In Review", Category: trackerport.CategoryIndeterminate},
	{ID: "4", Name: "Done", Category: trackerport.CategoryDone},
}

// DefaultTypes is the fake's stock type list (RemoteTypes nil).
var DefaultTypes = []trackerport.RemoteType{
	{ID: "10", Name: "Story"},
	{ID: "11", Name: "Bug"},
	{ID: "12", Name: "Task"},
}

func (s *TicketSource) Test(context.Context) error { return s.Err }

func (s *TicketSource) Search(_ context.Context, sq trackerport.SearchQuery) (trackerport.SearchPage, error) {
	if s.Err != nil {
		return trackerport.SearchPage{}, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := sq.Limit
	if limit <= 0 {
		limit = 25
	}
	start := 0
	if sq.Cursor != "" {
		n, err := strconv.Atoi(sq.Cursor)
		if err != nil || n < 0 {
			return trackerport.SearchPage{}, fmt.Errorf("fake: bad search cursor %q", sq.Cursor)
		}
		start = n
	}
	q := strings.ToLower(strings.TrimSpace(sq.Text))
	var page trackerport.SearchPage
	seen := 0
	for _, t := range s.Tickets {
		hay := strings.ToLower(t.Key + " " + t.Title + " " + t.Body)
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		if !s.matches(t, sq.Filter) {
			continue
		}
		t.Done = s.done(t)
		if sq.Done == trackerport.DoneOpen && t.Done || sq.Done == trackerport.DoneOnly && !t.Done {
			continue
		}
		seen++
		if seen <= start {
			continue
		}
		if len(page.Tickets) == limit {
			page.Next = strconv.Itoa(start + limit)
			break
		}
		// Search results carry no attachments (Fetch is authoritative),
		// as a real tracker's list endpoint returns.
		t = cloneTicket(t)
		t.Attachments = nil
		page.Tickets = append(page.Tickets, t)
	}
	return page, nil
}

// matches applies every TicketFilter field (AND); the caller holds mu.
// Assignee Me is User; Project is the key's prefix before the last "-"
// ("ABC" of "ABC-1"); statuses/types match by name, case-insensitively
// (a ticket with only a StatusID/TypeID resolves it through the lists).
func (s *TicketSource) matches(t trackerport.SourceTicket, f trackerport.TicketFilter) bool {
	switch {
	case f.Assignee.None && t.Assignee != "",
		f.Assignee.Me && !strings.EqualFold(t.Assignee, s.User),
		f.Assignee.Name != "" && !strings.EqualFold(t.Assignee, f.Assignee.Name):
		return false
	}
	if f.Project != "" {
		i := strings.LastIndex(t.Key, "-")
		if i < 0 || !strings.EqualFold(t.Key[:i], f.Project) {
			return false
		}
	}
	if len(f.Statuses) > 0 && !anyFold(f.Statuses, s.statusName(t)) {
		return false
	}
	if len(f.Types) > 0 && !anyFold(f.Types, s.typeName(t)) {
		return false
	}
	return hasAllFold(t.Labels, f.Labels)
}

func (s *TicketSource) statusName(t trackerport.SourceTicket) string {
	if t.Status != "" || t.StatusID == "" {
		return t.Status
	}
	for _, st := range s.statuses() {
		if st.ID == t.StatusID {
			return st.Name
		}
	}
	return ""
}

func (s *TicketSource) typeName(t trackerport.SourceTicket) string {
	if t.Type != "" || t.TypeID == "" {
		return t.Type
	}
	types := s.RemoteTypes
	if types == nil {
		types = DefaultTypes
	}
	for _, ty := range types {
		if ty.ID == t.TypeID {
			return ty.Name
		}
	}
	return ""
}

// anyFold: v is one of set, case-insensitively.
func anyFold(set []string, v string) bool {
	return slices.ContainsFunc(set, func(x string) bool { return strings.EqualFold(x, v) })
}

// hasAllFold: every want is in have, case-insensitively.
func hasAllFold(have, want []string) bool {
	for _, w := range want {
		if !anyFold(have, w) {
			return false
		}
	}
	return true
}

// done: the ticket says so, or its status (by id, else name) is in a done
// category; the caller holds mu.
func (s *TicketSource) done(t trackerport.SourceTicket) bool {
	if t.Done {
		return true
	}
	for _, st := range s.statuses() {
		if (t.StatusID != "" && st.ID == t.StatusID) || (t.StatusID == "" && t.Status != "" && strings.EqualFold(st.Name, t.Status)) {
			return st.Category == trackerport.CategoryDone
		}
	}
	return false
}

// Fetch finds the ticket by key or by RemoteID; none is
// trackerport.ErrTicketNotFound.
func (s *TicketSource) Fetch(_ context.Context, key string) (trackerport.SourceTicket, error) {
	if s.Err != nil {
		return trackerport.SourceTicket{}, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.find(key); t != nil {
		out := cloneTicket(*t)
		out.Done = s.done(out)
		return out, nil
	}
	return trackerport.SourceTicket{}, fmt.Errorf("fake: no ticket %q: %w", key, trackerport.ErrTicketNotFound)
}

// FetchByRemoteID finds the ticket by its RemoteID alone (a key is no
// ticket's id here); none is trackerport.ErrTicketNotFound.
func (s *TicketSource) FetchByRemoteID(_ context.Context, remoteID string) (trackerport.SourceTicket, error) {
	if s.Err != nil {
		return trackerport.SourceTicket{}, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	remoteID = strings.TrimSpace(remoteID)
	for i := range s.Tickets {
		if remoteID != "" && s.Tickets[i].RemoteID == remoteID {
			out := cloneTicket(s.Tickets[i])
			out.Done = s.done(out)
			return out, nil
		}
	}
	return trackerport.SourceTicket{}, fmt.Errorf("fake: no ticket with id %q: %w", remoteID, trackerport.ErrTicketNotFound)
}

// find matches a key, else a RemoteID; the caller holds mu.
func (s *TicketSource) find(key string) *trackerport.SourceTicket {
	key = strings.TrimSpace(key)
	if t := s.ticket(key); t != nil {
		return t
	}
	for i := range s.Tickets {
		if s.Tickets[i].RemoteID != "" && s.Tickets[i].RemoteID == key {
			return &s.Tickets[i]
		}
	}
	return nil
}

// cloneTicket copies the slices a caller could otherwise write through.
func cloneTicket(t trackerport.SourceTicket) trackerport.SourceTicket {
	t.Labels = slices.Clone(t.Labels)
	t.Attachments = slices.Clone(t.Attachments)
	return t
}

// Statuses serves RemoteStatuses (DefaultStatuses when nil).
func (s *TicketSource) Statuses(context.Context) ([]trackerport.RemoteStatus, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statuses()), nil
}

func (s *TicketSource) statuses() []trackerport.RemoteStatus {
	if s.RemoteStatuses != nil {
		return s.RemoteStatuses
	}
	return DefaultStatuses
}

// Labels serves RemoteLabels, else the distinct labels on Tickets (sorted).
func (s *TicketSource) Labels(context.Context) ([]string, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.RemoteLabels != nil {
		return slices.Clone(s.RemoteLabels), nil
	}
	var out []string
	for _, t := range s.Tickets {
		out = append(out, t.Labels...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Types serves RemoteTypes (DefaultTypes when nil).
func (s *TicketSource) Types(context.Context) ([]trackerport.RemoteType, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.RemoteTypes != nil {
		return slices.Clone(s.RemoteTypes), nil
	}
	return slices.Clone(DefaultTypes), nil
}

func (s *TicketSource) OpenAttachment(_ context.Context, a trackerport.SourceAttachment) (io.ReadCloser, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.Blobs[a.ID]
	if !ok {
		return nil, fmt.Errorf("fake: no blob for attachment %q", a.ID)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// --- TicketSource write side (trackerport.TicketWriter) ----------------------------

func (s *TicketSource) ticket(key string) *trackerport.SourceTicket {
	for i := range s.Tickets {
		if strings.EqualFold(s.Tickets[i].Key, key) {
			return &s.Tickets[i]
		}
	}
	return nil
}

func (s *TicketSource) record(format string, args ...any) {
	s.Calls = append(s.Calls, fmt.Sprintf(format, args...))
}

func (s *TicketSource) writeErr() error {
	if s.Err != nil {
		return s.Err
	}
	return s.WriteErr
}

// Transition moves the ticket when the status is reachable (Reachable's
// vocabulary wins over the flow's spelling); already there is a no-op that
// is still recorded, so a test can tell "called" from "moved".
func (s *TicketSource) Transition(_ context.Context, key, status string) error {
	if err := s.writeErr(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return fmt.Errorf("fake: no ticket %q", key)
	}
	if strings.EqualFold(t.Status, status) {
		s.record("transition %s %s (already there)", t.Key, t.Status)
		return nil
	}
	target := status
	if s.Reachable != nil {
		reachable := s.Reachable[t.Status]
		found := ""
		for _, r := range reachable {
			if strings.EqualFold(r, status) {
				found = r
			}
		}
		if found == "" {
			return &trackerport.ErrStatusUnreachable{Key: t.Key, From: t.Status, To: status, Reachable: reachable}
		}
		target = found
	}
	s.record("transition %s %s", t.Key, target)
	t.Status = target
	t.StatusID = ""
	t.Done = false // the new status's category says, not the seed
	for _, st := range s.statuses() {
		if strings.EqualFold(st.Name, target) {
			t.StatusID = st.ID
		}
	}
	return nil
}

func (s *TicketSource) Comment(_ context.Context, key, body string) error {
	if err := s.writeErr(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return fmt.Errorf("fake: no ticket %q", key)
	}
	if s.Posted == nil {
		s.Posted = map[string][]string{}
	}
	if s.Thread == nil {
		s.Thread = map[string][]trackerport.Comment{}
	}
	s.Posted[t.Key] = append(s.Posted[t.Key], body)
	s.commentSeq++
	now := time.Now().UTC()
	s.Thread[t.Key] = append(s.Thread[t.Key], trackerport.Comment{
		ID: fmt.Sprintf("c%d", s.commentSeq), Author: "apothecary", Body: body, Created: now, Updated: now,
	})
	s.record("comment %s", t.Key)
	return nil
}

// ListComments serves the ticket's Thread, oldest first.
func (s *TicketSource) ListComments(_ context.Context, key string) ([]trackerport.Comment, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return nil, fmt.Errorf("fake: no ticket %q", key)
	}
	return slices.Clone(s.Thread[t.Key]), nil
}

func (s *TicketSource) knows(field string) bool {
	if s.KnownFields == nil {
		return true
	}
	for _, f := range s.KnownFields {
		if strings.EqualFold(f, field) {
			return true
		}
	}
	return false
}

func (s *TicketSource) SetFields(_ context.Context, key string, fields map[string]string) error {
	if err := s.writeErr(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return fmt.Errorf("fake: no ticket %q", key)
	}
	if s.FieldValues == nil {
		s.FieldValues = map[string]map[string]string{}
	}
	if s.FieldValues[t.Key] == nil {
		s.FieldValues[t.Key] = map[string]string{}
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !s.knows(name) {
			return &trackerport.ErrFieldUnknown{Key: t.Key, Field: name, Candidates: s.KnownFields}
		}
		s.FieldValues[t.Key][name] = fields[name]
		// Labels are the ticket's own: the mirror reads them back.
		if strings.EqualFold(strings.TrimSpace(name), "labels") {
			t.Labels = nil
			for part := range strings.SplitSeq(fields[name], ",") {
				if p := strings.TrimSpace(part); p != "" {
					t.Labels = append(t.Labels, p)
				}
			}
		}
		s.record("set %s %s=%s", t.Key, name, fields[name])
	}
	return nil
}

func (s *TicketSource) Fields(_ context.Context, key string, names []string) (map[string]string, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return nil, fmt.Errorf("fake: no ticket %q", key)
	}
	out := map[string]string{}
	for _, name := range names {
		if !s.knows(name) {
			return nil, &trackerport.ErrFieldUnknown{Key: t.Key, Field: name, Candidates: s.KnownFields}
		}
		out[name] = s.FieldValues[t.Key][name]
	}
	return out, nil
}

// AddLink upserts on URL, the way Jira's remote links do on globalId.
func (s *TicketSource) AddLink(_ context.Context, key string, link trackerport.TicketLink) error {
	if err := s.writeErr(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return fmt.Errorf("fake: no ticket %q", key)
	}
	if s.Linked == nil {
		s.Linked = map[string][]trackerport.TicketLink{}
	}
	s.record("link %s %s", t.Key, link.URL)
	for i, l := range s.Linked[t.Key] {
		if l.URL == link.URL {
			s.Linked[t.Key][i] = link
			return nil
		}
	}
	s.Linked[t.Key] = append(s.Linked[t.Key], link)
	return nil
}

// Attach hosts a file for the issue at a deterministic URL and links it the
// way Jira does: a link, never an embedded image.
func (s *TicketSource) Attach(_ context.Context, key, name, contentType string, data []byte) (repoport.Attachment, error) {
	if err := s.writeErr(); err != nil {
		return repoport.Attachment{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.ticket(key)
	if t == nil {
		return repoport.Attachment{}, fmt.Errorf("fake: no ticket %q", key)
	}
	url := fmt.Sprintf("https://tracker.local/%s/attachments/%d/%s", t.Key, len(s.Attached)+1, name)
	s.Attached = append(s.Attached, Upload{Key: t.Key, Name: name, ContentType: contentType, Data: append([]byte(nil), data...), URL: url})
	s.record("attach %s %s", t.Key, name)
	return repoport.Attachment{URL: url, Markdown: "[" + name + "](" + url + ")"}, nil
}

// ReadOnlyTicketSource is a tracker with no write side — what an adapter
// that never implemented trackerport.TicketWriter looks like to the resolver (the
// "this integration cannot write back" path). It serves Src's corpus, and it
// cannot fetch by stable id (trackerport.TicketByRemoteID), as GitHub's
// and GitLab's adapters cannot.
type ReadOnlyTicketSource struct{ Src *TicketSource }

func (r ReadOnlyTicketSource) Test(ctx context.Context) error { return r.Src.Test(ctx) }
func (r ReadOnlyTicketSource) Search(ctx context.Context, q trackerport.SearchQuery) (trackerport.SearchPage, error) {
	return r.Src.Search(ctx, q)
}
func (r ReadOnlyTicketSource) Fetch(ctx context.Context, key string) (trackerport.SourceTicket, error) {
	return r.Src.Fetch(ctx, key)
}
func (r ReadOnlyTicketSource) OpenAttachment(ctx context.Context, a trackerport.SourceAttachment) (io.ReadCloser, error) {
	return r.Src.OpenAttachment(ctx, a)
}
func (r ReadOnlyTicketSource) Labels(ctx context.Context) ([]string, error) { return r.Src.Labels(ctx) }

// Compile-time port conformance.
var (
	_ envport.EnvProvisioner          = (*EnvProvisioner)(nil)
	_ agentport.AgentRunner           = (*AgentRunner)(nil)
	_ agentport.HarnessOptionsCapable = (*AgentRunner)(nil)
	_ agentport.SessionMuter          = (*AgentRunner)(nil)
	_ repoport.RepoHost               = (*RepoHost)(nil)
	_ notifyport.NotificationChannel  = (*Channel)(nil)
	_ trackerport.TicketSource        = (*TicketSource)(nil)
	_ trackerport.TicketWriter        = (*TicketSource)(nil)
	_ trackerport.TicketAttacher      = (*TicketSource)(nil)
	_ trackerport.TicketMetadata      = (*TicketSource)(nil)
	_ trackerport.TicketLabels        = (*TicketSource)(nil)
	_ trackerport.TicketLabels        = ReadOnlyTicketSource{}
	_ repoport.LabelLister            = (*RepoHost)(nil)
	_ trackerport.TicketByRemoteID    = (*TicketSource)(nil)
	_ trackerport.TicketSource        = ReadOnlyTicketSource{}
)
