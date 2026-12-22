// Package sidecar is the engine's client for the per-workspace runtime the
// shim serves (`shim sidecar`, workspace/shim/sidecar.go): the long-lived ACP
// agent host, the workspace's files and git state, and terminals. The wire
// types mirror the shim's — the shim builds standalone from its own source
// tree and cannot share a package with the engine, so the two are kept in
// step by hand and pinned by the integration test in this package.
package sidecar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/platform/telemetry"
)

// Dialer opens one connection to the sidecar (envport.PortConn satisfies it).
type Dialer interface {
	Dial(ctx context.Context) (net.Conn, error)
}

type Client struct {
	d    Dialer
	http *http.Client
	// stream is the same transport with no overall timeout, for the event
	// stream and the terminal, which live as long as their caller wants.
	stream *http.Client
}

// NewWithHeader is New, every request carrying header: an agent host that
// takes a token (the assistant pod's).
func NewWithHeader(d Dialer, name, value string) *Client {
	c := New(d)
	for _, hc := range []*http.Client{c.http, c.stream} {
		hc.Transport = headerTransport{next: hc.Transport, name: name, value: value}
	}
	return c
}

type headerTransport struct {
	next        http.RoundTripper
	name, value string
}

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(t.name, t.value)
	return t.next.RoundTrip(r)
}

func New(d Dialer) *Client {
	var tr http.RoundTripper = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.Dial(ctx)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	tr = telemetry.HTTPTransport(tr)
	return &Client{
		d:      d,
		http:   &http.Client{Transport: tr, Timeout: 5 * time.Minute},
		stream: &http.Client{Transport: tr},
	}
}

// base is a placeholder host: the transport ignores it and dials the socket.
const base = "http://sidecar"

// Error is a non-2xx answer from the sidecar.
type Error struct {
	Status int
	Msg    string
	// NoRoute: a 404 that is not the shim's own JSON error — the sidecar has
	// no such route (it predates it), rather than no such file.
	NoRoute bool
}

func (e *Error) Error() string { return fmt.Sprintf("sidecar %d: %s", e.Status, e.Msg) }

// IsStatus reports whether err is a sidecar answer with the given status.
func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

// IsNoRoute reports whether err is a sidecar that lacks the route: one
// started before the route existed.
func IsNoRoute(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.NoRoute
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		shimErr := json.Unmarshal(data, &e) == nil && e.Error != ""
		if !shimErr {
			e.Error = strings.TrimSpace(string(data))
		}
		return &Error{Status: res.StatusCode, Msg: e.Error, NoRoute: res.StatusCode == http.StatusNotFound && !shimErr}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// Health is what the sidecar says about itself: its boot id, the checkout
// it serves (Repo) and the directory that resolves to (Workspace) — the
// devcontainer's workspace folder, which $HOME/repo is a symlink onto, and
// what an editor opens.
type Health struct {
	Boot      string `json:"boot"`
	Repo      string `json:"repo"`
	Workspace string `json:"workspace"`
}

func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	err := c.do(ctx, http.MethodGet, "/health", nil, &h)
	return h, err
}

// SetEnv tells the sidecar the workspace's environment (the engine's size
// hints and the project's variables): laid over its own at each process it
// starts from then on — the harness, a terminal, an SSH session — replacing
// the set it was told before. A sidecar that predates the route answers
// IsNoRoute.
func (c *Client) SetEnv(ctx context.Context, env map[string]string) error {
	if env == nil {
		env = map[string]string{}
	}
	return c.do(ctx, http.MethodPut, "/env", map[string]any{"env": env}, nil)
}

// --- agent ---------------------------------------------------------------------

type StartRequest struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env,omitempty"`
	Cwd  string            `json:"cwd,omitempty"`
	// Confine starts the agent under Landlock rules (shim confine): the
	// assistant pod's sessions. Its environment is then Env alone.
	Confine *Confine `json:"confine,omitempty"`
}

// Confine is a confined agent's rules: what it reads, writes, runs, and the
// devices it opens. Absolute paths.
type Confine struct {
	Read    []string `json:"read,omitempty"`
	Write   []string `json:"write,omitempty"`
	Exec    []string `json:"exec,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

type StartResponse struct {
	Boot string          `json:"boot"`
	Init json.RawMessage `json:"init"`
	// Proc names the agent process started (or reused): what a session
	// request addresses, since a workspace may run several harnesses.
	Proc string `json:"proc"`
}

func (c *Client) Start(ctx context.Context, req StartRequest) (StartResponse, error) {
	var out StartResponse
	err := c.do(ctx, http.MethodPost, "/agent/start", req, &out)
	return out, err
}

// MCPServer is one MCP server for a session: Command (+Args, Env) for a
// local stdio server, URL (+Headers) for a remote one. The sidecar hands it
// to the agent in ACP's shape.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []EnvVar `json:"headers,omitempty"`
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SessionRequest struct {
	SessionID string `json:"session_id,omitempty"`
	// Proc is the agent process (StartResponse.Proc) the session runs in;
	// empty = the one process running.
	Proc       string      `json:"proc,omitempty"`
	Cwd        string      `json:"cwd,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	Model      string      `json:"model,omitempty"`
	MCPServers []MCPServer `json:"mcp_servers,omitempty"`
	// ReadOnly: the session must not change the workspace; the sidecar
	// refuses a permission request for a mutating tool (the harness is
	// configured not to make one in the first place).
	ReadOnly bool `json:"read_only,omitempty"`
	// Held: a session this opens or loads starts muted, until Mute lifts it
	// just before the caller drives it; one never driven (the request
	// cancelled before its answer arrived, the setup failed) stays muted.
	// A session already live keeps its state. A sidecar that predates
	// muting ignores it.
	Held bool `json:"held,omitempty"`
}

type SessionResponse struct {
	SessionID string `json:"session_id"`
	Loaded    bool   `json:"loaded"`
	// Proc is the process the session is live in: the one asked for, or,
	// for a session already live (Loaded false), the one that holds it.
	// Empty from a sidecar that does not say.
	Proc    string   `json:"proc,omitempty"`
	CostUSD float64  `json:"cost_usd"`
	Model   string   `json:"model,omitempty"`
	Models  []string `json:"models,omitempty"`
	Modes   []string `json:"modes,omitempty"`
}

func (c *Client) Session(ctx context.Context, req SessionRequest) (SessionResponse, error) {
	var out SessionResponse
	err := c.do(ctx, http.MethodPost, "/agent/session", req, &out)
	return out, err
}

type PromptRequest struct {
	SessionID string `json:"session_id"`
	Turn      string `json:"turn"`
	Text      string `json:"text"`
}

func (c *Client) Prompt(ctx context.Context, req PromptRequest) error {
	return c.do(ctx, http.MethodPost, "/agent/prompt", req, nil)
}

func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	return c.do(ctx, http.MethodPost, "/agent/cancel", map[string]string{"session_id": sessionID}, nil)
}

// Mute mutes (or unmutes) a session between its stage's turns: a muted
// session takes no turn — a prompt is refused, one it starts on its own is
// cancelled (an "out_of_turn" event) — and is kept as it is, its process
// and history untouched. Idempotent; a session the sidecar does not have is
// not an error. An older sidecar has no such route (IsNoRoute).
func (c *Client) Mute(ctx context.Context, sessionID string, muted bool) error {
	return c.do(ctx, http.MethodPost, "/agent/mute", map[string]any{"session_id": sessionID, "muted": muted}, nil)
}

func (c *Client) Stop(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/agent/stop", struct{}{}, nil)
}

// StopProc stops one agent process (StartResponse.Proc), leaving the others
// running. A process already gone is not an error.
func (c *Client) StopProc(ctx context.Context, proc string) error {
	err := c.do(ctx, http.MethodPost, "/agent/stop", map[string]string{"proc": proc}, nil)
	if IsStatus(err, http.StatusNotFound) && !IsNoRoute(err) {
		return nil
	}
	return err
}

type Status struct {
	Boot     string             `json:"boot"`
	Running  bool               `json:"running"`
	LastSeq  int64              `json:"last_seq"`
	Sessions map[string]float64 `json:"sessions"`
	// Muted are the live sessions that are muted (Mute), sorted.
	Muted []string `json:"muted,omitempty"`
	// Turns are the turns in flight, at most one per session, oldest first.
	Turns []TurnStatus `json:"turns,omitempty"`
	// Procs are the live agent processes (StartResponse.Proc ids).
	Procs []string `json:"procs,omitempty"`
}

// Turn is the turn in flight in a session, nil when none.
func (s Status) Turn(session string) *TurnStatus {
	for i := range s.Turns {
		if s.Turns[i].Session == session {
			return &s.Turns[i]
		}
	}
	return nil
}

type TurnStatus struct {
	ID      string    `json:"id"`
	Session string    `json:"session"`
	Since   time.Time `json:"since"`
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var out Status
	err := c.do(ctx, http.MethodGet, "/agent/status", nil, &out)
	return out, err
}

// Event mirrors the shim's sideEvent.
type Event struct {
	Seq     int64     `json:"seq"`
	Boot    string    `json:"boot"`
	TS      time.Time `json:"ts"`
	Session string    `json:"session,omitempty"`
	Turn    string    `json:"turn,omitempty"`
	Proc    string    `json:"proc,omitempty"` // agent_exit, out_of_turn: which process
	// Type is the shim's: message | thought | tool_call | tool_update |
	// plan | usage | turn_start | turn_end | permission | agent_exit | gap
	// | out_of_turn — a muted session woke on its own (another session of its
	// process woke it) and the sidecar cancelled that turn; Tool is the call
	// it opened with, if it did.
	Type        string     `json:"type"`
	Text        string     `json:"text,omitempty"`
	Tool        *Tool      `json:"tool,omitempty"`
	Plan        []Plan     `json:"plan,omitempty"`
	CostUSD     *float64   `json:"cost_usd,omitempty"`
	ContextUsed int64      `json:"context_used,omitempty"`
	ContextSize int64      `json:"context_size,omitempty"`
	StopReason  string     `json:"stop_reason,omitempty"`
	Error       string     `json:"error,omitempty"`
	Usage       *TurnUsage `json:"usage,omitempty"`
}

type Tool struct {
	ID        string   `json:"id"`
	Title     string   `json:"title,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Status    string   `json:"status,omitempty"`
	Input     string   `json:"input,omitempty"`
	Output    string   `json:"output,omitempty"`
	Locations []string `json:"locations,omitempty"`
	Diffs     []Diff   `json:"diffs,omitempty"`
	// Cut: what the sidecar's size caps cut from this update's payloads, and
	// the spool file in the workspace keeping the whole of them; nil when
	// nothing was cut (or the sidecar predates it).
	Cut *ToolCut `json:"cut,omitempty"`
}

// ToolCut mirrors the shim's toolCut: the original byte size of each payload
// cut (0: not cut). Spool is the call's spool file, "" when the sidecar
// could not write it.
type ToolCut struct {
	Spool       string `json:"spool"`
	InputBytes  int    `json:"input_bytes,omitempty"`
	OutputBytes int    `json:"output_bytes,omitempty"`
	// Diffs: one entry per diff of the update, in its order; set only when
	// one of them was cut.
	Diffs []DiffCut `json:"diffs,omitempty"`
}

type DiffCut struct {
	OldBytes int `json:"old_bytes,omitempty"`
	NewBytes int `json:"new_bytes,omitempty"`
}

type Diff struct {
	Path    string `json:"path"`
	OldText string `json:"old_text,omitempty"`
	NewText string `json:"new_text"`
}

type Plan struct {
	Content  string `json:"content"`
	Status   string `json:"status,omitempty"`
	Priority string `json:"priority,omitempty"`
}

type TurnUsage struct {
	InputTokens       int64 `json:"input_tokens,omitempty"`
	OutputTokens      int64 `json:"output_tokens,omitempty"`
	ThoughtTokens     int64 `json:"thought_tokens,omitempty"`
	CachedReadTokens  int64 `json:"cached_read_tokens,omitempty"`
	CachedWriteTokens int64 `json:"cached_write_tokens,omitempty"`
}

// Cursor encodes a stream position (boot + seq) as one opaque string.
func Cursor(boot string, seq int64) string { return boot + ":" + strconv.FormatInt(seq, 10) }

// ParseCursor is Cursor's inverse; ok=false for "" or garbage.
func ParseCursor(c string) (boot string, seq int64, ok bool) {
	b, s, found := strings.Cut(c, ":")
	if !found || b == "" {
		return "", 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return "", 0, false
	}
	return b, n, true
}

// Events follows the event stream from after (exclusive) until ctx ends or
// the connection drops. boot, when set, is the sidecar instance after was
// read from: a different instance answers with a "gap" event first.
func (c *Client) Events(ctx context.Context, boot string, after int64) (<-chan Event, <-chan error, error) {
	q := url.Values{"after": {strconv.FormatInt(after, 10)}}
	if boot != "" {
		q.Set("boot", boot)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/agent/events?"+q.Encode(), nil)
	if err != nil {
		return nil, nil, err
	}
	res, err := c.stream.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, nil, &Error{Status: res.StatusCode, Msg: "event stream refused"}
	}
	out := make(chan Event, 64)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		defer res.Body.Close()
		br := bufio.NewReaderSize(res.Body, 64<<10)
		for {
			line, err := br.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				var ev Event
				if json.Unmarshal(line, &ev) == nil {
					select {
					case out <- ev:
					case <-ctx.Done():
						errc <- ctx.Err()
						return
					}
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				errc <- err
				return
			}
		}
	}()
	return out, errc, nil
}

// Buffered returns the events the sidecar holds after (exclusive), without
// following: a look-back, e.g. at what happened while the engine was down.
func (c *Client) Buffered(ctx context.Context, boot string, after int64) ([]Event, error) {
	q := url.Values{"after": {strconv.FormatInt(after, 10)}, "follow": {"0"}}
	if boot != "" {
		q.Set("boot", boot)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/agent/events?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, &Error{Status: res.StatusCode, Msg: "event look-back refused"}
	}
	var out []Event
	dec := json.NewDecoder(res.Body)
	for {
		var ev Event
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
		out = append(out, ev)
	}
}

// --- workspace -------------------------------------------------------------------

type TreeEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size,omitempty"`
	Ignored bool   `json:"ignored,omitempty"`
	// Mtime: nanoseconds since the epoch as a decimal string (beyond
	// JavaScript's safe integers); "" when unknown.
	Mtime string `json:"mtime,omitempty"`
}

// Workspace calls take repo: the checkout name of a multi-repo run ("" or
// "repo" = the primary).
func (c *Client) Tree(ctx context.Context, repo, path string) ([]TreeEntry, error) {
	var out []TreeEntry
	err := c.do(ctx, http.MethodGet, "/fs/tree?"+url.Values{"repo": {repo}, "path": {path}}.Encode(), nil, &out)
	return out, err
}

type File struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Content   string `json:"content"`
	Mtime     string `json:"mtime"`
}

func (c *Client) File(ctx context.Context, repo, path string) (File, error) {
	var out File
	err := c.do(ctx, http.MethodGet, "/fs/file?"+url.Values{"repo": {repo}, "path": {path}}.Encode(), nil, &out)
	return out, err
}

// AbsTree lists a directory by absolute or ~ path, as the workspace's remote
// user; entries carry absolute paths.
func (c *Client) AbsTree(ctx context.Context, path string) ([]TreeEntry, error) {
	var out []TreeEntry
	err := c.do(ctx, http.MethodGet, "/fs/abs/tree?"+url.Values{"path": {path}}.Encode(), nil, &out)
	return out, err
}

// AbsFile reads a file by absolute or ~ path; File.Path is the expanded,
// cleaned path.
func (c *Client) AbsFile(ctx context.Context, path string) (File, error) {
	var out File
	err := c.do(ctx, http.MethodGet, "/fs/abs/file?"+url.Values{"path": {path}}.Encode(), nil, &out)
	return out, err
}

// StatItem is a path in a checkout (Repo, Path; "" = the primary) or an
// absolute one (Abs).
type StatItem struct {
	Repo string `json:"repo,omitempty"`
	Path string `json:"path,omitempty"`
	Abs  string `json:"abs,omitempty"`
}

// StatResult is one item's answer: Error says why it could not be looked
// at (unreadable, outside the checkout); a missing path is Exists false.
type StatResult struct {
	Exists bool   `json:"exists"`
	Dir    bool   `json:"dir"`
	Size   int64  `json:"size"`
	Mtime  string `json:"mtime"`
	Error  string `json:"error,omitempty"`
}

// Stat looks at each item on its own; the answers come in the same order.
func (c *Client) Stat(ctx context.Context, items []StatItem) ([]StatResult, error) {
	var out struct {
		Items []StatResult `json:"items"`
	}
	err := c.do(ctx, http.MethodPost, "/fs/stat", map[string][]StatItem{"items": items}, &out)
	return out.Items, err
}

// Resolved is where a mentioned path lives: a checkout's (Repo, Path; the
// primary is repo "") or an absolute one (Abs).
type Resolved struct {
	Repo string `json:"repo,omitempty"`
	Path string `json:"path,omitempty"`
	Abs  string `json:"abs,omitempty"`
	Dir  bool   `json:"dir"`
}

// Resolve finds path: relative in the checkout named repo first, then the
// others; absolute (or ~) mapped back to a checkout when it lies in one.
func (c *Client) Resolve(ctx context.Context, repo, path string) (Resolved, error) {
	var out Resolved
	err := c.do(ctx, http.MethodGet, "/fs/resolve?"+url.Values{"repo": {repo}, "path": {path}}.Encode(), nil, &out)
	return out, err
}

type ChangedFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	OldPath   string `json:"old_path,omitempty"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	Committed bool   `json:"committed"`
}

type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

type Changes struct {
	Branch    string        `json:"branch"`
	Head      string        `json:"head"`
	Base      string        `json:"base"`
	MergeBase string        `json:"merge_base"`
	Commits   []Commit      `json:"commits"`
	Files     []ChangedFile `json:"files"`
}

func (c *Client) Changes(ctx context.Context, repo, base string) (Changes, error) {
	var out Changes
	err := c.do(ctx, http.MethodGet, "/git/changes?"+url.Values{"repo": {repo}, "base": {base}}.Encode(), nil, &out)
	return out, err
}

type FileDiff struct {
	Path      string `json:"path"`
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

func (c *Client) Diff(ctx context.Context, repo, base, path string) (FileDiff, error) {
	var out FileDiff
	err := c.do(ctx, http.MethodGet, "/git/diff?"+url.Values{"repo": {repo}, "base": {base}, "path": {path}}.Encode(), nil, &out)
	return out, err
}

// TerminalSession is one of the workspace's terminal sessions (shim
// termSessionInfo): a login shell the sidecar keeps across clients. Busy is
// a process other than the shell running in it; Command names that program.
type TerminalSession struct {
	ID        string    `json:"id"`
	N         int       `json:"n"`
	Repo      string    `json:"repo"`
	Dir       string    `json:"dir"`
	StartedAt time.Time `json:"started_at"`
	Attached  int       `json:"attached"`
	Busy      bool      `json:"busy"`
	Command   string    `json:"command,omitempty"`
}

// TerminalSessions lists the live terminal sessions, oldest first.
func (c *Client) TerminalSessions(ctx context.Context) ([]TerminalSession, error) {
	var out []TerminalSession
	err := c.do(ctx, http.MethodGet, "/term/sessions", nil, &out)
	return out, err
}

// CloseTerminalSession ends a terminal session: its shell is hung up and
// every attached client told.
func (c *Client) CloseTerminalSession(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/term/sessions/"+url.PathEscape(id), nil, nil)
}

// TerminalProxy returns a handler that forwards a browser's WebSocket upgrade
// to the sidecar's /term, its query string preserved — ?session= attaches to
// a live session, none creates one — except repo, which is always the
// caller's. httputil.ReverseProxy passes a 101 Switching Protocols through
// and splices the two connections.
func (c *Client) TerminalProxy(repo string) http.Handler {
	target, _ := url.Parse(base)
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/term"
			q := pr.In.URL.Query()
			q.Set("repo", repo)
			pr.Out.URL.RawQuery = q.Encode()
			pr.Out.Host = "sidecar"
		},
		Transport: c.stream.Transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "terminal: "+err.Error(), http.StatusBadGateway)
		},
	}
}
