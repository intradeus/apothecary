package acpagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/sidecar"
)

// These tests run the REAL sidecar (the shim binary, built from source) with
// a scripted ACP agent behind it, and drive it through the runner exactly as
// the engine does: the whole engine↔workspace path minus docker.

type harness struct {
	sock    string
	fakeACP string
}

var (
	buildOnce sync.Once
	buildDir  string
	buildErr  error
)

func build(t *testing.T) (shim, fake string) {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "acpagent-test-*")
		if buildErr != nil {
			return
		}
		for _, b := range [][2]string{
			{"shim", "apothecary/workspace/shim"},
			{"fakeacp", "../../workspace/sidecar/testdata/fakeacp"},
		} {
			args := []string{"build", "-o", filepath.Join(buildDir, b[0])}
			// `task go:test`: what the real shim runs here counts too. Under `go
			// test -cover` GOCOVERDIR is the test binary's own, so it is pointed here.
			if dir := os.Getenv("APOTHECARY_COVERDIR"); dir != "" && b[0] == "shim" {
				_ = os.Setenv("GOCOVERDIR", dir)
				args = append(args, "-cover", "-covermode=atomic", "-tags=coverflush")
			}
			out, err := exec.Command("go", append(args, b[1])...).CombinedOutput()
			if err != nil {
				buildErr = errors.New(string(out))
				return
			}
		}
	})
	if buildErr != nil {
		t.Fatalf("build: %v", buildErr)
	}
	return filepath.Join(buildDir, "shim"), filepath.Join(buildDir, "fakeacp")
}

func startSidecar(t *testing.T) *harness {
	t.Helper()
	shim, fake := build(t)
	// Unix socket paths are short-limited; t.TempDir() can exceed it on macOS.
	dir, err := os.MkdirTemp("", "sc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	cmd := exec.Command(shim, "sidecar", "--listen", sock, "--repo", dir)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sidecar.New(unixConn(sock)).Stop(context.Background())
		if os.Getenv("APOTHECARY_COVERDIR") != "" {
			// A clean exit, so it writes its coverage (workspace/shim/coverflush.go).
			_ = cmd.Process.Signal(syscall.SIGUSR2)
			kill := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
			defer kill.Stop()
		} else {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	for range 500 {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close()
			return &harness{sock: sock, fakeACP: fake}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("sidecar never served")
	return nil
}

type unixConn string

func (u unixConn) Dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", string(u))
}
func (u unixConn) Close() error { return nil }

// env is a provisioner with nothing but a sidecar.
type env struct {
	envport.EnvProvisioner
	sock string
}

func (e env) Sidecar(context.Context, envport.EnvID) (envport.PortConn, error) {
	return unixConn(e.sock), nil
}

func (h *harness) runner() *Runner {
	r := New(env{sock: h.sock}, Profile{Harness: "fake", Command: h.fakeACP,
		Mode: func(s agentport.AgentSpec) string { return s.Agent }})
	r.cancelGrace = 5 * time.Second
	return r
}

// recorder collects events and serves as the inbox.
type recorder struct {
	mu      sync.Mutex
	events  []agentport.AgentEvent
	queue   []agentport.UserMessage
	held    bool
	stopped string
	wake    chan struct{}
	onText  func(string)
}

func newRecorder() *recorder { return &recorder{wake: make(chan struct{}, 1)} }

func (r *recorder) on(ev agentport.AgentEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	f := r.onText
	r.mu.Unlock()
	if f != nil && ev.Kind == agentport.AgentEvMessage {
		f(ev.Text)
	}
}

func (r *recorder) push(m agentport.UserMessage) {
	r.mu.Lock()
	r.queue = append(r.queue, m)
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *recorder) Wake() <-chan struct{} { return r.wake }
func (r *recorder) Take() []agentport.UserMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.queue
	r.queue = nil
	return q
}
func (r *recorder) Held() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held
}

// hold flips the take-over flag; letting go wakes the runner.
func (r *recorder) hold(held bool) {
	r.mu.Lock()
	r.held = held
	r.mu.Unlock()
	if !held {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

// stop records a forced take-over's request to stop a turn and wakes the
// runner.
func (r *recorder) stop(turn string) {
	r.mu.Lock()
	r.stopped = turn
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *recorder) StopTurn(turn string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return turn != "" && turn == r.stopped
}

func (r *recorder) kinds() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ks []string
	for _, e := range r.events {
		ks = append(ks, e.Kind)
	}
	return strings.Join(ks, " ")
}

func (r *recorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, e := range r.events {
		if e.Kind == agentport.AgentEvMessage {
			b.WriteString(e.Text)
			b.WriteString("|")
		}
	}
	return b.String()
}

func TestRunStreamsTheTranscript(t *testing.T) {
	h := startSidecar(t)
	rec := newRecorder()
	res, err := h.runner().Run(context.Background(), "e", agentport.AgentSpec{Agent: "planner", Model: "m/x"},
		agentport.AgentInput{Prompt: "hello", Events: rec.on, Inbox: rec})
	if err != nil {
		t.Fatal(err)
	}
	if want := "session turn_start message tool tool message plan turn_end"; rec.kinds() != want {
		t.Errorf("events = %s\nwant     %s", rec.kinds(), want)
	}
	if rec.text() != "echo: hello| done|" {
		t.Errorf("text = %q", rec.text())
	}
	if !strings.HasPrefix(string(res.Session), "s1-") || res.Usage.CostUSD < 0.0999 || res.Usage.CostUSD > 0.1001 ||
		res.Usage.InputTokens != 7 || res.Usage.OutputTokens != 3 || res.TurnsUsed != 2 {
		t.Errorf("result = %+v", res)
	}
	if res.Output != "echo: hello\n\ndone" {
		t.Errorf("output = %q", res.Output)
	}
	for _, e := range rec.events {
		if e.Cursor == "" && e.Kind != agentport.AgentEvSession {
			t.Errorf("event %s has no cursor", e.Kind)
		}
	}
}

// A message sent while the agent works is delivered into the same session
// A session the harness cannot load is told apart from any other failure: the
// engine starts the attempt in a new one.
func TestResumingALostSessionSaysSo(t *testing.T) {
	h := startSidecar(t)
	rec := newRecorder()
	_, err := h.runner().Resume(context.Background(), "e", "lost", agentport.AgentInput{Prompt: "again", Events: rec.on, Inbox: rec})
	if !errors.Is(err, agentport.ErrSessionGone) {
		t.Fatalf("resume = %v, want ErrSessionGone", err)
	}
}

// when the turn ends — no restart, no new process.
func TestQueuedMessageBecomesTheNextTurn(t *testing.T) {
	h := startSidecar(t)
	rec := newRecorder()
	var once sync.Once
	rec.onText = func(s string) {
		if s == "working slowly" {
			once.Do(func() { rec.push(agentport.UserMessage{ID: "m1", Text: "also add tests"}) })
		}
	}
	res, err := h.runner().Run(context.Background(), "e", agentport.AgentSpec{Agent: "builder"},
		agentport.AgentInput{Prompt: "SLOW", Events: rec.on, Inbox: rec})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.text(), "echo: Message from the human operator:\n\nalso add tests") {
		t.Errorf("the queued message was not the next prompt: %q", rec.text())
	}
	var delivered []agentport.UserMessage
	for _, e := range rec.events {
		if e.Kind == agentport.AgentEvUserMessage {
			delivered = append(delivered, e.Messages...)
		}
	}
	if len(delivered) != 1 || delivered[0].ID != "m1" {
		t.Errorf("delivered = %+v", delivered)
	}
	if res.Usage.CostUSD < 0.1999 || res.Usage.CostUSD > 0.2001 {
		t.Errorf("cost over two turns = %v", res.Usage.CostUSD)
	}
}

// A take-over: while the inbox is held, a turn ending with nothing queued is
// not the invocation's end — the runner waits for the holder's next message
// and runs it as the next turn in the same session; letting go ends it.
func TestHeldSessionWaitsForTheNextMessage(t *testing.T) {
	h := startSidecar(t)
	rec := newRecorder()
	rec.hold(true)
	done := make(chan error, 1)
	go func() {
		_, err := h.runner().Run(context.Background(), "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "hello", Events: rec.on, Inbox: rec})
		done <- err
	}()
	turnEnds := func() int {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		n := 0
		for _, e := range rec.events {
			if e.Kind == agentport.AgentEvTurnEnd {
				n++
			}
		}
		return n
	}
	deadline := time.Now().Add(10 * time.Second)
	for turnEnds() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// The turn is over, nothing is queued, and the runner has not returned.
	select {
	case err := <-done:
		t.Fatalf("a held session returned at the end of its turn (err=%v)", err)
	case <-time.After(150 * time.Millisecond):
	}
	rec.push(agentport.UserMessage{ID: "m1", Text: "and again"})
	for turnEnds() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if turnEnds() != 2 {
		t.Fatalf("turn ends = %d, want 2", turnEnds())
	}
	// Letting go with the handback queued: it is the last turn, then the
	// runner returns.
	rec.push(agentport.UserMessage{Text: "FINISH", Verbatim: true})
	rec.hold(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the runner never returned after the hold ended")
	}
	if turnEnds() != 3 {
		t.Errorf("turn ends = %d, want 3", turnEnds())
	}
	if got := rec.text(); !strings.Contains(got, "echo: hello|") || !strings.Contains(got, "and again") || !strings.Contains(got, "echo: FINISH") {
		t.Errorf("text = %q", got)
	}
	// The handback went verbatim, not framed as the operator's words.
	for _, e := range rec.events {
		if e.Kind == agentport.AgentEvUserMessage && len(e.Messages) == 1 && e.Messages[0].Verbatim && e.Text != "FINISH" {
			t.Errorf("verbatim message rendered as %q", e.Text)
		}
	}
	for _, e := range rec.events {
		if e.Kind == agentport.AgentEvTurnEnd && e.Usage == nil {
			t.Errorf("turn_end without its usage: %+v", e)
		}
	}
}

// A profile that promises read-only by process: a read-only session runs in
// its own agent process, started with the read-only command line, and gets
// none of the profile's own MCP servers (it answers, it does not ask).
func TestReadOnlySessionRunsInItsOwnProcessWithoutProfileServers(t *testing.T) {
	h := startSidecar(t)
	r := New(env{sock: h.sock}, Profile{Harness: "fake", Command: h.fakeACP,
		ReadOnlyBy: ReadOnlyByProcess, ReadOnlyCommand: h.fakeACP + " --read-only",
		MCPServers: []agentport.MCPServer{{Name: "ask_human", Command: []string{"/bin/true"}}}})
	r.cancelGrace = 5 * time.Second
	ctx := context.Background()
	normal := newRecorder()
	if _, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "MCP", Events: normal.on, Inbox: normal}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(normal.text(), "ask_human") {
		t.Errorf("a normal session has the profile's servers: %q", normal.text())
	}
	ro := newRecorder()
	res, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "MCP", Events: ro.on, Inbox: ro, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ro.text(), "ask_human") {
		t.Errorf("a read-only session got the profile's servers: %q", ro.text())
	}
	c := sidecar.New(unixConn(h.sock))
	st, err := c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Procs) != 2 || len(st.Sessions) != 2 {
		t.Errorf("status = %+v, want two processes and two sessions", st)
	}
	// Continuing the read-only session stays read-only and server-less.
	again := newRecorder()
	if _, err := r.Resume(ctx, "e", res.Session, agentport.AgentInput{Prompt: "MCP", Events: again.on, Inbox: again, ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(again.text(), "ask_human") {
		t.Errorf("a resumed read-only session got the profile's servers: %q", again.text())
	}
	if st, _ := c.Status(ctx); len(st.Procs) != 2 {
		t.Errorf("resume started another process: %+v", st)
	}
}

// The engine cancelling (timeout, park, abort) winds the turn down and still
// reports the session and spend.
func TestContextCancelEndsTheTurn(t *testing.T) {
	h := startSidecar(t)
	ctx, cancel := context.WithCancel(context.Background())
	rec := newRecorder()
	rec.onText = func(s string) {
		if s == "waiting" {
			cancel()
		}
	}
	start := time.Now()
	res, err := h.runner().Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "WAIT", Events: rec.on})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Session == "" || res.Usage.CostUSD < 0.0999 {
		t.Errorf("result after cancel = %+v", res)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("cancel took the whole grace period")
	}
}

func TestPromptErrorFailsTheInvocation(t *testing.T) {
	h := startSidecar(t)
	_, err := h.runner().Run(context.Background(), "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "FAIL"})
	if err == nil || !strings.Contains(err.Error(), "model exploded") {
		t.Fatalf("err = %v", err)
	}
}

// After an engine restart the turn is still running in the sidecar: Reattach
// follows it to its end instead of starting the agent over.
func TestReattachFollowsTheTurnInFlight(t *testing.T) {
	h := startSidecar(t)
	r := h.runner()
	c := sidecar.New(unixConn(h.sock))
	ctx := context.Background()
	if _, err := r.start(ctx, c, "e", agentport.AgentInput{}); err != nil {
		t.Fatal(err)
	}
	sess, err := c.Session(ctx, sidecar.SessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// What the previous engine process started, and the last event it saw.
	if err := c.Prompt(ctx, sidecar.PromptRequest{SessionID: sess.SessionID, Turn: "old-turn", Text: "SLOW"}); err != nil {
		t.Fatal(err)
	}
	st, _ := c.Status(ctx)
	cursor := sidecar.Cursor(st.Boot, 0)
	// The engine learns which turn it follows before it follows it: that
	// turn's start lies before the cursor it hands back.
	if turn, ok := r.Reattachable(ctx, "e", agentport.SessionID(sess.SessionID), cursor); !ok || turn != "old-turn" {
		t.Fatalf("reattachable = %q %v", turn, ok)
	}

	rec := newRecorder()
	res, ok, err := r.Reattach(ctx, "e", agentport.SessionID(sess.SessionID), cursor, agentport.AgentInput{Events: rec.on})
	if err != nil || !ok {
		t.Fatalf("reattach = %v %v", ok, err)
	}
	if !strings.Contains(rec.text(), "working slowly") || !strings.Contains(rec.kinds(), "turn_end") {
		t.Errorf("reattached stream = %s / %q", rec.kinds(), rec.text())
	}
	if res.Session != agentport.SessionID(sess.SessionID) {
		t.Errorf("session = %q", res.Session)
	}
	// Nothing in flight, and nothing after the last event recorded: the
	// caller resumes normally.
	st, _ = c.Status(ctx)
	end := sidecar.Cursor(st.Boot, st.LastSeq)
	if _, ok := r.Reattachable(ctx, "e", agentport.SessionID(sess.SessionID), end); ok {
		t.Error("reattachable with nothing new")
	}
	if _, ok, _ := r.Reattach(ctx, "e", agentport.SessionID(sess.SessionID), end, agentport.AgentInput{}); ok {
		t.Error("reattached with nothing to follow")
	}
}

// A turn that FINISHED while the engine was down is still followed: its
// events are in the sidecar's buffer, and the attempt continues from its
// result instead of re-prompting the agent.
func TestReattachReplaysATurnThatFinishedMeanwhile(t *testing.T) {
	h := startSidecar(t)
	r := h.runner()
	c := sidecar.New(unixConn(h.sock))
	ctx := context.Background()
	if _, err := r.start(ctx, c, "e", agentport.AgentInput{}); err != nil {
		t.Fatal(err)
	}
	sess, _ := c.Session(ctx, sidecar.SessionRequest{})
	st, _ := c.Status(ctx)
	before := sidecar.Cursor(st.Boot, st.LastSeq)
	if err := c.Prompt(ctx, sidecar.PromptRequest{SessionID: sess.SessionID, Turn: "done-turn", Text: "finished while away"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		st, _ = c.Status(ctx)
		if st.Turn(sess.SessionID) == nil {
			break
		}
		if i > 200 {
			t.Fatal("turn never ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if turn, ok := r.Reattachable(ctx, "e", agentport.SessionID(sess.SessionID), before); !ok || turn != "done-turn" {
		t.Fatal("a turn that finished after the cursor is reattachable")
	}
	rec := newRecorder()
	res, ok, err := r.Reattach(ctx, "e", agentport.SessionID(sess.SessionID), before, agentport.AgentInput{Events: rec.on})
	if err != nil || !ok || !strings.Contains(res.Output, "echo: finished while away") {
		t.Fatalf("reattach = %+v %v %v", res, ok, err)
	}
}

func TestResumeContinuesTheSession(t *testing.T) {
	h := startSidecar(t)
	r := h.runner()
	first, err := r.Run(context.Background(), "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
	if err != nil {
		t.Fatal(err)
	}
	rec := newRecorder()
	again, err := r.Resume(context.Background(), "e", first.Session, agentport.AgentInput{Prompt: "two", Events: rec.on})
	if err != nil {
		t.Fatal(err)
	}
	if again.Session != first.Session || !strings.Contains(rec.text(), "echo: two") {
		t.Errorf("resume = %+v / %q", again, rec.text())
	}
	// Each invocation reports only its own spend.
	if again.Usage.CostUSD < 0.0999 || again.Usage.CostUSD > 0.1001 {
		t.Errorf("resume cost = %v", again.Usage.CostUSD)
	}
}

// A session muted between its stage's turns stays live in its process, and
// another session's broadcast (an agent's in-process message, as omp's)
// cannot make it act: the sidecar cancels the woken turn, and the attempt in
// flight hears of it. Resume continues the same session. Unmuted — the bug
// — the woken session writes in the workspace.
func TestMutedSessionDoesNotActOnABroadcast(t *testing.T) {
	for _, muted := range []bool{true, false} {
		t.Run(fmt.Sprintf("muted=%v", muted), func(t *testing.T) {
			ctx := context.Background()
			h := startSidecar(t)
			r := h.runner()
			build, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
			if err != nil {
				t.Fatal(err)
			}
			if muted {
				if err := r.MuteSession(ctx, "e", build.Session); err != nil {
					t.Fatal(err)
				}
			}
			rec := newRecorder()
			if _, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "BROADCAST", Events: rec.on}); err != nil {
				t.Fatal(err)
			}
			woken := filepath.Join(filepath.Dir(h.sock), "woken-"+string(build.Session))
			if !muted {
				deadline := time.Now().Add(5 * time.Second)
				for _, err := os.Stat(woken); err != nil; _, err = os.Stat(woken) {
					if time.Now().After(deadline) {
						t.Fatal("the unmuted session never acted on the broadcast: the test proves nothing")
					}
					time.Sleep(20 * time.Millisecond)
				}
				return
			}
			notice := ""
			for _, e := range rec.events {
				if e.Kind == agentport.AgentEvNotice {
					notice = e.Text
				}
			}
			if !strings.Contains(notice, string(build.Session)) || !strings.Contains(notice, "cancelled") {
				t.Errorf("notice = %q (events %s)", notice, rec.kinds())
			}
			time.Sleep(time.Second) // twice the fake's grace before it writes
			if _, err := os.Stat(woken); !os.IsNotExist(err) {
				t.Fatalf("the muted session wrote %s (%v)", woken, err)
			}
			st, err := sidecar.New(unixConn(h.sock)).Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, live := st.Sessions[string(build.Session)]; !live || !slices.Contains(st.Muted, string(build.Session)) {
				t.Fatalf("status = %+v: the muted session must stay live", st)
			}
			again := newRecorder()
			res, err := r.Resume(ctx, "e", build.Session, agentport.AgentInput{Prompt: "two", Events: again.on})
			if err != nil {
				t.Fatal(err)
			}
			if res.Session != build.Session || !strings.Contains(again.text(), "echo: two") {
				t.Errorf("resume = %+v / %q", res, again.text())
			}
		})
	}
}

// Two broadcasts less than a burst apart wake a muted session twice: each
// woken turn is cancelled, not just the first, and it writes nothing.
func TestMutedSessionCancelsEveryWake(t *testing.T) {
	ctx := context.Background()
	h := startSidecar(t)
	r := h.runner()
	build, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MuteSession(ctx, "e", build.Session); err != nil {
		t.Fatal(err)
	}
	review, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "BROADCAST"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := r.Resume(ctx, "e", review.Session, agentport.AgentInput{Prompt: "BROADCAST"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // twice the fake's grace before it writes
	if _, err := os.Stat(filepath.Join(filepath.Dir(h.sock), "woken-"+string(build.Session))); !os.IsNotExist(err) {
		t.Fatalf("the muted session acted on the second broadcast (%v)", err)
	}
}

// A Resume whose setup fails leaves its session muted: the engine opens a
// new one in its place and mutes that after its turn, and a later broadcast
// wakes neither. The old session is kept, live.
func TestFailedResumeLeavesTheSessionMuted(t *testing.T) {
	ctx := context.Background()
	h := startSidecar(t)
	var old atomic.Value
	old.Store("")
	sock := h.behind(t, func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path != "/agent/session" {
			return false
		}
		data, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(data))
		var body struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(data, &body)
		if body.SessionID == "" || body.SessionID != old.Load() {
			return false
		}
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return true
	})
	r := New(env{sock: sock}, Profile{Harness: "fake", Command: h.fakeACP})
	build, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MuteSession(ctx, "e", build.Session); err != nil {
		t.Fatal(err)
	}
	old.Store(string(build.Session))
	if _, err := r.Resume(ctx, "e", build.Session, agentport.AgentInput{Prompt: "two"}); !errors.Is(err, agentport.ErrSessionGone) {
		t.Fatalf("resume = %v, want ErrSessionGone", err)
	}
	// The engine's fallback: a new session for the attempt, muted after it.
	repl, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "two"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MuteSession(ctx, "e", repl.Session); err != nil {
		t.Fatal(err)
	}
	st, err := sidecar.New(unixConn(h.sock)).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []agentport.SessionID{build.Session, repl.Session} {
		if _, live := st.Sessions[string(s)]; !live || !slices.Contains(st.Muted, string(s)) {
			t.Fatalf("status = %+v: %s must stay live and muted", st, s)
		}
	}
	if _, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "BROADCAST"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // twice the fake's grace before it writes
	for _, s := range []agentport.SessionID{build.Session, repl.Session} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(h.sock), "woken-"+string(s))); !os.IsNotExist(err) {
			t.Errorf("muted session %s acted on the broadcast (%v)", s, err)
		}
	}
}

// A session whose setup fails once the agent has it — after session/new or
// after session/load — is kept, live and muted: the engine never learns a
// new one's id, and opens another in place of a reloaded one, so nothing
// else would mute it. A later broadcast wakes neither it nor the session
// opened in its place.
func TestFailedSetupKeepsTheSessionMuted(t *testing.T) {
	broken := agentport.AgentSpec{Agent: "broken"} // the fake refuses this mode
	for _, reload := range []bool{false, true} {
		t.Run(fmt.Sprintf("reload=%v", reload), func(t *testing.T) {
			ctx := context.Background()
			h := startSidecar(t)
			r := h.runner()
			c := sidecar.New(unixConn(h.sock))
			kept := ""
			if reload {
				build, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
				if err != nil {
					t.Fatal(err)
				}
				if err := r.MuteSession(ctx, "e", build.Session); err != nil {
					t.Fatal(err)
				}
				// The agent's process restarts: Resume reloads the session.
				if err := c.Stop(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := r.Resume(ctx, "e", build.Session, agentport.AgentInput{Prompt: "two", Attempt: &broken}); !errors.Is(err, agentport.ErrSessionGone) {
					t.Fatalf("resume = %v, want ErrSessionGone", err)
				}
				kept = string(build.Session)
			} else {
				if res, err := r.Run(ctx, "e", broken, agentport.AgentInput{Prompt: "one"}); err == nil || res.Session != "" {
					t.Fatalf("run = %+v %v, want a setup error and no session", res, err)
				}
				st, err := c.Status(ctx)
				if err != nil {
					t.Fatal(err)
				}
				for s := range st.Sessions {
					kept = s
				}
				if len(st.Sessions) != 1 {
					t.Fatalf("status = %+v: the session the agent opened is kept", st)
				}
			}
			// The engine's fallback: a new session for the attempt, muted after it.
			repl, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "two"})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.MuteSession(ctx, "e", repl.Session); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "BROADCAST"}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second) // twice the fake's grace before it writes
			st, err := c.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{kept, string(repl.Session)} {
				if _, live := st.Sessions[s]; !live || !slices.Contains(st.Muted, s) {
					t.Errorf("status = %+v: %s must stay live and muted", st, s)
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(h.sock), "woken-"+s)); !os.IsNotExist(err) {
					t.Errorf("muted session %s acted on the broadcast (%v)", s, err)
				}
			}
		})
	}
}

// A session whose allocation succeeds but whose answer never reaches Run —
// Run cancelled, or timed out, while /agent/session answers — has an id the
// engine never learns, so nothing would mute it: it is held muted from the
// start. It stays live and muted, and a later broadcast does not make it
// act; a new session's first turn and its resume work as ever.
func TestAnAbandonedSessionSetupStaysMuted(t *testing.T) {
	for _, how := range []string{"cancelled", "timed out"} {
		t.Run(how, func(t *testing.T) {
			h := startSidecar(t)
			direct := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return unixConn(h.sock).Dial(ctx)
			}}}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var armed atomic.Bool
			armed.Store(true)
			abandoned := make(chan string, 1)
			sock := h.behind(t, func(w http.ResponseWriter, req *http.Request) bool {
				if req.URL.Path != "/agent/session" || !armed.CompareAndSwap(true, false) {
					return false
				}
				// The sidecar allocates the session; its answer never
				// reaches the caller, gone before it is delivered.
				data, _ := io.ReadAll(req.Body)
				out, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://sidecar/agent/session", bytes.NewReader(data))
				if err != nil {
					t.Error(err)
					return false
				}
				out.Header.Set("Content-Type", "application/json")
				resp, err := direct.Do(out)
				if err != nil {
					t.Error(err)
					return false
				}
				var sess sidecar.SessionResponse
				_ = json.NewDecoder(resp.Body).Decode(&sess)
				_ = resp.Body.Close()
				abandoned <- sess.SessionID
				if how == "cancelled" {
					cancel()
				}
				<-req.Context().Done()
				return true
			})
			r := New(env{sock: sock}, Profile{Harness: "fake", Command: h.fakeACP})
			res, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
			if err == nil || res.Session != "" {
				t.Fatalf("run = %+v %v, want an error and no session", res, err)
			}
			lost := <-abandoned
			if lost == "" {
				t.Fatal("the sidecar allocated no session: the test proves nothing")
			}
			bg := context.Background()
			// The engine's fallback: a new session, its first turn driven,
			// muted after it.
			rec := newRecorder()
			repl, err := r.Run(bg, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "two", Events: rec.on})
			if err != nil || !strings.Contains(rec.text(), "echo: two") {
				t.Fatalf("first turn = %+v %v / %q", repl, err, rec.text())
			}
			if err := r.MuteSession(bg, "e", repl.Session); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Run(bg, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "BROADCAST"}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second) // twice the fake's grace before it writes
			st, err := sidecar.New(unixConn(h.sock)).Status(bg)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{lost, string(repl.Session)} {
				if _, live := st.Sessions[s]; !live || !slices.Contains(st.Muted, s) {
					t.Errorf("status = %+v: %s must stay live and muted", st, s)
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(h.sock), "woken-"+s)); !os.IsNotExist(err) {
					t.Errorf("muted session %s acted on the broadcast (%v)", s, err)
				}
			}
			// reuse_session: the replacement continues.
			again := newRecorder()
			if res, err := r.Resume(bg, "e", repl.Session, agentport.AgentInput{Prompt: "three", Events: again.on}); err != nil ||
				res.Session != repl.Session || !strings.Contains(again.text(), "echo: three") {
				t.Errorf("resume = %+v %v / %q", res, err, again.text())
			}
		})
	}
}

// behind serves the real sidecar through a proxy on a socket of its own;
// intercept answers a request itself by returning true.
func (h *harness) behind(t *testing.T, intercept func(http.ResponseWriter, *http.Request) bool) string {
	t.Helper()
	sock := h.sock + ".proxy"
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(pr *httputil.ProxyRequest) { pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "sidecar" },
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return unixConn(h.sock).Dial(ctx) }},
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !intercept(w, req) {
			proxy.ServeHTTP(w, req)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// A sidecar that predates muting: Run's held session is not held, and Run
// drives it all the same; MuteSession says it cannot mute, and Resume,
// whose unmute that sidecar does not know either, carries on.
func TestMuteOnASidecarWithoutTheRoute(t *testing.T) {
	h := startSidecar(t)
	ctx := context.Background()
	// The real sidecar, behind a proxy that has no /agent/mute and drops
	// the session request's "held", as an old sidecar's decoder does.
	sock := h.behind(t, func(w http.ResponseWriter, req *http.Request) bool {
		switch req.URL.Path {
		case "/agent/mute":
			http.NotFound(w, req)
			return true
		case "/agent/session":
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			delete(body, "held")
			data, _ := json.Marshal(body)
			req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
		}
		return false
	})
	r := New(env{sock: sock}, Profile{Harness: "fake", Command: h.fakeACP})
	first, err := r.Run(ctx, "e", agentport.AgentSpec{}, agentport.AgentInput{Prompt: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MuteSession(ctx, "e", first.Session); !errors.Is(err, agentport.ErrCannotMute) {
		t.Errorf("mute = %v, want ErrCannotMute", err)
	}
	if err := r.MuteSession(ctx, "e", ""); err != nil {
		t.Errorf("no session = %v", err)
	}
	if res, err := r.Resume(ctx, "e", first.Session, agentport.AgentInput{Prompt: "two"}); err != nil || res.Session != first.Session {
		t.Errorf("resume = %+v, %v", res, err)
	}
}

// A stage's MCP servers ride the session it opens, in ACP's shape: stdio
// untagged with every field, http tagged — and a resumed session that has to
// be reloaded gets them again.
func TestMCPServersRideTheSession(t *testing.T) {
	h := startSidecar(t)
	rec := newRecorder()
	servers := []agentport.MCPServer{
		{Name: "browser", Command: []string{"/opt/apothecary/shim", "browser-mcp"}},
		{Name: "figma", URL: "https://mcp.figma.test/mcp", Headers: map[string]string{"X-B": "2", "Authorization": "Bearer t"}},
		{Name: "db", Command: []string{"dbmcp"}, Env: map[string]string{"DSN": "pg://x"}},
	}
	res, err := h.runner().Run(context.Background(), "e", agentport.AgentSpec{Agent: "planner"},
		agentport.AgentInput{Prompt: "MCP", Events: rec.on, Inbox: rec, MCPServers: servers})
	if err != nil {
		t.Fatal(err)
	}
	want := `mcp: [{"name":"browser","command":"/opt/apothecary/shim","args":["browser-mcp"],"env":[]},` +
		`{"type":"http","name":"figma","url":"https://mcp.figma.test/mcp","headers":[{"name":"Authorization","value":"Bearer t"},{"name":"X-B","value":"2"}]},` +
		`{"name":"db","command":"dbmcp","args":[],"env":[{"name":"DSN","value":"pg://x"}]}]|`
	if rec.text() != want {
		t.Errorf("session saw\n%s\nwant\n%s", rec.text(), want)
	}
	// Resume: the session is live, so nothing is reloaded — and a session the
	// process lost is loaded with the servers again (fakeacp keeps no state
	// across processes, so restarting the agent stands in for that).
	if err := sidecar.New(unixConn(h.sock)).Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec2 := newRecorder()
	if _, err := h.runner().Resume(context.Background(), "e", res.Session,
		agentport.AgentInput{Prompt: "MCP", Events: rec2.on, Inbox: rec2, MCPServers: servers[:1]}); err != nil {
		t.Fatal(err)
	}
	if want := `mcp: [{"name":"browser","command":"/opt/apothecary/shim","args":["browser-mcp"],"env":[]}]|`; rec2.text() != want {
		t.Errorf("reloaded session saw %s, want %s", rec2.text(), want)
	}
}

// A harness's own MCP servers (omp reads no MCP config file in ACP mode) ride
// every session ahead of the stage's, reloads included; a stage server of
// the same name is refused rather than shadowed.
func TestProfileMCPServersRideEverySession(t *testing.T) {
	h := startSidecar(t)
	r := h.runner()
	r.p.MCPServers = []agentport.MCPServer{{Name: "ask_human", Command: []string{"/opt/apothecary/shim", "ask-human"}}}
	rec := newRecorder()
	res, err := r.Run(context.Background(), "e", agentport.AgentSpec{Agent: "planner"},
		agentport.AgentInput{Prompt: "MCP", Events: rec.on, Inbox: rec,
			MCPServers: []agentport.MCPServer{{Name: "db", Command: []string{"dbmcp"}}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `mcp: [{"name":"ask_human","command":"/opt/apothecary/shim","args":["ask-human"],"env":[]},` +
		`{"name":"db","command":"dbmcp","args":[],"env":[]}]|`
	if rec.text() != want {
		t.Errorf("session saw\n%s\nwant\n%s", rec.text(), want)
	}
	if err := sidecar.New(unixConn(h.sock)).Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec2 := newRecorder()
	if _, err := r.Resume(context.Background(), "e", res.Session,
		agentport.AgentInput{Prompt: "MCP", Events: rec2.on, Inbox: rec2}); err != nil {
		t.Fatal(err)
	}
	if want := `mcp: [{"name":"ask_human","command":"/opt/apothecary/shim","args":["ask-human"],"env":[]}]|`; rec2.text() != want {
		t.Errorf("reloaded session saw %s, want %s", rec2.text(), want)
	}
	_, err = r.Run(context.Background(), "e", agentport.AgentSpec{},
		agentport.AgentInput{Prompt: "MCP", Events: rec.on, Inbox: rec,
			MCPServers: []agentport.MCPServer{{Name: "ask_human", Command: []string{"other"}}}})
	if err == nil || !strings.Contains(err.Error(), `"ask_human" is the harness's own`) {
		t.Errorf("err = %v, want the shadowing server refused", err)
	}
}

// A remote server on a harness that takes none is refused before any session
// is opened, naming the server.
func TestRemoteMCPServerRefusedWhereTheAgentTakesNone(t *testing.T) {
	h := startSidecar(t)
	r := New(env{sock: h.sock}, Profile{Harness: "fake", Command: "env FAKEACP_NO_HTTP_MCP=1 " + h.fakeACP})
	rec := newRecorder()
	_, err := r.Run(context.Background(), "e", agentport.AgentSpec{},
		agentport.AgentInput{Prompt: "MCP", Events: rec.on, Inbox: rec,
			MCPServers: []agentport.MCPServer{{Name: "figma", URL: "https://mcp.figma.test/mcp"}}})
	if err == nil || !strings.Contains(err.Error(), `mcp server "figma" is remote`) {
		t.Fatalf("err = %v, want the remote server refused", err)
	}
	if rec.kinds() != "" {
		t.Errorf("a session was opened anyway: %s", rec.kinds())
	}
}
