package engine

// The session history (snapshot kind session): an agent attempt's whole
// session, as JSON Lines, captured at every stop of the attempt. It is
// rendered from the event log — the one complete order, across restarts,
// parks and re-entries — with each text the log copy had to cut put back
// whole from where that text originates: the engine's uncut store
// (sessionstore.go) for prompts, messages and thoughts, the workspace
// sidecar's spool for tool payloads; every string scrubbed before it is
// encoded (scrubItem). What still cannot be kept whole is a cut record,
// never a silent loss. Best-effort like every capture: a failure is a
// warning, never the run's.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"apothecary/internal/platform/filestore"
	"apothecary/internal/platform/logs"
	"apothecary/internal/run/event"
)

// sessionFormat is the history's format version (its header's format).
const sessionFormat = 1

// sessionMime is a session history's media type.
const sessionMime = "application/x-ndjson"

// A capture's reads of the workspace's spool: each bounded, and all of them
// together, so a workspace that does not answer delays a stop by seconds and
// never wedges the loop.
const (
	spoolReadTimeout = 10 * time.Second
	spoolReadBudget  = 30 * time.Second
)

// histHeader is a history's first line.
type histHeader struct {
	Type       string   `json:"type"`
	Format     int      `json:"format"`
	RunID      string   `json:"run_id"`
	Stage      string   `json:"stage"`
	Attempt    int      `json:"attempt"`
	Agent      string   `json:"agent,omitempty"`
	Harness    string   `json:"harness,omitempty"`
	Model      string   `json:"model,omitempty"`
	Sessions   []string `json:"sessions,omitempty"`
	StartedAt  string   `json:"started_at"`
	CapturedAt string   `json:"captured_at"`
	Over       bool     `json:"over"`
	Stop       string   `json:"stop"`
}

// histEnd is a history's last line: how the attempt stands, and every cut.
type histEnd struct {
	Type       string    `json:"type"`
	CapturedAt string    `json:"captured_at"`
	Over       bool      `json:"over"`
	Stop       string    `json:"stop"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason,omitempty"`
	Entries    int       `json:"entries"`
	Cuts       int       `json:"cuts"`
	CutList    []cutNote `json:"cut_list,omitempty"`
}

type cutNote struct {
	EntrySeq int64  `json:"entry_seq"`
	Field    string `json:"field"`
	Reason   string `json:"reason"`
}

// histEntry is one line between the header and the end: an entry of the
// session, or (histCut set) a cut of the entry before it.
type histEntry struct {
	Type       string            `json:"type"`
	Seq        int64             `json:"seq,omitempty"`
	At         string            `json:"at,omitempty"`
	Turn       string            `json:"turn,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Text       string            `json:"text,omitempty"`
	SessionID  string            `json:"session_id,omitempty"`
	ID         string            `json:"id,omitempty"`
	Title      string            `json:"title,omitempty"`
	Status     string            `json:"status,omitempty"`
	Input      string            `json:"input,omitempty"`
	Output     string            `json:"output,omitempty"`
	Locations  []string          `json:"locations,omitempty"`
	Diffs      []histDiff        `json:"diffs,omitempty"`
	Plan       []event.PlanEntry `json:"entries,omitempty"`
	MessageID  string            `json:"message_id,omitempty"`
	MessageIDs []string          `json:"message_ids,omitempty"`
	User       string            `json:"user,omitempty"`
	PingID     string            `json:"ping_id,omitempty"`
	PingType   string            `json:"ping_type,omitempty"`
	Question   string            `json:"question,omitempty"`
	Context    string            `json:"context,omitempty"`
	AnswerKind string            `json:"answer_kind,omitempty"`
	Form       *event.Form       `json:"form,omitempty"`
	Choices    []event.Choice    `json:"choices,omitempty"`
	Answer     string            `json:"answer,omitempty"`
	Feedback   string            `json:"feedback,omitempty"`
	Content    map[string]any    `json:"content,omitempty"`
	Start      bool              `json:"start,omitempty"`
	Outcome    string            `json:"outcome,omitempty"`
	Event      string            `json:"event,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Error      string            `json:"error,omitempty"`
	DurationMS int64             `json:"duration_ms,omitempty"`
	*histCut
}

type histDiff struct {
	Path    string `json:"path"`
	OldText string `json:"old_text,omitempty"`
	NewText string `json:"new_text"`
}

// histCut is a cut record's own fields (its reason is the entry's Reason).
type histCut struct {
	EntrySeq int64  `json:"entry_seq"`
	Entry    string `json:"entry"`
	Field    string `json:"field"`
	Kept     int    `json:"kept"`
	Bytes    int    `json:"bytes"`
}

// histItem is an entry with the cuts that follow it.
type histItem struct {
	e    *histEntry
	cuts []*histEntry
}

func (it *histItem) cut(field string, kept, bytes int, reason string) *histEntry {
	c := &histEntry{Type: "cut", Reason: reason,
		histCut: &histCut{EntrySeq: it.e.Seq, Entry: it.e.Type, Field: field, Kept: kept, Bytes: bytes}}
	it.cuts = append(it.cuts, c)
	return c
}

// sessionWindow is what of the log belongs to one attempt's session.
type sessionWindow struct {
	started   *event.StageStarted
	startedAt time.Time
	evs       []event.Event
	// lastShot is the seq of the attempt's latest session snapshot; fresh,
	// whether a session event came after it.
	lastShot int64
	fresh    bool
	prompted bool
	end      event.Payload // stage_completed or stage_failed
	held     bool          // the latest stage_paused was on a holder
	sessions []string
}

// publishSession captures the attempt's session history, unless nothing of
// the session happened since its last one (a re-entry that parked again at
// once) or the attempt never reached its agent. cause is how stageAgent
// returned.
func (x *exec) publishSession(stageID string, iter int, cause error) {
	if x.e.snapshots == nil {
		return
	}
	data, err := x.sessionHistory(stageID, iter, cause)
	if err != nil {
		x.e.log.WarnContext(x.bg, "building the session history", logs.RunID, x.rs.RunID, logs.StageID, stageID, "err", err)
		return
	}
	if data == nil {
		return
	}
	x.capture(filestore.Snapshot{Kind: filestore.KindSession, StageID: stageID, Attempt: iter,
		Filename: stageID + ".session.jsonl", Mime: sessionMime}, data)
}

// sessionHistory renders the attempt's history; nil when there is nothing
// new to capture.
func (x *exec) sessionHistory(stageID string, iter int, cause error) ([]byte, error) {
	from := x.rs.StartedSeq[stageID]
	if from == 0 {
		return nil, errors.New("the attempt's stage_started is not on the log")
	}
	evs, err := x.e.store.Events(x.bg, x.rs.RunID, from-1)
	if err != nil {
		return nil, fmt.Errorf("reading the log: %w", err)
	}
	w, err := attemptWindow(evs, stageID, iter)
	if err != nil {
		return nil, err
	}
	if !w.prompted || !w.fresh {
		return nil, nil
	}
	stop, over := x.sessionStop(w, cause)
	if len(w.sessions) == 0 {
		if s := x.rs.Sessions[stageID]; s != "" {
			w.sessions = []string{string(s)}
		}
	}
	now := x.e.clock().UTC().Format(time.RFC3339Nano)
	s := x.redact.Scrub
	head := histHeader{Type: "header", Format: sessionFormat, RunID: x.rs.RunID, Stage: stageID, Attempt: iter,
		Agent: s(w.started.Agent), Harness: s(w.started.Harness), Model: s(w.started.Model), Sessions: scrubStrings(w.sessions, s),
		StartedAt: w.startedAt.UTC().Format(time.RFC3339Nano), CapturedAt: now, Over: over, Stop: stop}
	end := histEnd{Type: "end", CapturedAt: now, Over: over, Stop: stop, Outcome: "unfinished"}
	switch e := w.end.(type) {
	case *event.StageCompleted:
		end.Outcome = "completed"
	case *event.StageFailed:
		end.Outcome, end.Reason = "failed", s(e.Reason)
	}
	sp := &spoolReader{x: x, deadline: time.Now().Add(spoolReadBudget), files: map[string]spoolResult{}}
	items := make([]*histItem, 0, len(w.evs))
	for i := range w.evs {
		if it := x.entryOf(&w.evs[i], sp); it != nil {
			items = append(items, it)
		}
	}
	limit := int64(-1)
	if m := x.e.snapshots.MaxBytes(); m > 0 {
		// The store's scrub runs again over the file: room for a marker
		// longer than the secret it replaces.
		limit = m - m/20
	}
	return encodeHistory(&head, items, &end, limit)
}

// attemptWindow selects, from the log read from the attempt's stage_started
// on, what belongs to the attempt's session: its transcript, the take-over
// and the questions of its stage, its pauses and its end, and the run's
// pauses and abort while it ran.
func attemptWindow(evs []event.Event, stageID string, iter int) (*sessionWindow, error) {
	if len(evs) == 0 {
		return nil, errors.New("the attempt's stage_started is not on the log")
	}
	st, ok := evs[0].Payload.(*event.StageStarted)
	if !ok || st.StageID != stageID || st.Attempt != iter {
		return nil, fmt.Errorf("the log at seq %d is not attempt %d's stage_started", evs[0].Seq, iter)
	}
	w := &sessionWindow{started: st, startedAt: evs[0].TS}
	raised := map[string]bool{}
	var latest int64 // the latest session event's seq
	own := func(s string, a int) bool { return s == stageID && (a == 0 || a == iter) }
	for _, ev := range evs[1:] {
		keep, session := false, true
		switch p := ev.Payload.(type) {
		case *event.StageStarted:
			return w.finish(latest), nil
		case *event.AgentSession:
			keep = own(p.StageID, p.Attempt)
			if keep && p.SessionID != "" && !contains(w.sessions, p.SessionID) {
				w.sessions = append(w.sessions, p.SessionID)
			}
		case *event.AgentPrompted:
			keep = own(p.StageID, p.Attempt)
			w.prompted = w.prompted || keep
		case *event.AgentMessage:
			keep = own(p.StageID, p.Attempt)
		case *event.AgentTool:
			keep = own(p.StageID, p.Attempt)
		case *event.AgentPlan:
			keep = own(p.StageID, p.Attempt)
		case *event.AgentNotice:
			keep = own(p.StageID, p.Attempt)
		case *event.MessageQueued:
			keep = p.StageID == stageID
		case *event.MessageDelivered:
			keep = own(p.StageID, p.Attempt)
		case *event.HoldTaken:
			keep = own(p.StageID, p.Attempt)
		case *event.HoldOpened:
			keep = own(p.StageID, p.Attempt)
		case *event.HoldReleased:
			keep = own(p.StageID, p.Attempt)
		case *event.PingRaised:
			keep = p.StageID == stageID
			if keep {
				raised[p.PingID] = true
			}
		case *event.PingAnswered:
			keep = raised[p.PingID]
		case *event.StagePaused:
			keep = own(p.StageID, p.Attempt)
			if keep {
				w.held = p.Reason == event.PauseHeld
			}
		case *event.StageResumed:
			keep = own(p.StageID, p.Attempt)
			if keep {
				w.held = false
			}
		case *event.StageCompleted:
			keep = p.StageID == stageID
		case *event.StageFailed:
			keep = p.StageID == stageID
		case *event.RunPaused, *event.RunUnpaused, *event.RunAbandoned, *event.RunFailed:
			keep, session = true, false
		case *event.SnapshotCaptured:
			if p.Kind == string(filestore.KindSession) && p.StageID == stageID && p.Attempt == iter {
				w.lastShot = ev.Seq
			}
		}
		if !keep {
			continue
		}
		w.evs = append(w.evs, ev)
		if session {
			latest = ev.Seq
		}
		switch ev.Payload.(type) {
		case *event.StageCompleted, *event.StageFailed:
			w.end = ev.Payload
			return w.finish(latest), nil
		}
	}
	return w.finish(latest), nil
}

func (w *sessionWindow) finish(latest int64) *sessionWindow {
	w.fresh = latest > w.lastShot
	return w
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// sessionStop says why the attempt stopped where it did, and whether it is
// over (else a later capture of the same attempt supersedes this one).
func (x *exec) sessionStop(w *sessionWindow, cause error) (stop string, over bool) {
	switch e := w.end.(type) {
	case *event.StageCompleted:
		return "completed", true
	case *event.StageFailed:
		switch e.Reason {
		case event.ReasonTimeout, event.ReasonHarnessError:
			return e.Reason, true
		}
		return "failed", true
	}
	if errors.Is(cause, errWaitingOnHuman) {
		if w.held {
			return "held", false
		}
		return "waiting_on_human", false
	}
	c := context.Cause(x.ctx)
	var fired outcomeFired
	var budget budgetPaused
	switch {
	case errors.Is(c, errAborted):
		return "aborted", true
	case errors.Is(c, errPaused):
		return "paused", false
	case errors.Is(c, errShutdown):
		return "shutdown", false
	case errors.As(c, &budget):
		return "budget", false
	case errors.As(c, &fired):
		return "outcome", true
	}
	return "error", false
}

// entryOf is one event of the window as an entry, its cut texts put back
// whole where they are kept, and what still is not, as cuts.
func (x *exec) entryOf(ev *event.Event, sp *spoolReader) *histItem {
	e := &histEntry{Seq: ev.Seq, At: ev.TS.UTC().Format(time.RFC3339Nano)}
	it := &histItem{e: e}
	switch p := ev.Payload.(type) {
	case *event.AgentSession:
		e.Type, e.SessionID = "session", p.SessionID
	case *event.AgentPrompted:
		e.Type, e.Kind, e.Text = "prompt", p.Kind, p.Text
		if p.Truncated {
			x.uncutText(it, &e.Text, p.Bytes, p.Uncut)
		}
	case *event.AgentMessage:
		e.Type, e.Turn, e.Text = "message", p.Turn, p.Text
		if p.Thought {
			e.Type = "thought"
		}
		switch {
		case p.Truncated:
			e.Text = strings.TrimSuffix(e.Text, logCutMark)
			x.uncutText(it, &e.Text, p.Bytes, p.Uncut)
		case strings.HasSuffix(p.Text, logCutMark):
			// Recorded before the log said what it cut.
			e.Text = strings.TrimSuffix(e.Text, logCutMark)
			it.cut("text", len(e.Text), 0, "cut to the log's limit; recorded before the engine kept cut texts whole")
		}
	case *event.AgentTool:
		e.Type, e.Turn, e.ID, e.Title, e.Kind, e.Status = "tool", p.Turn, p.ToolCallID, p.Title, p.Kind, p.Status
		e.Input, e.Output, e.Locations = p.Input, p.Output, p.Locations
		for _, d := range p.Diffs {
			e.Diffs = append(e.Diffs, histDiff{Path: d.Path, OldText: d.OldText, NewText: d.NewText})
		}
		x.uncutTool(it, p.Cut, sp)
	case *event.AgentPlan:
		e.Type, e.Turn, e.Plan = "plan", p.Turn, p.Entries
	case *event.AgentNotice:
		e.Type, e.Text = "notice", p.Text
	case *event.MessageQueued:
		e.Type, e.MessageID, e.Text = "human_message", p.MessageID, p.Text
	case *event.MessageDelivered:
		e.Type, e.MessageIDs = "delivered", p.MessageIDs
	case *event.HoldTaken:
		e.Type, e.User, e.Start = "hold_taken", p.UserID, p.Start
	case *event.HoldOpened:
		e.Type = "hold_opened"
	case *event.HoldReleased:
		e.Type, e.User, e.Reason, e.DurationMS = "hold_released", p.UserID, p.Reason, p.DurationMS
	case *event.PingRaised:
		e.Type, e.PingID, e.PingType, e.Question, e.Context = "question", p.PingID, p.Type, p.Question, p.Context
		e.AnswerKind, e.Form, e.Choices = p.Kind(), p.Form, p.Choices
	case *event.PingAnswered:
		e.Type, e.PingID, e.Answer, e.Feedback, e.User, e.Content = "answer", p.PingID, p.Answer, p.Feedback, p.By, p.Content
	case *event.StagePaused:
		e.Type, e.Reason = "paused", p.Reason
	case *event.StageResumed:
		e.Type, e.Reason = "resumed", p.Reason
	case *event.StageCompleted:
		e.Type, e.Outcome = "stage_end", "completed"
	case *event.StageFailed:
		e.Type, e.Outcome, e.Reason, e.Error = "stage_end", "failed", p.Reason, p.Error
	case *event.RunPaused:
		e.Type, e.Event, e.Reason = "run", string(ev.Type), p.Reason
	case *event.RunUnpaused:
		e.Type, e.Event = "run", string(ev.Type)
	case *event.RunAbandoned:
		e.Type, e.Event, e.Reason = "run", string(ev.Type), p.Reason
	case *event.RunFailed:
		e.Type, e.Event, e.Reason = "run", string(ev.Type), p.Reason
	default:
		return nil
	}
	x.scrubItem(it)
	return it
}

// scrubItem hides every known secret in the item's strings, nested ones (a
// form, an answer's values) included, before they are encoded: the store's
// scrub of the file sees them JSON-escaped, where a secret holding a quote,
// a backslash or a control character no longer reads as itself. What the
// entry shares with the log's event (its plan, form and values) is copied,
// never changed in place.
func (x *exec) scrubItem(it *histItem) {
	s := x.redact.Scrub
	e := it.e
	for _, p := range []*string{&e.Turn, &e.Kind, &e.Text, &e.SessionID, &e.ID, &e.Title, &e.Status,
		&e.Input, &e.Output, &e.MessageID, &e.User, &e.PingID, &e.PingType, &e.Question, &e.Context,
		&e.AnswerKind, &e.Answer, &e.Feedback, &e.Outcome, &e.Event, &e.Reason, &e.Error} {
		*p = s(*p)
	}
	e.Locations, e.MessageIDs = scrubStrings(e.Locations, s), scrubStrings(e.MessageIDs, s)
	for i := range e.Diffs { // the entry's own copy
		d := &e.Diffs[i]
		d.Path, d.OldText, d.NewText = s(d.Path), s(d.OldText), s(d.NewText)
	}
	if e.Plan != nil {
		plan := make([]event.PlanEntry, len(e.Plan))
		for i, p := range e.Plan {
			plan[i] = event.PlanEntry{Content: s(p.Content), Status: s(p.Status), Priority: s(p.Priority)}
		}
		e.Plan = plan
	}
	if e.Choices != nil {
		cs := make([]event.Choice, len(e.Choices))
		for i, c := range e.Choices {
			cs[i] = event.Choice{ID: s(c.ID), NoteRequired: c.NoteRequired}
		}
		e.Choices = cs
	}
	if e.Form != nil {
		e.Form = scrubForm(e.Form, s)
	}
	if e.Content != nil {
		e.Content = scrubAny(e.Content, s).(map[string]any)
	}
	for _, c := range it.cuts { // the cuts entryOf made: a reason may quote an error
		c.Reason = s(c.Reason)
	}
}

func scrubStrings(ss []string, s func(string) string) []string {
	if ss == nil {
		return nil
	}
	out := make([]string, len(ss))
	for i, v := range ss {
		out[i] = s(v)
	}
	return out
}

// scrubForm is a copy of f with its strings scrubbed.
func scrubForm(f *event.Form, s func(string) string) *event.Form {
	out := &event.Form{Fields: make([]event.Field, len(f.Fields))}
	for i, fd := range f.Fields {
		fd.ID, fd.Type, fd.Title, fd.Description = s(fd.ID), s(fd.Type), s(fd.Title), s(fd.Description)
		fd.Format, fd.Pattern, fd.Default = s(fd.Format), s(fd.Pattern), scrubAny(fd.Default, s)
		if fd.Options != nil {
			opts := make([]event.Option, len(fd.Options))
			for j, o := range fd.Options {
				opts[j] = event.Option{ID: s(o.ID), Label: s(o.Label), Detail: s(o.Detail)}
			}
			fd.Options = opts
		}
		out.Fields[i] = fd
	}
	return out
}

// scrubAny is a copy of a decoded JSON value (or a form's value as the
// engine holds it) with its strings, keys included, scrubbed.
func scrubAny(v any, s func(string) string) any {
	switch t := v.(type) {
	case string:
		return s(t)
	case []string:
		return scrubStrings(t, s)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = scrubAny(e, s)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[s(k)] = scrubAny(e, s)
		}
		return out
	}
	return v
}

// logCutMark ends a message segment the log cut (flushText).
const logCutMark = "\n… [truncated]"

// uncutText puts a text the log cut back whole from the uncut store, or
// records the cut.
func (x *exec) uncutText(it *histItem, text *string, size int, ref string) {
	if ref == "" {
		reason := "cut to the log's limit; the engine keeps no whole copy (no runs directory)"
		if size == 0 {
			reason = "cut to the log's limit; recorded before the engine kept cut texts whole"
		} else if x.e.uncutDir(x.rs.RunID) != "" {
			reason = "cut to the log's limit; its whole copy could not be written"
		}
		it.cut("text", len(*text), size, reason)
		return
	}
	whole, err := x.e.uncut(x.rs.RunID, ref)
	if err != nil {
		it.cut("text", len(*text), size, "cut to the log's limit; its whole copy could not be read: "+err.Error())
		return
	}
	*text = whole // scrubbed with the rest of the entry (scrubItem)
}

// spoolText is one payload in a sidecar spool: Text whole unless the
// spool's own ceiling cut it (len(Text) < Bytes).
type spoolText struct {
	Text  string `json:"text"`
	Bytes int    `json:"bytes"`
}

type spoolFile struct {
	Input  *spoolText `json:"input,omitempty"`
	Output *spoolText `json:"output,omitempty"`
	Diffs  []struct {
		Path string     `json:"path"`
		Old  *spoolText `json:"old,omitempty"`
		New  *spoolText `json:"new,omitempty"`
	} `json:"diffs,omitempty"`
}

type spoolResult struct {
	f   *spoolFile
	err error
}

// spoolReader reads the workspace's spool files for one capture, each once,
// within the capture's read budget.
type spoolReader struct {
	x        *exec
	deadline time.Time
	files    map[string]spoolResult
}

func (s *spoolReader) read(p string) (*spoolFile, error) {
	if r, ok := s.files[p]; ok {
		return r.f, r.err
	}
	f, err := s.load(p)
	s.files[p] = spoolResult{f, err}
	return f, err
}

func (s *spoolReader) load(p string) (*spoolFile, error) {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return nil, fmt.Errorf("not a spool path: %q", p)
	}
	if s.x.res == nil || s.x.res.Envp == nil || s.x.rs.EnvID == "" {
		return nil, errors.New("the run has no workspace")
	}
	left := time.Until(s.deadline)
	if left <= 0 {
		return nil, errors.New("the capture ran out of time to read the workspace")
	}
	ctx, cancel := context.WithTimeout(s.x.bg, min(left, spoolReadTimeout))
	defer cancel()
	b, err := s.x.res.Envp.ReadFile(ctx, s.x.rs.EnvID, p)
	if err != nil {
		return nil, err
	}
	var f spoolFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("the spool does not parse: %w", err)
	}
	return &f, nil
}

// sidecarCut is the marker the workspace sidecar leaves where it cut a
// payload (workspace/shim truncate).
var sidecarCut = regexp.MustCompile(`\n… \[(\d+) bytes elided\] …\n`)

// uncutTool puts a tool call's payloads the sidecar cut back whole from its
// spool, or records each cut.
func (x *exec) uncutTool(it *histItem, c *event.ToolCut, sp *spoolReader) {
	e := it.e
	var f *spoolFile
	var ferr error
	if c != nil {
		if c.Spool == "" {
			ferr = errors.New("the workspace could not keep a whole copy")
		} else {
			f, ferr = sp.read(c.Spool)
		}
	}
	put := func(field string, text *string, size int, whole *spoolText) {
		switch {
		case size == 0:
			// Not reported cut: an older sidecar's marker is a cut all the same.
			if m := sidecarCut.FindStringSubmatch(*text); m != nil {
				n, _ := strconv.Atoi(m[1])
				kept := len(*text) - len(m[0])
				it.cut(field, kept, kept+n, "cut by the workspace sidecar, which kept no whole copy")
			}
		case ferr != nil:
			it.cut(field, len(*text), size, "cut by the workspace sidecar; its whole copy could not be read: "+ferr.Error())
		case whole == nil:
			it.cut(field, len(*text), size, "cut by the workspace sidecar; its whole copy holds no such payload")
		default:
			*text = whole.Text
			if len(whole.Text) < whole.Bytes {
				it.cut(field, len(whole.Text), whole.Bytes, "the workspace kept only the head of a payload this large")
			}
		}
	}
	var cut event.ToolCut
	if c != nil {
		cut = *c
	}
	var in, out *spoolText
	if f != nil {
		in, out = f.Input, f.Output
	}
	put("input", &e.Input, cut.InputBytes, in)
	put("output", &e.Output, cut.OutputBytes, out)
	for i := range e.Diffs {
		var dc event.DiffCut
		if i < len(cut.Diffs) {
			dc = cut.Diffs[i]
		}
		var o, n *spoolText
		if f != nil && i < len(f.Diffs) {
			o, n = f.Diffs[i].Old, f.Diffs[i].New
		}
		put(fmt.Sprintf("diffs[%d].old_text", i), &e.Diffs[i].OldText, dc.OldBytes, o)
		put(fmt.Sprintf("diffs[%d].new_text", i), &e.Diffs[i].NewText, dc.NewBytes, n)
	}
}

// encodeHistory writes the history, shortening its largest texts first when
// it would exceed limit (-1: none) — each shortening a cut record — then
// dropping its earliest entries, so the store never cuts its tail: the
// header and the end are always there. An error when not even they fit.
func encodeHistory(head *histHeader, items []*histItem, end *histEnd, limit int64) ([]byte, error) {
	budget := map[*string]*histEntry{} // the texts shortened, and their cut
	for round := 0; ; round++ {
		data := encodeLines(head, items, end)
		over := int64(len(data)) - limit
		if limit < 0 || over <= 0 {
			return data, nil
		}
		if round < 12 && shorten(shrinkable(items), over, budget) {
			continue
		}
		// Not even the shortest texts fit: the earliest entries go.
		if len(items) == 0 || len(items) == 1 && dropMark(items[0]) {
			return nil, fmt.Errorf("the history does not fit the artifact size limit: its header and end alone are %d bytes, over %d", len(data), limit)
		}
		items = dropEarliest(items, over)
	}
}

// dropMark is whether it is the cut record of dropped entries.
func dropMark(it *histItem) bool {
	return it.e.histCut != nil && it.e.Entry == "entries"
}

// encodeLines renders the lines and fills the end's account of the cuts.
func encodeLines(head *histHeader, items []*histItem, end *histEnd) []byte {
	end.Entries, end.Cuts, end.CutList = 0, 0, nil
	for _, it := range items {
		if it.e.Type != "cut" {
			end.Entries++
		}
		for _, c := range append([]*histEntry{it.e}, it.cuts...) {
			if c.histCut != nil {
				end.Cuts++
				end.CutList = append(end.CutList, cutNote{EntrySeq: c.EntrySeq, Field: c.Field, Reason: c.Reason})
			}
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(head)
	for _, it := range items {
		_ = enc.Encode(it.e)
		for _, c := range it.cuts {
			_ = enc.Encode(c)
		}
	}
	_ = enc.Encode(end)
	return buf.Bytes()
}

// histText is one text an entry holds that may be shortened.
type histText struct {
	it    *histItem
	field string
	p     *string
}

func shrinkable(items []*histItem) []histText {
	var out []histText
	for _, it := range items {
		e := it.e
		add := func(field string, p *string) {
			if *p != "" {
				out = append(out, histText{it, field, p})
			}
		}
		add("text", &e.Text)
		add("input", &e.Input)
		add("output", &e.Output)
		add("question", &e.Question)
		add("context", &e.Context)
		add("feedback", &e.Feedback)
		add("error", &e.Error)
		for i := range e.Diffs {
			add(fmt.Sprintf("diffs[%d].old_text", i), &e.Diffs[i].OldText)
			add(fmt.Sprintf("diffs[%d].new_text", i), &e.Diffs[i].NewText)
		}
	}
	return out
}

// cutRecordCost is about what a cut record and its end note add.
const cutRecordCost = 260

// minKept is the least of a shortened text the history keeps.
const minKept = 256

// shorten cuts the longest texts down to one length, the largest that
// frees over bytes; false when cutting every text to minKept would not.
func shorten(texts []histText, over int64, budget map[*string]*histEntry) bool {
	lens := make([]int, len(texts))
	for i, t := range texts {
		lens[i] = len(*t.p)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(lens)))
	freed := func(keep int) int64 {
		var n int64
		for _, l := range lens {
			if l <= keep {
				break
			}
			n += int64(l-keep) - cutRecordCost
		}
		return n
	}
	if len(lens) == 0 || freed(minKept) < over {
		return false
	}
	lo, hi := minKept, lens[0] // freed(lo) >= over; find the largest keep that still frees enough
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if freed(mid) >= over {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	for _, t := range texts {
		if len(*t.p) <= lo || (budget[t.p] != nil && len(*t.p) <= lo+len(headTailMark)) {
			continue
		}
		whole := len(*t.p)
		var kept int
		*t.p, kept = headTail(*t.p, lo)
		const why = "shortened to fit the artifact size limit"
		if c := budget[t.p]; c != nil {
			c.Kept = kept
			continue
		}
		var prior *histEntry
		for _, c := range t.it.cuts {
			if c.Field == t.field {
				prior = c
			}
		}
		if prior != nil {
			prior.Kept = kept
			prior.Reason += "; then " + why
			budget[t.p] = prior
			continue
		}
		budget[t.p] = t.it.cut(t.field, kept, whole, why)
	}
	return true
}

// headTail keeps about n bytes of s, its head and its tail, cut on rune
// boundaries with a mark between them; kept is how many of s's bytes.
func headTail(s string, n int) (_ string, kept int) {
	const mark = headTailMark
	if len(s) <= n {
		return s, len(s)
	}
	h := n / 2
	for h > 0 && !utf8.RuneStart(s[h]) {
		h--
	}
	t := len(s) - (n - h)
	for t < len(s) && !utf8.RuneStart(s[t]) {
		t++
	}
	return s[:h] + mark + s[t:], h + len(s) - t
}

// headTailMark stands where headTail cut a text.
const headTailMark = "\n…\n"

// dropEarliest drops the earliest entries until about over bytes are gone,
// at least one of them, leaving a cut record in their place (one that
// stands for the entries an earlier drop took too).
func dropEarliest(items []*histItem, over int64) []*histItem {
	var freed, dropped int64
	first, lead := items[0].e.Seq, 0
	if dropMark(items[0]) {
		first, dropped, lead = items[0].e.EntrySeq, int64(items[0].e.Bytes), 1
	}
	n := 0
	for n < len(items) && (n <= lead || freed < over+cutRecordCost) {
		b, _ := json.Marshal(items[n].e)
		size := int64(len(b))
		for _, c := range items[n].cuts {
			b, _ := json.Marshal(c)
			size += int64(len(b))
		}
		freed += size
		if n >= lead {
			dropped += size
		}
		n++
	}
	last := int64(0)
	for _, it := range items[:n] {
		last = max(last, it.e.Seq)
	}
	marker := &histItem{e: &histEntry{Type: "cut",
		Reason:  fmt.Sprintf("the entries from seq %d to %d were dropped to fit the artifact size limit", first, last),
		histCut: &histCut{EntrySeq: first, Entry: "entries", Bytes: int(dropped)}}}
	return append([]*histItem{marker}, items[n:]...)
}
