// Package acpagent adapts the AgentRunner port to any coding agent that
// speaks the Agent Client Protocol, hosted by the workspace sidecar
// (internal/workspace/sidecar). One runner, every ACP harness: opencode (`opencode
// acp`), codex (`codex-acp`), and anything else that speaks the protocol. A
// harness kind contributes only a Profile — how to start it and how a flow's
// agent maps onto it.
//
// What this buys over one-shot CLI invocations:
//   - the transcript streams as it happens (message text, tool calls with
//     their input/output, plans), normalized by the protocol, not scraped;
//   - the agent process and its session outlive a turn, so a human message
//     is delivered into the SAME session, at the end of the turn, and an
//     ask_human tool call can simply block;
//   - the process outlives the engine: after a restart, Reattach follows the
//     turn still in flight instead of restarting it.
package acpagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/sidecar"
)

// Profile is what one harness contributes.
type Profile struct {
	// Harness names the harness in errors ("opencode").
	Harness string
	// Command is the shell command that starts the agent speaking ACP on
	// stdio ("opencode acp"). It runs in the repo after provider.env is
	// sourced, as the workspace user.
	Command string
	// Mode maps a stage's agent to the ACP session mode, "" for none
	// (opencode's modes ARE its agents; codex has no named agents).
	Mode func(spec agentport.AgentSpec) string
	// Preamble, when set, is prepended to a NEW session's first prompt —
	// the role prompt, for harnesses with nowhere else to put it.
	Preamble func(ctx context.Context, env envport.EnvID, spec agentport.AgentSpec) (string, error)
	// MCPServers ride EVERY session, ahead of the stage's own — for a
	// harness that reads no MCP config file in ACP mode (omp), this is the
	// only way ask_human reaches it.
	MCPServers []agentport.MCPServer
	// ReadOnlyBy says how the harness honours a read-only session
	// (agentport.AgentInput.ReadOnly, the Ask pane's): ReadOnlyByMode puts the
	// session in ReadOnlyMode; ReadOnlyByAgent relies on the agent
	// definition the engine prepared (its mutating tools denied);
	// ReadOnlyByProcess runs the session in a SEPARATE agent process started
	// with ReadOnlyCommand — a command line that loads no mutating tool
	// (omp's --tools). "" = the harness cannot promise it, and the engine
	// keeps Ask off for it. A read-only session never gets the profile's own
	// MCP servers either (ask_human): it answers, it does not ask.
	ReadOnlyBy      string
	ReadOnlyMode    string
	ReadOnlyCommand string
	// OptionArgs renders a stage's harness options
	// (agentport.AgentInput.HarnessOptions) into arguments appended to
	// Command, first writing any file they name. The result must be a pure
	// function of the options: the sidecar keeps one process per command
	// line, so the same options must reach the same process on every Run,
	// Resume and Reattach. nil: the harness takes none.
	OptionArgs func(ctx context.Context, env envport.EnvID, opts map[string]string) (string, error)
}

// How a Profile honours a read-only session.
const (
	ReadOnlyByMode    = "mode"
	ReadOnlyByAgent   = "agent"
	ReadOnlyByProcess = "process"
)

// CanReadOnly reports whether the harness can run a session that cannot
// change the workspace (agentport.ReadOnlyCapable).
func (r *Runner) CanReadOnly() bool { return r.p.ReadOnlyBy != "" }

// TakesHarnessOptions reports whether the harness can apply a stage's
// harness options (agentport.HarnessOptionsCapable).
func (r *Runner) TakesHarnessOptions() bool { return r.p.OptionArgs != nil }

type Runner struct {
	envp envport.EnvProvisioner
	p    Profile
	// cancelGrace bounds how long a cancelled turn may take to wind down
	// before the runner gives up on it. A var for tests.
	cancelGrace time.Duration
}

func New(envp envport.EnvProvisioner, p Profile) *Runner {
	return &Runner{envp: envp, p: p, cancelGrace: 30 * time.Second}
}

// envPrelude loads the engine-written credentials into the agent's
// environment, exactly as the one-shot invocations did.
const envPrelude = `set -a; [ -f /apothecary/provider.env ] && . /apothecary/provider.env; ` +
	`[ -s /apothecary/proxy.env ] && . /apothecary/proxy.env; set +a; `

func (r *Runner) client(ctx context.Context, env envport.EnvID) (*sidecar.Client, error) {
	sc, ok := r.envp.(envport.Sidecar)
	if !ok {
		return nil, fmt.Errorf("%s: this workspace provisioner cannot host the agent sidecar", r.p.Harness)
	}
	conn, err := sc.Sidecar(ctx, env)
	if err != nil {
		return nil, fmt.Errorf("%s: start workspace sidecar: %w", r.p.Harness, err)
	}
	return sidecar.New(conn), nil
}

// start launches (or reuses) the harness process a session runs in: the
// read-only command line's own process for a read-only session, when that
// is how the profile promises read-only; otherwise the command line with
// the stage's harness options — each distinct set its own process.
func (r *Runner) start(ctx context.Context, c *sidecar.Client, env envport.EnvID, in agentport.AgentInput) (sidecar.StartResponse, error) {
	cmd := r.p.Command
	switch {
	case in.ReadOnly && r.p.ReadOnlyBy == ReadOnlyByProcess:
		cmd = r.p.ReadOnlyCommand
	case !in.ReadOnly && len(in.HarnessOptions) > 0:
		if r.p.OptionArgs == nil {
			return sidecar.StartResponse{}, fmt.Errorf("%s: this harness takes no harness options", r.p.Harness)
		}
		args, err := r.p.OptionArgs(ctx, env, in.HarnessOptions)
		if err != nil {
			return sidecar.StartResponse{}, fmt.Errorf("%s: harness options: %w", r.p.Harness, err)
		}
		cmd += " " + args
	}
	st, err := c.Start(ctx, sidecar.StartRequest{Argv: []string{"bash", "-c", envPrelude + "exec " + cmd}})
	if err != nil {
		return st, fmt.Errorf("%s: start agent: %w", r.p.Harness, err)
	}
	return st, nil
}

// mcpServers maps a stage's MCP servers onto the session: ACP carries them
// on session/new and session/load, so they belong to the session — the
// agent's — rather than to a config file every agent in the workspace
// reads. A remote server needs the agent to say it takes one (initialize:
// agentCapabilities.mcpCapabilities.http); one that does not is refused
// here, before the session, rather than silently dropped by the agent.
func (r *Runner) mcpServers(init json.RawMessage, stage []agentport.MCPServer, readOnly bool) ([]sidecar.MCPServer, error) {
	servers := stage
	if !readOnly {
		servers = append(slices.Clone(r.p.MCPServers), stage...)
	}
	if len(servers) == 0 {
		return nil, nil
	}
	for _, m := range stage {
		for _, own := range r.p.MCPServers {
			if m.Name == own.Name {
				return nil, fmt.Errorf("%s: mcp server %q is the harness's own; name the flow's server something else", r.p.Harness, m.Name)
			}
		}
	}
	var caps struct {
		AgentCapabilities struct {
			MCPCapabilities struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(init, &caps)
	out := make([]sidecar.MCPServer, 0, len(servers))
	for _, m := range servers {
		if m.URL != "" {
			if !caps.AgentCapabilities.MCPCapabilities.HTTP {
				return nil, fmt.Errorf("%s: mcp server %q is remote (url), and this harness takes only local (command) MCP servers", r.p.Harness, m.Name)
			}
			out = append(out, sidecar.MCPServer{Name: m.Name, URL: m.URL, Headers: pairs(m.Headers)})
			continue
		}
		if len(m.Command) == 0 {
			return nil, fmt.Errorf("%s: mcp server %q has neither a command nor a url", r.p.Harness, m.Name)
		}
		out = append(out, sidecar.MCPServer{Name: m.Name, Command: m.Command[0], Args: m.Command[1:], Env: pairs(m.Env)})
	}
	return out, nil
}

// pairs lists a map as ACP's name/value pairs, in name order.
func pairs(m map[string]string) []sidecar.EnvVar {
	if len(m) == 0 {
		return nil
	}
	out := make([]sidecar.EnvVar, 0, len(m))
	for k, v := range m {
		out = append(out, sidecar.EnvVar{Name: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Runner) Run(ctx context.Context, env envport.EnvID, spec agentport.AgentSpec, in agentport.AgentInput) (agentport.AgentResult, error) {
	c, err := r.client(ctx, env)
	if err != nil {
		return agentport.AgentResult{}, err
	}
	st, err := r.start(ctx, c, env, in)
	if err != nil {
		return agentport.AgentResult{}, err
	}
	mcp, err := r.mcpServers(st.Init, in.MCPServers, in.ReadOnly)
	if err != nil {
		return agentport.AgentResult{}, err
	}
	mode := ""
	if r.p.Mode != nil {
		mode = r.p.Mode(spec)
	}
	if in.ReadOnly && r.p.ReadOnlyBy == ReadOnlyByMode {
		mode = r.p.ReadOnlyMode
	}
	// Held: the session starts muted, and is unmuted only just before it is
	// driven. One this never gets the id of (the request cancelled or timed
	// out before the answer came) or never drives stays muted: the engine
	// has no id to mute it by.
	sess, err := c.Session(ctx, sidecar.SessionRequest{Proc: st.Proc, Mode: mode, Model: spec.Model, MCPServers: mcp, ReadOnly: in.ReadOnly, Held: true})
	if err != nil {
		return agentport.AgentResult{}, fmt.Errorf("%s: %w", r.p.Harness, err)
	}
	s := agentport.SessionID(sess.SessionID)
	prompt := in.Prompt
	if r.p.Preamble != nil {
		pre, err := r.p.Preamble(ctx, env, spec)
		if err != nil {
			return agentport.AgentResult{Session: s}, err
		}
		prompt = pre + prompt
	}
	if err := r.unmute(ctx, c, s); err != nil {
		return agentport.AgentResult{Session: s}, err
	}
	return r.drive(ctx, c, st.Proc, sess.SessionID, sess.CostUSD, prompt, "", "", in)
}

func (r *Runner) Resume(ctx context.Context, env envport.EnvID, s agentport.SessionID, in agentport.AgentInput) (agentport.AgentResult, error) {
	if s == "" {
		return agentport.AgentResult{}, fmt.Errorf("%s resume: no session recorded for this stage", r.p.Harness)
	}
	c, err := r.client(ctx, env)
	if err != nil {
		return agentport.AgentResult{}, err
	}
	st, err := r.start(ctx, c, env, in)
	if err != nil {
		return agentport.AgentResult{}, err
	}
	mcp, err := r.mcpServers(st.Init, in.MCPServers, in.ReadOnly)
	if err != nil {
		return agentport.AgentResult{Session: s}, err
	}
	// Live in the process: a no-op (but for a model switch asked for).
	// Otherwise (the container restarted, the harness was swapped) the agent
	// reloads it from its own store — with the stage's MCP servers again,
	// which a reloaded session does not keep, its mode, and read-only again
	// if it was.
	spec := agentport.AgentSpec{Model: in.Model}
	if in.Attempt != nil {
		spec = *in.Attempt
	}
	req := sidecar.SessionRequest{SessionID: string(s), Proc: st.Proc, MCPServers: mcp, ReadOnly: in.ReadOnly, Model: spec.Model, Held: true}
	if r.p.Mode != nil {
		req.Mode = r.p.Mode(spec)
	}
	if in.ReadOnly && r.p.ReadOnlyBy == ReadOnlyByMode {
		req.Mode = r.p.ReadOnlyMode
	}
	sess, err := c.Session(ctx, req)
	if err != nil {
		return agentport.AgentResult{Session: s}, fmt.Errorf("%s: resume session: %w: %w", r.p.Harness, agentport.ErrSessionGone, err)
	}
	// Unmuted only now, about to be driven: a setup that failed above leaves
	// s muted, whatever the engine opens in its place.
	if err := r.unmute(ctx, c, s); err != nil {
		return agentport.AgentResult{Session: s}, err
	}
	return r.drive(ctx, c, st.Proc, sess.SessionID, sess.CostUSD, in.Prompt, "", "", in)
}

// attachable finds what Reattach would follow: the turn of s in flight, or
// the last turn of s that ran after cursor (it may have finished while the
// engine was down — its events are still in the sidecar's buffer).
func (r *Runner) attachable(ctx context.Context, c *sidecar.Client, s, cursor string) (turn string, cost float64, ok bool) {
	st, err := c.Status(ctx)
	if err != nil {
		return "", 0, false
	}
	if t := st.Turn(s); t != nil {
		return t.ID, st.Sessions[s], true
	}
	boot, seq, okc := sidecar.ParseCursor(cursor)
	if !okc {
		boot, seq = st.Boot, 0
	}
	if boot != st.Boot {
		return "", 0, false // the sidecar restarted: nothing of that turn survives
	}
	evs, err := c.Buffered(ctx, boot, seq)
	if err != nil {
		return "", 0, false
	}
	for _, ev := range evs {
		if ev.Session == s && ev.Turn != "" && (ev.Type == "turn_start" || ev.Type == "turn_end") {
			turn = ev.Turn
		}
	}
	return turn, st.Sessions[s], turn != ""
}

func (r *Runner) Reattachable(ctx context.Context, env envport.EnvID, s agentport.SessionID, cursor string) (string, bool) {
	if s == "" {
		return "", false
	}
	c, err := r.client(ctx, env)
	if err != nil {
		return "", false
	}
	turn, _, ok := r.attachable(ctx, c, string(s), cursor)
	return turn, ok
}

func (r *Runner) Reattach(ctx context.Context, env envport.EnvID, s agentport.SessionID, cursor string, in agentport.AgentInput) (agentport.AgentResult, bool, error) {
	if s == "" {
		return agentport.AgentResult{}, false, nil
	}
	c, err := r.client(ctx, env)
	if err != nil {
		return agentport.AgentResult{}, false, nil
	}
	turn, cost, ok := r.attachable(ctx, c, string(s), cursor)
	if !ok {
		return agentport.AgentResult{Session: s}, false, nil
	}
	// The process is the one the turn runs in (a reuse); its id keeps
	// another harness's exit out of this session's transcript.
	st, err := r.start(ctx, c, env, in)
	if err != nil {
		return agentport.AgentResult{Session: s}, false, nil
	}
	// Unmuted only now, about to be driven: a failure above leaves s muted.
	if err := r.unmute(ctx, c, s); err != nil {
		return agentport.AgentResult{Session: s}, true, err
	}
	// Spend before the cursor was already banked by the engine; what the
	// session cost meanwhile is not recoverable, so this undercounts by at
	// most the turn's own spend up to the restart.
	res, err := r.drive(ctx, c, st.Proc, string(s), cost, "", turn, cursor, in)
	return res, true, err
}

// AgentModels opens a throwaway session and returns the models the agent
// advertises for it. An agent that advertises none returns an empty list
// with no error — callers treat that as "cannot check".
func (r *Runner) AgentModels(ctx context.Context, env envport.EnvID) ([]string, error) {
	c, err := r.client(ctx, env)
	if err != nil {
		return nil, err
	}
	st, err := r.start(ctx, c, env, agentport.AgentInput{})
	if err != nil {
		return nil, err
	}
	// Held, and never driven: the throwaway session stays muted.
	sess, err := c.Session(ctx, sidecar.SessionRequest{Proc: st.Proc, Held: true})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.p.Harness, err)
	}
	return sess.Models, nil
}

func (r *Runner) StopAgent(ctx context.Context, env envport.EnvID) error {
	c, err := r.client(ctx, env)
	if err != nil {
		return err
	}
	return c.Stop(ctx)
}

// MuteSession mutes s between its stage's turns (agentport.SessionMuter):
// the sidecar keeps it, its process and its history, and lets it take no
// turn until Resume or Reattach drive it again.
func (r *Runner) MuteSession(ctx context.Context, env envport.EnvID, s agentport.SessionID) error {
	if s == "" {
		return nil
	}
	c, err := r.client(ctx, env)
	if err != nil {
		return err
	}
	if err := c.Mute(ctx, string(s), true); err != nil {
		if sidecar.IsNoRoute(err) {
			return fmt.Errorf("%s: %w: %w", r.p.Harness, agentport.ErrCannotMute, err)
		}
		return fmt.Errorf("%s: mute session: %w", r.p.Harness, err)
	}
	return nil
}

// unmute lifts MuteSession before s is driven. A sidecar that predates
// muting muted nothing, and is not asked.
func (r *Runner) unmute(ctx context.Context, c *sidecar.Client, s agentport.SessionID) error {
	if err := c.Mute(ctx, string(s), false); err != nil && !sidecar.IsNoRoute(err) {
		return fmt.Errorf("%s: unmute session: %w", r.p.Harness, err)
	}
	return nil
}

// outOfTurnNotice says what a muted session tried when another agent's
// message woke it: its turn was cancelled, and it changed nothing it was
// allowed to.
func outOfTurnNotice(ev sidecar.Event) string {
	tried := "to take a turn"
	if ev.Tool != nil && ev.Tool.Title != "" {
		tried = "to run " + strconv.Quote(ev.Tool.Title)
	}
	return fmt.Sprintf("Agent session %s, muted between its stage's turns, woke on its own (another agent's message) and tried %s; its turn was cancelled.", ev.Session, tried)
}

// gapNotice says that events of this session fell out of the sidecar's
// buffer before the engine read them: the record of the session lacks them.
// The sidecar's gap text ends with how many ("…: N"); an older one's does
// not.
func gapNotice(ev sidecar.Event) string {
	dropped := "events"
	if _, n, ok := strings.Cut(ev.Text, ": "); ok {
		if k, err := strconv.Atoi(n); err == nil && k > 0 {
			dropped = strconv.Itoa(k) + " events"
		}
	}
	return "The workspace sidecar's buffer dropped " + dropped + ": this part of the session is missing from the record."
}

func newTurnID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "t" + hex.EncodeToString(b)
}

// stream follows the sidecar's event stream from a position, reconnecting
// across dropped connections (an engine-side hiccup, not the agent's).
type stream struct {
	c    *sidecar.Client
	ctx  context.Context
	boot string
	seq  int64
}

// errSidecarRestarted: the sidecar itself restarted, so the turn in flight
// (and its agent process) is gone.
var errSidecarRestarted = errors.New("the workspace sidecar restarted mid-turn")

// pump delivers events to out until ctx ends; a fatal error goes to errc.
func (s *stream) pump(out chan<- sidecar.Event, errc chan<- error) {
	failures := 0
	for {
		evs, errs, err := s.c.Events(s.ctx, s.boot, s.seq)
		if err == nil {
			for ev := range evs {
				failures = 0
				if ev.Type == "gap" && s.boot != "" && ev.Boot != s.boot {
					errc <- errSidecarRestarted
					return
				}
				if ev.Boot != "" {
					s.boot = ev.Boot
				}
				if ev.Seq > 0 {
					s.seq = ev.Seq
				}
				select {
				case out <- ev:
				case <-s.ctx.Done():
					return
				}
			}
			<-errs
		}
		if s.ctx.Err() != nil {
			return
		}
		failures++
		if failures > 30 {
			errc <- errors.New("lost the agent's event stream")
			return
		}
		select {
		case <-time.After(time.Second):
		case <-s.ctx.Done():
			return
		}
	}
}

// drive runs turns in one session until the agent has nothing left to do:
// the first turn is text (or, when attaching, the turn already in flight),
// and each human message queued meanwhile becomes the next turn. It can stop
// a turn: it takes up a forced take-over's request to stop the turn in
// flight (Inbox.StopTurn) and cancels that turn alone: its end is then any
// turn's end, and the session waits on the holder. proc is the agent process
// the session runs in: another process's exit (a second harness in the same
// workspace) is not this session's news.
func (r *Runner) drive(ctx context.Context, c *sidecar.Client, proc, sid string, costBase float64,
	text, attachTurn, cursor string, in agentport.AgentInput) (agentport.AgentResult, error) {
	res := agentport.AgentResult{Session: agentport.SessionID(sid)}
	cost := costBase
	done := func(err error) (agentport.AgentResult, error) {
		res.Usage.CostUSD = cost - costBase
		return res, err
	}

	// The stream outlives ctx by the cancel grace, so a cancelled turn can
	// still be followed to its end (its usage is real spend).
	sctx, cancelStream := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelStream()
	st := &stream{c: c, ctx: sctx}
	if b, seq, ok := sidecar.ParseCursor(cursor); ok && attachTurn != "" {
		st.boot, st.seq = b, seq
	} else {
		status, err := c.Status(ctx)
		if err != nil {
			return done(fmt.Errorf("%s: sidecar status: %w", r.p.Harness, err))
		}
		st.boot, st.seq = status.Boot, status.LastSeq
		if attachTurn != "" {
			st.seq = 0 // no recorded position: replay the whole buffer for this session
		}
	}
	evc := make(chan sidecar.Event, 64)
	perr := make(chan error, 1)
	go st.pump(evc, perr)

	var wake <-chan struct{}
	if in.Inbox != nil {
		wake = in.Inbox.Wake()
	}
	emit := func(ev agentport.AgentEvent) {
		if in.Events != nil {
			in.Events(ev)
		}
	}
	emit(agentport.AgentEvent{Kind: agentport.AgentEvSession, Text: sid})
	// Output is what the agent SAID — its message text, turn by turn: the
	// stage log and the on_fail feed, as the one-shot CLIs' text was.
	var said []string
	var saying strings.Builder
	flushSaid := func() {
		if t := strings.TrimSpace(saying.String()); t != "" {
			said = append(said, t)
		}
		saying.Reset()
	}
	done = func(err error) (agentport.AgentResult, error) {
		flushSaid()
		res.Usage.CostUSD = cost - costBase
		res.Output = strings.Join(said, "\n\n")
		if err != nil && res.Output == "" {
			res.Output = err.Error()
		}
		return res, err
	}
	ctxDone := ctx.Done()
	cancelled := false
	stopping := false // a take-over asked to stop the turn in flight
	var deadline <-chan time.Time
	// askStop asks the agent to stop its turn without blocking the loop: the
	// request and the turn's wind-down share the one cancelGrace deadline, so
	// a wedged /agent/cancel cannot hold up a turn_end; the next prompt waits
	// for its answer (bounded by the same grace). stopRes carries the answer.
	var stopRes <-chan error
	askStop := func() {
		res := make(chan error, 1)
		rctx, release := context.WithTimeout(sctx, r.cancelGrace)
		go func() {
			defer release()
			res <- c.Cancel(rctx, sid)
		}()
		stopRes = res
		deadline = time.After(r.cancelGrace)
	}
	lastWasTool := false
	for {
		turn := attachTurn
		attachTurn = ""
		if turn == "" {
			if cancelled {
				return done(ctx.Err())
			}
			turn = newTurnID()
			if err := c.Prompt(ctx, sidecar.PromptRequest{SessionID: sid, Turn: turn, Text: text}); err != nil {
				return done(fmt.Errorf("%s: prompt: %w", r.p.Harness, err))
			}
		}
		res.TurnsUsed++
		turnCost := cost
		var end *sidecar.Event
		for end == nil {
			select {
			case err := <-perr:
				if errors.Is(err, errSidecarRestarted) {
					emit(agentport.AgentEvent{Kind: agentport.AgentEvNotice, Text: "The workspace sidecar restarted; the turn in flight was lost."})
				}
				return done(fmt.Errorf("%s: %w", r.p.Harness, err))
			case <-ctxDone:
				// Cancelled by the engine (timeout, park, abort): ask the
				// agent to stop, then follow the turn to its end for a while.
				ctxDone, cancelled = nil, true
				askStop()
			case <-wake:
				// A forced take-over: stop this turn, keep the session —
				// unless a question the turn raised first keeps it. A wake
				// for anything else is read again at the turn's end.
				if !stopping && !cancelled && in.Inbox.StopTurn(turn) {
					stopping = true
					askStop()
				}
			case err := <-stopRes:
				stopRes = nil
				// A take-over whose stop the agent refused fails now rather
				// than at the deadline. An engine cancel follows the turn on
				// regardless, as it always has.
				if err != nil && stopping && !cancelled {
					return done(fmt.Errorf("%s: could not stop the turn for the take-over: %w", r.p.Harness, err))
				}
			case <-deadline:
				if !cancelled {
					return done(fmt.Errorf("%s: turn did not stop within %s of the take-over", r.p.Harness, r.cancelGrace))
				}
				return done(fmt.Errorf("%s: turn did not end within %s of being cancelled", r.p.Harness, r.cancelGrace))
			case ev := <-evc:
				if ev.Type == "gap" {
					// The same sidecar, but this reader fell behind its
					// buffer (a restarted one ended the turn in pump).
					emit(agentport.AgentEvent{Kind: agentport.AgentEvNotice, Text: gapNotice(ev)})
					continue
				}
				if ev.Type == "out_of_turn" {
					// Whichever session it was — another stage's,
					// muted — what it tried is this attempt's news.
					emit(agentport.AgentEvent{Kind: agentport.AgentEvNotice, Text: outOfTurnNotice(ev), Cursor: sidecar.Cursor(ev.Boot, ev.Seq)})
					continue
				}
				if ev.Session != "" && ev.Session != sid {
					continue // another session's traffic (a previous stage's leftovers)
				}
				cur := sidecar.Cursor(ev.Boot, ev.Seq)
				switch ev.Type {
				case "message", "thought":
					if lastWasTool {
						res.TurnsUsed++ // a new model step after tool results
						lastWasTool = false
					}
					kind := agentport.AgentEvMessage
					if ev.Type == "thought" {
						kind = agentport.AgentEvThought
					} else {
						saying.WriteString(ev.Text)
					}
					emit(agentport.AgentEvent{Kind: kind, Turn: ev.Turn, Text: ev.Text, Cursor: cur})
				case "tool_call", "tool_update":
					if !lastWasTool {
						flushSaid()
					}
					lastWasTool = true
					emit(agentport.AgentEvent{Kind: agentport.AgentEvTool, Turn: ev.Turn, Tool: toTool(ev.Tool), Cursor: cur})
				case "permission":
					emit(agentport.AgentEvent{Kind: agentport.AgentEvPermission, Turn: ev.Turn, Tool: toTool(ev.Tool), Text: ev.Text, Cursor: cur})
				case "plan":
					var plan []agentport.AgentPlanEntry
					for _, p := range ev.Plan {
						plan = append(plan, agentport.AgentPlanEntry{Content: p.Content, Status: p.Status, Priority: p.Priority})
					}
					emit(agentport.AgentEvent{Kind: agentport.AgentEvPlan, Turn: ev.Turn, Plan: plan, Cursor: cur})
				case "usage":
					if ev.CostUSD != nil {
						cost = *ev.CostUSD
					}
				case "turn_start":
					if ev.Turn == turn {
						emit(agentport.AgentEvent{Kind: agentport.AgentEvTurnStart, Turn: turn, Cursor: cur})
					}
				case "agent_exit":
					if ev.Proc != "" && proc != "" && ev.Proc != proc {
						continue
					}
					msg := strings.TrimSpace(ev.Error)
					if t := strings.TrimSpace(ev.Text); t != "" {
						msg += "\n" + shell.Tail(t, 2000)
					}
					emit(agentport.AgentEvent{Kind: agentport.AgentEvNotice, Text: msg, Cursor: cur})
				case "turn_end":
					if ev.Turn == turn {
						e := ev
						end = &e
						// What this one turn spent, for the engine's account
						// of the turns a take-over prompted.
						spent := &agentport.Usage{CostUSD: cost - turnCost}
						if u := ev.Usage; u != nil {
							spent.InputTokens = int(u.InputTokens + u.CachedWriteTokens)
							spent.OutputTokens = int(u.OutputTokens + u.ThoughtTokens)
						}
						emit(agentport.AgentEvent{Kind: agentport.AgentEvTurnEnd, Turn: turn, StopReason: ev.StopReason,
							Error: ev.Error, Cursor: cur, Usage: spent})
					}
				}
			}
		}
		if u := end.Usage; u != nil {
			res.Usage.InputTokens += int(u.InputTokens + u.CachedWriteTokens)
			res.Usage.OutputTokens += int(u.OutputTokens + u.ThoughtTokens)
		}
		if end.StopReason == "error" {
			return done(fmt.Errorf("%s: %s", r.p.Harness, end.Error))
		}
		if cancelled {
			return done(ctx.Err())
		}
		if stopping {
			// Stopped for the holder: carry on as at any turn's end, once
			// the stop request has its answer. /agent/cancel names the
			// session, not the turn: a request still on its way (the turn
			// ended on its own first) would stop the holder's next turn.
			if stopRes != nil {
				select {
				case err := <-stopRes:
					if err != nil {
						return done(fmt.Errorf("%s: could not stop the turn for the take-over: %w", r.p.Harness, err))
					}
				case <-ctxDone:
					return done(ctx.Err())
				case err := <-perr:
					return done(fmt.Errorf("%s: %w", r.p.Harness, err))
				}
			}
			stopping, deadline, stopRes = false, nil, nil
		}
		if in.Inbox == nil {
			return done(nil)
		}
		msgs := in.Inbox.Take()
		for len(msgs) == 0 {
			if !in.Inbox.Held() {
				// One last look: a release queues the handback and lets go
				// in the same breath, and the runner must not miss it.
				if msgs = in.Inbox.Take(); len(msgs) == 0 {
					return done(nil)
				}
				break
			}
			// A human holds the session: the turn's end is not the task's
			// end. Wait for their next word, or the release.
			select {
			case <-wake:
			case <-ctxDone:
				return done(ctx.Err())
			case err := <-perr:
				return done(fmt.Errorf("%s: %w", r.p.Harness, err))
			}
			msgs = in.Inbox.Take()
		}
		text = FormatMessages(msgs)
		emit(agentport.AgentEvent{Kind: agentport.AgentEvUserMessage, Messages: msgs, Text: text})
	}
}

// FormatMessages renders human messages as the agent's next prompt. Text
// the engine composed (Verbatim — the handback that ends a take-over)
// follows the human's, as it is.
func FormatMessages(msgs []agentport.UserMessage) string {
	var human []agentport.UserMessage
	var verbatim []string
	for _, m := range msgs {
		if m.Verbatim {
			verbatim = append(verbatim, m.Text)
		} else {
			human = append(human, m)
		}
	}
	var b strings.Builder
	switch len(human) {
	case 0:
	case 1:
		b.WriteString("Message from the human operator:\n\n" + human[0].Text)
	default:
		b.WriteString("Messages from the human operator:\n")
		for i, m := range human {
			fmt.Fprintf(&b, "\n%d. %s\n", i+1, m.Text)
		}
	}
	for _, v := range verbatim {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(v)
	}
	return b.String()
}

func toTool(t *sidecar.Tool) *agentport.AgentTool {
	if t == nil {
		return nil
	}
	out := &agentport.AgentTool{ID: t.ID, Title: t.Title, Kind: t.Kind, Status: t.Status,
		Input: t.Input, Output: t.Output, Locations: t.Locations}
	for _, d := range t.Diffs {
		out.Diffs = append(out.Diffs, agentport.AgentDiff{Path: d.Path, OldText: d.OldText, NewText: d.NewText})
	}
	if c := t.Cut; c != nil {
		out.Cut = &agentport.ToolCut{Spool: c.Spool, InputBytes: c.InputBytes, OutputBytes: c.OutputBytes}
		for _, d := range c.Diffs {
			out.Cut.Diffs = append(out.Cut.Diffs, agentport.DiffCut{OldBytes: d.OldBytes, NewBytes: d.NewBytes})
		}
	}
	return out
}

var (
	_ agentport.AgentRunner      = (*Runner)(nil)
	_ agentport.AgentReattacher  = (*Runner)(nil)
	_ agentport.AgentStopper     = (*Runner)(nil)
	_ agentport.AgentModelLister = (*Runner)(nil)
)
