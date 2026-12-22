package event

// The agent transcript (DESIGN: chat). An agent stage runs as a live session
// whose conversation the engine records as it happens: what the engine sent
// (agent_prompted), what the agent said and did (agent_message, agent_tool,
// agent_plan), what the human sent it (message_queued → message_delivered).
//
// These events are COALESCED by the engine before they are appended — one
// event per message segment and per finished tool call, never one per
// streamed token — so the log stays replay-cheap. Token-level progress is
// ephemeral and travels separately (the run stream's "delta" frames). Replay
// ignores the content: only sessions, cursors and the message queue feed the
// run state.

const (
	// TypeAgentSession records the harness session an attempt runs in, as
	// soon as it exists — so a crash mid-invocation can resume (or reattach
	// to) the same session instead of starting the agent over.
	TypeAgentSession  Type = "agent_session"
	TypeAgentPrompted Type = "agent_prompted"
	TypeAgentMessage  Type = "agent_message"
	TypeAgentTool     Type = "agent_tool"
	TypeAgentPlan     Type = "agent_plan"
	TypeAgentNotice   Type = "agent_notice"
	// TypeMessageQueued / TypeMessageDelivered are a holder's message to the
	// agent they took over: accepted, then handed to it at the end of its turn.
	TypeMessageQueued    Type = "message_queued"
	TypeMessageDelivered Type = "message_delivered"
	// TypeHoldTaken / TypeHoldReleased bracket a TAKE-OVER: a human holding
	// the running agent's session. While held, the end of a turn is not the
	// end of the stage — the agent waits for the holder's next message — and
	// the stage can only end once the hold is released, which hands the
	// task back with a fixed prompt. The pair is the timeline's record of the
	// hold: who, how long, how many turns, what it cost.
	TypeHoldTaken    Type = "hold_taken"
	TypeHoldReleased Type = "hold_released"
	// TypeHoldOpened: the opening turn of a hold that opened its attempt
	// (start_held) ended — the agent's own answer to the stage prompt. Every
	// turn after it is the holder's.
	TypeHoldOpened Type = "hold_opened"
)

// AgentPrompted kinds: why the engine sent the agent this text.
const (
	PromptStage    = "stage"    // the stage's assembled prompt (a fresh attempt)
	PromptAnswer   = "answer"   // answers to the questions the attempt parked on
	PromptRestart  = "restart"  // re-entry after an engine restart
	PromptMessages = "messages" // human messages carried into the prompt
	PromptHandback = "handback" // the take-over ended: finish the task
)

type AgentSession struct {
	StageID   string `json:"stage_id"`
	Attempt   int    `json:"attempt,omitempty"`
	SessionID string `json:"session_id"`
}

type AgentPrompted struct {
	StageID   string `json:"stage_id"`
	Attempt   int    `json:"attempt,omitempty"`
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
	// Bytes is the text's whole size when Truncated; Uncut names the whole
	// text in the engine's uncut store ("" when it was not kept).
	Bytes int    `json:"bytes,omitempty"`
	Uncut string `json:"uncut,omitempty"`
}

// AgentMessage is one contiguous segment of the agent's reply (or, Thought,
// of its visible reasoning). Segment is stable across the live deltas that
// preceded it, so a viewer can replace its streamed draft with this.
type AgentMessage struct {
	StageID string `json:"stage_id"`
	Attempt int    `json:"attempt,omitempty"`
	Turn    string `json:"turn,omitempty"`
	Segment string `json:"segment"`
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
	// Truncated: Text is the head of a longer segment, Bytes its whole
	// size, Uncut its name in the engine's uncut store ("" when not kept).
	Truncated bool   `json:"truncated,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Uncut     string `json:"uncut,omitempty"`
}

// AgentTool is one tool call in its final state (or its last known state,
// when the turn ended before it finished).
type AgentTool struct {
	StageID    string      `json:"stage_id"`
	Attempt    int         `json:"attempt,omitempty"`
	Turn       string      `json:"turn,omitempty"`
	ToolCallID string      `json:"tool_call_id"`
	Title      string      `json:"title,omitempty"`
	Kind       string      `json:"kind,omitempty"`
	Status     string      `json:"status,omitempty"`
	Input      string      `json:"input,omitempty"`
	Output     string      `json:"output,omitempty"`
	Locations  []string    `json:"locations,omitempty"`
	Diffs      []AgentDiff `json:"diffs,omitempty"`
	// Cut: what the workspace sidecar cut from the payloads above, and the
	// workspace file holding them whole (agentport.ToolCut).
	Cut    *ToolCut `json:"cut,omitempty"`
	Cursor string   `json:"cursor,omitempty"`
}

// ToolCut is a tool call's payloads' original sizes in bytes (0: not cut)
// and Spool, the workspace file that holds them whole.
type ToolCut struct {
	Spool       string    `json:"spool"`
	InputBytes  int       `json:"input_bytes,omitempty"`
	OutputBytes int       `json:"output_bytes,omitempty"`
	Diffs       []DiffCut `json:"diffs,omitempty"`
}

type DiffCut struct {
	OldBytes int `json:"old_bytes,omitempty"`
	NewBytes int `json:"new_bytes,omitempty"`
}

type AgentDiff struct {
	Path    string `json:"path"`
	OldText string `json:"old_text,omitempty"`
	NewText string `json:"new_text"`
}

type AgentPlan struct {
	StageID string      `json:"stage_id"`
	Attempt int         `json:"attempt,omitempty"`
	Turn    string      `json:"turn,omitempty"`
	Entries []PlanEntry `json:"entries"`
	Cursor  string      `json:"cursor,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status,omitempty"`
	Priority string `json:"priority,omitempty"`
}

// AgentNotice is something about the agent session itself rather than its
// work: the process exited, a permission was auto-approved, a turn errored.
type AgentNotice struct {
	StageID string `json:"stage_id"`
	Attempt int    `json:"attempt,omitempty"`
	Text    string `json:"text"`
	Cursor  string `json:"cursor,omitempty"`
}

type MessageQueued struct {
	MessageID string `json:"message_id"`
	Text      string `json:"text"`
	StageID   string `json:"stage_id,omitempty"`
	// AttachmentIDs are the files the holder attached to the message: owned
	// by the run in its take-over chat, delivered under takeover/.
	AttachmentIDs []string `json:"attachment_ids,omitempty"`
}

type MessageDelivered struct {
	MessageIDs []string `json:"message_ids"`
	StageID    string   `json:"stage_id,omitempty"`
	Attempt    int      `json:"attempt,omitempty"`
}

// HoldTaken: a human took over the agent stage's live session. From here
// the agent's turns end into a wait for the holder, not into the stage's
// output check. Start marks a hold the attempt opened in (start_held),
// taken before its stage prompt: the agent owes it an opening turn of its
// own, until hold_opened.
type HoldTaken struct {
	StageID string `json:"stage_id"`
	Attempt int    `json:"attempt,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	Start   bool   `json:"start,omitempty"`
}

// HoldOpened: a start hold's opening turn is over (TypeHoldOpened).
type HoldOpened struct {
	StageID string `json:"stage_id"`
	Attempt int    `json:"attempt,omitempty"`
}

// HoldReleased closes a hold with its account: how long it lasted (from
// hold_taken to here), and what the holder's turns spent — every leg of it,
// across any park. Reason says how it ended: the holder handing the task
// back (the handback prompt follows), or the attempt ending underneath it
// (a harness error, a timeout, an abort).
type HoldReleased struct {
	StageID    string `json:"stage_id"`
	Attempt    int    `json:"attempt,omitempty"`
	UserID     string `json:"user_id,omitempty"`
	Reason     string `json:"reason"` // released|stage_ended
	DurationMS int64  `json:"duration_ms"`
	HoldSpend
}

// HoldSpend is what a hold's turns cost: the turns the holder's messages
// prompted, the messages themselves, and their token/cost usage.
type HoldSpend struct {
	Turns    int    `json:"turns,omitempty"`
	Messages int    `json:"messages,omitempty"`
	Usage    *Usage `json:"usage,omitempty"`
}

// Add folds another leg's spend in.
func (s *HoldSpend) Add(o HoldSpend) {
	s.Turns += o.Turns
	s.Messages += o.Messages
	if o.Usage != nil {
		if s.Usage == nil {
			s.Usage = &Usage{}
		}
		s.Usage.InputTokens += o.Usage.InputTokens
		s.Usage.OutputTokens += o.Usage.OutputTokens
		s.Usage.CostUSD += o.Usage.CostUSD
	}
}

// HoldReleased reasons.
const (
	HoldReleasedByUser = "released"
	HoldEndedWithStage = "stage_ended"
)

func (*AgentSession) EventType() Type     { return TypeAgentSession }
func (*AgentPrompted) EventType() Type    { return TypeAgentPrompted }
func (*AgentMessage) EventType() Type     { return TypeAgentMessage }
func (*AgentTool) EventType() Type        { return TypeAgentTool }
func (*AgentPlan) EventType() Type        { return TypeAgentPlan }
func (*AgentNotice) EventType() Type      { return TypeAgentNotice }
func (*MessageQueued) EventType() Type    { return TypeMessageQueued }
func (*MessageDelivered) EventType() Type { return TypeMessageDelivered }
func (*HoldTaken) EventType() Type        { return TypeHoldTaken }
func (*HoldReleased) EventType() Type     { return TypeHoldReleased }
func (*HoldOpened) EventType() Type       { return TypeHoldOpened }

func init() {
	registry[TypeAgentSession] = func() Payload { return &AgentSession{} }
	registry[TypeAgentPrompted] = func() Payload { return &AgentPrompted{} }
	registry[TypeAgentMessage] = func() Payload { return &AgentMessage{} }
	registry[TypeAgentTool] = func() Payload { return &AgentTool{} }
	registry[TypeAgentPlan] = func() Payload { return &AgentPlan{} }
	registry[TypeAgentNotice] = func() Payload { return &AgentNotice{} }
	registry[TypeMessageQueued] = func() Payload { return &MessageQueued{} }
	registry[TypeMessageDelivered] = func() Payload { return &MessageDelivered{} }
	registry[TypeHoldTaken] = func() Payload { return &HoldTaken{} }
	registry[TypeHoldReleased] = func() Payload { return &HoldReleased{} }
	registry[TypeHoldOpened] = func() Payload { return &HoldOpened{} }
}
