package main

// The sidecar's agent host: it owns ONE long-lived coding agent process per
// workspace and speaks the Agent Client Protocol (ACP, JSON-RPC 2.0 over the
// agent's stdio, one message per line) to it. Everything the engine knows
// about a running agent comes through here, normalized into one small event
// vocabulary — the same for every harness, because ACP already is.
//
// The engine drives it (start, session new/load, prompt, cancel) and follows
// its event stream; the host never decides what to do next. What it DOES own
// is the process: a turn keeps running when the engine restarts, and the
// buffered events let the engine pick the stream up where it left off.

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

// --- JSON-RPC over stdio ------------------------------------------------------

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		if data := tailStr(string(e.Data), 300); data != "" {
			return fmt.Sprintf("%s (%d): %s", e.Message, e.Code, data)
		}
	}
	return fmt.Sprintf("%s (%d)", e.Message, e.Code)
}

type rpcResult struct {
	result json.RawMessage
	err    error
}

type rpcFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcConn is a bidirectional JSON-RPC peer: we call the agent (initialize,
// session/*), and the agent calls us (session/update notifications,
// session/request_permission and elicitation/create requests).
type rpcConn struct {
	w      io.Writer
	wmu    sync.Mutex
	nextID atomic.Int64

	pmu     sync.Mutex
	pending map[int64]chan rpcResult
	closed  bool
	// serving holds the agent's requests in flight, by id: their channel
	// closes when the agent cancels one ($/cancel_request) or goes away, so
	// a handler that waits — a question waiting on the human — stops.
	serving map[string]chan struct{}

	onNotify func(method string, params json.RawMessage)
	// onRequest answers a request; done closes when it is cancelled.
	onRequest func(method string, params json.RawMessage, done <-chan struct{}) (any, *rpcError)
}

func newRPCConn(w io.Writer) *rpcConn {
	return &rpcConn{w: w, pending: map[int64]chan rpcResult{}, serving: map[string]chan struct{}{}}
}

// cancelServing stops the handler of the agent's request id, if it runs.
func (c *rpcConn) cancelServing(id string) {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if ch, ok := c.serving[id]; ok {
		close(ch)
		delete(c.serving, id)
	}
}

func (c *rpcConn) write(f rpcFrame) error {
	f.JSONRPC = "2.0"
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(data, '\n'))
	return err
}

// call sends a request and waits for its response (or the connection dying).
// There is deliberately no timeout here: session/prompt legitimately runs for
// as long as the agent works. Callers that need one cancel via done.
func (c *rpcConn) call(method string, params any, done <-chan struct{}) (json.RawMessage, error) {
	wait, err := c.send(method, params)
	if err != nil {
		return nil, err
	}
	return wait(done)
}

// send writes a request and returns the wait for its response, so a caller
// can order what it writes next after the request (a cancel after the
// prompt it cancels) without waiting for the answer.
func (c *rpcConn) send(method string, params any) (wait func(done <-chan struct{}) (json.RawMessage, error), err error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	id := c.nextID.Add(1)
	ch := make(chan rpcResult, 1)
	c.pmu.Lock()
	if c.closed {
		c.pmu.Unlock()
		return nil, errAgentGone
	}
	c.pending[id] = ch
	c.pmu.Unlock()
	if err := c.write(rpcFrame{ID: json.RawMessage(fmt.Sprint(id)), Method: method, Params: raw}); err != nil {
		c.pmu.Lock()
		delete(c.pending, id)
		c.pmu.Unlock()
		return nil, err
	}
	return func(done <-chan struct{}) (json.RawMessage, error) {
		select {
		case r := <-ch:
			return r.result, r.err
		case <-done:
			c.pmu.Lock()
			delete(c.pending, id)
			c.pmu.Unlock()
			return nil, errors.New(method + ": abandoned")
		}
	}, nil
}

func (c *rpcConn) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(rpcFrame{Method: method, Params: raw})
}

var errAgentGone = errors.New("agent process is not running")

// readLoop dispatches frames until the agent's stdout closes. Lines can be
// large (a whole file read back as a tool result), hence a Reader, not a
// Scanner with a line cap.
func (c *rpcConn) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			c.dispatch(line)
		}
		if err != nil {
			break
		}
	}
	c.pmu.Lock()
	c.closed = true
	for id, ch := range c.pending {
		ch <- rpcResult{err: errAgentGone}
		delete(c.pending, id)
	}
	for id, ch := range c.serving {
		close(ch)
		delete(c.serving, id)
	}
	c.pmu.Unlock()
}

func (c *rpcConn) dispatch(line []byte) {
	var f rpcFrame
	if err := json.Unmarshal(line, &f); err != nil {
		return // agents print the odd non-JSON log line on stdout; skip it
	}
	hasID := len(f.ID) > 0 && string(f.ID) != "null"
	switch {
	case f.Method != "" && hasID: // a request from the agent
		key := string(f.ID)
		done := make(chan struct{})
		c.pmu.Lock()
		c.serving[key] = done
		c.pmu.Unlock()
		go func() {
			defer func() {
				c.pmu.Lock()
				if c.serving[key] == done {
					delete(c.serving, key)
				}
				c.pmu.Unlock()
			}()
			var result any
			var rerr *rpcError
			if c.onRequest != nil {
				result, rerr = c.onRequest(f.Method, f.Params, done)
			} else {
				rerr = &rpcError{Code: -32601, Message: "method not found"}
			}
			if rerr != nil {
				_ = c.write(rpcFrame{ID: f.ID, Error: rerr})
				return
			}
			raw, _ := json.Marshal(result)
			_ = c.write(rpcFrame{ID: f.ID, Result: raw})
		}()
	case f.Method == "$/cancel_request": // the agent gave up on one of its requests
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(f.Params, &p) == nil {
			c.cancelServing(string(p.RequestID))
		}
	case f.Method != "": // a notification
		if c.onNotify != nil {
			c.onNotify(f.Method, f.Params)
		}
	case hasID: // a response to one of our calls
		var id int64
		if err := json.Unmarshal(f.ID, &id); err != nil {
			return
		}
		c.pmu.Lock()
		ch, ok := c.pending[id]
		delete(c.pending, id)
		c.pmu.Unlock()
		if !ok {
			return
		}
		if f.Error != nil {
			ch <- rpcResult{err: f.Error}
		} else {
			ch <- rpcResult{result: f.Result}
		}
	}
}

// --- normalized events ----------------------------------------------------------

// sideEvent is the one vocabulary the engine consumes, whatever the agent.
// The engine mirrors this type (internal/workspace/sidecar); keep the two in step.
type sideEvent struct {
	Seq     int64     `json:"seq"`
	Boot    string    `json:"boot"`
	TS      time.Time `json:"ts"`
	Session string    `json:"session,omitempty"`
	Turn    string    `json:"turn,omitempty"`
	// Proc: the agent process an agent_exit is about (several may run).
	Proc string `json:"proc,omitempty"`
	// Type: message | thought | tool_call | tool_update | plan | usage |
	// turn_start | turn_end | permission | agent_exit | gap | out_of_turn
	// (a muted session woke on its own and its turn was cancelled: Proc is
	// its process, Tool the call it opened with, if it did)
	Type    string      `json:"type"`
	Text    string      `json:"text,omitempty"`
	Tool    *toolInfo   `json:"tool,omitempty"`
	Plan    []planEntry `json:"plan,omitempty"`
	CostUSD *float64    `json:"cost_usd,omitempty"` // usage: cumulative for the session
	// ContextUsed/ContextSize: usage — how full the model's context window is.
	ContextUsed int64      `json:"context_used,omitempty"`
	ContextSize int64      `json:"context_size,omitempty"`
	StopReason  string     `json:"stop_reason,omitempty"`
	Error       string     `json:"error,omitempty"`
	Usage       *turnUsage `json:"usage,omitempty"` // turn_end
}

type toolInfo struct {
	ID        string     `json:"id"`
	Title     string     `json:"title,omitempty"`
	Kind      string     `json:"kind,omitempty"`   // read|edit|delete|move|search|execute|think|fetch|other
	Status    string     `json:"status,omitempty"` // pending|in_progress|completed|failed
	Input     string     `json:"input,omitempty"`  // JSON of rawInput, truncated
	Output    string     `json:"output,omitempty"` // text content, truncated
	Locations []string   `json:"locations,omitempty"`
	Diffs     []toolDiff `json:"diffs,omitempty"`
	// Cut: what the size caps cut from this update's payloads, and the
	// spool file keeping the whole of them; nil when nothing was cut.
	Cut *toolCut `json:"cut,omitempty"`
}

// toolCut is what one tool call update lost to the caps: the original byte
// size of each payload cut (0: not cut). Spool is the call's spool file, ""
// when it could not be written (the cut text is then gone for good).
type toolCut struct {
	Spool       string `json:"spool"`
	InputBytes  int    `json:"input_bytes,omitempty"`
	OutputBytes int    `json:"output_bytes,omitempty"`
	// Diffs: one entry per diff of the update, in its order; set only when
	// one of them was cut.
	Diffs []diffCut `json:"diffs,omitempty"`
}

type diffCut struct {
	OldBytes int `json:"old_bytes,omitempty"`
	NewBytes int `json:"new_bytes,omitempty"`
}

type toolDiff struct {
	Path    string `json:"path"`
	OldText string `json:"old_text,omitempty"`
	NewText string `json:"new_text"`
}

type planEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status,omitempty"`
	Priority string `json:"priority,omitempty"`
}

type turnUsage struct {
	InputTokens       int64 `json:"input_tokens,omitempty"`
	OutputTokens      int64 `json:"output_tokens,omitempty"`
	ThoughtTokens     int64 `json:"thought_tokens,omitempty"`
	CachedReadTokens  int64 `json:"cached_read_tokens,omitempty"`
	CachedWriteTokens int64 `json:"cached_write_tokens,omitempty"`
}

// Size caps: events travel to the engine and (coalesced) into its durable log;
// a tool that cats a megabyte file must not become a megabyte event. What the
// caps cut is spooled whole, up to maxSpoolText per payload: one runaway tool
// must not fill the workspace's disk.
const (
	maxToolText  = 16 << 10
	maxDiffText  = 32 << 10
	maxSpoolText = 8 << 20
	maxEventsBuf = 20000
)

// eventLog is the host's replayable buffer: the engine follows it live and,
// after its own restart, re-reads from the last seq it persisted.
type eventLog struct {
	mu    sync.Mutex
	boot  string
	seq   int64
	buf   []sideEvent
	subs  map[chan struct{}]struct{}
	first int64 // seq of buf[0] (events before it were dropped)
}

func newEventLog() *eventLog {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return &eventLog{boot: hex.EncodeToString(b), subs: map[chan struct{}]struct{}{}, first: 1}
}

func (l *eventLog) emit(ev sideEvent) sideEvent {
	l.mu.Lock()
	l.seq++
	ev.Seq, ev.Boot, ev.TS = l.seq, l.boot, time.Now().UTC()
	l.buf = append(l.buf, ev)
	if len(l.buf) > maxEventsBuf {
		drop := len(l.buf) - maxEventsBuf
		l.buf = append([]sideEvent(nil), l.buf[drop:]...)
		l.first = l.buf[0].Seq
	}
	for ch := range l.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	l.mu.Unlock()
	return ev
}

// since returns the buffered events after seq, and how many were lost
// (dropped from the buffer before the caller read them).
func (l *eventLog) since(after int64) ([]sideEvent, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var lost int64
	if after+1 < l.first && l.seq >= l.first {
		lost = l.first - after - 1
	}
	var out []sideEvent
	for _, ev := range l.buf {
		if ev.Seq > after {
			out = append(out, ev)
		}
	}
	return out, lost
}

func (l *eventLog) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	l.mu.Lock()
	l.subs[ch] = struct{}{}
	l.mu.Unlock()
	return ch, func() {
		l.mu.Lock()
		delete(l.subs, ch)
		l.mu.Unlock()
	}
}

func (l *eventLog) last() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// --- the agent host -----------------------------------------------------------------

// agentHost runs the ACP agent processes of one workspace: one process per
// command line (a harness), any number of sessions on each, and one turn in
// flight per session — so a stage's session and the Ask pane's can work at
// the same time, on the same harness or on two. A session is kept for as
// long as its process lives, its stage's turns over or not: between them
// the engine mutes it (mute), and a muted session takes no turn — a prompt
// is refused, a turn it starts on its own (another session of its process
// woke it) is cancelled and reported as out_of_turn, and it is granted no
// permission and asks no question — until the engine drives it again. The
// engine opens and loads its sessions held (sessionReq.Held): muted from
// the start, until it is about to drive them.
type agentHost struct {
	log *eventLog
	// idle, when set, stops a process no turn has used for that long (the
	// assistant pod's sessions, --agent-idle): the next start relaunches it
	// and the engine loads its session again.
	idle time.Duration
	// spool, when set, is the directory keeping the whole tool payloads
	// the event caps cut (--spool): one file per session and tool call.
	// spoolMu serializes their read-merge-write.
	spool   string
	spoolMu sync.Mutex

	mu       sync.Mutex
	procs    map[string]*agentProc // by id
	sessions map[string]*sessState // by session id
	turns    map[string]*turnState // by session id: one turn per session
}

type agentProc struct {
	id  string // short, what the engine addresses sessions to
	key string // identity of the command line: same key = reuse
	// used is when the engine last addressed the process (unix nanos): the
	// idle exit's clock. idled marks a process the host stopped for idleness.
	used   atomic.Int64
	idled  atomic.Bool
	cmd    *exec.Cmd
	conn   *rpcConn
	init   json.RawMessage
	exited chan struct{}
	stderr *tailBuffer
}

type sessState struct {
	proc    *agentProc
	cwd     string
	costUSD float64
	// readOnly: the session must not change anything (the Ask pane's). The
	// harness is configured not to; this is the backstop for one that asks.
	readOnly bool
	// replaying is set while session/load replays history: those updates are
	// the past, which the engine already has, so they are not re-emitted.
	replaying bool
	// muted: not its stage's turn (mute). outOfTurnAt is when it was last
	// seen acting anyway, what tells one burst of out-of-turn activity from
	// the next for the out_of_turn notice.
	muted       bool
	outOfTurnAt time.Time
}

// outOfTurnBurst: updates of a muted session less than this apart are
// reported as one out_of_turn notice. Each is cancelled all the same.
const outOfTurnBurst = 2 * time.Second

// mute sets whether a session may act. The session, its process and its
// history are left as they are: a muted session is continued exactly as an
// unmuted one is. A session the host does not have is a no-op.
func (h *agentHost) mute(sid string, muted bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st := h.sessions[sid]; st != nil {
		st.muted = muted
		st.outOfTurnAt = time.Time{}
	}
}

// isMuted reports whether a session is muted.
func (h *agentHost) isMuted(sid string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.sessions[sid]
	return st != nil && st.muted
}

type turnState struct {
	id      string
	session string
	since   time.Time
	// produced: the agent said or did something this turn. A turn that ends
	// "normally" having produced nothing usually means the model call failed
	// and the agent only logged it (opencode does exactly this).
	produced   bool
	stderrMark int64
}

func newAgentHost(log *eventLog) *agentHost {
	return &agentHost{log: log, procs: map[string]*agentProc{}, sessions: map[string]*sessState{}, turns: map[string]*turnState{}}
}

// procID names a process by its command line, short enough to travel.
func procID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:6])
}

type startReq struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env,omitempty"`
	Cwd  string            `json:"cwd,omitempty"`
	// Confine starts the process under these Landlock rules (shim confine):
	// the assistant's sessions. Its environment is then Env alone, never the
	// sidecar's own; and the rules are part of the process's identity, so
	// two sessions' rules are two processes.
	Confine *confineSpec `json:"confine,omitempty"`
}

// start launches (or reuses) the agent process for a command line and runs
// ACP initialize. Another command line is another process beside it, not a
// replacement: a harness the Ask pane runs on lives next to the stage's.
func (h *agentHost) start(req startReq) (*agentProc, error) {
	if len(req.Argv) == 0 {
		return nil, errors.New("argv is required")
	}
	key := launchKey(req)
	argv := req.Argv
	base := engineEnv.over(os.Environ())
	if req.Confine != nil {
		spec, err := json.Marshal(req.Confine)
		if err != nil {
			return nil, err
		}
		self, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("confine: %w", err)
		}
		argv = append([]string{self, "confine", "--spec", string(spec), "--"}, req.Argv...)
		base = nil
		// A rule names a path that exists: a session's home (and the temp
		// folder its environment names inside it) is made on its first start.
		dirs := append([]string{}, req.Confine.Write...)
		if tmp := req.Env["TMPDIR"]; tmp != "" {
			for _, w := range req.Confine.Write {
				if strings.HasPrefix(tmp, w+"/") {
					dirs = append(dirs, tmp)
				}
			}
		}
		for _, d := range dirs {
			if err := os.MkdirAll(d, 0o700); err != nil {
				return nil, fmt.Errorf("confine: %w", err)
			}
		}
	}
	id := procID(key)
	h.mu.Lock()
	if p := h.procs[id]; p != nil && p.alive() {
		h.mu.Unlock()
		p.touch()
		return p, nil
	}
	h.mu.Unlock()

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = req.Cwd
	// The agent marker: ask-human offers its tool only below it, so the
	// human's own codex/opencode (editor extension, terminal), which load
	// the same MCP config, never ask the run.
	cmd.Env = append(base, agentEnv+"=1")
	for k, v := range req.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	// Own process group: a stop kills the agent AND whatever it spawned
	// (MCP servers, shells), not just the top process.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &agentProc{id: id, key: key, cmd: cmd, exited: make(chan struct{}), stderr: newTailBuffer(16 << 10)}
	p.touch()
	cmd.Stderr = io.MultiWriter(p.stderr, os.Stderr)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start agent %q: %w", req.Argv[0], err)
	}
	p.conn = newRPCConn(stdin)
	p.conn.onNotify = h.onNotify
	p.conn.onRequest = h.onRequest
	go func() {
		p.conn.readLoop(stdout)
		err := cmd.Wait()
		close(p.exited)
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		h.mu.Lock()
		current := h.procs[id] == p
		if current {
			delete(h.procs, id)
			for sid, st := range h.sessions {
				if st.proc == p {
					delete(h.sessions, sid)
					delete(h.turns, sid)
				}
			}
		}
		h.mu.Unlock()
		if current {
			msg := fmt.Sprintf("agent exited (code %d)", code)
			if err != nil && code == -1 {
				msg = "agent exited: " + err.Error()
			}
			h.log.emit(sideEvent{Type: "agent_exit", Proc: id, Error: msg, Text: p.stderr.String()})
		}
	}()

	res, err := p.conn.call("initialize", map[string]any{
		"protocolVersion": 1,
		// No client-side fs or terminal: the agent works on the workspace
		// directly, as it does on a developer's machine. Form elicitation:
		// a harness's own question tool asks the human through a ping, as
		// ask_human does (elicitation.go). No url mode — nobody here can
		// open a link mid-turn.
		"clientCapabilities": map[string]any{
			"fs":          map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal":    false,
			"elicitation": map[string]any{"form": map[string]any{}},
		},
		"clientInfo": map[string]any{"name": "apothecary", "version": "1"},
	}, p.exited)
	if err != nil {
		p.kill()
		return nil, fmt.Errorf("initialize: %w%s", err, stderrHint(p.stderr))
	}
	p.init = res
	h.mu.Lock()
	if old := h.procs[id]; old != nil && old != p && old.alive() {
		// Two starts raced; the first one in wins.
		h.mu.Unlock()
		p.kill()
		return old, nil
	}
	h.procs[id] = p
	h.mu.Unlock()
	return p, nil
}

func stderrHint(t *tailBuffer) string {
	if s := strings.TrimSpace(t.String()); s != "" {
		if tail := tailStr(s, 2000); tail != "" {
			return "\n" + tail
		}
	}
	return ""
}

// lastWords is what an agent that went away left on stderr. Its stdout's EOF
// says it went, but stderr only drains in cmd.Wait; the bound is for one that
// closed stdout and lingers.
func (p *agentProc) lastWords() string {
	select {
	case <-p.exited:
	case <-time.After(time.Second):
	}
	return stderrHint(p.stderr)
}

func (p *agentProc) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// agentKillGrace is how long an agent has to go after a TERM; a var for tests.
var agentKillGrace = 5 * time.Second

func (p *agentProc) kill() {
	if p.cmd.Process != nil {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-p.exited:
		case <-time.After(agentKillGrace):
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			<-p.exited
		}
	}
}

// launchKey is a start request's identity: its command line, and its rules
// when it is confined.
func launchKey(req startReq) string {
	key := strings.Join(req.Argv, "\x00")
	if req.Confine != nil {
		spec, _ := json.Marshal(req.Confine)
		key += "\x00confine\x00" + string(spec)
	}
	return key
}

// touch marks the process used now.
func (p *agentProc) touch() { p.used.Store(time.Now().UnixNano()) }

// reapIdle stops each process with no turn in flight that no request has
// used for h.idle, every interval until done closes.
func (h *agentHost) reapIdle(every time.Duration, done <-chan struct{}) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		h.stopIdle(time.Now())
	}
}

// stopIdle stops the processes idle at now. Each is taken out of the
// host's tables under the lock that found it idle, before it is killed: a
// request arriving meanwhile finds no process (and a start makes a new
// one), never one about to die under its turn.
func (h *agentHost) stopIdle(now time.Time) {
	h.mu.Lock()
	var idle []*agentProc
	for _, p := range h.procs {
		if now.Sub(time.Unix(0, p.used.Load())) < h.idle {
			continue
		}
		busy := false
		for sid, st := range h.sessions {
			if st.proc == p && h.turns[sid] != nil {
				busy = true
			}
		}
		if !busy {
			idle = append(idle, p)
			h.detachLocked(p)
		}
	}
	h.mu.Unlock()
	for _, p := range idle {
		p.kill()
		h.log.emit(sideEvent{Type: "agent_idle", Proc: p.id})
	}
}

// detachLocked takes a process and its sessions out of the host's tables
// (h.mu held): its exit is then no one's to report.
func (h *agentHost) detachLocked(p *agentProc) {
	delete(h.procs, p.id)
	for sid, st := range h.sessions {
		if st.proc == p {
			delete(h.sessions, sid)
			delete(h.turns, sid)
		}
	}
}

// stopProc kills one process, by id, as asked: not a crash to report.
// false when there is none.
func (h *agentHost) stopProc(id string) bool {
	h.mu.Lock()
	p := h.procs[id]
	if p != nil {
		h.detachLocked(p)
	}
	h.mu.Unlock()
	if p == nil {
		return false
	}
	p.kill()
	return true
}

// stop kills every agent process.
func (h *agentHost) stop() {
	h.mu.Lock()
	procs := h.procs
	h.procs = map[string]*agentProc{}
	h.sessions = map[string]*sessState{}
	h.turns = map[string]*turnState{}
	h.mu.Unlock()
	for _, p := range procs {
		p.kill()
	}
}

// procFor is the process a request addresses: by id, or the one live
// process when the request names none (one harness, the common case).
func (h *agentHost) procFor(id string) (*agentProc, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id != "" {
		p := h.procs[id]
		if p == nil || !p.alive() {
			return nil, errAgentGone
		}
		p.touch()
		return p, nil
	}
	var only *agentProc
	for _, p := range h.procs {
		if !p.alive() {
			continue
		}
		if only != nil {
			return nil, errors.New("several agent processes are running; say which (proc)")
		}
		only = p
	}
	if only == nil {
		return nil, errAgentGone
	}
	return only, nil
}

// sessionProc is the process a live session runs in.
func (h *agentHost) sessionProc(sid string) (*agentProc, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.sessions[sid]
	if st == nil {
		return nil, fmt.Errorf("session %s is not live in this agent process", sid)
	}
	if !st.proc.alive() {
		return nil, errAgentGone
	}
	st.proc.touch()
	return st.proc, nil
}

// mcpServer is one MCP server for a session, as the engine sends it: a
// local stdio server (Command) or a remote one (URL).
type mcpServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []envVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []envVar `json:"headers,omitempty"`
}

// MarshalJSON writes ACP's McpServer: an untagged union in which stdio has
// no type and every field present, while http is tagged — an agent decoding
// it variant by variant must not see a stdio-shaped http server.
func (m mcpServer) MarshalJSON() ([]byte, error) {
	if m.URL != "" {
		headers := m.Headers
		if headers == nil {
			headers = []envVar{}
		}
		return json.Marshal(struct {
			Type    string   `json:"type"`
			Name    string   `json:"name"`
			URL     string   `json:"url"`
			Headers []envVar `json:"headers"`
		}{"http", m.Name, m.URL, headers})
	}
	args, env := m.Args, m.Env
	if args == nil {
		args = []string{}
	}
	if env == nil {
		env = []envVar{}
	}
	return json.Marshal(struct {
		Name    string   `json:"name"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Env     []envVar `json:"env"`
	}{m.Name, m.Command, args, env})
}

type envVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type sessionReq struct {
	// SessionID set = load that session (resume); empty = a new one.
	SessionID string `json:"session_id,omitempty"`
	// Proc is the agent process (from /agent/start) the session runs in;
	// empty = the one process running.
	Proc       string      `json:"proc,omitempty"`
	Cwd        string      `json:"cwd"`
	Mode       string      `json:"mode,omitempty"`  // ACP session mode (opencode: the agent)
	Model      string      `json:"model,omitempty"` // provider/model as the flow says it
	MCPServers []mcpServer `json:"mcp_servers,omitempty"`
	// ReadOnly: the session must not change anything; a permission request
	// for a mutating tool is refused.
	ReadOnly bool `json:"read_only,omitempty"`
	// Held: a session this opens or loads starts muted, and stays so until
	// /agent/mute lifts it, just before its caller drives it. One the caller
	// then never drives — its request cancelled or timed out before the
	// answer reached it, its setup failed — stays live and muted: nothing
	// else knows its id to mute it by, and another agent's message must not
	// make it act. A session already live keeps its state.
	Held bool `json:"held,omitempty"`
}

type sessionResp struct {
	SessionID string `json:"session_id"`
	Loaded    bool   `json:"loaded"` // false: it was already live in this process
	// Proc is the process the session is live in: the one asked for, or,
	// for a session already live, the one that holds it (its MCP servers
	// and its rules were that process's when the session was opened).
	Proc    string  `json:"proc"`
	CostUSD float64 `json:"cost_usd"`
	Model   string  `json:"model,omitempty"`
	// Models / Modes are what the agent advertised for the session: the
	// authoritative list of what it will accept (empty when not reported).
	Models []string `json:"models,omitempty"`
	Modes  []string `json:"modes,omitempty"`
}

// session creates or loads an ACP session and applies the mode and model.
// A session already live in its process is left as it is, except that a
// mode or model given now is switched to (the Ask pane changing model
// mid-conversation).
func (h *agentHost) session(req sessionReq) (sessionResp, error) {
	if req.MCPServers == nil {
		req.MCPServers = []mcpServer{}
	}
	var raw json.RawMessage
	sid := req.SessionID
	loaded := false
	if sid != "" {
		h.mu.Lock()
		st, live := h.sessions[sid]
		if live && req.ReadOnly {
			st.readOnly = true
		}
		h.mu.Unlock()
		if live {
			lp := st.proc
			if !lp.alive() {
				return sessionResp{}, errAgentGone
			}
			if req.Mode != "" {
				if err := h.setMode(lp, sid, req.Mode, sessionCaps{}); err != nil {
					return sessionResp{}, err
				}
			}
			model := ""
			if req.Model != "" {
				var err error
				if model, err = h.setModel(lp, sid, req.Model, sessionCaps{}); err != nil {
					return sessionResp{}, err
				}
			}
			h.mu.Lock()
			cost := st.costUSD
			h.mu.Unlock()
			return sessionResp{SessionID: sid, Proc: lp.id, CostUSD: cost, Model: model}, nil
		}
	}
	p, err := h.procFor(req.Proc)
	if err != nil {
		return sessionResp{}, err
	}
	if sid != "" {
		h.mu.Lock()
		h.sessions[sid] = &sessState{proc: p, cwd: req.Cwd, replaying: true, readOnly: req.ReadOnly, muted: req.Held}
		h.mu.Unlock()
		raw, err = p.conn.call("session/load", map[string]any{
			"sessionId": sid, "cwd": req.Cwd, "mcpServers": req.MCPServers,
		}, p.exited)
		h.mu.Lock()
		if st := h.sessions[sid]; st != nil {
			st.replaying = false
		}
		h.mu.Unlock()
		if err != nil {
			h.mu.Lock()
			delete(h.sessions, sid)
			h.mu.Unlock()
			return sessionResp{}, fmt.Errorf("session/load %s: %w", sid, err)
		}
		loaded = true
	} else {
		raw, err = p.conn.call("session/new", map[string]any{
			"cwd": req.Cwd, "mcpServers": req.MCPServers,
		}, p.exited)
		if err != nil {
			return sessionResp{}, fmt.Errorf("session/new: %w%s", err, stderrHint(p.stderr))
		}
		var nr struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(raw, &nr); err != nil || nr.SessionID == "" {
			if tail := tailStr(string(raw), 300); tail != "" {
				return sessionResp{}, fmt.Errorf("session/new: no sessionId in %s", tail)
			}
			return sessionResp{}, fmt.Errorf("session/new: no sessionId in the agent's answer")
		}
		sid = nr.SessionID
		h.mu.Lock()
		h.sessions[sid] = &sessState{proc: p, cwd: req.Cwd, readOnly: req.ReadOnly, muted: req.Held}
		h.mu.Unlock()
	}
	caps := parseSessionCaps(raw)
	if req.Mode != "" {
		if err := h.setMode(p, sid, req.Mode, caps); err != nil {
			return sessionResp{}, err
		}
	}
	model := ""
	if req.Model != "" {
		model, err = h.setModel(p, sid, req.Model, caps)
		if err != nil {
			return sessionResp{}, err
		}
	}
	h.mu.Lock()
	cost := 0.0
	if st := h.sessions[sid]; st != nil {
		cost = st.costUSD
	}
	h.mu.Unlock()
	return sessionResp{SessionID: sid, Proc: p.id, Loaded: loaded, CostUSD: cost, Model: model,
		Models: caps.models, Modes: caps.modes}, nil
}

// sessionCaps is what session/new|load said the session can be set to.
type sessionCaps struct {
	modes   []string
	models  []string
	configs []configOption
}

type configOption struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Options  []struct {
		Value string `json:"value"`
	} `json:"options"`
}

func parseSessionCaps(raw json.RawMessage) sessionCaps {
	var r struct {
		Modes *struct {
			AvailableModes []struct {
				ID string `json:"id"`
			} `json:"availableModes"`
		} `json:"modes"`
		Models *struct {
			AvailableModels []struct {
				ModelID string `json:"modelId"`
			} `json:"availableModels"`
		} `json:"models"`
		ConfigOptions []configOption `json:"configOptions"`
	}
	_ = json.Unmarshal(raw, &r)
	var c sessionCaps
	if r.Modes != nil {
		for _, m := range r.Modes.AvailableModes {
			c.modes = append(c.modes, m.ID)
		}
	}
	if r.Models != nil {
		for _, m := range r.Models.AvailableModels {
			c.models = append(c.models, m.ModelID)
		}
	}
	c.configs = r.ConfigOptions
	for _, o := range r.ConfigOptions {
		switch {
		case o.ID == "mode" || o.Category == "mode":
			for _, v := range o.Options {
				c.modes = append(c.modes, v.Value)
			}
		case o.ID == "model" || o.Category == "model":
			for _, v := range o.Options {
				c.models = append(c.models, v.Value)
			}
		}
	}
	return c
}

func (h *agentHost) setMode(p *agentProc, sid, mode string, caps sessionCaps) error {
	_, err := p.conn.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": mode}, p.exited)
	if err == nil {
		return nil
	}
	// The same mode under another spelling (codex-acp: "agent-read-only" one
	// release, "read-only" the next).
	for _, id := range caps.modes {
		if id != mode && (strings.HasSuffix(id, "-"+mode) || strings.HasSuffix(mode, "-"+id)) {
			if _, aerr := p.conn.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": id}, p.exited); aerr == nil {
				return nil
			}
		}
	}
	if id := configID(caps, "mode"); id != "" {
		if _, cerr := p.conn.call("session/set_config_option",
			map[string]any{"sessionId": sid, "configId": id, "value": mode}, p.exited); cerr == nil {
			return nil
		}
	}
	if len(caps.modes) > 0 {
		return fmt.Errorf("agent %q is not available in this harness (available: %s): %w",
			mode, strings.Join(caps.modes, ", "), err)
	}
	return fmt.Errorf("set agent %q: %w", mode, err)
}

// setModel applies the flow's provider/model. Agents spell model ids their
// own way (opencode: provider/model, codex: bare model[/effort]), so the
// exact string is tried first, then the closest advertised id.
func (h *agentHost) setModel(p *agentProc, sid, model string, caps sessionCaps) (string, error) {
	candidates := modelCandidates(model, caps.models)
	var lastErr error
	for _, m := range candidates {
		_, err := p.conn.call("session/set_model", map[string]any{"sessionId": sid, "modelId": m}, p.exited)
		if err == nil {
			return m, nil
		}
		lastErr = err
		if id := configID(caps, "model"); id != "" {
			if _, cerr := p.conn.call("session/set_config_option",
				map[string]any{"sessionId": sid, "configId": id, "value": m}, p.exited); cerr == nil {
				return m, nil
			}
		}
	}
	if len(caps.models) > 0 {
		return "", fmt.Errorf("model %q is not available in this harness (available: %s): %v",
			model, strings.Join(truncList(caps.models, 30), ", "), lastErr)
	}
	return "", fmt.Errorf("set model %q: %v", model, lastErr)
}

func configID(caps sessionCaps, kind string) string {
	for _, o := range caps.configs {
		if o.ID == kind || o.Category == kind {
			return o.ID
		}
	}
	return ""
}

// modelCandidates orders the ids worth trying for a flow model string: the
// exact string, then advertised ids that match it with or without the
// provider prefix, then the bare id.
func modelCandidates(model string, advertised []string) []string {
	bare := model
	if _, rest, ok := strings.Cut(model, "/"); ok {
		bare = rest
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(model)
	for _, a := range advertised {
		if a == model || a == bare {
			add(a)
		}
	}
	for _, a := range advertised {
		if strings.HasPrefix(a, model+"/") || strings.HasPrefix(a, bare+"/") || strings.HasSuffix(a, "/"+bare) {
			add(a)
		}
	}
	add(bare)
	return out
}

type promptReq struct {
	SessionID string `json:"session_id"`
	Turn      string `json:"turn"`
	Text      string `json:"text"`
}

var errBusy = errors.New("a turn is already in progress in this session")

// errMuted refuses a prompt to a muted session: the engine drives a session
// only after unmuting it, so this is its bug, never a turn to start.
var errMuted = errors.New("the session is muted: it is not its stage's turn")

// prompt starts a turn and returns at once; the turn's end arrives as a
// turn_end event. One turn at a time per SESSION: the engine queues the rest
// of a session's, while another session's turn runs beside it.
func (h *agentHost) prompt(req promptReq) error {
	p, err := h.sessionProc(req.SessionID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	if st := h.sessions[req.SessionID]; st != nil && st.muted {
		h.mu.Unlock()
		return errMuted
	}
	if h.turns[req.SessionID] != nil {
		h.mu.Unlock()
		return errBusy
	}
	turn := &turnState{id: req.Turn, session: req.SessionID, since: time.Now(), stderrMark: p.stderr.mark()}
	h.turns[req.SessionID] = turn
	h.mu.Unlock()
	h.log.emit(sideEvent{Type: "turn_start", Session: req.SessionID, Turn: req.Turn})
	// The request is written before prompt returns, so a cancel the engine
	// sends next reaches the agent after the prompt it cancels.
	wait, err := p.conn.send("session/prompt", map[string]any{
		"sessionId": req.SessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": req.Text}},
	})
	go func() {
		var raw json.RawMessage
		if err == nil {
			raw, err = wait(p.exited)
		}
		ev := sideEvent{Type: "turn_end", Session: req.SessionID, Turn: req.Turn}
		if err != nil {
			ev.StopReason = "error"
			ev.Error = err.Error()
			if errors.Is(err, errAgentGone) {
				ev.Error += p.lastWords()
			}
		} else {
			var r struct {
				StopReason string `json:"stopReason"`
				Usage      *struct {
					InputTokens       int64 `json:"inputTokens"`
					OutputTokens      int64 `json:"outputTokens"`
					ThoughtTokens     int64 `json:"thoughtTokens"`
					CachedReadTokens  int64 `json:"cachedReadTokens"`
					CachedWriteTokens int64 `json:"cachedWriteTokens"`
				} `json:"usage"`
			}
			_ = json.Unmarshal(raw, &r)
			ev.StopReason = r.StopReason
			h.mu.Lock()
			produced := turn.produced
			h.mu.Unlock()
			if !produced && r.StopReason != "cancelled" {
				if errs := errorLines(p.stderr.since(turn.stderrMark)); errs != "" {
					ev.StopReason = "error"
					ev.Error = "the agent ended its turn without any output; its log reports:\n" + errs
				}
			}
			if r.Usage != nil {
				ev.Usage = &turnUsage{InputTokens: r.Usage.InputTokens, OutputTokens: r.Usage.OutputTokens,
					ThoughtTokens: r.Usage.ThoughtTokens, CachedReadTokens: r.Usage.CachedReadTokens,
					CachedWriteTokens: r.Usage.CachedWriteTokens}
			}
		}
		h.mu.Lock()
		if h.turns[req.SessionID] == turn {
			delete(h.turns, req.SessionID)
		}
		if st := h.sessions[req.SessionID]; st != nil {
			st.proc.touch() // idle from the end of its last turn
		}
		h.mu.Unlock()
		h.log.emit(ev)
	}()
	return nil
}

func (h *agentHost) cancel(sessionID string) error {
	p, err := h.sessionProc(sessionID)
	if err != nil {
		return err
	}
	return p.conn.notify("session/cancel", map[string]any{"sessionId": sessionID})
}

type hostStatus struct {
	Boot     string             `json:"boot"`
	Running  bool               `json:"running"` // at least one agent process is alive
	LastSeq  int64              `json:"last_seq"`
	Sessions map[string]float64 `json:"sessions"` // live session id -> cumulative cost
	// Muted are the live sessions that are muted (mute), sorted.
	Muted []string `json:"muted,omitempty"`
	// Turns are the turns in flight, one per session at most, oldest first.
	Turns []turnStatus `json:"turns,omitempty"`
	// Procs are the live agent processes' ids.
	Procs []string `json:"procs,omitempty"`
}

type turnStatus struct {
	ID      string    `json:"id"`
	Session string    `json:"session"`
	Since   time.Time `json:"since"`
}

func (h *agentHost) status() hostStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := hostStatus{Boot: h.log.boot, LastSeq: h.log.last(), Sessions: map[string]float64{}}
	for id, p := range h.procs {
		if p.alive() {
			st.Running = true
			st.Procs = append(st.Procs, id)
		}
	}
	sort.Strings(st.Procs)
	for id, s := range h.sessions {
		st.Sessions[id] = s.costUSD
		if s.muted {
			st.Muted = append(st.Muted, id)
		}
	}
	sort.Strings(st.Muted)
	for _, t := range h.turns {
		st.Turns = append(st.Turns, turnStatus{ID: t.id, Session: t.session, Since: t.since})
	}
	sort.Slice(st.Turns, func(i, j int) bool { return st.Turns[i].Since.Before(st.Turns[j].Since) })
	return st
}

// onRequest answers what the agent asks of the client. Permissions are
// granted: the workspace is the sandbox (container + egress gateway), and the
// harnesses are configured not to ask in the first place — this is the
// backstop that keeps a stray prompt from hanging a turn forever. A question
// (elicitation/create) goes to the human as a ping. A muted session is
// granted nothing and asks nobody: it is not its turn.
func (h *agentHost) onRequest(method string, params json.RawMessage, done <-chan struct{}) (any, *rpcError) {
	switch method {
	case "elicitation/create":
		var s struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &s)
		if s.SessionID != "" && h.isMuted(s.SessionID) {
			return elicitResult("cancel", nil), nil
		}
		return h.onElicitation(params, done)
	case "session/request_permission":
		var r struct {
			SessionID string          `json:"sessionId"`
			ToolCall  json.RawMessage `json:"toolCall"`
			Options   []struct {
				OptionID string `json:"optionId"`
				Kind     string `json:"kind"`
				Name     string `json:"name"`
			} `json:"options"`
		}
		_ = json.Unmarshal(params, &r)
		pick := func(kinds ...string) string {
			for _, want := range kinds {
				for _, o := range r.Options {
					if o.Kind == want {
						return o.OptionID
					}
				}
			}
			return ""
		}
		tool, whole := normalizeTool(r.ToolCall)
		h.spoolTool(r.SessionID, tool, whole)
		ev := sideEvent{Type: "permission", Session: r.SessionID, Tool: tool, Turn: h.turnIDFor(r.SessionID)}
		h.mu.Lock()
		st := h.sessions[r.SessionID]
		readOnly := st != nil && st.readOnly
		muted := st != nil && st.muted
		h.mu.Unlock()
		reject := func() (any, *rpcError) {
			h.log.emit(ev)
			if no := pick("reject_once", "reject_always"); no != "" {
				return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": no}}, nil
			}
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		if muted {
			ev.Text = "denied (muted: not its turn)"
			return reject()
		}
		if readOnly && !readOnlyAllows(tool) {
			// The session was opened read-only: whatever the harness's own
			// config let through is refused here.
			ev.Text = "denied (read-only session)"
			return reject()
		}
		choice := pick("allow_always", "allow_once")
		if choice == "" {
			ev.Text = "denied (no allow option offered)"
			h.log.emit(ev)
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		ev.Text = "auto-approved"
		h.log.emit(ev)
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": choice}}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not supported by this client: " + method}
	}
}

// turnIDFor is the id of the turn in flight in a session, "" when none.
func (h *agentHost) turnIDFor(sid string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.turns[sid]; t != nil {
		return t.id
	}
	return ""
}

func (h *agentHost) onNotify(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var n struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if err := json.Unmarshal(params, &n); err != nil {
		return
	}
	h.mu.Lock()
	st := h.sessions[n.SessionID]
	replaying := st != nil && st.replaying
	turn := ""
	if t := h.turns[n.SessionID]; t != nil {
		turn = t.id
	}
	muted := st != nil && st.muted
	h.mu.Unlock()
	ev, whole, ok := normalizeUpdate(n.Update)
	if !ok {
		return
	}
	if ev.Type == "usage" && ev.CostUSD != nil {
		h.mu.Lock()
		if st != nil {
			st.costUSD = *ev.CostUSD
		}
		h.mu.Unlock()
	}
	if replaying {
		return
	}
	h.spoolTool(n.SessionID, ev.Tool, whole)
	if muted && turn == "" {
		// Out of turn: the session acts with no turn of the engine's in
		// flight — another session of its process woke it. A turn in flight
		// as the mute landed (one the engine cancelled, winding down) is
		// not this, and streams as ever.
		h.outOfTurn(st, n.SessionID, ev)
		return
	}
	if ev.Type != "usage" {
		h.mu.Lock()
		if t := h.turns[n.SessionID]; t != nil {
			t.produced = true
		}
		h.mu.Unlock()
	}
	ev.Session, ev.Turn = n.SessionID, turn
	h.log.emit(ev)
}

// outOfTurn cancels a muted session's woken turn and reports it; the update
// itself is never emitted. Every update is answered with a cancel — a second
// wake right after the first is a turn of its own, and nothing on the wire
// tells it from the first's tail — but reported once per burst. A usage
// report is the tail of a turn already over, not an act.
func (h *agentHost) outOfTurn(st *sessState, sid string, ev sideEvent) {
	if ev.Type == "usage" {
		return
	}
	now := time.Now()
	h.mu.Lock()
	fresh := now.Sub(st.outOfTurnAt) >= outOfTurnBurst
	st.outOfTurnAt = now
	p := st.proc
	h.mu.Unlock()
	if err := p.conn.notify("session/cancel", map[string]any{"sessionId": sid}); err != nil {
		log.Printf("sidecar: cancel out-of-turn session %s: %v", sid, err)
	}
	if !fresh {
		return
	}
	out := sideEvent{Type: "out_of_turn", Session: sid, Proc: p.id}
	if ev.Type == "tool_call" {
		out.Tool = ev.Tool
	}
	h.log.emit(out)
}

// readOnlyAllows reports whether a read-only session may be granted a tool
// call the harness asks permission for: only one that plainly reads. A kind
// it does not know (or none at all) is refused — the harness thought the
// call worth asking about.
func readOnlyAllows(t *toolInfo) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case "read", "search", "fetch", "think":
		return true
	}
	return false
}

// normalizeUpdate maps one ACP session/update to the engine's vocabulary,
// with a tool update's whole payloads when the caps cut one (normalizeTool).
// Unknown update kinds are dropped: they are UI sugar for editors
// (available commands, mode changes) the engine has no use for.
func normalizeUpdate(raw json.RawMessage) (sideEvent, *spoolFile, bool) {
	var u struct {
		Kind string `json:"sessionUpdate"`
		// Content is one block for message chunks but an ARRAY for tool
		// calls, so it is decoded per kind below.
		Content json.RawMessage `json:"content"`
		Entries []struct {
			Content  string `json:"content"`
			Status   string `json:"status"`
			Priority string `json:"priority"`
		} `json:"entries"`
		Used int64 `json:"used"`
		Size int64 `json:"size"`
		Cost *struct {
			Amount   float64 `json:"amount"`
			Currency string  `json:"currency"`
		} `json:"cost"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return sideEvent{}, nil, false
	}
	var block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	switch u.Kind {
	case "agent_message_chunk":
		if json.Unmarshal(u.Content, &block) != nil || block.Type != "text" || block.Text == "" {
			return sideEvent{}, nil, false
		}
		return sideEvent{Type: "message", Text: block.Text}, nil, true
	case "agent_thought_chunk":
		if json.Unmarshal(u.Content, &block) != nil || block.Text == "" {
			return sideEvent{}, nil, false
		}
		return sideEvent{Type: "thought", Text: block.Text}, nil, true
	case "tool_call", "tool_call_update":
		typ := "tool_call"
		if u.Kind == "tool_call_update" {
			typ = "tool_update"
		}
		ti, whole := normalizeTool(raw)
		return sideEvent{Type: typ, Tool: ti}, whole, true
	case "plan":
		ev := sideEvent{Type: "plan"}
		for _, e := range u.Entries {
			ev.Plan = append(ev.Plan, planEntry{Content: e.Content, Status: e.Status, Priority: e.Priority})
		}
		return ev, nil, true
	case "usage_update":
		ev := sideEvent{Type: "usage", ContextUsed: u.Used, ContextSize: u.Size}
		if u.Cost != nil && (u.Cost.Currency == "" || strings.EqualFold(u.Cost.Currency, "USD")) {
			c := u.Cost.Amount
			ev.CostUSD = &c
		}
		return ev, nil, true
	}
	return sideEvent{}, nil, false
}

// normalizeTool flattens an ACP ToolCall / ToolCallUpdate. Updates carry only
// the fields that changed, so empty fields mean "unchanged", not "cleared".
// When the caps cut a payload, ti.Cut records the original sizes and whole is
// every payload the update set, uncut, for the call's spool (spoolTool);
// otherwise whole is nil.
func normalizeTool(raw json.RawMessage) (ti *toolInfo, whole *spoolFile) {
	var t struct {
		ID        string          `json:"toolCallId"`
		Title     string          `json:"title"`
		Kind      string          `json:"kind"`
		Status    string          `json:"status"`
		RawInput  json.RawMessage `json:"rawInput"`
		RawOutput json.RawMessage `json:"rawOutput"`
		Content   []struct {
			Type    string `json:"type"`
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Path    string  `json:"path"`
			OldText *string `json:"oldText"`
			NewText string  `json:"newText"`
		} `json:"content"`
		Locations []struct {
			Path string `json:"path"`
			Line *int   `json:"line"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return &toolInfo{}, nil
	}
	ti = &toolInfo{ID: t.ID, Title: t.Title, Kind: t.Kind, Status: t.Status}
	cut := &toolCut{}
	all := &spoolFile{}
	if len(t.RawInput) > 0 && string(t.RawInput) != "null" && string(t.RawInput) != "{}" {
		in := string(t.RawInput)
		ti.Input = truncate(in, maxToolText)
		all.Input = spoolTextOf(in)
		if len(in) > maxToolText {
			cut.InputBytes = len(in)
		}
	}
	var texts []string
	diffCuts := false
	for _, c := range t.Content {
		switch c.Type {
		case "content":
			if c.Content.Type == "text" && c.Content.Text != "" {
				texts = append(texts, c.Content.Text)
			}
		case "diff":
			d := toolDiff{Path: c.Path, NewText: truncate(c.NewText, maxDiffText)}
			sd := spoolDiff{Path: c.Path, New: *spoolTextOf(c.NewText)}
			var dc diffCut
			if len(c.NewText) > maxDiffText {
				dc.NewBytes = len(c.NewText)
			}
			if c.OldText != nil {
				d.OldText = truncate(*c.OldText, maxDiffText)
				sd.Old = spoolTextOf(*c.OldText)
				if len(*c.OldText) > maxDiffText {
					dc.OldBytes = len(*c.OldText)
				}
			}
			ti.Diffs = append(ti.Diffs, d)
			all.Diffs = append(all.Diffs, sd)
			cut.Diffs = append(cut.Diffs, dc)
			diffCuts = diffCuts || dc != diffCut{}
		}
	}
	if !diffCuts {
		cut.Diffs = nil
	}
	if len(texts) == 0 && len(t.RawOutput) > 0 && string(t.RawOutput) != "null" {
		var s string
		if json.Unmarshal(t.RawOutput, &s) == nil {
			texts = append(texts, s)
		} else {
			var o struct {
				Output string `json:"output"`
			}
			if json.Unmarshal(t.RawOutput, &o) == nil && o.Output != "" {
				texts = append(texts, o.Output)
			}
		}
	}
	if len(texts) > 0 {
		out := strings.Join(texts, "\n")
		ti.Output = truncate(out, maxToolText)
		all.Output = spoolTextOf(out)
		if len(out) > maxToolText {
			cut.OutputBytes = len(out)
		}
	}
	for _, l := range t.Locations {
		loc := l.Path
		if l.Line != nil {
			loc = fmt.Sprintf("%s:%d", l.Path, *l.Line)
		}
		ti.Locations = append(ti.Locations, loc)
	}
	if cut.InputBytes > 0 || cut.OutputBytes > 0 || cut.Diffs != nil {
		ti.Cut, whole = cut, all
	}
	return ti, whole
}

// truncate keeps the head and tail of s within n bytes: tool output's useful
// part is usually its end (the error), a file's its start.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	half := n / 2
	return s[:half] + fmt.Sprintf("\n… [%d bytes elided] …\n", len(s)-n) + s[len(s)-half:]
}

// spoolFile is a tool call's spool: the whole of the payloads the event caps
// cut, merged across the call's updates (the engine reads it back when it
// records the session). A payload is set only once an update cutting
// something carried it.
type spoolFile struct {
	Input  *spoolText  `json:"input,omitempty"`
	Output *spoolText  `json:"output,omitempty"`
	Diffs  []spoolDiff `json:"diffs,omitempty"`
}

// spoolText is one payload: Bytes its original size; Text all of it, or its
// head when it is over maxSpoolText (len(Text) < Bytes: the spool's own cut).
type spoolText struct {
	Text  string `json:"text"`
	Bytes int    `json:"bytes"`
}

type spoolDiff struct {
	Path string     `json:"path"`
	Old  *spoolText `json:"old,omitempty"` // nil: a new file
	New  spoolText  `json:"new"`
}

func spoolTextOf(s string) *spoolText {
	t := &spoolText{Text: s, Bytes: len(s)}
	if len(s) > maxSpoolText {
		n := maxSpoolText
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		t.Text = s[:n]
	}
	return t
}

// spoolTool keeps the whole payloads of a tool call update the caps cut in
// the call's spool file, <spool>/<session>/<call>.json, and records the file
// in ti.Cut. Nothing to keep, or nowhere to: a no-op. A failure is logged
// and leaves the cut's Spool "": what was cut is gone.
func (h *agentHost) spoolTool(sid string, ti *toolInfo, whole *spoolFile) {
	if ti == nil || ti.Cut == nil || whole == nil || h.spool == "" || sid == "" || ti.ID == "" {
		return
	}
	path := filepath.Join(h.spool, spoolName(sid), spoolName(ti.ID)+".json")
	h.spoolMu.Lock()
	err := mergeSpool(path, whole)
	h.spoolMu.Unlock()
	if err != nil {
		log.Printf("sidecar: spool tool call %s of session %s: %v", ti.ID, sid, err)
		return
	}
	ti.Cut.Spool = path
}

// mergeSpool writes upd over the spool file at path, atomically. Updates
// carry only what changed: a payload upd sets replaces the file's, the others
// are kept; diffs are replaced as a whole, an update carrying all of them.
func mergeSpool(path string, upd *spoolFile) error {
	var f spoolFile
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &f) // unreadable: rewritten from this update
	}
	if upd.Input != nil {
		f.Input = upd.Input
	}
	if upd.Output != nil {
		f.Output = upd.Output
	}
	if upd.Diffs != nil {
		f.Diffs = upd.Diffs
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".spool-*")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(tmp)
	enc.SetEscapeHTML(false)
	err = enc.Encode(f)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// spoolName is a session or tool call id as a file name: itself when it is
// a plain one, else its plain characters and a hash of it, so two ids never
// share a file and none escapes the spool.
func spoolName(id string) string {
	plain := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, id)
	if plain == id && id != "" && id[0] != '.' && len(id) <= 128 {
		return id
	}
	if len(plain) > 64 {
		plain = plain[:64]
	}
	sum := sha256.Sum256([]byte(id))
	return plain + "-" + hex.EncodeToString(sum[:8])
}

// tailStr is the last n bytes of s, starting at a line: a cut must not keep
// the tail of a token, which the engine's redactor could no longer recognise
// (a token never spans lines). "" when those bytes hold no line start.
func tailStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return fromLineStart(s[len(s)-n:])
}

// fromLineStart is what follows the first newline in a cut text, or "".
func fromLineStart(t string) string {
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		return t[i+1:]
	}
	return ""
}

func truncList(xs []string, n int) []string {
	if len(xs) <= n {
		return xs
	}
	return append(append([]string{}, xs[:n]...), fmt.Sprintf("… %d more", len(xs)-n))
}

// tailBuffer keeps the last n bytes written to it (the agent's stderr, shown
// when it dies so the failure explains itself). Once bytes were dropped, it
// shows only what follows the first kept newline, like tailStr.
type tailBuffer struct {
	mu      sync.Mutex
	n       int
	buf     []byte
	total   int64 // bytes ever written: a mark for "what came after"
	dropped bool
}

func newTailBuffer(n int) *tailBuffer { return &tailBuffer{n: n} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	t.total += int64(len(p))
	if len(t.buf) > t.n {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.n:]...)
		t.dropped = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dropped {
		return fromLineStart(string(t.buf))
	}
	return string(t.buf)
}

func (t *tailBuffer) mark() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.total
}

// since returns what was written after mark (as much of it as is kept, from
// a line start when part of it was dropped).
func (t *tailBuffer) since(mark int64) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.total - mark
	if n <= 0 {
		return ""
	}
	if n > int64(len(t.buf)) {
		return fromLineStart(string(t.buf))
	}
	return string(t.buf[int64(len(t.buf))-n:])
}

// errorLines picks the lines of an agent's log that report errors.
func errorLines(log string) string {
	var out []string
	for line := range strings.SplitSeq(log, "\n") {
		l := strings.ToLower(line)
		if strings.Contains(l, "level=error") || strings.Contains(l, "error:") || strings.HasPrefix(l, "error") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	if len(out) > 8 {
		out = out[len(out)-8:]
	}
	return strings.Join(out, "\n")
}
