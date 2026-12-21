// Package agentport is the harness port: running an agent in a workspace —
// a session started or resumed with a prompt, its normalized event stream,
// the messages a person sends mid-turn, and what it cost — plus the optional
// capabilities a harness may offer (reattaching after a restart, listing the
// models it can reach, stopping a turn, promising a read-only session,
// muting a session between its stage's turns).
package agentport

import (
	"context"
	"errors"

	"apothecary/internal/ports/envport"
)

type SessionID string

// AgentSpec is what a harness needs to invoke one agent stage. The agent
// name resolves inside the workspace: harness-native config is generated at
// bootstrap from the flow document's own agent declarations (FLOWLANG v3 —
// a flow carries its agents; there is no repo-side agents directory).
type AgentSpec struct {
	Agent    string
	Harness  string
	Model    string // provider/model
	MaxTurns int
}

type AgentInput struct {
	Prompt string // assembled per §3.2 (Run), or the reply to deliver (Resume)
	// Events receives the invocation's transcript AS IT HAPPENS — message
	// text, tool calls, plans, turn boundaries. nil = nobody is listening.
	// Called from the runner's goroutine; implementations must not block for
	// long (the engine buffers). A turn's turn_end is reported before the
	// runner prompts its next turn: the engine takes a question raised with
	// no turn reported open for one after the turn last ended.
	Events func(AgentEvent)
	// MCPServers are the MCP servers the stage's agent may call (its `mcp:`
	// list, FLOWLANG §1), resolved for this run: secrets filled, the builtin
	// browser turned into its workspace command. A runner registers them on
	// the session it opens or loads — so they are the agent's, not the
	// workspace's — and must never log or persist them.
	MCPServers []MCPServer
	// HarnessOptions are the stage's options for the harness it runs on
	// (flow.Stage.HarnessOptions). Like MCPServers they ride every call —
	// Run, Resume, Reattach — because they choose the agent process the
	// session lives in. Never set for a read-only session.
	HarnessOptions map[string]string
	// Attempt is the stage's spec when a Resume starts a new attempt in the
	// stage's session, nil when it replies within one.
	Attempt *AgentSpec
	// Inbox holds the human's messages for this invocation. A runner that can
	// deliver them mid-invocation takes them at the end of each turn; one
	// that cannot simply never takes them, and the engine carries them into
	// the next prompt. It also carries a forced take-over's request to stop
	// the turn in flight, which only a runner that can stop a turn takes up
	// (StopTurn); one that cannot never calls it.
	// nil = no messages.
	Inbox Inbox
	// ReadOnly: the session must not change the workspace (the Ask pane's
	// session, beside a stage's). A runner that cannot promise it says so
	// (ReadOnlyCapable) and is never asked.
	ReadOnly bool
	// Model, on a Resume, switches the session to this model before the
	// prompt; "" keeps the session's.
	Model string
}

// ReadOnlyCapable is an OPTIONAL AgentRunner capability: whether it can run
// a session that cannot change the workspace (AgentInput.ReadOnly).
type ReadOnlyCapable interface {
	CanReadOnly() bool
}

// HarnessOptionsCapable is an OPTIONAL AgentRunner capability: whether it can
// apply a stage's harness options (AgentInput.HarnessOptions).
type HarnessOptionsCapable interface {
	TakesHarnessOptions() bool
}

// MCPServer is one MCP server an agent session can call: a local command
// speaking MCP on stdio in the workspace (Command), or a remote server over
// streamable HTTP (URL). Values are final — a harness passes them through.
type MCPServer struct {
	Name    string
	Command []string
	URL     string
	Env     map[string]string
	Headers map[string]string
}

// UserMessage is one message a human sent to a running agent.
type UserMessage struct {
	ID   string
	Text string
	// Verbatim marks text the engine composed (the handback prompt that
	// ends a take-over): delivered as it is, not framed as a human's words.
	Verbatim bool
}

// Inbox is the engine-owned queue of human messages for one invocation.
type Inbox interface {
	// Wake is signalled (buffered, coalescing) whenever a message is queued,
	// when a hold ends and when a forced take-over asks to stop a turn.
	Wake() <-chan struct{}
	// Take removes and returns every queued message: taking IS delivering,
	// so a runner takes only what it is about to send, and reports it as a
	// user_message before the turn it starts (a hold's release waits on it).
	Take() []UserMessage
	// Held reports whether a human holds the session (a take-over). While
	// held, a turn that ends with nothing queued is not the invocation's
	// end: the runner waits for the holder's next message (Wake) and keeps
	// going in the same session. The hold ends with a Wake and Held false.
	Held() bool
	// StopTurn is how a runner that can stop a turn takes up a forced
	// take-over's request to stop the turn with this id (AgentEvent.Turn),
	// on a Wake. True: a stop was asked for and still stands, and the
	// runner, having taken it up, must end that turn and carry on as at any
	// turn end, so the same session waits for the holder; the engine
	// refuses the turn's questions (ask_human) from then until the runner
	// reports its turn_end (Events), which it must before starting another.
	// False: no stop for that turn — none was asked, or a question the turn
	// raised first keeps it running. A runner that cannot stop a turn never
	// calls it, and its turn runs on, questions and all. Naming the turn
	// keeps a request that arrives late from stopping the holder's next one.
	StopTurn(turn string) bool
}

// AgentEvent kinds.
const (
	AgentEvMessage     = "message"      // Text: a chunk of the agent's reply
	AgentEvThought     = "thought"      // Text: a chunk of visible reasoning
	AgentEvTool        = "tool"         // Tool: a tool call, created or updated
	AgentEvPlan        = "plan"         // Plan: the agent's current todo list
	AgentEvPermission  = "permission"   // Tool + Text: a permission request and its outcome
	AgentEvTurnStart   = "turn_start"   // Turn
	AgentEvTurnEnd     = "turn_end"     // Turn, StopReason, Error
	AgentEvUserMessage = "user_message" // Messages: what was delivered to the agent, Text: as sent
	AgentEvNotice      = "notice"       // Text: something about the agent process itself (it exited, a gap)
	AgentEvSession     = "session"      // Text: the session id, as soon as it exists
)

// AgentEvent is one normalized fact about a running agent. Cursor is an
// opaque position in the runner's own stream: handed back to Reattach after
// an engine restart, it resumes the stream right after this event.
type AgentEvent struct {
	Kind       string
	Turn       string
	Text       string
	Tool       *AgentTool
	Plan       []AgentPlanEntry
	StopReason string
	Error      string
	Messages   []UserMessage
	Cursor     string
	// Usage, on a turn_end, is what that one turn spent — so the engine can
	// account for the turns a take-over prompted.
	Usage *Usage
}

type AgentTool struct {
	ID        string
	Title     string
	Kind      string // read|edit|delete|move|search|execute|think|fetch|other
	Status    string // pending|in_progress|completed|failed
	Input     string // raw input, JSON (truncated)
	Output    string // text output (truncated)
	Locations []string
	Diffs     []AgentDiff
	// Cut: what the runner cut from this update's payloads, and where the
	// whole of them is kept; nil when nothing was cut.
	Cut *ToolCut
}

// ToolCut is what a tool call update lost to the stream's size caps: each
// payload's original size in bytes (0: not cut), and Spool, the workspace
// file that holds the call's payloads whole.
type ToolCut struct {
	Spool       string
	InputBytes  int
	OutputBytes int
	// Diffs is one entry per diff of the update, in its order.
	Diffs []DiffCut
}

type DiffCut struct {
	OldBytes int
	NewBytes int
}

type AgentDiff struct {
	Path    string
	OldText string
	NewText string
}

type AgentPlanEntry struct {
	Content  string
	Status   string // pending|in_progress|completed
	Priority string
}

type Usage struct {
	InputTokens  int
	OutputTokens int
	CostUSD      float64
}

// AgentResult is what a harness reports about one agent invocation. Note what
// is absent: a verdict. A verdict is a declared output file (FLOWLANG §4), and
// the engine reads it from the path the flow bound — one source of truth, so a
// harness cannot report APPROVE over a file that says REJECT.
type AgentResult struct {
	Session   SessionID
	Output    string
	TurnsUsed int
	Usage     Usage
}

// ErrSessionGone: the session cannot be loaded any more (the workspace was
// rebuilt, the harness lost it). An attempt then starts a new one.
var ErrSessionGone = errors.New("session cannot be loaded")

type AgentRunner interface {
	Run(ctx context.Context, env envport.EnvID, spec AgentSpec, in AgentInput) (AgentResult, error)
	// Resume continues session s with in.Prompt as the next message;
	// ErrSessionGone when s cannot be loaded.
	Resume(ctx context.Context, env envport.EnvID, s SessionID, in AgentInput) (AgentResult, error)
}

// AgentReattacher is an OPTIONAL AgentRunner capability: after an engine
// restart, pick up a turn that is STILL RUNNING in session s (the agent
// process outlived the engine) instead of resuming it with a new message.
// cursor is the last AgentEvent.Cursor the engine recorded ("" = none). ok is
// false when nothing is in flight for s — the caller then resumes normally.
type AgentReattacher interface {
	// Reattachable reports, quickly, whether Reattach has something to
	// follow: a turn of s still running, or one that finished after cursor
	// while nobody was listening. turn is that turn's id (AgentEvent.Turn):
	// its turn_start may lie before cursor, so the engine learns from here
	// which turn is open — the one a forced take-over stops.
	Reattachable(ctx context.Context, env envport.EnvID, s SessionID, cursor string) (turn string, ok bool)
	Reattach(ctx context.Context, env envport.EnvID, s SessionID, cursor string, in AgentInput) (res AgentResult, ok bool, err error)
}

// SessionMuter is an OPTIONAL AgentRunner capability: mute session s once an
// invocation in it has returned. A muted session answers nothing until the
// runner is next asked to drive it, so another session's message (an
// agent's broadcast in the same harness process) cannot make it act. Resume
// and Reattach unmute it only once its setup has succeeded, just before
// driving it: one that fails before that (ErrSessionGone) leaves it muted.
// A session Run opens is muted from the start in the same way, so one
// whose id never reaches the caller (Run cancelled mid-setup) stays muted.
// Nothing is closed or stopped: the session, its process and its history
// stay as they were, for the stage's next attempt to continue.
type SessionMuter interface {
	MuteSession(ctx context.Context, env envport.EnvID, s SessionID) error
}

// ErrCannotMute: the runner's workspace cannot mute a session (its sidecar
// predates muting). The session acts as it always did; the caller says so.
var ErrCannotMute = errors.New("this workspace cannot mute an agent session")

// AgentModelLister is an OPTIONAL AgentRunner capability: ask the agent IN
// the environment which models it will accept — the authoritative list, as
// opposed to what the provider serves (the installed harness version may not
// know a model the provider still offers). Ids are the agent's own spelling.
type AgentModelLister interface {
	AgentModels(ctx context.Context, env envport.EnvID) ([]string, error)
}

// AgentStopper is an OPTIONAL AgentRunner capability: stop whatever agent
// process the runner keeps alive in the environment (a run that ended gives
// up its credentials, and a live agent holds them in memory).
type AgentStopper interface {
	StopAgent(ctx context.Context, env envport.EnvID) error
}
