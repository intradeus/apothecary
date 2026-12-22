// Package engine is the factory engine: it interprets flows (DESIGN.md §3),
// drives runs through their lifecycle (§2) as single-writer goroutines, owns
// ping raising/answering (§10), and performs run-creation preflight (§1).
// All vendor interaction goes through the ports (§4).
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oklog/ulid/v2"
	"go.opentelemetry.io/otel"

	"apothecary/internal/engine/authsink"
	"apothecary/internal/engine/modelcheck"
	"apothecary/internal/flow"
	"apothecary/internal/flow/reviewfile"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/logs"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/browserport"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/notifyport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/project/resolution"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runcore"
	"apothecary/internal/run/runinput"
	"apothecary/internal/skills"
	"apothecary/internal/workitem"
	"apothecary/internal/workitem/items"
	"apothecary/internal/workspace/checkout"
	"apothecary/internal/workspace/envstate"
	"apothecary/internal/workspace/idle"
	"apothecary/internal/workspace/runports"
	"apothecary/internal/workspace/wsname"
)

// SkillStore is the skill library as the engine sees it (TODO 38): turn a
// request's skillset refs into pins at run creation, carry a run's pins over
// to its rerun, and turn pins into the trees bootstrap lays down.
// Implemented by skillstore.Store.
type SkillStore interface {
	ResolveSkillsets(ctx context.Context, userID string, refs []skills.Ref) ([]event.SkillsetPin, error)
	RepinSkillsets(ctx context.Context, userID string, pins []event.SkillsetPin) ([]event.SkillsetPin, error)
	SkillTrees(ctx context.Context, pins []event.SkillsetPin) ([]skills.Tree, error)
}

// Config is the engine's static wiring (DESIGN2 §6.1): project-shaped
// configuration lives in Resolutions, policy limits in the SettingsSource.
type Config struct {
	EngineURL string // reachable from workspaces; default http://127.0.0.1:8080 (reverse tunnel)
	// MRPollInterval is the signal poll cadence (§3: 60s).
	MRPollInterval time.Duration
	// ThreadPollInterval is how often an idle run lists a merge request's
	// review threads (a second, heavier call than its status) when a phase
	// reacts to review comments. Default 4 × MRPollInterval.
	ThreadPollInterval time.Duration
	// RunsDir holds the uncut store (sessions/<run>/, sessionstore.go): the
	// whole of each transcript text the log cuts. Empty: none is kept.
	RunsDir string

	// AskHumanHold is how long an agent's turn stays live, blocked in
	// ask_human, before the engine parks the run: it cancels the turn,
	// gives the concurrency slot back, and resumes the same session with
	// the answer when it lands. Default 30m.
	AskHumanHold time.Duration
	// PingFileRetry is the wait between two reads of a ping's file when it
	// is captured (publishPingFiles, up to pingFileTries reads). Default 1s.
	PingFileRetry time.Duration
	// PublicURL is the UI's origin as a browser reaches it
	// (APOTHECARY_PUBLIC_URL): a notification links back to the gate or the
	// run it is about. Empty: notifications carry no link.
	PublicURL string
}

// Limits are the §14 caps: runs beyond MaxConcurrentRuns queue in pending
// FIFO; at MaxEnvironments live environments new tickets are refused. They
// protect the host, so they are the deployment's (the boot env), the same
// for every user. Negative means no cap; zero takes the default.
type Limits struct {
	MaxConcurrentRuns int
	MaxEnvironments   int
	// Sandbox is the sandbox sizing policy: the default size and the
	// ceiling a project's own size is held to. Unset: no limits.
	Sandbox envport.SandboxPolicy
}

// Unlimited is the Limits value meaning "no cap".
const Unlimited = -1

// RunsCapped reports whether concurrent runs are capped at all.
func (l Limits) RunsCapped() bool { return l.MaxConcurrentRuns >= 0 }

// EnvsCapped reports whether live environments are capped at all.
func (l Limits) EnvsCapped() bool { return l.MaxEnvironments >= 0 }

// engineURLFor is the URL env's workspace reaches the engine at: the
// provisioner's own when it supplies one (a Kubernetes pod reaches a Service,
// not a loopback relay), the configured one otherwise.
func (e *Engine) engineURLFor(envp envport.EnvProvisioner, env envport.EnvID) string {
	if p, ok := envp.(envport.EngineURLProvider); ok {
		if u := p.EngineURL(env); u != "" {
			return u
		}
	}
	return e.cfg.EngineURL
}

func (c *Config) withDefaults() Config {
	out := *c
	if out.EngineURL == "" {
		// Workspaces reach the engine through the provisioner's bridge:
		// localhost on both ends (deviation from §8's host.docker.internal
		// path — see docs/notes).
		out.EngineURL = "http://127.0.0.1:8080"
	}
	if out.MRPollInterval == 0 {
		out.MRPollInterval = 60 * time.Second
	}
	if out.ThreadPollInterval == 0 {
		out.ThreadPollInterval = 4 * out.MRPollInterval
	}
	if out.AskHumanHold == 0 {
		out.AskHumanHold = 30 * time.Minute
	}
	if out.PingFileRetry == 0 {
		out.PingFileRetry = time.Second
	}
	out.PublicURL = strings.TrimRight(out.PublicURL, "/")
	return out
}

func (l Limits) withDefaults() Limits {
	if l.MaxConcurrentRuns == 0 {
		l.MaxConcurrentRuns = 3
	}
	if l.MaxEnvironments == 0 {
		l.MaxEnvironments = 6
	}
	return l
}

type Engine struct {
	cfg   Config
	store event.Store
	// runs reads run views from store (the read side the services share).
	runs           *run.Reader
	resolver       resolution.Resolver
	flows          flow.Source
	configurations Configurations // nil = none: a start names its flow
	// holds is the idle loop's latest observation of which phase signals
	// hold, per run (the run page's "pending" for start: manual phases).
	holds    holdsRegistry
	settings SettingsSource
	channels []notifyport.NotificationChannel

	clock       func() time.Time
	newID       func() string
	log         *slog.Logger
	sink        EventSink
	runPorts    RunPorts
	attachments AttachmentStore
	snapshots   SnapshotStore
	skillLib    SkillStore
	pingIndex   PingLookup
	// wakeMu serializes the writes to a dormant run's log from outside its
	// goroutine that decide whether it gets a loop again: the dormant answer
	// path (two humans answering the two questions of one parked run must
	// not both decide they were the last, append, and wake it twice), the
	// other wakes, Play, RetryRun, Pause and Abort's dormant path.
	wakeMu sync.Mutex
	// settling (under wakeMu): runs Abort abandoned without a loop and is
	// still scrubbing and archiving; RetryRun and Archive refuse them as
	// still active, so no retry can slip in between the abandon and the
	// archive, and no other archive destroys the workspace before the scrub.
	settling map[string]bool
	// projectSecrets re-reads a project's secrets when an agent stage opens
	// its MCP servers; browser is the project browser, warmed for a run that
	// will use it (mcp.go). nil = off.
	projectSecrets ProjectSecretSource
	browser        browserport.Browser

	mu      sync.Mutex
	closing bool // Shutdown in progress: scheduleLocked stops admitting runs
	handles map[string]*runHandle
	// live fans out ephemeral agent progress (LiveDelta) to run viewers.
	live liveHub
	// crew is the agents on station right now, per run (crew.go): the war
	// room's live picture, never history.
	crew  crewBoard
	queue []string // pending runs waiting for a concurrency slot (§14 FIFO)
	// capacityLine is the runs waiting for room for their sandbox, first
	// come first served; capacityWake is closed when room may have freed
	// (capacity.go).
	capacityLine []string
	capacityWake chan struct{}
	// lastLimits are the limits scheduleLocked last admitted under: what the
	// slots gauge reports (metrics.go).
	lastLimits Limits
	pings      map[string]*Ping
	tokens     map[string]string // runID -> per-run bearer token (regenerated each boot, see notes)

	// authSink is the live workspaces a refreshed login is pushed into, and
	// the per-run auth brokers.
	authSink *authsink.Sink

	// envState is the workspace op gate and reconciled container statuses.
	envState *envstate.Store
	// use tracks what holds each run's sandbox, for stop-on-idle (sleep.go).
	use *idle.Tracker
	// teardown is told about every env destroy, in registration order.
	teardown []EnvTeardown
	// keepAwake looks inside a workspace due to stop for a use (sleep.go);
	// nil = none.
	keepAwake EnvKeepAwake

	// appendLocks holds one mutex per run serializing its appends (see
	// appendLock): runID -> *sync.Mutex.
	appendLocks sync.Map
	// items are the kinds of work item runs are started on; they hold the
	// per-item creation locks (the one-active-run rule).
	items *workitem.Registry
	// tickets reads the ticket a run starts from (freshRunTicket, Rerun);
	// nil = a run starts from the caller's copy, a rerun from the old run's.
	tickets TicketReader
	// notices hears install-level problems; nil = log only.
	notices Notices
}

type runHandle struct {
	cancel  context.CancelCauseFunc
	mailbox chan raiseReq  // agent-raised pings (ask_human shim path)
	answers chan answerReq // answers for any of this run's open pings
	// messages carries a human's messages to the running agent. Unbuffered:
	// a send succeeds only when an agent invocation, or a start hold's
	// opening prompt (promptOpening), is there to take it.
	messages chan msgReq
	// holds carries a take-over (or its release) to the running agent's
	// invocation, unbuffered for the same reason.
	holds chan holdReq
	// agentLive is set while an agent invocation runs (messages can land),
	// and while a start hold's opening invocation is still on its way, from
	// just before its hold_taken (admitOpening): a send then waits for it.
	agentLive atomic.Bool
	// opening is held by the loop from the drain of a start hold's opening
	// messages until its stage prompt is on the log (promptOpening). A send
	// reads agentLive under it: one that comes while the prompt is being
	// fixed waits until it is written, then reaches the opening invocation
	// like any message to a turn in progress — never the prompt it missed.
	opening sync.Mutex
	// parking is set while the loop goes from an invocation towards parked:
	// from the decision until the next invocation, or until it is gone. It
	// takes no delivery in between; liveLoop waits to see which way it went.
	parking atomic.Bool
	// leaving (under Engine.mu) is the loop past reading its cancel cause, or
	// committed to an end of its own (exec.commitEnd): a cancel can no longer
	// change how it exits (cancelLoop).
	leaving bool
	// cause (under Engine.mu) is the cancellation the loop exits on: the
	// first one sent (cancelLoop, Shutdown), as the run context reads it.
	cause error
	// archiveOnExit (under Engine.mu): an abort asked for the run to be
	// archived once its loop has abandoned it (Abort, runLoop).
	archiveOnExit bool
	// loading (under Engine.mu) is open while the loop reads the run's log,
	// nil once it has (runLoop): a loop that cannot read it leaves without
	// acting on a cancel, so cancelLoop waits to see which way it goes
	// rather than hand it a cause it would lose.
	loading chan struct{}
	// relaunch: the loop left for an outcome's chain, and the next one runs
	// it (finish). Set and read on the loop's own goroutine.
	relaunch bool
	// raising (under Engine.mu) counts the agent's questions registered by
	// RaiseQuestion and not yet opened by the invocation (admit): a forced
	// take-over counts them as open.
	raising int
	// stopAsked and stopping (under Engine.mu), until that turn ends or the
	// invocation does: stopAsked is the turn a forced take-over asked to
	// stop, which a question RaiseQuestion registers first withdraws;
	// stopping is that turn once the runner has taken the stop up
	// (acceptStop), and RaiseQuestion refuses meanwhile. A runner that
	// cannot stop a turn never takes it up: its questions stay welcome.
	stopAsked string
	stopping  string
	// agentTurn (under Engine.mu) is the turn the runner last reported
	// started and not yet ended, as it reports it (ahead of the loop, which
	// may be behind on its events): the turn a question raised now is from.
	// endedTurn is the turn it last reported ended. A runner reports a
	// turn's end before it prompts the next, but may report the next one's
	// start only after that prompt has run tools: a question raised with no
	// turn reported open comes after endedTurn, and is not that turn's.
	agentTurn string
	endedTurn string
	// idle is set while the run sits between phases with its merge requests
	// open (PLAN6): the loop only polls the repository host, so it does not
	// hold a concurrency slot.
	idle atomic.Bool
	// capacity (under Engine.mu) is set while the run waits for room for
	// its sandbox on the capacity line: like idle, it holds no slot.
	capacity bool
	// phaseStarts carries a human's "run this phase now" to an idle loop.
	phaseStarts chan phaseStartReq
	done        chan struct{}
}

// PingGate, PingDebug, PingManual and PingImpasse are re-exported for the
// engine's callers (the HTTP layer and tests); the vocabulary itself belongs
// to the event catalog.
const (
	PingGate    = event.PingGate
	PingDebug   = event.PingDebug
	PingManual  = event.PingManual
	PingImpasse = event.PingImpasse
)

// Ping is an open (or answered) human interaction. Gate pings are raised by
// the engine at human_gate stages; agent pings arrive via RaisePing (§10).
type Ping struct {
	ID       string
	RunID    string
	Type     string // event.Ping*: gate|debug|phase_confirm|select|clarification|blocker|permission
	Question string
	Context  string
	// Files are the attached workspace paths (first = the primary reviewed
	// document); Link is a resolved URL payload (a gate's mr_url/workspace
	// sentinel). Typed at the source — never sniffed apart (DESIGN-FILES §4).
	Files []string
	Link  string
	// FileTypes is each shown file's port type, by path, for the files with
	// a structured type: what offers curation (event.PingRaised.FileTypes).
	FileTypes map[string]string
	StageID   string      // flow stage in flight when raised (PLAN4 M15)
	Form      *event.Form // what a question asks (AnswerKind form)
	// AnswerKind is the shape of the answer this ping takes (event.Answer*):
	// what the UI renders and the one thing validation reads.
	AnswerKind string
	// Choices is what a choice ping may be answered (event.AnswerChoice).
	Choices []event.Choice
	// Phase is the phase the ping belongs to; EndsPhase, on a debug ping,
	// says giving up ends that phase run rather than the run (the card
	// words its button by it).
	Phase     string
	EndsPhase bool
	// Trees, on a debug ping: each checkout's working copy as the run
	// parked (handedits.go).
	Trees map[string]string
	// Ref is the ping's reference (build#3/decision#1), set as it is
	// recorded (runcore.State.PingRefs).
	Ref      string
	RaisedAt time.Time

	key            string       // the raiser's idempotency key (RaisePing)
	turn           string       // the agent's turn that raised it (runHandle.agentTurn); "" unknown
	after          string       // with turn unknown, the turn reported ended before it was raised (runHandle.endedTurn): not its turn
	answered       bool         // guarded by Engine.mu
	queued         bool         // an answer is on its way to the loop; guarded by Engine.mu
	answer         *PingAnswer  // set before done closes; read only after <-done
	deliveredFiles []answerFile // the answer's attachments, where delivered; set before done closes
	done           chan struct{}
	// handedBack: the agent's turn ended without the answer — the engine
	// parked the run after the live hold (Config.AskHumanHold), or the turn
	// ended on its own. An answer arriving after that point was NEVER seen
	// by the agent, however fast it lands, so the stage must pause and
	// deliver it on resume rather than treat the question as closed. The
	// ask_human long-poll reads it (410: stop waiting). Atomic, not
	// mutex-guarded: the HTTP side reads it without the engine lock.
	handedBack atomic.Bool
}

// HandOff records how a ping's tool call ended: delivered=false when the
// agent was handed back its turn without the answer, true when the answer
// went back in-band and the agent has it.
func (p *Ping) HandOff(delivered bool) { p.handedBack.Store(!delivered) }

// HandedBack reports whether the agent was given its turn back without an
// answer — the run parked on it — i.e. whether an answer arriving now is
// news to the agent, delivered by resuming its session.
func (p *Ping) HandedBack() bool { return p.handedBack.Load() }

// Primary is the ping's primary payload for notifications and legacy JSON:
// the link, or the first attached file.
func (p *Ping) Primary() string {
	if p.Link != "" {
		return p.Link
	}
	if len(p.Files) > 0 {
		return p.Files[0]
	}
	return ""
}

// DeliveredArtifacts are the workspace paths the human's answer attachments
// were written to. Valid only after Await returns true (set before done closes).
func (p *Ping) DeliveredArtifacts() []string { return answerPaths(p.deliveredFiles) }

type PingAnswer struct {
	Answer   string // approve|reject (yes_no), accept|decline (form), a choice's id (choice)
	Feedback string
	// By is who answered: the account that sent it (event.PingAnswered.By).
	By string
	// Content is an accepted form's values, by field id (validateForm).
	Content map[string]any
	// AttachmentIDs are the answer's attached files (claimed for the ping by
	// the API before the answer is submitted); recorded on ping_answered so
	// the association is a replayable fact.
	AttachmentIDs []string
	// Review is the person's comments on the files the ping showed
	// (validateReview); Feedback is then its summary.
	Review []event.ReviewComment
	// Curated is what the person made of each review document the gate
	// showed, by path (validateCuration): decisions over the document as
	// shown — which items are posted, how they read.
	Curated map[string]reviewfile.Curation
}

// Await blocks until the ping is answered or ctx expires. It is safe to call
// from any number of goroutines (long-poll handlers, the ask_human shim path).
func (p *Ping) Await(ctx context.Context) (PingAnswer, bool) {
	select {
	case <-p.done:
		return *p.answer, true
	case <-ctx.Done():
		return PingAnswer{}, false
	}
}

// Answered reports the answer without blocking, if there is one.
func (p *Ping) Answered() (PingAnswer, bool) {
	select {
	case <-p.done:
		return *p.answer, true
	default:
		return PingAnswer{}, false
	}
}

// ComposeAnswer renders a ping's answer the way the agent that asked it should
// read it. ONE renderer for both delivery paths — the ask_human tool return
// (the shim prints this text verbatim) and the resume message of a stage that
// paused on the question — so what the agent is told never depends on which
// path the answer happened to take.
func ComposeAnswer(p *Ping) string {
	ans, ok := p.Answered()
	if !ok {
		return ""
	}
	return composeAnswerText(p.AnswerKind, p.Form, ans, p.Files, p.deliveredFiles)
}

// composeAnswerText is the renderer proper. It takes the form and the answer
// rather than a Ping because the resume path reads them off the ping_raised
// and ping_answered EVENTS — the run had no loop when the human answered, so
// there is no live ping to ask.
func composeAnswerText(kind string, form *event.Form, ans PingAnswer, shown []string, delivered []answerFile) string {
	var text string
	switch {
	case kind == event.AnswerForm:
		text = composeFormText(form, ans.Answer, ans.Feedback, ans.Content)
	case ans.Feedback != "":
		text = ans.Answer + "\n(note: " + ans.Feedback + ")"
	default:
		text = ans.Answer
	}
	// A review of the files the question showed follows the answer, each
	// comment where it was made.
	var b strings.Builder
	if len(ans.Review) > 0 {
		if text != "" {
			b.WriteString("\n\n")
		}
		named := renderReview(&b, shown, ans.Review, delivered)
		return text + strings.TrimRight(b.String(), "\n") + attachedFilesNote(unnamed(delivered, named))
	}
	return text + attachedFilesNote(answerPaths(delivered))
}

type raiseReq struct {
	p   *Ping
	ack chan struct{}
}

// answerReq hands one answer to the run's loop. ack is how the loop says what
// it did with it: nil (recorded), or an error the caller must act on. Without
// it an answer could be dropped into the buffered channel of a loop that is
// already exiting and the human would be told it landed — which is the
// failure mode this whole path exists to remove, one level down.
type answerReq struct {
	p   *Ping
	ans PingAnswer
	ack chan error // buffered 1
}

// answerSettle bounds how long AnswerPing keeps trying across a run's
// live/dormant transition before telling the human to retry.
const (
	answerSettle     = 5 * time.Second
	answerSettleStep = 50 * time.Millisecond
	// answerLanding is how long an answer waits to hear it landed before the
	// queue's word for it is enough (answerLive).
	answerLanding = 2 * time.Second
)

var (
	errAborted  = errors.New("run aborted")
	errPaused   = errors.New("run paused")
	errShutdown = errors.New("engine shutting down")
	// errWaitingOnHuman parks a run that has nothing left to do but wait for
	// an answer. Not a failure and not the pause button: the loop exits, the
	// concurrency slot goes back to the pool, and the answer itself brings
	// the run back (Engine.AnswerPing's dormant path). Everything needed to
	// re-enter is already in the log — that is what makes giving up the
	// goroutine safe rather than clever.
	errWaitingOnHuman = errors.New("run waiting on a human")
	// errNoLoop is internal: the run's loop went away between the handle
	// lookup and the answer reaching it, so the caller retries as dormant.
	errNoLoop = errors.New("run loop gone")
	// errRunBusy is internal: the run is mid-transition — a loop is starting,
	// or one is exiting into dormancy — and neither path owns the answer yet.
	// Retried within answerSettle rather than shown to a human, who would
	// only be told to click the same button again.
	errRunBusy = errors.New("run busy")

	// Sentinel errors for API status mapping.
	ErrRunNotActive = errors.New("run is not active")
	ErrPingNotFound = errors.New("ping not found")
	ErrPingAnswered = errors.New("ping already answered")
	// ErrArtifactIsURL marks a gate whose payload is a link (mr_url), not a
	// workspace artifact — the UI keeps the link-out behavior (DESIGN3 §3).
	ErrArtifactIsURL = errors.New("ping payload is a URL, not an artifact")
	// ErrNoArtifact marks a ping without a readable payload artifact.
	ErrNoArtifact = errors.New("ping has no payload artifact")

	// ErrNoConfiguration: the configuration a start names is not the
	// workshop's.
	ErrNoConfiguration = errors.New("no such configuration in this workshop")
	// ErrNoDefault: a start names neither a configuration nor a flow, and
	// the workshop sets no default for what it is on.
	ErrNoDefault = errors.New("no default configuration")
	// ErrConfigurationAndFlow: a start names both (a configuration names
	// its flow).
	ErrConfigurationAndFlow = errors.New("name a configuration or a flow, not both")
	// ErrSecretsNotAllowed: a person may not start a flow that reads the
	// workshop's secrets outside its configurations.
	ErrSecretsNotAllowed = errors.New("not allowed to run a flow that reads the workshop's secrets")
)

// Deps is everything an Engine is built from. Config, Store, Resolver and
// Flows are required; every other field may be left zero:
//
//   - Settings: StaticSettings at the default limits.
//   - Configurations: none; a start must name its flow.
//   - Sink, Attachments, Snapshots, Skills, PingLookup, ProjectSecrets,
//     Browser: off (see each type for what "off" means).
//   - RunPorts: a relay-less runports service (exposure off).
//   - EnvState: a store over the same store and resolver, on Clock.
//   - AuthSink: a keyless sink (omp's broker logins off).
//   - Teardown: none; hooks run in order on every workspace destroy.
//   - KeepAwake: none; an idle workspace stops whatever runs in its
//     terminals.
//   - Tickets: none; a run starts from the caller's copy of its ticket, and
//     a rerun from the old run's, instead of the ticket as it is now.
//   - Notices: none; reaper failures are only logged.
//   - Clock: time.Now; NewID: a ULID; Log: slog.Default().
//
// The composition root (cmd/apothecaryd) shares RunPorts, EnvState and
// AuthSink with the API, so it builds them first and hands them in here.
type Deps struct {
	Config   Config
	Store    event.Store
	Resolver resolution.Resolver
	Flows    flow.Source
	Settings SettingsSource
	Channels []notifyport.NotificationChannel
	// Configurations are the workshop's configurations and defaults.
	Configurations Configurations

	Sink           EventSink
	Attachments    AttachmentStore
	Snapshots      SnapshotStore
	Skills         SkillStore
	PingLookup     PingLookup
	ProjectSecrets ProjectSecretSource
	Browser        browserport.Browser

	RunPorts  RunPorts
	EnvState  *envstate.Store
	AuthSink  *authsink.Sink
	Teardown  []EnvTeardown
	KeepAwake EnvKeepAwake
	Tickets   TicketReader
	// Items are the kinds of work item runs start on; nil = every kind
	// (workitem/items).
	Items   *workitem.Registry
	Notices Notices

	Clock func() time.Time
	NewID func() string
	Log   *slog.Logger
}

// Notices hears the install-level problems the engine meets (notices.Service); nil = log only.
type Notices interface {
	ReaperEnvs(ctx context.Context, failures []string)
}

func New(d Deps) *Engine {
	if d.Settings == nil {
		d.Settings = StaticSettings{L: Limits{}.withDefaults()}
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.NewID == nil {
		d.NewID = func() string { return ulid.Make().String() }
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Items == nil {
		d.Items = items.All()
	}
	e := &Engine{
		items:          d.Items,
		cfg:            d.Config.withDefaults(),
		store:          d.Store,
		runs:           &run.Reader{Store: d.Store},
		resolver:       d.Resolver,
		flows:          d.Flows,
		configurations: d.Configurations,
		settings:       d.Settings,
		channels:       d.Channels,
		clock:          d.Clock,
		newID:          d.NewID,
		log:            d.Log,
		sink:           d.Sink,
		attachments:    d.Attachments,
		snapshots:      d.Snapshots,
		skillLib:       d.Skills,
		pingIndex:      d.PingLookup,
		projectSecrets: d.ProjectSecrets,
		browser:        d.Browser,
		runPorts:       d.RunPorts,
		envState:       d.EnvState,
		authSink:       d.AuthSink,
		teardown:       d.Teardown,
		keepAwake:      d.KeepAwake,
		tickets:        d.Tickets,
		notices:        d.Notices,
		use:            idle.NewAt(d.Clock),
		handles:        map[string]*runHandle{},
		settling:       map[string]bool{},
		pings:          map[string]*Ping{},
		tokens:         map[string]string{},
	}
	if e.envState == nil {
		e.envState = envstate.New(e.runs, d.Resolver, d.Clock, e.log)
	}
	if e.authSink == nil {
		e.authSink = authsink.New(e.runs, d.Resolver, nil, e.log)
	}
	if e.runPorts == nil {
		e.runPorts = runports.New(e.runs, d.Resolver, nil, runports.Config{}, e.log)
	}
	e.registerMetrics(otel.Meter("apothecaryd"))
	return e
}

// RunPorts is what the engine asks of port exposure: publish a workspace's
// ports when it comes up, bring them back after a rebuild, and expose one
// port (a service's) on demand.
type RunPorts interface {
	AutoExpose(ctx context.Context, runID string, envp envport.EnvProvisioner, id envport.EnvID) []event.Link
	ReopenAfterRebuild(ctx context.Context, runID string, envp envport.EnvProvisioner, id envport.EnvID, editor envport.EditorSettings)
	Expose(ctx context.Context, runID string, port int) (string, error)
}

// runOwner is a run's owner (its run_created user_id), "" when unknown:
// the store's row when it keeps one, else the reduced log.
func (e *Engine) runOwner(ctx context.Context, runID string) string {
	if vl, ok := e.store.(run.ViewLookup); ok {
		if v, found, err := vl.RunView(ctx, runID); err == nil && found {
			return v.UserID
		}
	}
	evs, err := e.store.Events(ctx, runID, 0)
	if err != nil || len(evs) == 0 {
		return ""
	}
	return run.Reduce(evs).UserID
}

// limits reads the deployment's caps, falling back to defaults on error
// (a broken source must not brick admission).
func (e *Engine) limits(ctx context.Context) Limits {
	l, err := e.settings.Limits(ctx)
	if err != nil {
		e.log.Warn("settings read failed; using defaults", "err", err)
		return Limits{}.withDefaults()
	}
	return l.withDefaults()
}

// EventSink receives every freshly appended event exactly once (§7
// telemetry projection). Replayed history is never re-emitted.
type EventSink interface {
	OnEvent(e event.Event)
}

// AttachmentStore is the engine's delivery+claims port over human-given
// files (DESIGN-FILES §5.2). nil = attachments off (delivery a no-op).
// Implemented by *filestore.Attachments.
type AttachmentStore interface {
	// ClaimForRun binds still-unclaimed uploads to a run (goal files) or,
	// with a pingID, to an answer within that run. One-shot per attachment.
	ClaimForRun(ctx context.Context, userID string, ids []string, runID, pingID string) error
	// ClaimForChat binds userID's uploads to one of the run's chats
	// (filestore.ChatTakeOver, ChatAsk), all or nothing:
	// filestore.ErrNotClaimable when any id is not theirs to send.
	ClaimForChat(ctx context.Context, userID string, ids []string, runID, chat string) error
	// UnclaimForChat gives back a chat claim whose message was refused
	// after it: the files are the sender's unsent uploads again.
	UnclaimForChat(ctx context.Context, userID string, ids []string, runID, chat string) error
	// Get resolves one attachment by id — ticket attachments belong to the
	// ticket, not the run, so ForRun cannot find them; the ids ride on
	// run_created.
	Get(ctx context.Context, id string) (filestore.Attachment, error)
	Bytes(ctx context.Context, id string) ([]byte, filestore.Attachment, error)
	ForRun(ctx context.Context, runID string) ([]filestore.Attachment, error)
	ForPing(ctx context.Context, pingID string) ([]filestore.Attachment, error)
	DeleteForRun(ctx context.Context, runID string) error
}

// SnapshotStore is the engine's capture port. The engine writes snapshots
// and reads back exactly one kind: what a gate showed (ping files), which a
// curation is resolved against — never a workspace file, which may have
// moved on. Every other read lives in the API against the concrete store.
// Implemented by *filestore.Snapshots.
type SnapshotStore interface {
	Capture(ctx context.Context, s filestore.Snapshot, scrub func(string) string, data []byte) (filestore.Snapshot, error)
	ForPing(ctx context.Context, pingID string) ([]filestore.Snapshot, error)
	Bytes(ctx context.Context, id string) ([]byte, filestore.Snapshot, error)
	// Open is a verified handle on a snapshot's bytes; ErrContentGone when
	// retention swept them.
	Open(ctx context.Context, id string) (io.ReadSeekCloser, filestore.Snapshot, error)
	// MaxBytes is the most a capture keeps; a session history is fitted
	// to it rather than tail-truncated.
	MaxBytes() int64
}

// PingLookup reads the DURABLE ping projection. The engine needs it because a
// run parked on a human has no loop and no registry entry, yet its question
// must still be listable and answerable: the log is the only thing that knows
// about it. nil falls back to folding the event store, which is correct but
// scans (pgstore's SQL view is the real implementation).
type PingLookup interface {
	GetPing(ctx context.Context, id string) (run.PingView, error)
	// ListPings is the pings of the runs seen sees (nil = everyone's: the engine's own passes).
	ListPings(ctx context.Context, seen *run.Seen, status string, limit int) ([]run.PingView, error)
}

// pingViews lists projected pings of a status, from the index when one is
// wired and by folding the log when not.
func (e *Engine) pingViews(ctx context.Context, status string) []run.PingView {
	if e.pingIndex != nil {
		vs, err := e.pingIndex.ListPings(ctx, nil, status, 500)
		if err != nil {
			e.log.Warn("ping projection list failed", "err", err)
			return nil
		}
		return vs
	}
	ids, err := e.store.RunIDs(ctx)
	if err != nil {
		e.log.Warn("ping fold: listing runs", "err", err)
		return nil
	}
	var out []run.PingView
	for _, id := range ids {
		evs, err := e.store.Events(ctx, id, 0)
		if err != nil {
			continue
		}
		for _, v := range run.ReducePings(evs) {
			if v.Status == status {
				out = append(out, v)
			}
		}
	}
	return out
}

// pingView resolves one projected ping by id.
func (e *Engine) pingView(ctx context.Context, id string) (run.PingView, bool) {
	if e.pingIndex != nil {
		v, err := e.pingIndex.GetPing(ctx, id)
		return v, err == nil && v.PingID != ""
	}
	for _, v := range e.pingViews(ctx, "pending") {
		if v.PingID == id {
			return v, true
		}
	}
	return run.PingView{}, false
}

// resolveSkillsets pins a request's skillsets: the starter's only, at the
// head version unless one is named.
func (e *Engine) resolveSkillsets(ctx context.Context, userID string, refs []skills.Ref) ([]event.SkillsetPin, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if e.skillLib == nil {
		return nil, errors.New("skills are not available on this server")
	}
	return e.skillLib.ResolveSkillsets(ctx, userID, refs)
}

// repinSkillsets carries a run's pins over to its rerun by userID: theirs
// at their head, anyone else's exactly as the run installed them.
func (e *Engine) repinSkillsets(ctx context.Context, userID string, pins []event.SkillsetPin) ([]event.SkillsetPin, error) {
	if len(pins) == 0 {
		return nil, nil
	}
	if e.skillLib == nil {
		return nil, errors.New("skills are not available on this server")
	}
	return e.skillLib.RepinSkillsets(ctx, userID, pins)
}

// rerunSkillsets pins a rerun's edited list, in the order named: a set the
// original installed, named without a version, carries over as
// repinSkillsets carries it (the starter's at its head, anyone else's at
// the version the original installed); anything else is the starter's own,
// as at a start — so a version of someone else's set the original did not
// hold stays "not found".
func (e *Engine) rerunSkillsets(ctx context.Context, starter string, orig []event.SkillsetPin, refs []skills.Ref) ([]event.SkillsetPin, error) {
	var pins []event.SkillsetPin
	seen := map[string]bool{}
	for _, r := range refs {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		var (
			p   []event.SkillsetPin
			err error
		)
		if i := slices.IndexFunc(orig, func(o event.SkillsetPin) bool { return o.ID == r.ID }); i >= 0 && r.Seq == 0 {
			p, err = e.repinSkillsets(ctx, starter, orig[i:i+1])
		} else {
			p, err = e.resolveSkillsets(ctx, starter, []skills.Ref{r})
		}
		if err != nil {
			return nil, err
		}
		pins = append(pins, p...)
	}
	return pins, nil
}

// skillTrees is what bootstrap installs for a run's pins. A server with no
// library configured installs nothing rather than failing a workspace.
func (e *Engine) skillTrees(ctx context.Context, pins []event.SkillsetPin) ([]skills.Tree, error) {
	if len(pins) == 0 {
		return nil, nil
	}
	if e.skillLib == nil {
		e.log.Warn("skills: run pins skillsets but no skill library is configured; installing none")
		return nil, nil
	}
	return e.skillLib.SkillTrees(ctx, pins)
}

// emit fans freshly appended events to the sink (nil-safe).
func (e *Engine) emit(evs []event.Event) {
	if e.sink == nil {
		return
	}
	for _, ev := range evs {
		e.sink.OnEvent(ev)
	}
}

// AppendEvents is the store append for writers outside a run goroutine
// (Archive, ReapOnce, a person's service action): the only write path into a
// run's log besides its own loop, serialized with it per run (appendLock).
func (e *Engine) AppendEvents(ctx context.Context, runID string, ps ...event.Payload) error {
	event.Clean(ps...)
	unlock := e.appendLock(runID)
	evs, err := e.store.Append(ctx, runID, ps...)
	unlock()
	if err != nil {
		return err
	}
	e.emit(evs)
	return nil
}

// CreateRun is CreateRunWith on a ticket with nothing else: flowName ""
// is the workshop's default configuration for it.
func (e *Engine) CreateRun(ctx context.Context, t runinput.Ticket, flowName, projectID string) (string, error) {
	return e.CreateRunWith(ctx, t, flowName, projectID, runinput.Input{})
}

// CreateRunWith performs §1 preflight against the project's resolved
// configuration and, if it passes, appends run_created and starts the run's
// writer goroutine. What runs:
//
//   - in.Configuration: that configuration as it is now, in.Params laid
//     over its values key by key, in.Skillsets (when not nil) in place of
//     its own;
//   - flowName (or in.Flow — the same): a custom start, the flow's
//     defaults under in.Params, the starter's in.Skillsets, no
//     configuration recorded;
//   - neither: the workshop's default configuration for the kind and type
//     of item the start is on (workitem.Registry.On), as the first case;
//     none is ErrNoDefault. Naming both is ErrConfigurationAndFlow.
//
// in.MR is the merge request a flow with operates_on: merge_request is
// started on. The flow is resolved with the values before preflight, so a
// configured harness, model or run_ref is checked exactly like a literal
// one. Preflight failures refuse the run naming the exact missing item —
// no events are written.
//
// The work items a start names (t.TicketID, in.MR — workitem) each have at
// most one active run: a start naming one a non-terminal run holds is
// refused with workitem.ErrBusy before anything else is checked. The check
// holds the items' creation locks until run_created is appended, so
// concurrent starts on one item cannot both pass. A run on a bare title
// names none. The flow must operate on what the start names (operates_on),
// and each item points the run at itself (its branch, its checkout) through
// its kind. A run on a ticket starts from the ticket as it is now
// (freshRunTicket: the remote issue read live, the base branch rendered for
// this workshop) — in the engine rather than in each caller, because every
// start path (API, automations, reruns, merge requests) builds t from the
// record before calling; a read that fails never refuses the run, but an
// internal ticket of another workshop does (runinput.ErrTicketElsewhere).
//
// in.Skillsets are in.Starter's (the workshop owner's when no one is
// named), plus on a configuration start the ones it lists at their latest:
// a set of anyone else's is "not found", whoever owns the workshop. A
// person (in.Starter) starting a flow that reads the workshop's secrets
// outside its configurations needs in.MaySecrets (ErrSecretsNotAllowed).
func (e *Engine) CreateRunWith(ctx context.Context, t runinput.Ticket, flowName, projectID string, in runinput.Input) (string, error) {
	return e.createRun(ctx, t, flowName, projectID, in, nil, nil)
}

// createRun is CreateRunWith plus what a rerun carries over: pins
// (repinSkillsets), installed as they are next to in.Skillsets, and, on a
// custom start, the original's configuration to record (Rerun).
func (e *Engine) createRun(ctx context.Context, t runinput.Ticket, flowName, projectID string, in runinput.Input, carried []event.SkillsetPin, rerunOf *event.RunConfiguration) (string, error) {
	if strings.TrimSpace(t.Title) == "" {
		return "", errors.New("ticket title is required")
	}
	if projectID == "" {
		return "", errors.New("project_id is required")
	}
	flowName = cmp.Or(flowName, in.Flow)
	if flowName != "" && in.Configuration != "" {
		return "", ErrConfigurationAndFlow
	}
	items := e.items.Requested(projectID, t, in)
	if len(items) > 0 {
		unlock := e.items.Lock(items)
		defer unlock()
		all, err := e.runs.All(ctx)
		if err != nil {
			return "", fmt.Errorf("listing the runs of %v: %w", items, err)
		}
		if err := e.items.Idle(all, items); err != nil {
			return "", err
		}
	}
	if t.TicketID != "" {
		var err error
		if t, err = e.freshRunTicket(ctx, t, projectID); err != nil {
			return "", err
		}
	}
	conf, err := e.startConfiguration(ctx, t, flowName, projectID, in)
	if err != nil {
		return "", err
	}
	var configured map[string]string
	recorded := rerunOf
	if conf != nil {
		flowName, configured = conf.FlowName, conf.Params
		recorded = &event.RunConfiguration{ID: conf.ID, Name: conf.Name,
			Customized: len(in.Params) > 0 || in.Skillsets != nil}
	}
	res, err := e.resolver.Resolve(ctx, projectID)
	if err != nil {
		return "", fmt.Errorf("preflight: %w", err)
	}
	defer res.Close()
	fl, err := e.flows.Get(ctx, projectID, flowName)
	if err != nil {
		if conf != nil {
			return "", fmt.Errorf("configuration %q: flow %q: %w", conf.Name, flowName, err)
		}
		return "", fmt.Errorf("flow %q: %w", flowName, err)
	}
	// From here on, what refuses a configuration's start names it: a
	// workshop may hold several configurations of one flow, and its next
	// start is where one that broke since its save is found.
	named := func(err error) error {
		if conf == nil {
			return err
		}
		return fmt.Errorf("configuration %q: %w", conf.Name, err)
	}
	if err := e.items.StartsOn(fl.Name, fl.OperatesOn, items); err != nil {
		return "", named(err)
	}
	params, err := e.resolveParams(fl, projectID, configured, in.Params)
	if err != nil {
		return "", named(fmt.Errorf("preflight: parameters: %w", err))
	}
	if fl, err = fl.Resolve(params); err != nil {
		return "", named(fmt.Errorf("preflight: parameters: %w", err))
	}
	// A model or a harness the flow left to the configuration, still
	// unbound: the run cannot say what its agents run on. Refused here,
	// before any workspace, naming where a value comes from.
	if err := flow.UnboundError(fl.Unbound()); err != nil {
		return "", named(fmt.Errorf("preflight: parameters: %w", err))
	}
	if in.Starter != "" && conf == nil && !in.MaySecrets {
		if err := e.secretsAllowed(ctx, projectID, fl, nil); err != nil {
			return "", err
		}
	}
	if err := e.preflight(ctx, res, fl); err != nil {
		return "", named(err)
	}
	if err := e.preflightTicket(ctx, res, fl, t); err != nil {
		return "", named(err)
	}
	pins, err := e.startSkillsets(ctx, res.UserID, in.Starter, conf, in.Skillsets)
	if err != nil {
		return "", named(fmt.Errorf("preflight: skillsets: %w", err))
	}
	pins = append(pins, carried...)
	e.warmBrowser(res, fl)
	by := in.By
	if by == "" {
		by = "human"
	}

	if err := e.checkEnvCapacity(ctx, res.UserID); err != nil {
		return "", err
	}

	runID := e.newID()
	// The run's branch: the start's own, which the items it is started on
	// may rename (a ticket's base + tail) or replace with their own
	// checkout (a merge request's head).
	st := &workitem.Start{RunID: runID, Title: t.Title, Res: res, Base: strings.TrimSpace(t.Branch)}
	st.Branch = st.Base
	// SourceBranch is the base this run forks off from; empty falls back to the
	// project's default branch (itself "main" by default).
	st.SourceBranch = strings.TrimSpace(t.SourceBranch)
	if st.SourceBranch == "" {
		st.SourceBranch = res.RepoRef.DefaultBranch
	} else if err := checkout.CheckBranch(st.SourceBranch); err != nil {
		return "", fmt.Errorf("source branch %q: %v", st.SourceBranch, err)
	}
	if err := e.items.Prepare(ctx, st, items); err != nil {
		return "", fmt.Errorf("preflight: %w", err)
	}
	if st.Branch == "" {
		// A start on a bare name: the name plus the run's tail, the shape a
		// ticket's run gets, so the branch and the workspace read alike.
		st.Base = "apothecary/" + cmp.Or(wsname.Slug(t.Title, workitem.MaxBranchSlug), "run")
		st.Branch = st.Base + "-" + wsname.RunIDTail(runID)
	} else if err := checkout.CheckBranch(st.Branch); err != nil {
		return "", fmt.Errorf("branch %q: %v", st.Branch, err)
	}
	checkouts := runCheckouts(res, st.Branch, st.SourceBranch)
	for _, rp := range st.Repoints {
		for i := range checkouts {
			co := &checkouts[i]
			if co.Name != rp.Repo {
				continue
			}
			co.Branch, co.Source, co.Fetch, co.Fork = rp.Branch, rp.Source, rp.Fetch, rp.Fork
			if co.Primary {
				st.Branch, st.Base, st.SourceBranch = co.Branch, "", co.Source
			}
		}
	}
	branch, base, sourceBranch, adopted := st.Branch, st.Base, st.SourceBranch, st.Adopted
	if err := e.AppendEvents(ctx, runID, &event.RunCreated{
		TicketTitle:         t.Title,
		TicketGoal:          t.Goal,
		TicketChangeType:    cmp.Or(t.ChangeType, string(trackerport.ChangeFeat)),
		RunGoal:             t.RunGoal,
		FlowName:            fl.Name,
		FlowHash:            fl.Hash,
		RepoURL:             res.RepoRef.URL,
		Branch:              branch,
		BranchBase:          base,
		SourceBranch:        sourceBranch,
		Checkouts:           checkouts,
		ProjectID:           projectID,
		UserID:              res.UserID,
		TicketID:            t.TicketID,
		TicketAttachmentIDs: t.TicketAttachmentIDs,
		TicketSourceID:      t.SourceID,
		TicketSourceKind:    t.SourceKind,
		TicketSourceKey:     t.SourceKey,
		TicketSourceURL:     t.SourceURL,
		Params:              params,
		By:                  by,
		Automation:          in.Automation,
		MR:                  adopted,
		Skillsets:           pins,
		Configuration:       recorded,
	}); err != nil {
		return "", err
	}
	// The files are the starter's uploads, whoever owns the run.
	if e.attachments != nil && len(t.AttachmentIDs) > 0 {
		if err := e.attachments.ClaimForRun(ctx, in.Starter, t.AttachmentIDs, runID, ""); err != nil {
			e.log.Warn("claim goal attachments", logs.RunID, runID, "err", err)
		}
	}
	lim := e.limits(ctx)
	e.mu.Lock()
	e.queue = append(e.queue, runID)
	e.scheduleLocked(lim)
	e.mu.Unlock()
	return runID, nil
}

// runCheckouts is what a new run checks out: the primary on the branch it
// forks from, and every extra repo on the same branch name forked from its
// own default branch.
func runCheckouts(res *resolution.Resolution, branch, sourceBranch string) []event.Checkout {
	out := []event.Checkout{{Name: event.PrimaryCheckoutName, Dir: event.PrimaryCheckoutDir,
		URL: res.RepoRef.URL, Locator: res.RepoRef.Locator, Branch: branch, Source: sourceBranch, Primary: true}}
	for _, x := range res.ExtraRepos {
		out = append(out, event.Checkout{Name: x.Name, Dir: "repos/" + x.Name,
			URL: x.URL, Locator: x.Locator, Branch: branch, Source: x.DefaultBranch})
	}
	return out
}

// ErrEnvCapacity refuses new tickets at the §14 environment cap (HTTP 409).
var ErrEnvCapacity = errors.New("environment capacity reached")

// checkEnvCapacity counts live environments (env_ready without a later
// env_destroyed) across all runs; at the cap it refuses and raises a
// blocker notification, to the would-be run's owner, naming the runs whose
// archiving would free envs — and, apart, the archived runs whose workspace
// a destroy left behind: archiving those again is the retry, not advice to
// archive what already is.
func (e *Engine) checkEnvCapacity(ctx context.Context, userID string) error {
	ids, err := e.store.RunIDs(ctx)
	if err != nil {
		return err
	}
	live := 0
	var archivable, pending []string
	for _, id := range ids {
		evs, err := e.store.Events(ctx, id, 0)
		if err != nil {
			return err
		}
		v := run.Reduce(evs)
		if v.EnvID == "" {
			continue
		}
		live++
		switch {
		case v.ArchivedAt != nil:
			pending = append(pending, id)
		case v.State.Terminal():
			archivable = append(archivable, id)
		}
	}
	lim := e.limits(ctx)
	maxEnvs := lim.MaxEnvironments
	if !lim.EnvsCapped() || live < maxEnvs {
		return nil
	}
	var advice, body []string
	if len(archivable) > 0 {
		advice = append(advice, "archivable runs: "+strings.Join(archivable, ", "))
		body = append(body, "archive finished runs to free environments: "+strings.Join(archivable, ", "))
	}
	if len(pending) > 0 {
		advice = append(advice, "workspaces pending cleanup (destroy them from the run, or wait for the reaper): "+strings.Join(pending, ", "))
		body = append(body, "the workspaces of these archived runs could not be destroyed yet — destroy them from the run page, or wait for the reaper's retry: "+strings.Join(pending, ", "))
	}
	e.notify(ctx, notifyport.Notification{
		UserID: userID,
		Type:   "blocker",
		Title:  fmt.Sprintf("environment capacity reached (%d/%d)", live, maxEnvs),
		Body:   strings.Join(body, "\n"),
	})
	return fmt.Errorf("%w (%d live, max %d); %s",
		ErrEnvCapacity, live, maxEnvs, strings.Join(advice, "; "))
}

// Archive marks a terminal run archived and destroys its environment
// (§2, §14: archived envs are reclaimed immediately). The run has no writer
// goroutine anymore, so appending directly is safe.
//
// The destroy outlives the request: a client that goes away mid-destroy (a
// sysbox pod takes seconds to terminate) must not cut the teardown short and
// strand what comes after the pod. A destroy that fails anyway is on the
// run's timeline and the reaper retries it; archiving the run again is the
// manual retry — the one case an archived run may be archived again, and
// the one that reports the destroy's failure.
func (e *Engine) Archive(ctx context.Context, runID string) error {
	if err := e.archivable(ctx, runID); err != nil {
		return err
	}
	return e.archive(ctx, runID)
}

// archivable is Archive's guard, judged under wakeMu, which Abort's dormant
// path holds from abandoning a run to marking it settling: a run with a
// loop, or one an abort is still scrubbing and archiving, is refused, and so
// is one not yet terminal — read under the guard, so an abort cannot abandon
// it between this check and the archive and destroy its workspace before the
// abort's scrub. A run found terminal and not settling stays out of reach of
// the dormant abort, which refuses terminal runs.
func (e *Engine) archivable(ctx context.Context, runID string) error {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	e.mu.Lock()
	_, active := e.handles[runID]
	e.mu.Unlock()
	if active {
		return fmt.Errorf("run %s is still active; abort it first", runID)
	}
	if e.settling[runID] {
		return fmt.Errorf("run %s is still active: it is being aborted and archived", runID)
	}
	v, err := e.runs.View(ctx, runID)
	if err != nil {
		return err
	}
	if !v.State.Terminal() {
		return fmt.Errorf("run %s is %s; only terminal runs can be archived", runID, v.State)
	}
	return nil
}

// archive is Archive past its guard against a live loop: the one archive
// path, which the run loop also takes, before it lets go of the run, for an
// abort that asked for it (Abort).
func (e *Engine) archive(ctx context.Context, runID string) error {
	v, err := e.runs.View(ctx, runID)
	if err != nil {
		return err
	}
	if v.ArchivedAt != nil {
		if v.EnvID == "" {
			return fmt.Errorf("run %s is already archived", runID)
		}
		return e.reclaimEnv(ctx, v)
	}
	if !v.State.Terminal() {
		return fmt.Errorf("run %s is %s; only terminal runs can be archived", runID, v.State)
	}
	if err := e.AppendEvents(ctx, runID, &event.RunArchived{}); err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	if v.EnvID != "" {
		if err := e.reclaimEnv(bg, v); err != nil {
			e.log.Warn("archive: env destroy failed; the reaper retries it", logs.RunID, runID, "env", v.EnvID, "err", err)
		}
	}
	if e.attachments != nil {
		if err := e.attachments.DeleteForRun(bg, runID); err != nil {
			e.log.Warn("archive: attachment cleanup failed", logs.RunID, runID, "err", err)
		}
	}
	return nil
}

// Rerun starts a terminal run over from scratch: a FRESH run (new
// id, branch, workspace, events) with the original ticket, project and
// flow name — resolved against the CURRENT config and flow version, and
// re-preflighted like any new ticket. History is immutable; the old run
// keeps its record. `in` carries this attempt's optional direction, extra
// attachments and flow override — a rerun after a failure is exactly when a
// human wants to steer the next try.
//
// The ticket is read as it is NOW (Deps.Tickets): its title, goal, change
// type, base branch, attachments and tracker issue, not the old run's copy
// of them — the issue may have moved on since the old run started. A ticket
// deleted since falls back to that copy. Like any run on a ticket, the rerun
// is refused with workitem.ErrBusy while another run of the ticket is
// active, in this workshop or any other.
//
// Vocabulary: "rerun" is a new run of the same ticket, "retry" (RetryRun)
// re-enters a failed stage in place, "play" continues a paused run, and
// "restart" is reserved for the engine PROCESS restarting (recovery).
func (e *Engine) Rerun(ctx context.Context, runID string, in runinput.Input) (string, error) {
	e.mu.Lock()
	_, active := e.handles[runID]
	e.mu.Unlock()
	if active {
		return "", fmt.Errorf("run %s is still active; abort it first", runID)
	}
	v, err := e.runs.View(ctx, runID)
	if err != nil {
		return "", err
	}
	if !v.State.Terminal() {
		return "", fmt.Errorf("run %s is %s; only terminal runs can be restarted", runID, v.State)
	}
	if v.ProjectID == "" {
		return "", fmt.Errorf("run %s has no project; cannot restart", runID)
	}
	// A ticketed run restarts as a fresh attempt under the same ticket: the
	// ticket's base branch (rerunTicket), and CreateRun derives a new per-run
	// tail (new unique branch, same readable stem). Legacy runs with no ticket
	// keep the old behavior: preserve a user branch, but regenerate an auto
	// branch so the OLD run's id doesn't get baked into the new run's name.
	if in.Configuration != "" && in.Flow != "" {
		return "", ErrConfigurationAndFlow
	}
	// A restart reuses the original run's source branch unless overridden.
	sourceBranch := v.SourceBranch
	if in.SourceBranch != "" {
		sourceBranch = in.SourceBranch
	}
	next := runinput.Input{By: in.By, MR: in.MR, Skillsets: in.Skillsets, Starter: in.Starter, MaySecrets: in.MaySecrets}
	// A run started on someone's merge request is rerun on it.
	if next.MR == nil && v.Adopted != nil {
		next.MR = &runinput.MR{Repo: v.Adopted.Repo, IID: v.Adopted.IID}
	}
	var (
		flowName string
		carried  []event.SkillsetPin
		rerunOf  *event.RunConfiguration
	)
	if in.Configuration != "" {
		// A configuration named: it as it is now, the request over it, as a
		// start — nothing of the original's carries.
		next.Configuration, next.Params = in.Configuration, in.Params
	} else {
		flowName = cmp.Or(in.Flow, v.FlowName)
		// The attempt runs with the original's parameter values — unless
		// the flow changed, or the request says otherwise. Values the flow
		// no longer declares drop.
		next.Params = map[string]string{}
		// The original's skillsets carry over unless the request says which
		// (an empty list clears them): the starter's re-pinned to their
		// latest version (as the flow is re-read by name), anyone else's at
		// the version the original installed — a rerun never reaches a
		// version of a set its starter could not name. A list the request
		// edits keeps the original's sets it still names the same way.
		starter := cmp.Or(in.Starter, v.UserID)
		if next.Skillsets == nil {
			carried, err = e.repinSkillsets(ctx, starter, v.Skillsets)
		} else {
			carried, err = e.rerunSkillsets(ctx, starter, v.Skillsets, next.Skillsets)
			next.Skillsets = nil
		}
		if err != nil {
			return "", fmt.Errorf("preflight: skillsets: %w", err)
		}
		if in.Flow == "" || in.Flow == v.FlowName {
			if fl, ferr := e.flows.Get(ctx, v.ProjectID, flowName); ferr == nil {
				for k, val := range v.Params {
					if fl.Param(k) != nil {
						next.Params[k] = val
					}
				}
			}
			// Still the original's configuration's flow: the rerun is
			// recorded as a rerun of it, customized when either was.
			if v.Configuration != nil {
				rc := *v.Configuration
				rc.Rerun = true
				rc.Customized = rc.Customized || len(in.Params) > 0 || in.Skillsets != nil
				rerunOf = &rc
			}
		}
		maps.Copy(next.Params, in.Params)
	}
	if v.TicketID != "" {
		t, err := e.rerunTicket(ctx, v)
		if err != nil {
			return "", err
		}
		t.SourceBranch, t.RunGoal, t.AttachmentIDs = sourceBranch, in.Goal, in.AttachmentIDs
		return e.createRun(ctx, t, flowName, v.ProjectID, next, carried, rerunOf)
	}
	// A branch the engine named after the run (its base plus the run's
	// tail; before, the run's whole id) is named again for the new run. One
	// the start chose — a run on nothing working on main itself — is kept.
	branch := v.Branch
	if branch == "" || strings.HasPrefix(branch, "apothecary/"+strings.ToLower(runID)+"-") ||
		(v.BranchBase != "" && branch == v.BranchBase+"-"+wsname.RunIDTail(runID)) {
		branch = ""
	}
	return e.createRun(ctx, runinput.Ticket{
		Title: v.TicketTitle, Goal: v.TicketGoal, Branch: branch,
		SourceBranch: sourceBranch,
		RunGoal:      in.Goal, AttachmentIDs: in.AttachmentIDs,
	}, flowName, v.ProjectID, next, carried, rerunOf)
}

// RetryRun re-enters the stage where an abandoned/failed run stalled,
// in the SAME workspace ("try again"): the plan/build/earlier stages and
// the agent's commits are reused; only the failed stage re-runs, with
// retry budgets reset. Distinct from Rerun (a fresh run from stage
// one). Refused when the run is active, not terminal, completed, archived
// (its workspace is gone and the run moved out of the way), has no stalled
// stage, or its workspace is gone — except a run that failed provisioning
// its workspace: retrying it provisions the workspace again. maySecrets:
// the person retrying holds the secrets permission (retryPin).
func (e *Engine) RetryRun(ctx context.Context, runID string, maySecrets bool) error {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	e.mu.Lock()
	_, active := e.handles[runID]
	e.mu.Unlock()
	if active || e.settling[runID] {
		return fmt.Errorf("run %s is still active", runID)
	}
	v, err := e.runs.View(ctx, runID)
	if err != nil {
		return err
	}
	if v.State != run.Abandoned && v.State != run.Failed {
		return fmt.Errorf("run %s is %s; only abandoned or failed runs can be retried (completed runs have nothing to retry)", runID, v.State)
	}
	if v.ArchivedAt != nil {
		return fmt.Errorf("run %s is archived; rerun it as a new run instead", runID)
	}
	if v.ProvisionFailed {
		// The workspace is what failed: trying again is provisioning it
		// again, whether or not a stage ever started or anything was left.
		return e.retry(ctx, runID, &event.RunRetried{StageID: v.CurrentStage, FlowHash: e.retryPin(ctx, v, maySecrets), Provision: true})
	}
	if v.CurrentStage == "" {
		return fmt.Errorf("run %s has no stage to retry (it never started one); rerun it as a new run instead", runID)
	}
	if v.EnvID == "" {
		return fmt.Errorf("run %s has no workspace to retry in; rerun it as a new run instead", runID)
	}
	if fl, ferr := e.flows.Get(ctx, v.ProjectID, v.FlowName); ferr == nil && fl.Stage(v.CurrentStage) == nil {
		return fmt.Errorf("run %s cannot resume: flow %q no longer has a stage %q — rerun it as a new run instead",
			runID, v.FlowName, v.CurrentStage)
	}
	return e.retry(ctx, runID, &event.RunRetried{StageID: v.CurrentStage, FlowHash: e.retryPin(ctx, v, maySecrets)})
}

// retryPin is the flow version a retry re-pins the run to: the current one.
// A retry is human-initiated, so it is where an edited flow (an edited
// prompt, a fixed value) legitimately reaches a run in flight — unlike
// crash recovery or play, which must never change behavior underneath a
// running stage (PLAN5 M19). A flow that no longer resolves keeps the old
// pin ("") rather than blocking the retry, and so does one that now reads
// a workshop secret the pinned one did not, unless the person retrying may
// (maySecrets) or a configuration of the workshop names the flow — the
// secrets rule a start keeps (secretsAllowed).
func (e *Engine) retryPin(ctx context.Context, v run.View, maySecrets bool) string {
	fl, err := e.flows.Get(ctx, v.ProjectID, v.FlowName)
	if err != nil {
		return ""
	}
	cur, rerr := fl.Resolve(v.Params)
	if rerr != nil {
		e.log.Warn("retry keeps the pinned flow version: the current one does not resolve with the run's parameters",
			logs.RunID, v.RunID, "flow", v.FlowName, "err", rerr)
		return ""
	}
	if !maySecrets && fl.Hash != v.FlowHash {
		// What the pinned version read, when it can still be read by its
		// hash; one that cannot counts as having read none.
		var had []string
		if pinned, perr := e.RunFlow(ctx, v); perr == nil && pinned.Hash == v.FlowHash {
			had = pinned.Secrets()
		}
		if serr := e.secretsAllowed(ctx, v.ProjectID, cur, had); serr != nil {
			e.log.Warn("retry keeps the pinned flow version: the current one reads a secret the pinned one did not",
				logs.RunID, v.RunID, "flow", v.FlowName, "err", serr)
			return ""
		}
	}
	return fl.Hash
}

// retry records a retry and queues the run.
func (e *Engine) retry(ctx context.Context, runID string, ev *event.RunRetried) error {
	if err := e.AppendEvents(ctx, runID, ev); err != nil {
		return err
	}
	lim := e.limits(ctx)
	e.mu.Lock()
	e.queue = append(e.queue, runID)
	e.scheduleLocked(lim)
	e.mu.Unlock()
	return nil
}

// EnvTeardown is told when a run's workspace is destroyed, so the services
// that keep per-run state about it (exposed ports, browser sessions, the
// egress audit) can drop it or flush it first.
type EnvTeardown interface {
	// Forget drops per-run state; called right after the env-op gate opens,
	// before the project check, so it also runs for pre-v2 runs and when
	// resolution fails.
	Forget(runID string)
	// BeforeDestroy runs after the run resolved, immediately before the
	// provisioner destroys the workspace.
	BeforeDestroy(ctx context.Context, v run.View, res *resolution.Resolution)
}

// ActiveRunIDs is a snapshot of the runs that have a live loop.
func (e *Engine) ActiveRunIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := make([]string, 0, len(e.handles))
	for id := range e.handles {
		ids = append(ids, id)
	}
	return ids
}

// destroyEnv resolves the run's project to reach its provisioner (§6.1:
// no global envp anymore). Pre-v2 runs with no project cannot be destroyed
// through the engine — their envs outlived the config that owned them.
func (e *Engine) destroyEnv(ctx context.Context, v run.View) (derr error) {
	// Claim the op-gate first: this is the single choke point for env
	// destruction (Archive + the reaper both funnel here), so the claim
	// serializes destroy against a concurrent rebuild and against each other.
	// A rebuild in flight refuses the destroy (reaper skips this pass, Archive
	// surfaces the error) rather than yanking ports/containers mid-rebuild.
	rel, err := e.envState.Begin(v.RunID, "destroying")
	if err != nil {
		return err
	}
	defer func() { rel(derr) }()

	for _, h := range e.teardown {
		h.Forget(v.RunID)
	}
	e.use.Forget(v.RunID)
	if v.ProjectID == "" {
		return fmt.Errorf("run %s has no project (pre-v2); destroy its environment manually", v.RunID)
	}
	res, err := e.resolver.Resolve(ctx, v.ProjectID)
	if err != nil {
		return err
	}
	defer res.Close()
	for _, h := range e.teardown {
		h.BeforeDestroy(ctx, v, res)
	}
	if err := res.Envp.Destroy(ctx, envport.EnvID(v.EnvID)); err != nil {
		return err
	}
	// Its room is free: the run waiting longest for capacity tries now.
	e.capacityFreed()
	return nil
}

// envDestroyTimeout bounds one destroy of a run's environment: a pod's
// termination, its volume, the gateway detach. A variable for tests.
var envDestroyTimeout = 5 * time.Minute

// reclaimEnv destroys v's environment and records how that went: env_destroyed,
// or — on the first failure of a streak, not on every retry of it —
// env_destroy_failed and a notification to the run's owner. The destroy runs
// on its own deadline, cut loose from ctx's cancellation: half a teardown is
// worse than a slow one. Every failure is returned, to be retried.
func (e *Engine) reclaimEnv(ctx context.Context, v run.View) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), envDestroyTimeout)
	defer cancel()
	derr := e.destroyEnv(ctx, v)
	if derr == nil {
		return e.AppendEvents(ctx, v.RunID, &event.EnvDestroyed{EnvID: v.EnvID})
	}
	derr = fmt.Errorf("destroy workspace %s: %w", v.EnvID, derr)
	if v.EnvDestroyError != "" || errors.Is(derr, envstate.ErrInFlight) {
		// Already on the timeline and with the owner — or not a failure at
		// all: a rebuild holds the workspace, and the destroy waits its turn.
		return derr
	}
	if err := e.AppendEvents(ctx, v.RunID, &event.EnvDestroyFailed{EnvID: v.EnvID, Error: derr.Error()}); err != nil {
		return errors.Join(derr, err)
	}
	e.notify(ctx, notifyport.Notification{
		UserID: v.UserID,
		RunID:  v.RunID,
		Type:   string(event.TypeEnvDestroyFailed),
		Title:  fmt.Sprintf("workspace %s could not be destroyed", v.EnvID),
		Body: derr.Error() + "\nIt still counts against the environment cap. The reaper retries it; " +
			"destroying it from the run page retries now.",
	})
	return derr
}

// preflight refuses a run naming the exact missing item (§1, extended by
// DESIGN2 §6.3): repository host access, repo files, run_ref resolution, and
// the harness pin check. Model strings are deliberately NOT validated against
// provider kinds — harnesses route provider/model themselves (openrouter
// serves anthropic/*), so any check would false-negative. hasDevcontainer
// reports whether the repo carries a devcontainer config at either standard
// path — what a workshop on the devcontainer definition requires.
func hasDevcontainer(ctx context.Context, res *resolution.Resolution) (bool, error) {
	for _, p := range []string{".devcontainer/devcontainer.json", ".devcontainer.json"} {
		ok, err := res.RepoHost.FileExists(ctx, res.RepoRef, p)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// checkDefinition: the workshop's workspace definition can set a workspace
// up. On the devcontainer definition the repository must carry one (there
// is no apothecary-built fallback); a custom one must read (it was checked
// when saved) and needs nothing of the repository.
func checkDefinition(ctx context.Context, res *resolution.Resolution) error {
	if res.WorkspaceDefinitionErr != nil {
		return res.WorkspaceDefinitionErr
	}
	if res.WorkspaceDefinition == envport.DefinitionCustom {
		return nil
	}
	dc, err := hasDevcontainer(ctx, res)
	if err != nil {
		return fmt.Errorf("checking for a devcontainer: %w", err)
	}
	if !dc {
		return fmt.Errorf("repo has no .devcontainer/devcontainer.json — the workshop runs the repo's own devcontainer; add one, or set the workshop's workspace up itself (Workspace → Definition: custom)")
	}
	return nil
}

func (e *Engine) preflight(ctx context.Context, res *resolution.Resolution, fl *flow.Flow) error {
	if err := res.RepoHost.CheckAccess(ctx, res.RepoRef); err != nil {
		return fmt.Errorf("preflight: repository access: %w", err)
	}
	for _, x := range res.ExtraRepos {
		if f := res.RepoHosts[x.Name]; f != nil {
			if err := f.CheckAccess(ctx, repoport.RepoRef{URL: x.URL, DefaultBranch: x.DefaultBranch, Locator: x.Locator}); err != nil {
				return fmt.Errorf("preflight: repository access to repo %s: %w", x.Name, err)
			}
		}
	}
	// The agent guide is an optional repo file (it describes the repo): an
	// empty path means none and checks nothing. Agents themselves live in the
	// project's library since v3 — the .apothecary/agents/ repo contract is
	// retired.
	if res.AgentsMDPath != "" {
		ok, err := res.RepoHost.FileExists(ctx, res.RepoRef, res.AgentsMDPath)
		if err != nil {
			return fmt.Errorf("preflight: checking %s: %w", res.AgentsMDPath, err)
		}
		if !ok {
			return fmt.Errorf("preflight: %s not found in repo", res.AgentsMDPath)
		}
	}
	if err := checkDefinition(ctx, res); err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	// What the flow names, against the workshop's stored side and then what
	// only the live resolution can say: the same checks the workshop's
	// preflight runs (preflightFlowRefs).
	if err := e.preflightFlowRefs(res, fl); err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	// Every agent stage's model must be one its harness can reach — checked
	// now, before a workspace is built, not when the stage opens its session.
	// A list that cannot be fetched is not a reason to refuse the run.
	mc := modelcheck.Models(ctx, res, fl)
	if len(mc.Missing) > 0 {
		return fmt.Errorf("preflight: %s", strings.Join(mc.Missing, "; "))
	}
	if len(mc.Unverified) > 0 {
		e.log.Warn("preflight: could not verify the flow's models", "flow", fl.Name,
			"harnesses", strings.Join(mc.Unverified, "; "))
	}
	// And the providers must accept the harness credentials — probed without
	// spending tokens. A probe that says nothing is not a reason to refuse.
	rejected, unverified := modelcheck.Auth(ctx, res, fl.Stages)
	if len(rejected) > 0 {
		return fmt.Errorf("preflight: %s", strings.Join(rejected, "; "))
	}
	if len(unverified) > 0 {
		e.log.Warn("preflight: could not verify harness credentials", "flow", fl.Name,
			"why", strings.Join(unverified, "; "))
	}
	// The agent I/O contract is enforced at parse time now that the flow
	// carries its agents; what is left here is advisory.
	if len(fl.Warnings) > 0 {
		e.log.Warn("flow warnings", "flow", fl.Name, "count", len(fl.Warnings), "first", fl.Warnings[0])
	}
	return nil
}

// RunsOf lists the runs that hold the work item — started on it, or made
// it their own on the way — in the order the store keeps them: what an
// automation asks before starting a run on an item it found, and what a
// work item's page lists.
func (e *Engine) RunsOf(ctx context.Context, item workitem.Ref) ([]run.View, error) {
	all, err := e.runs.All(ctx)
	if err != nil {
		return nil, err
	}
	var out []run.View
	for _, v := range all {
		if e.items.Holds(v, item) {
			out = append(out, v)
		}
	}
	return out, nil
}

// AutomationRuns lists the runs an automation created, in the order the
// store keeps them: what a scheduled run on nothing asks before a slot
// starts another, since such a run holds no work item to be busy on.
func (e *Engine) AutomationRuns(ctx context.Context, automationID string) ([]run.View, error) {
	all, err := e.runs.All(ctx)
	if err != nil {
		return nil, err
	}
	var out []run.View
	for _, v := range all {
		if automationID != "" && v.AutomationID == automationID {
			out = append(out, v)
		}
	}
	return out, nil
}

// ItemRuns is RunsOf for every item of one kind in a project at once, by
// item key: one scan for a list of them.
func (e *Engine) ItemRuns(ctx context.Context, projectID, kind string) (map[string][]run.View, error) {
	k, ok := e.items.Get(kind)
	if !ok {
		return nil, fmt.Errorf("no kind of work item %q", kind)
	}
	all, err := e.runs.All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]run.View{}
	for _, v := range all {
		if v.ProjectID != projectID {
			continue
		}
		for _, item := range k.Held(v) {
			out[item.Key] = append(out[item.Key], v)
		}
	}
	return out, nil
}

// Items is the registry of work item kinds the engine starts runs on.
func (e *Engine) Items() *workitem.Registry { return e.items }

// Recover replays events on boot (§2) and restarts every non-terminal run.
// Runs that already hold resources (provisioning and beyond) restart
// unconditionally; still-pending runs re-queue FIFO by creation order and
// start as §14 slots allow. A workspace rebuild the previous process never
// finished is closed as failed first: nothing is rebuilding it anymore.
func (e *Engine) Recover(ctx context.Context) error {
	views, err := e.runs.All(ctx)
	if err != nil {
		return err
	}
	type pend struct {
		id      string
		created time.Time
	}
	var pending, waiting []pend
	lim := e.limits(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range views {
		id := v.RunID
		if v.Rebuilding {
			// The op-gate that owned this rebuild died with the process, so
			// the record would otherwise show a rebuild that never ends.
			// Appending here is safe: a rebuild only runs on a run with no
			// loop, and this one has none yet.
			if err := e.AppendEvents(ctx, id, &event.EnvRebuildFailed{EnvID: v.EnvID,
				Error: "interrupted: the engine restarted while the workspace was being rebuilt"}); err != nil {
				return err
			}
		}
		if v.State.Terminal() {
			continue
		}
		if v.Dormant {
			// Parked: either the user pressed pause (only play re-admits it)
			// or the run is waiting on a human. A waiting run whose answers
			// have all landed IS owed a loop, though — that is the crash
			// window between recording an answer and re-queuing the run, and
			// skipping it here would park the run forever.
			if v.State == run.Paused {
				continue
			}
			evs, err := e.store.Events(ctx, id, 0)
			if err != nil {
				return err
			}
			if !answersAllIn(evs) {
				continue
			}
			// Parked on the holder of a take-over: only their word (a
			// message, a release — wakeHeld) wakes it, never a restart.
			if len(runcore.Replay(evs, nil).PausedHold) > 0 {
				continue
			}
		}
		if v.State == run.Pending {
			pending = append(pending, pend{id, v.CreatedAt})
			continue
		}
		e.startLocked(id)
		if v.CapacityWait != "" && v.CapacityWaitSince != nil {
			waiting = append(waiting, pend{id, *v.CapacityWaitSince})
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].created.Before(pending[j].created) })
	for _, p := range pending {
		e.queue = append(e.queue, p.id)
	}
	// The runs that were waiting for capacity are back on the line in the
	// order they joined it, ahead of anything queued; the head tries at once.
	sort.SliceStable(waiting, func(i, j int) bool { return waiting[i].created.Before(waiting[j].created) })
	for _, w := range waiting {
		e.capacityLine = append(e.capacityLine, w.id)
		if h := e.handles[w.id]; h != nil {
			h.capacity = true
		}
	}
	e.scheduleLocked(lim)
	return nil
}

// scheduleLocked starts queued pending runs while concurrency slots are
// free (§14), and none while a run waits for capacity: the queue moves
// only behind it (capacity.go). Callers hold e.mu and pass limits read
// outside the lock (settings live in the DB, §6.4).
func (e *Engine) scheduleLocked(lim Limits) {
	e.lastLimits = lim
	if e.closing {
		// A run finishing during Shutdown must not admit a queued run that
		// nobody will cancel or wait for; it recovers on next boot.
		return
	}
	for (!lim.RunsCapped() || e.busyLocked() < lim.MaxConcurrentRuns) && len(e.queue) > 0 && len(e.capacityLine) == 0 {
		id := e.queue[0]
		e.queue = e.queue[1:]
		e.startLocked(id)
	}
}

// busyLocked counts the resident loops that hold a concurrency slot: every
// one except runs idling between phases and runs waiting for capacity.
func (e *Engine) busyLocked() int {
	n := 0
	for _, h := range e.handles {
		if !h.idle.Load() && !h.capacity {
			n++
		}
	}
	return n
}

func (e *Engine) startLocked(runID string) {
	if _, exists := e.handles[runID]; exists {
		return
	}
	// The loop's ctx stamps run_id on every line logged under it. It carries
	// no span: a run outlives any sensible trace, so each stage attempt runs
	// under its own (exec.attempt) and work between attempts is untraced.
	base := logs.With(context.Background(), logs.RunID, runID)
	ctx, cancel := context.WithCancelCause(base)
	h := &runHandle{
		cancel:      cancel,
		loading:     make(chan struct{}),
		mailbox:     make(chan raiseReq, 8),
		answers:     make(chan answerReq, 8),
		messages:    make(chan msgReq),
		holds:       make(chan holdReq),
		phaseStarts: make(chan phaseStartReq),
		done:        make(chan struct{}),
	}
	e.handles[runID] = h
	go e.runLoop(ctx, runID, h)
}

// cancelLoop cancels the run's loop with cause and reports whether the loop
// will act on it. A loop already past reading its cause is leaving for good,
// and one another cause reached first exits on that one: either way this
// waits it out and reports false, as for a run with no loop, whose log is
// then settled for the caller's dormant path. A loop still reading the run's
// log is waited for first: one that cannot read it leaves as if it had no
// cause. onLoop runs under e.mu when the loop will act on the cause.
func (e *Engine) cancelLoop(runID string, cause error, onLoop func(*runHandle)) bool {
	for {
		e.mu.Lock()
		h := e.handles[runID]
		if h == nil {
			e.mu.Unlock()
			return false
		}
		if ld := h.loading; ld != nil {
			e.mu.Unlock()
			select {
			case <-ld:
			case <-h.done:
			}
			continue
		}
		if !h.leaving && h.cause == nil {
			h.cause = cause
			h.cancel(cause)
		}
		acts := !h.leaving && errors.Is(h.cause, cause)
		if acts && onLoop != nil {
			onLoop(h)
		}
		e.mu.Unlock()
		if acts {
			return true
		}
		<-h.done
	}
}

// liveLoop returns the run's loop, nil without one. A loop on its way to
// parked takes no delivery, and a human who got there first must not be told
// there is nothing to talk to: this waits, within answerSettle, to see which
// way it goes — gone, and the run is parked on the log for the caller's
// dormant path, or back at work.
func (e *Engine) liveLoop(runID string) *runHandle {
	deadline := time.NewTimer(answerSettle)
	defer deadline.Stop()
	for {
		e.mu.Lock()
		h := e.handles[runID]
		e.mu.Unlock()
		if h == nil || !h.parking.Load() {
			return h
		}
		select {
		case <-h.done:
		case <-deadline.C:
			return h
		case <-time.After(answerSettleStep):
		}
	}
}

// Abort cancels the run context, kills any in-flight exec and ABANDONS the
// run (§2). The environment is kept, unless archive: then the run the abort
// ended is archived (Archive's step, archive) — by its loop on its way out, after the terminal
// scrub, or here for a run without one. An abort the loop takes is how the
// run ends, whatever the loop was ending on (exec.commitEnd, runLoop); one
// that comes after the loop committed to its own end, or after a pause or a
// shutdown reached it, waits the loop out and acts on the run it left. Runs
// without a live goroutine (paused, or still queued pending) are aborted
// directly: they are dequeued and the terminal event is appended here —
// safe, no writer goroutine exists.
//
// Abandoned rather than failed (PLAN5 M24): `failed` is reserved for the
// engine's own faults — infrastructure, an unresolvable project, a flow that
// no longer parses. A person deliberately stopping a run is a decision, and
// reporting it as a failure both misstates the history and makes the two
// spellings of "abort" (this verb and the flow's `abort` terminal) land in
// opposite states. Resumability is unchanged: RetryRun accepts both, as long
// as the run is not archived.
func (e *Engine) Abort(runID string, archive bool) error {
	ctx := context.Background()
	for {
		if e.cancelLoop(runID, errAborted, func(h *runHandle) {
			h.archiveOnExit = h.archiveOnExit || archive
		}) {
			return nil
		}
		v, again, err := e.abandonDormant(ctx, runID, archive)
		if err != nil {
			return err
		}
		if again {
			continue // a loop started since: it is the one to abort
		}
		// Aborting an INACTIVE run (queued, or parked by pause) never enters
		// the run loop, so its terminal scrub has to happen here. A paused
		// run has a live workspace full of credentials, which is exactly the
		// case that matters.
		e.ScrubWorkspaceSecrets(ctx, v)
		if !archive {
			return nil
		}
		defer func() {
			e.wakeMu.Lock()
			delete(e.settling, runID)
			e.wakeMu.Unlock()
		}()
		return e.archive(ctx, runID)
	}
}

// abandonDormant is Abort's dormant path: under wakeMu, which every
// admission of a dormant run holds (RetryRun, Play, the wakes), it looks
// again for a loop — again, when one started since cancelLoop looked — and
// otherwise dequeues the run, so scheduleLocked can never start it, and
// abandons it. A run to be archived stays in settling until Abort has
// archived it, so no retry takes the abandoned run back before.
func (e *Engine) abandonDormant(ctx context.Context, runID string, archive bool) (v run.View, again bool, err error) {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	e.mu.Lock()
	_, again = e.handles[runID]
	if i := slices.Index(e.queue, runID); !again && i >= 0 {
		e.queue = append(e.queue[:i], e.queue[i+1:]...)
	}
	e.mu.Unlock()
	if again {
		return v, true, nil
	}
	if v, err = e.runs.View(ctx, runID); err != nil {
		return v, false, err
	}
	if v.State.Terminal() {
		return v, false, fmt.Errorf("run %s is already %s: %w", runID, v.State, ErrRunNotActive)
	}
	// A run paused while it waited for capacity keeps what its last try
	// left behind (env_capacity_wait's env_id): recorded, partial, as the
	// loop's abort records it (provisionStopped), or neither archive nor
	// the reaper would ever destroy it. It is no workspace to scrub.
	evs, err := e.store.Events(ctx, runID, 0)
	if err != nil {
		return v, false, err
	}
	var end event.Payload = &event.RunAbandoned{StalledAt: v.CurrentStage, Reason: "aborted by user"}
	v.State = run.Abandoned
	if left := runcore.Replay(evs, nil).CapacityLeft; left != "" {
		end = &event.EnvFailed{Error: "provisioning stopped: aborted by user", EnvID: string(left), Partial: true}
		v.State = run.Failed
	}
	if err := e.AppendEvents(ctx, runID, end); err != nil {
		return v, false, err
	}
	e.dropUncut(runID)
	if archive {
		e.settling[runID] = true
	}
	return v, false, nil
}

// Pause parks an active run: its goroutine exits cleanly (a controlled
// crash — the event log stays consistent at every point) and the run is
// NOT recovered on boot until Play. The workspace is kept as-is for
// inspection; an in-flight agent attempt is cancelled and re-entered on
// play via its recorded session, exactly like crash recovery.
func (e *Engine) Pause(runID string) error {
	if e.cancelLoop(runID, errPaused, nil) {
		return nil
	}
	// No loop: a run parked on a human is still pausable, and pausing it is
	// meaningful — it says "do not pick this up when the answer lands". The
	// answer is still recorded; the run just will not wake on it. The view
	// is read and judged under wakeMu, with the append: an abort's dormant
	// path (abandonDormant) between the read and the append would otherwise
	// be followed by a run_paused that takes the abandoned run back.
	ctx := context.Background()
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	evs, err := e.store.Events(ctx, runID, 0)
	if err != nil {
		return err
	}
	v := run.Reduce(evs)
	if !v.Dormant || v.State.Terminal() {
		return fmt.Errorf("run %s: %w (only running runs can be paused)", runID, ErrRunNotActive)
	}
	if v.State == run.Paused {
		return fmt.Errorf("run %s: %w (already paused)", runID, ErrRunNotActive)
	}
	return e.AppendEvents(ctx, runID, &event.RunPaused{StageID: v.CurrentStage, Reason: event.PauseUser})
}

// Play restarts a paused run through the normal scheduling queue; the loop
// replays events and re-enters mid-stage like crash recovery. Distinct
// from RetryRun ("try again"): play resets no retry budgets — the run
// simply continues.
func (e *Engine) Play(ctx context.Context, runID string) error {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	e.mu.Lock()
	_, active := e.handles[runID]
	e.mu.Unlock()
	if active {
		return fmt.Errorf("run %s is still active", runID)
	}
	evs, err := e.store.Events(ctx, runID, 0)
	if err != nil {
		return err
	}
	if len(evs) == 0 {
		return fmt.Errorf("run %s not found", runID)
	}
	v := run.Reduce(evs)
	if v.State != run.Paused {
		if v.Dormant {
			// Parked on a human, not by one. Playing it would re-enter the
			// stage and park again on the same unanswered question; the thing
			// that moves it is the answer.
			return fmt.Errorf("run %s is waiting for an answer, not paused — answering it resumes the run", runID)
		}
		return fmt.Errorf("run %s is %s; only paused runs can be played", runID, v.State)
	}
	// A paused gate re-arms without a fresh ping_raised, so the event must
	// carry whether the run lands back on waiting_on_human.
	waiting := false
	for _, p := range run.ReducePings(evs) {
		if p.Status == "pending" {
			waiting = true
			break
		}
	}
	if err := e.AppendEvents(ctx, runID, &event.RunUnpaused{Waiting: waiting, Reason: event.UnpausePlay}); err != nil {
		return err
	}
	lim := e.limits(ctx)
	e.mu.Lock()
	e.queue = append(e.queue, runID)
	e.scheduleLocked(lim)
	e.mu.Unlock()
	return nil
}

// Shutdown stops all run goroutines without marking runs failed — they
// resume via Recover on next boot.
func (e *Engine) Shutdown() {
	e.mu.Lock()
	e.closing = true
	hs := make([]*runHandle, 0, len(e.handles))
	for _, h := range e.handles {
		// The cause a verb then finds is this one: it waits the loop out
		// and acts on the run it left (cancelLoop).
		if h.cause == nil {
			h.cause = errShutdown
		}
		hs = append(hs, h)
	}
	e.mu.Unlock()
	// Cancel every loop first, then wait: a harness that ignores its
	// cancellation gets a 60s grace (runloop.awaitAgent), and paying that
	// once per run in sequence would stretch a shutdown to minutes.
	for _, h := range hs {
		h.cancel(errShutdown)
	}
	for _, h := range hs {
		<-h.done
	}
}

// Wait blocks until the run is neither active nor queued (test/CLI
// convenience).
// active reports whether a run currently holds a loop goroutine (and with it a
// concurrency slot). Exported to tests only through the package boundary; the
// distinction it names — running vs parked — is the point of dormancy.
func (e *Engine) active(runID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.handles[runID]
	if ok {
		return true
	}
	return slices.Contains(e.queue, runID)
}

func (e *Engine) Wait(runID string) {
	for {
		e.mu.Lock()
		h, active := e.handles[runID]
		queued := slices.Contains(e.queue, runID)
		e.mu.Unlock()
		switch {
		case active:
			<-h.done
		case queued:
			time.Sleep(time.Millisecond)
		default:
			return
		}
	}
}

// RaisePing is the ask_human entry point (§10): an agent in the workspace
// asks a question; the stage parks (its timeout suspends) until answered.
// options declare a closed answer set the human picks one of (a one-field
// form); artifact points the question at a workspace file for the review
// workbench. The returned Ping's Result channel yields the answer exactly
// once.
func (e *Engine) RaisePing(runID, ptype, question, context_ string, options, artifactRefs []string) (*Ping, error) {
	return e.RaisePingKeyed(runID, "", ptype, question, context_, options, artifactRefs)
}

// RaisePingKeyed is RaisePing with the raiser's idempotency key.
func (e *Engine) RaisePingKeyed(runID, key, ptype, question, context_ string, options, artifactRefs []string) (*Ping, error) {
	q := Question{Key: key, Type: ptype, Question: question, Context: context_, Artifacts: artifactRefs}
	if len(options) > 0 {
		fd := event.Field{ID: AnswerField, Type: event.FieldString, Required: true}
		for _, o := range options {
			fd.Options = append(fd.Options, event.Option{ID: o, Label: o})
		}
		q.Fields = []event.Field{fd}
	}
	return e.RaiseQuestion(runID, q)
}

// Question is what an agent asks through ask_human (§10).
type Question struct {
	// Key is the raiser's idempotency key: a raise retried with the same key
	// (its response was lost in transit) returns the ping the first one
	// created instead of asking the human twice.
	Key      string
	Type     string // clarification|blocker|permission
	Question string
	Context  string
	// Fields are what it asks, in order (event.Form); none is one free-text
	// answer.
	Fields    []event.Field
	Artifacts []string
}

// RaiseQuestion raises an agent's question and hands it to the running
// agent stage.
func (e *Engine) RaiseQuestion(runID string, q Question) (*Ping, error) {
	key, ptype, question, context_, artifactRefs := q.Key, q.Type, q.Question, q.Context, q.Artifacts
	if key != "" {
		e.mu.Lock()
		for _, p := range e.pings {
			if p.RunID == runID && p.key == key {
				e.mu.Unlock()
				return p, nil
			}
		}
		e.mu.Unlock()
	}
	switch ptype {
	case "clarification", "blocker", "permission":
	default:
		return nil, fmt.Errorf("invalid ask_human ping type %q", ptype)
	}
	form := &event.Form{Fields: q.Fields}
	if len(form.Fields) == 0 {
		form.Fields = []event.Field{{ID: AnswerField, Type: event.FieldString, Required: true}}
	}
	if err := normalizeForm(form); err != nil {
		return nil, fmt.Errorf("ask_human: %w", err)
	}
	var refs []string
	for _, a := range artifactRefs {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		ref, err := agentRef(a)
		if err != nil {
			return nil, fmt.Errorf("ask_human: %w", err)
		}
		refs = append(refs, ref)
	}
	if len(refs) > 8 {
		return nil, fmt.Errorf("ask_human: at most 8 artifacts (got %d)", len(refs))
	}
	e.mu.Lock()
	h, ok := e.handles[runID]
	if !ok {
		e.mu.Unlock()
		return nil, fmt.Errorf("run %s: %w", runID, ErrRunNotActive)
	}
	if h.stopping != "" {
		// The runner is stopping the turn this question comes from, for a
		// forced take-over: opened, it would park the run as that turn ends.
		e.mu.Unlock()
		return nil, fmt.Errorf("run %s: %w", runID, ErrTurnStopping)
	}
	// A stop asked for and not yet taken up: the question keeps its turn.
	h.stopAsked = ""
	p := &Ping{
		ID: e.newID(), RunID: runID, Type: ptype, Question: question, Context: context_,
		Form: form, AnswerKind: event.AnswerForm, Files: refs, key: key, turn: h.agentTurn, after: h.endedTurn,
		RaisedAt: e.clock(), done: make(chan struct{}),
	}
	e.pings[p.ID] = p
	h.raising++ // on its way to the loop: open to a take-over from here
	e.mu.Unlock()
	raiseRegistered(p)

	req := raiseReq{p: p, ack: make(chan struct{})}
	// The mailbox is only drained while an agent stage is executing. Never
	// block the caller (an HTTP handler + the workspace shim) forever: if no
	// agent stage picks the ping up in time, withdraw it.
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	select {
	case h.mailbox <- req:
	case <-h.done:
		e.dropPing(h, p.ID, false)
		return nil, fmt.Errorf("run %s: %w", runID, ErrRunNotActive)
	case <-timeout.C:
		e.dropPing(h, p.ID, false)
		return nil, fmt.Errorf("run %s is not in an agent stage; ask_human is unavailable right now", runID)
	}
	select {
	case <-req.ack:
	case <-h.done:
		e.dropPing(h, p.ID, true)
		return nil, fmt.Errorf("run %s: %w", runID, ErrRunNotActive)
	}
	return p, nil
}

// raiseRegistered is called once RaiseQuestion has registered a question,
// before it hands it to the run's loop. A variable for tests.
var raiseRegistered = func(*Ping) {}

// dropPing withdraws a never-delivered ping (RaiseQuestion failure paths).
// One that never reached the mailbox is no longer on its way to the loop;
// one that did is the mailbox's, counted until it is taken out (admit).
func (e *Engine) dropPing(h *runHandle, id string, queued bool) {
	e.mu.Lock()
	delete(e.pings, id)
	if !queued {
		h.raising--
	}
	e.mu.Unlock()
}

// GetPing looks up a ping by id (nil if unknown).
func (e *Engine) GetPing(id string) *Ping {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pings[id]
}

// AnswerPing records a human answer. Gate pings accept approve|reject;
// agent pings accept free text.
func (e *Engine) AnswerPing(pingID string, ans PingAnswer) error {
	ctx := context.Background()
	// A ping is answered either by the loop that is holding it or, when the
	// run is parked on it, against the log. The only thing between those two
	// worlds is a transition — a loop starting, or exiting into dormancy —
	// and a human who clicked answer inside that window deserves it to work,
	// not to be told the run is busy.
	deadline := e.clock().Add(answerSettle)
	for attempt := 0; ; attempt++ {
		err := e.answerLive(pingID, ans)
		if !errors.Is(err, errNoLoop) {
			return err
		}
		err = e.answerDormant(ctx, pingID, ans)
		if !errors.Is(err, errRunBusy) {
			return err
		}
		if e.clock().After(deadline) {
			return fmt.Errorf("run is busy; the answer was not accepted — try again")
		}
		time.Sleep(answerSettleStep)
	}
}

// validateAnswer enforces the answer contract: a yes/no takes
// approve|reject, a form accept with its fields or decline with a note
// (validateForm, which tidies the content in place), a choice one of the
// ping's choices, with a note where the choice requires one. A continue at
// the debug leaf says what the person did (the plan's D13): the agents read
// it in the run journal, beside the files they changed. One implementation,
// because the live and dormant paths must not be able to disagree about what
// a valid answer is.
func validateAnswer(typ, kind string, form *event.Form, choices []event.Choice, ans *PingAnswer) error {
	switch kind {
	case event.AnswerYesNo:
		if ans.Answer != "approve" && ans.Answer != "reject" {
			return fmt.Errorf("this question is answered approve|reject")
		}
		if typ == event.PingDebug && ans.Answer == "approve" && strings.TrimSpace(ans.Feedback) == "" {
			return fmt.Errorf("continuing needs a summary of what you did — even \"nothing\": the agents read it in the run journal")
		}
	case event.AnswerForm:
		return validateForm(form, ans)
	case event.AnswerChoice:
		for _, c := range choices {
			if c.ID != ans.Answer {
				continue
			}
			if c.NoteRequired && strings.TrimSpace(ans.Feedback) == "" {
				return fmt.Errorf("answering %s needs a note saying why", c.ID)
			}
			return nil
		}
		return fmt.Errorf("this question is answered %s", strings.Join(event.ChoiceIDs(choices), "|"))
	}
	return nil
}

// answerLive hands the answer to the run's loop and waits a moment to hear
// that it landed. The queue is the acceptance: an answer it holds lands when
// the loop next reads it, and a second one is refused. Returns errNoLoop when
// there is no loop to hand it to (or it went away mid-flight), which is the
// caller's cue to take the dormant path.
func (e *Engine) answerLive(pingID string, ans PingAnswer) error {
	e.mu.Lock()
	p, known := e.pings[pingID]
	if !known {
		e.mu.Unlock()
		return errNoLoop
	}
	if p.answered || p.queued {
		e.mu.Unlock()
		return fmt.Errorf("ping %s: %w", pingID, ErrPingAnswered)
	}
	h, active := e.handles[p.RunID]
	e.mu.Unlock()
	if !active {
		return errNoLoop
	}
	if err := validateAnswer(p.Type, p.AnswerKind, p.Form, p.Choices, &ans); err != nil {
		return fmt.Errorf("ping %s: %w", pingID, err)
	}
	if err := validateReview(p.Files, ans); err != nil {
		return fmt.Errorf("ping %s: %w", pingID, err)
	}
	if err := e.validateCuration(context.Background(), pingID, p.Files, p.FileTypes, &ans); err != nil {
		return fmt.Errorf("ping %s: %w", pingID, err)
	}
	e.mu.Lock()
	if p.queued {
		e.mu.Unlock()
		return fmt.Errorf("ping %s: %w", pingID, ErrPingAnswered)
	}
	p.queued = true
	e.mu.Unlock()
	unqueue := func() {
		e.mu.Lock()
		p.queued = false
		e.mu.Unlock()
	}
	// The answers channel is read in agent stages and between chains. Don't
	// wedge the HTTP handler if the buffer is full.
	ack := make(chan error, 1)
	timeout := time.NewTimer(answerLanding)
	defer timeout.Stop()
	select {
	case h.answers <- answerReq{p: p, ans: ans, ack: ack}:
	case <-h.done:
		unqueue()
		return errNoLoop
	case <-timeout.C:
		unqueue()
		return fmt.Errorf("run %s is busy; the answer was not accepted — try again", p.RunID)
	}
	// Wait for the loop to say what it did with it. An ack that is already
	// there wins over a closed done: the loop can record the answer and exit
	// in the same breath (that is exactly what a stage pausing on it does).
	select {
	case err := <-ack:
		if err != nil {
			unqueue()
		}
		return err
	case <-h.done:
		unqueue()
		select {
		case err := <-ack:
			return err
		default:
			return errNoLoop
		}
	case <-timeout.C:
		// A confirmation answered during another chain's command: that stage
		// reads no answers, and this one lands when it ends.
		return nil
	}
}

// answerDormant records an answer for a run with no loop and wakes it.
//
// This is the one place outside a run's own goroutine that appends to its log,
// and it is safe for the same reason the loop's monopoly is: a dormant run has
// no writer, and nothing can start one behind our back — Recover skips parked
// runs, Play refuses a run that is merely waiting, and the only path that
// re-queues one is this function, serialized by wakeMu.
func (e *Engine) answerDormant(ctx context.Context, pingID string, ans PingAnswer) error {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()

	v, ok := e.pingView(ctx, pingID)
	if !ok {
		return fmt.Errorf("ping %s: %w", pingID, ErrPingNotFound)
	}
	switch v.Status {
	case "answered":
		return fmt.Errorf("ping %s: %w", pingID, ErrPingAnswered)
	case "withdrawn":
		// The run ended without it; the projection already says so.
		return fmt.Errorf("run %s: %w", v.RunID, ErrRunNotActive)
	}
	if err := validateAnswer(v.Type, v.AnswerKind, v.Form, v.Choices, &ans); err != nil {
		return fmt.Errorf("ping %s: %w", pingID, err)
	}
	if err := validateReview(v.Files, ans); err != nil {
		return fmt.Errorf("ping %s: %w", pingID, err)
	}
	if err := e.validateCuration(ctx, pingID, v.Files, v.FileTypes, &ans); err != nil {
		return fmt.Errorf("ping %s: %w", pingID, err)
	}

	e.mu.Lock()
	_, active := e.handles[v.RunID]
	e.mu.Unlock()
	if active {
		// A loop appeared between the live path giving up and here. It owns
		// the log; refusing beats writing behind it.
		return fmt.Errorf("run %s: %w", v.RunID, errRunBusy)
	}

	evs, err := e.store.Events(ctx, v.RunID, 0)
	if err != nil {
		return err
	}
	view := run.Reduce(evs)
	if view.State.Terminal() {
		return fmt.Errorf("run %s: %w", v.RunID, ErrRunNotActive)
	}
	if !view.Dormant {
		// Non-terminal, no loop, not parked: the run is mid-admission and a
		// loop is owed to it. Its own goroutine will take the answer.
		return fmt.Errorf("run %s: %w", v.RunID, errRunBusy)
	}

	payloads := []event.Payload{&event.PingAnswered{PingID: pingID, Answer: ans.Answer,
		Feedback: ans.Feedback, By: ans.By, Content: ans.Content, AttachmentIDs: ans.AttachmentIDs, Review: ans.Review, Curated: ans.Curated}}
	// Wake only when this was the last thing the run was waiting for, and only
	// if a human has not deliberately parked it: an agent may have asked two
	// questions, and pause means pause.
	wake := view.State != run.Paused && lastPendingPing(evs, pingID)
	if wake {
		payloads = append(payloads, &event.RunUnpaused{Reason: event.UnpauseAnswered})
	}
	if err := e.AppendEvents(ctx, v.RunID, payloads...); err != nil {
		return err
	}
	if !wake {
		return nil
	}
	lim := e.limits(ctx)
	e.mu.Lock()
	e.queue = append(e.queue, v.RunID)
	e.scheduleLocked(lim)
	e.mu.Unlock()
	return nil
}

// answersAllIn reports whether a parked run has every question it was waiting
// on answered — the signal that it has work to do and is owed a loop.
func answersAllIn(evs []event.Event) bool {
	for _, v := range run.ReducePings(evs) {
		if v.Status == "pending" {
			return false
		}
	}
	return true
}

// lastPendingPing reports whether pingID is the only question of its run still
// open — i.e. whether answering it leaves the run with work to do.
func lastPendingPing(evs []event.Event, pingID string) bool {
	for _, v := range run.ReducePings(evs) {
		if v.Status == "pending" && v.PingID != pingID {
			return false
		}
	}
	return true
}

// PendingPings returns open pings (the CPUI inbox source until the DB
// projection exists).
func (e *Engine) PendingPings() []*Ping {
	e.mu.Lock()
	live := map[string]bool{}
	var out []*Ping
	for _, p := range e.pings {
		if !p.answered {
			live[p.ID] = true
			out = append(out, p)
		}
	}
	e.mu.Unlock()
	// A run parked on a human has no loop and therefore no registry entries,
	// but its question is precisely the one somebody has to see. Fold the
	// durable projection in for those — pending means answerable, and this
	// list would otherwise hide exactly the pings that are waiting longest.
	for _, v := range e.pingViews(context.Background(), "pending") {
		if live[v.PingID] {
			continue
		}
		out = append(out, &Ping{
			ID: v.PingID, RunID: v.RunID, Type: v.Type, Question: v.Question,
			Context: v.Context, Files: v.Files, FileTypes: v.FileTypes, Link: v.Link, StageID: v.StageID,
			Form: v.Form, AnswerKind: v.AnswerKind, Choices: v.Choices, Phase: v.Phase, EndsPhase: v.EndsPhase,
			Ref: v.Ref, RaisedAt: v.RaisedAt,
		})
	}
	return out
}

// RunToken returns the per-run bearer token for §8 ping-endpoint auth.
func (e *Engine) RunToken(runID string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tokens[runID]
}

// ReapOnce implements the §14 reaper pass: destroy environments of
// completed runs older than the window. Abandoned runs are never reaped
// (inspection material); archived runs lose their env at archive time, so
// an archived run that still has one is a destroy that failed: it is retried
// on every pass, with no window — as is a completed run's failed reap.
// Then each project's gateway is pruned of the runs it still routes that
// are not live (pruneEgress).
// Appending env_destroyed for a terminal run is safe — no writer goroutine
// exists anymore.
// Window is the one-window-for-everyone shape of ReapOnce's argument
// (tests, a single-user install).
func Window(d time.Duration) func(string) time.Duration {
	return func(string) time.Duration { return d }
}

func (e *Engine) ReapOnce(ctx context.Context, destroyCompletedAfter func(userID string) time.Duration) error {
	views, err := e.runs.All(ctx)
	if err != nil {
		return err
	}
	var failures []string
	for _, v := range views {
		id := v.RunID
		if v.EnvID == "" {
			continue
		}
		switch {
		case v.ArchivedAt != nil:
			// Archived whatever its outcome: the destroy is retried at once.
		case v.State == run.Completed:
			// The window is the run owner's setting: each person decides how
			// long their finished workspaces stand. A reap that already
			// failed is retried at once (its env_destroy_failed moved
			// UpdatedAt).
			if v.EnvDestroyError == "" && e.clock().Sub(v.UpdatedAt) < destroyCompletedAfter(v.UserID) {
				continue
			}
		default:
			continue
		}
		if err := e.reclaimEnv(ctx, v); err != nil {
			e.log.Warn("reaper: env destroy failed", logs.RunID, id, "env", v.EnvID, "err", err)
			failures = append(failures, fmt.Sprintf("run %s (workspace %s): %v", id, v.EnvID, err))
			continue
		}
		e.log.Info("reaper: destroyed env of "+string(v.State)+" run", logs.RunID, id, "env", v.EnvID)
	}
	if e.notices != nil {
		e.notices.ReaperEnvs(ctx, failures)
	}
	e.pruneEgress(ctx, views)
	return nil
}

// pruneEgress detaches from each project's gateway the runs it still routes
// that are not live: a tunnel peer outlives a destroy that never reached the
// gateway (or a link deleted by hand), holding an address the next run could
// be given. The projects are those any run belongs to; a gateway has no peer
// of a project without runs.
func (e *Engine) pruneEgress(ctx context.Context, views []run.View) {
	projects := map[string]bool{}
	for _, v := range views {
		if v.ProjectID != "" {
			projects[v.ProjectID] = true
		}
	}
	for _, p := range slices.Sorted(maps.Keys(projects)) {
		res, err := e.resolver.Resolve(ctx, p)
		if err != nil {
			e.log.Debug("reaper: egress prune skipped: project unresolvable", logs.ProjectID, p, "err", err)
			continue
		}
		if pr, ok := res.Envp.(egressport.EgressPruner); ok {
			pruned, err := pr.PruneEgress(ctx, p, e.liveEnvs)
			for _, env := range pruned {
				e.log.Warn("reaper: detached an orphaned gateway peer (a destroy never reached the gateway)", logs.ProjectID, p, "env", env)
			}
			if err != nil {
				e.log.Warn("reaper: egress prune failed", logs.ProjectID, p, "err", err)
			}
		}
		res.Close()
	}
}

// liveEnvs names every environment that keeps its gateway route: each run's
// recorded one (a failed destroy's included: its retry detaches it), and the
// workspace of each run not over — a run being provisioned is on the
// gateway before env_ready records its workspace.
func (e *Engine) liveEnvs(ctx context.Context) (map[envport.EnvID]bool, error) {
	views, err := e.runs.All(ctx)
	if err != nil {
		return nil, err
	}
	live := map[envport.EnvID]bool{}
	for _, v := range views {
		if v.EnvID != "" {
			live[envport.EnvID(v.EnvID)] = true
		}
		if !v.State.Terminal() {
			live[envport.EnvID(workspaceName(v))] = true
		}
	}
	return live, nil
}

func (e *Engine) notify(ctx context.Context, n notifyport.Notification) {
	// A run's notifications go to its owner's channels: fill the owner in
	// from the run when the caller did not.
	if n.UserID == "" && n.RunID != "" {
		n.UserID = e.runOwner(ctx, n.RunID)
	}
	if n.URL == "" {
		n.URL = e.notificationLink(n)
	}
	for _, ch := range e.channels {
		if err := ch.Send(ctx, n); err != nil {
			e.log.Error("notification send failed", logs.RunID, n.RunID, "err", err)
		}
	}
}

// notificationLink is where a notification's link opens in the UI: the ping
// it asks the human to answer, else the run it is about; "" when the UI's
// origin is unknown (a relative link is not clickable in a chat) or the
// notification names neither. The paths are the CPUI's to.ping and to.run
// (cpui/src/lib/core/urls.ts).
func (e *Engine) notificationLink(n notifyport.Notification) string {
	switch {
	case e.cfg.PublicURL == "":
		return ""
	case n.PingID != "":
		return e.cfg.PublicURL + "/inbox/" + url.PathEscape(n.PingID)
	case n.RunID != "":
		return e.cfg.PublicURL + "/runs/" + url.PathEscape(n.RunID)
	}
	return ""
}

func (e *Engine) finish(runID string, h *runHandle) {
	lim := e.limits(context.Background())
	e.mu.Lock()
	delete(e.handles, runID)
	// A loop that leaves while on the capacity line (one put back on it at
	// boot that never reached its provisioning) must not hold the line.
	if i := slices.Index(e.capacityLine, runID); i >= 0 {
		e.capacityLine = slices.Delete(e.capacityLine, i, i+1)
		e.capacityBroadcastLocked()
	}
	// Answers that arrived as the loop was leaving: nobody will read them, so
	// tell their senders rather than let the buffer swallow them. errNoLoop
	// sends the caller down the dormant path, which is where the run now is.
	for {
		select {
		case ar := <-h.answers:
			if ar.ack != nil {
				ar.ack <- errNoLoop
			}
			continue
		default:
		}
		break
	}
	// Prune this run's pings: an open ping of a dead run is a permanently
	// unanswerable inbox entry (recovery re-registers open pings from the
	// event log), and answered ones are only read while the run lives.
	for id, p := range e.pings {
		if p.RunID == runID {
			delete(e.pings, id)
		}
	}
	if h.relaunch {
		e.queue = append(e.queue, runID)
	}
	e.scheduleLocked(lim) // a slot freed; admit the next queued run
	e.mu.Unlock()
	e.holds.clear(runID)
	close(h.done)
}

// PreflightProject runs the §6.3 checks for a workshop without creating a
// run (POST /api/projects/{id}/preflight). Each step reports independently
// so the UI can show exactly what failed: the workshop's own steps once,
// then the flow steps of the configuration named, or — none named — of
// each configuration a default names. With neither there is no flow to
// check, and one skipped step says so.
type PreflightStep struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Configuration is the name of the configuration a flow step checks.
	Configuration string `json:"configuration,omitempty"`
	// Skipped: the step could not run (no configuration to check).
	Skipped bool `json:"skipped,omitempty"`
}

func preflightStep(id string, err error) PreflightStep {
	s := PreflightStep{ID: id, OK: err == nil}
	if err != nil {
		s.Error = err.Error()
	}
	return s
}

func (e *Engine) PreflightProject(ctx context.Context, projectID, configurationID string) []PreflightStep {
	step := preflightStep
	res, err := e.resolver.Resolve(ctx, projectID)
	if err != nil {
		return []PreflightStep{step("resolve", err)}
	}
	defer res.Close()
	steps := []PreflightStep{step("resolve", nil)}
	steps = append(steps, step("repo_access", res.RepoHost.CheckAccess(ctx, res.RepoRef)))
	for _, x := range res.ExtraRepos {
		if f := res.RepoHosts[x.Name]; f != nil {
			steps = append(steps, step("repo_access:"+x.Name,
				f.CheckAccess(ctx, repoport.RepoRef{URL: x.URL, DefaultBranch: x.DefaultBranch, Locator: x.Locator})))
		}
	}
	if res.AgentsMDPath != "" {
		ok, ferr := res.RepoHost.FileExists(ctx, res.RepoRef, res.AgentsMDPath)
		if ferr == nil && !ok {
			ferr = fmt.Errorf("%s not found in repo", res.AgentsMDPath)
		}
		steps = append(steps, step("repo_file:"+res.AgentsMDPath, ferr))
	}
	steps = append(steps, step("definition", checkDefinition(ctx, res)))

	var confs []Configuration
	var defaults []ConfigurationDefault
	if configurationID != "" {
		c, cerr := e.configuration(ctx, projectID, configurationID)
		if cerr != nil {
			return append(steps, step("flow", cerr))
		}
		confs = []Configuration{c}
	} else {
		// Every default as stored, not as a start looks it up: one whose
		// flow now starts on another kind is skipped by a start, and is
		// what this check must show.
		if defaults, err = e.defaultRows(ctx, projectID); err != nil {
			return append(steps, step("flow", err))
		}
		if len(defaults) == 0 {
			return append(steps, PreflightStep{ID: "flow", Skipped: true,
				Error: "no default configuration in this workshop — set one, or name a configuration to check its flow"})
		}
		seen := map[string]bool{}
		for _, d := range defaults {
			if !seen[d.Configuration.ID] {
				seen[d.Configuration.ID] = true
				confs = append(confs, d.Configuration)
			}
		}
	}
	for _, c := range confs {
		var named []ConfigurationDefault
		for _, d := range defaults {
			if d.Configuration.ID == c.ID {
				named = append(named, d)
			}
		}
		steps = append(steps, e.preflightConfiguration(ctx, res, c, named)...)
	}
	return steps
}

// preflightConfiguration is the flow steps of one configuration: its flow,
// each of defaults (the ones naming it) its flow still fits, its values,
// what the flow names, its models and its harnesses' logins.
func (e *Engine) preflightConfiguration(ctx context.Context, res *resolution.Resolution, c Configuration, defaults []ConfigurationDefault) []PreflightStep {
	var steps []PreflightStep
	add := func(id string, err error) {
		s := preflightStep(id, err)
		s.Configuration = c.Name
		steps = append(steps, s)
	}
	fl, bound, err := e.configuredFlow(ctx, res.ProjectID, c)
	if fl == nil {
		add("flow", err)
		return steps
	}
	add("flow", nil)
	for _, d := range defaults {
		add("default:"+d.Kind+"/"+d.Type, e.defaultFits(d, fl))
	}
	// The configuration's values, applied: a configured harness, model or
	// run_ref is then checked below exactly like a literal one.
	add("parameters", err)
	if bound == nil {
		return steps
	}
	add("flow_refs", e.preflightFlowRefs(res, bound))
	if res.Models != nil {
		mc := modelcheck.Models(ctx, res, bound)
		var merr error
		switch {
		case len(mc.Missing) > 0:
			merr = errors.New(strings.Join(mc.Missing, "; "))
		case len(mc.Unverified) > 0:
			merr = fmt.Errorf("could not list models to check against — %s", strings.Join(mc.Unverified, "; "))
		}
		add("models", merr)
	}
	if res.CheckAuth != nil {
		// Only a refusal fails: a subscription login has no probe, and
		// must not fail the project's preflight forever.
		var aerr error
		if rejected, _ := modelcheck.Auth(ctx, res, bound.Stages); len(rejected) > 0 {
			aerr = errors.New(strings.Join(rejected, "; "))
		}
		add("harness_auth", aerr)
	}
	return steps
}

// defaultFits: d's configuration's flow, fl, still starts on d's kind. One
// that no longer does is skipped by a start, which falls through to the
// kind's default for any type, or to none.
func (e *Engine) defaultFits(d ConfigurationDefault, fl *flow.Flow) error {
	if fl.OperatesOn == d.Kind {
		return nil
	}
	return fmt.Errorf("the default for runs on %s is skipped: its flow %q starts its runs on %s", e.itemsOf(d.Kind, d.Type), fl.Name, fl.OperatesOn)
}

// preflightFlowRefs checks what the flow names against the project: its
// stored side (resolution.StoredRefs — what a configuration's save checks
// too), then what only the live resolution can say.
func (e *Engine) preflightFlowRefs(res *resolution.Resolution, fl *flow.Flow) error {
	for i := range fl.Phases {
		if err := res.PhaseAvailable(&fl.Phases[i]); err != nil {
			return fmt.Errorf("%s: %w", fl.Phases[i].Label(), err)
		}
	}
	if err := resolution.StoredRefs(res.Stored(), fl); err != nil {
		return err
	}
	if err := res.MCPAvailable(fl, e.browser != nil); err != nil {
		return err
	}
	for i := range fl.Stages {
		st := &fl.Stages[i]
		if st.Type == flow.StageAgent && !appliesHarnessOptions(res, st) {
			return fmt.Errorf("stage %q sets harness_options.%s, which the %s harness cannot apply", st.ID, st.Harness, st.Harness)
		}
		if st.Type == flow.StageAction {
			if err := res.ActionAvailable(st); err != nil {
				return fmt.Errorf("stage %q: %w", st.ID, err)
			}
		}
		if st.WaitFor != "" {
			if err := res.SignalAvailable(st.WaitFor); err != nil {
				return fmt.Errorf("stage %q: %w", st.ID, err)
			}
		}
	}
	return nil
}

// appliesHarnessOptions reports whether the runner of st's harness can apply
// the harness options st sets (true when it sets none): a registry row whose
// adapter renders nothing is refused before a run starts, never partway.
func appliesHarnessOptions(res *resolution.Resolution, st *flow.Stage) bool {
	if len(st.HarnessOptions) == 0 {
		return true
	}
	c, ok := res.RunnerFor(st.Harness).(agentport.HarnessOptionsCapable)
	return ok && c.TakesHarnessOptions()
}
