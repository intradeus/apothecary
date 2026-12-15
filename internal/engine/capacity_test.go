package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/flow"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/project/resolution"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runcore"
	"apothecary/internal/run/runinput"
)

// capacityRetry sets the capacity line's backoff for a test.
func capacityRetry(t *testing.T, lo, hi time.Duration) {
	t.Helper()
	pmin, pmax := capacityRetryMin, capacityRetryMax
	capacityRetryMin, capacityRetryMax = lo, hi
	t.Cleanup(func() { capacityRetryMin, capacityRetryMax = pmin, pmax })
}

// fullCluster is a harness on a cluster with room for one sandbox, whose
// agents work until release is closed.
func fullCluster(t *testing.T) (h *harness, release chan struct{}) {
	t.Helper()
	h = newHarness(t, mustFlow(t, loopFlowDoc))
	h.envp.Capacity = 1
	release = make(chan struct{})
	h.runner.RunFunc = func(ctx context.Context, _ fake.RunCall) (agentport.AgentResult, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return agentport.AgentResult{}, ctx.Err()
		}
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	return h, release
}

func (h *harness) start(t *testing.T, title string) string {
	t.Helper()
	id, err := h.e.CreateRun(context.Background(), runinput.Ticket{Title: title}, "loop", testProject)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (h *harness) waitingForCapacity(t *testing.T, id string) run.View {
	t.Helper()
	waitUntil(t, id+" waiting for capacity", func() bool { return h.view(t, id).CapacityWait != "" })
	return h.view(t, id)
}

func (h *harness) line() []string {
	h.e.mu.Lock()
	defer h.e.mu.Unlock()
	return slices.Clone(h.e.capacityLine)
}

// restart shuts h's engine down and boots another on its store and its
// cluster, as a restart does; Recover is the caller's.
func (h *harness) restart(t *testing.T, fl *flow.Flow) *harness {
	t.Helper()
	h.e.Shutdown()
	h2 := newHarnessOn(t, func(*event.MemStore) event.Store { return h.store }, fl)
	h2.store = h.store
	h2.envp, h2.res.Envp = h.envp, h.envp
	h2.runner.RunFunc = h.runner.RunFunc
	return h2
}

func countEvents(evs []event.Event, ty event.Type) int {
	n := 0
	for _, e := range evs {
		if e.Type == ty {
			n++
		}
	}
	return n
}

// A run that meets a full cluster waits for capacity — provisioning, saying
// why, holding no slot — and starts by itself as soon as another run's
// sandbox is destroyed, without waiting out its backoff.
func TestCapacityWaitHoldsNoSlotAndWakesOnADestroy(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	h, release := fullCluster(t)
	a := h.start(t, "a")
	waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
	b := h.start(t, "b")
	v := h.waitingForCapacity(t, b)
	if v.State != run.Provisioning || !strings.Contains(v.CapacityWait, "Insufficient cpu") || v.CapacityWaitSince == nil {
		t.Fatalf("b = %s, %q since %v", v.State, v.CapacityWait, v.CapacityWaitSince)
	}
	h.e.mu.Lock()
	busy := h.e.busyLocked()
	h.e.mu.Unlock()
	if busy != 1 || !slices.Equal(h.line(), []string{b}) {
		t.Errorf("busy = %d (want a alone), line %v", busy, h.line())
	}

	close(release)
	h.e.Wait(a)
	if v := h.view(t, b); v.CapacityWait == "" {
		t.Fatal("b got in while a's sandbox still stood")
	}
	if err := h.e.Archive(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(b)
	if v := h.view(t, b); v.State != run.Completed || v.CapacityWait != "" || v.CapacityWaitSince != nil {
		t.Errorf("b = %s, still waiting %q", v.State, v.CapacityWait)
	}
	if len(h.line()) != 0 {
		t.Errorf("line = %v", h.line())
	}
}

// With nothing to wake it, the head of the line tries again on its backoff:
// room that came some other way (a node joined) is found.
func TestCapacityWaitRetriesOnItsBackoff(t *testing.T) {
	capacityRetry(t, 5*time.Millisecond, 20*time.Millisecond)
	h, release := fullCluster(t)
	defer close(release)
	a := h.start(t, "a")
	waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
	b := h.start(t, "b")
	h.waitingForCapacity(t, b)
	h.envp.SetCapacity(2)
	waitUntil(t, "b's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 2 })
	if v := h.view(t, b); v.State != run.Running || v.CapacityWait != "" {
		t.Errorf("b = %s, %q", v.State, v.CapacityWait)
	}
	if v := h.view(t, a); v.State != run.Running {
		t.Errorf("a = %s", v.State)
	}
}

// First come, first served: while a run waits for capacity, a later one is
// not even tried — it stays queued — so it cannot take the room the first
// waits for. Once the first is in, the queue moves.
func TestCapacityLineIsFIFO(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	h, release := fullCluster(t)
	defer close(release)
	a := h.start(t, "a")
	waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
	b := h.start(t, "big")
	h.waitingForCapacity(t, b)
	c := h.start(t, "small")
	time.Sleep(20 * time.Millisecond)
	if v := h.view(t, c); v.State != run.Pending || slices.Contains(h.envp.Asked(), c) {
		t.Fatalf("c = %s, asked %v: it went ahead of the run waiting for capacity", v.State, h.envp.Asked())
	}
	h.e.mu.Lock()
	queued := slices.Contains(h.e.queue, c)
	h.e.mu.Unlock()
	if !queued {
		t.Error("c is not queued")
	}

	h.envp.SetCapacity(3)
	h.e.capacityFreed()
	waitUntil(t, "both in", func() bool { return len(h.runner.SnapshotRunCalls()) == 3 })
	asked := h.envp.Asked()
	if slices.Index(asked, c) < slices.Index(asked, b) || slices.Contains(asked[:slices.Index(asked, c)], c) {
		t.Errorf("asked = %v, want %s before %s", asked, b, c)
	}
	if vb, vc := h.view(t, b), h.view(t, c); vb.EnvID != "env-2" || vc.EnvID != "env-3" {
		t.Errorf("envs: b %s, c %s", vb.EnvID, vc.EnvID)
	}
	_ = a
}

// A sandbox no machine could ever hold fails at once: no wait, no retry.
func TestNeverFitsFailsAtOnce(t *testing.T) {
	h := newHarness(t, mustFlow(t, loopFlowDoc))
	h.envp.NeverFits = true
	id := h.start(t, "huge")
	h.e.Wait(id)
	v := h.view(t, id)
	if v.State != run.Failed || !v.ProvisionFailed || v.CapacityWait != "" {
		t.Fatalf("run = %s, provision failed %v, waiting %q", v.State, v.ProvisionFailed, v.CapacityWait)
	}
	evs := h.events(t, id)
	if countEvents(evs, event.TypeEnvCapacityWait) != 0 || len(h.envp.Asked()) != 1 {
		t.Errorf("events %v, asked %v", eventTypes(evs), h.envp.Asked())
	}
	var failed *event.EnvFailed
	for _, e := range evs {
		if f, ok := e.Payload.(*event.EnvFailed); ok {
			failed = f
		}
	}
	if failed == nil || !strings.Contains(failed.Error, "no node can hold") {
		t.Errorf("env_failed = %+v", failed)
	}
}

// Aborting a run that waits for capacity takes it off the line: the run
// behind it gets its turn.
func TestAbortLeavesTheCapacityLine(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	h, release := fullCluster(t)
	defer close(release)
	a := h.start(t, "a")
	waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
	b := h.start(t, "b")
	h.waitingForCapacity(t, b)
	c := h.start(t, "c")
	if err := h.e.Abort(b, false); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(b)
	if v := h.view(t, b); v.State != run.Abandoned || v.CapacityWait != "" {
		t.Errorf("b = %s, %q", v.State, v.CapacityWait)
	}
	h.waitingForCapacity(t, c)
	if got := h.line(); !slices.Equal(got, []string{c}) {
		t.Errorf("line = %v, want c alone", got)
	}
	_ = a
}

// A boot puts the runs that were waiting for capacity back on the line in
// the order they joined it, and the head tries at once.
func TestRecoverRebuildsTheCapacityLine(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	fl := mustFlow(t, loopFlowDoc)
	h := newHarness(t, fl)
	ctx := context.Background()
	h.envp.Capacity = 1
	if _, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "other"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"r-first", "r-second"} {
		for _, p := range []event.Payload{
			&event.RunCreated{TicketTitle: id, FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: id},
			&event.EnvRequested{},
			&event.EnvCapacityWait{Message: "0/1 nodes are available: 1 Insufficient cpu (1 sandboxes up)."},
		} {
			if _, err := h.store.Append(ctx, id, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.line(); !slices.Equal(got, []string{"r-first", "r-second"}) {
		t.Fatalf("line = %v", got)
	}
	waitUntil(t, "the head's try", func() bool { return slices.Contains(h.envp.Asked(), "r-first") })
	time.Sleep(20 * time.Millisecond)
	if slices.Contains(h.envp.Asked(), "r-second") {
		t.Errorf("asked %v: the second tried before the head got in", h.envp.Asked())
	}
	// Still the same message: no new event for it.
	if n := countEvents(h.events(t, "r-first"), event.TypeEnvCapacityWait); n != 1 {
		t.Errorf("r-first has %d capacity waits", n)
	}
	h.envp.SetCapacity(3)
	h.e.capacityFreed()
	h.e.Wait("r-first")
	h.e.Wait("r-second")
	asked := h.envp.Asked()
	second := slices.Index(asked, "r-second")
	if second < 0 || slices.Contains(asked[second:], "r-first") {
		t.Errorf("asked = %v: the second tried before the first got in", asked)
	}
	for _, id := range []string{"r-first", "r-second"} {
		if v := h.view(t, id); v.State != run.Completed {
			t.Errorf("%s = %s", id, v.State)
		}
	}
}

// The head tries again and again while the cluster stays full; the run's
// log says so once while the scheduler's words stay the same.
func TestCapacityWaitRecordsAChangeOnly(t *testing.T) {
	capacityRetry(t, time.Millisecond, 2*time.Millisecond)
	h, release := fullCluster(t)
	defer close(release)
	h.start(t, "a")
	waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
	b := h.start(t, "b")
	waitUntil(t, "b's tries", func() bool {
		n := 0
		for _, id := range h.envp.Asked() {
			if id == b {
				n++
			}
		}
		return n >= 5
	})
	if n := countEvents(h.events(t, b), event.TypeEnvCapacityWait); n != 1 {
		t.Errorf("%d capacity waits recorded", n)
	}
}

// A run paused while it waits for capacity and played while the cluster is
// still full waits again as it did: provisioning, saying why, holding no
// slot.
func TestPlayedWaiterWaitsForCapacityAgain(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	h, release := fullCluster(t)
	defer close(release)
	h.start(t, "a")
	waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
	b := h.start(t, "b")
	h.waitingForCapacity(t, b)
	if err := h.e.Pause(b); err != nil {
		t.Fatal(err)
	}
	h.e.Wait(b)
	if v := h.view(t, b); v.State != run.Paused || v.CapacityWait != "" {
		t.Fatalf("paused b = %s, %q", v.State, v.CapacityWait)
	}
	if err := h.e.Play(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	v := h.waitingForCapacity(t, b)
	if v.State != run.Provisioning || !strings.Contains(v.CapacityWait, "Insufficient cpu") {
		t.Errorf("played b = %s, %q", v.State, v.CapacityWait)
	}
	h.e.mu.Lock()
	busy := h.e.busyLocked()
	h.e.mu.Unlock()
	if busy != 1 || !slices.Equal(h.line(), []string{b}) {
		t.Errorf("busy = %d (want a alone), line %v", busy, h.line())
	}
}

// What a try that found no room left behind (a cluster keeps the sandbox's
// claim, secret and network policy) is the run's to destroy: a waiter put
// back on the line by a boot and aborted before its turn records it, and
// archive destroys it.
func TestRecoveredWaiterAbortedBeforeItsTurnLeavesNothing(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	fl := mustFlow(t, loopFlowDoc)
	h := newHarness(t, fl)
	ctx := context.Background()
	h.envp.Capacity = 1
	h.envp.LeaveOnFailure = true
	if _, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "other"}); err != nil {
		t.Fatal(err)
	}
	left, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "r-second", Name: "apo-r-second"})
	if left == "" || err == nil {
		t.Fatalf("seeding the leftovers: %q, %v", left, err)
	}
	const full = "0/1 nodes are available: 1 Insufficient cpu (1 sandboxes up)."
	for _, w := range []struct{ id, left string }{{"r-first", ""}, {"r-second", string(left)}} {
		for _, p := range []event.Payload{
			&event.RunCreated{TicketTitle: w.id, FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: w.id},
			&event.EnvRequested{},
			&event.EnvCapacityWait{Message: full, EnvID: w.left},
		} {
			if _, err := h.store.Append(ctx, w.id, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.e.Abort("r-second", false); err != nil {
		t.Fatal(err)
	}
	h.e.Wait("r-second")
	if asked := h.envp.Asked(); slices.Contains(asked[2:], "r-second") { // [other r-second] seeded the cluster
		t.Fatalf("asked %v: the second tried before its turn", asked)
	}
	if v := h.view(t, "r-second"); !v.State.Terminal() || v.EnvID != string(left) || v.CapacityWait != "" {
		t.Fatalf("r-second = %s, env %q (want %s), waiting %q", v.State, v.EnvID, left, v.CapacityWait)
	}
	if err := h.e.Archive(ctx, "r-second"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.envp.Destroyed, left) {
		t.Errorf("archive left %s standing (destroyed %v)", left, h.envp.Destroyed)
	}
}

// A recovered waiter aborted with the archive before its loop reaches
// provisioning ends on what its last try left behind, and the archive it
// asked for still happens: the leftovers are destroyed.
func TestRecoveredWaiterAbortedWithTheArchiveBeforeProvisioning(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	fl := mustFlow(t, loopFlowDoc)
	h := newHarness(t, fl)
	ctx := context.Background()
	h.envp.Capacity = 1
	h.envp.LeaveOnFailure = true
	if _, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "other"}); err != nil {
		t.Fatal(err)
	}
	left, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "r1", Name: "apo-r1"})
	if left == "" || err == nil {
		t.Fatalf("seeding the leftovers: %q, %v", left, err)
	}
	for _, p := range []event.Payload{
		&event.RunCreated{TicketTitle: "r1", FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: "r1"},
		&event.EnvRequested{},
		&event.EnvCapacityWait{Message: "0/1 nodes are available: 1 Insufficient cpu (1 sandboxes up).", EnvID: string(left)},
	} {
		if _, err := h.store.Append(ctx, "r1", p); err != nil {
			t.Fatal(err)
		}
	}
	// The loop has read the log and is resolving the project when the
	// abort lands: it leaves before it ever reaches provisioning.
	resolving, release := make(chan struct{}), make(chan struct{})
	h.e.resolver = &onResolve{Resolver: h.e.resolver, hook: func() { close(resolving); <-release }}
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	<-resolving
	if err := h.e.Abort("r1", true); err != nil {
		t.Fatal(err)
	}
	close(release)
	h.e.Wait("r1")
	if v := h.view(t, "r1"); !v.State.Terminal() || v.ArchivedAt == nil {
		t.Fatalf("r1 = %s, archived %v: %v", v.State, v.ArchivedAt, eventTypes(h.events(t, "r1")))
	}
	if !slices.Contains(h.envp.Destroyed, left) {
		t.Errorf("the archive left %s standing (destroyed %v)", left, h.envp.Destroyed)
	}
}

// A recovered waiter whose loop cannot take it up — its flow deleted, no
// longer parsing, or no longer holding the run's stage or phase, its project
// gone for good — fails on what its last try left behind, partial, with the
// reason, and archive destroys it.
func TestRecoveredWaiterThatCannotLoadFailsOnItsLeftovers(t *testing.T) {
	// The flow as edited after the run pinned its version: its test stage
	// is gone.
	const drifted = `name: loop
version: 2
parameters: { harness: fake, model: fake/model }
main:
  - { id: build, type: agent, harness: $harness, model: $model, agent: builder,
      input: { ticket: { from: run.ticket, type: ticket } } }
`
	for _, c := range []struct {
		name   string
		seed   []event.Payload
		fault  func(h *harness)
		reason string
	}{
		{"flow deleted", nil, func(h *harness) {
			h.e.flows = funcSource(func(string) (*flow.Flow, error) { return nil, flow.ErrNotFound })
		}, `flow "loop" not found`},
		{"flow no longer parses", nil, func(h *harness) {
			h.e.flows = funcSource(func(string) (*flow.Flow, error) {
				return nil, &flow.Error{File: "f.yaml", Line: 3, Msg: "unknown key"}
			})
		}, `flow "loop" no longer parses`},
		{"project unresolvable", nil, func(h *harness) { h.e.resolver = resolution.StaticResolver{} }, "unresolvable"},
		// The pinned version is gone and the current flow lost the stage
		// the run waits to provision for.
		{"stage removed from the flow", []event.Payload{
			&event.PhaseStarted{Phase: flow.MainPhase},
			&event.StageCompleted{StageID: "build"},
			&event.StageStarted{StageID: "test", Attempt: 1},
		}, func(h *harness) {
			cur := mustFlow(t, drifted)
			h.e.flows = funcSource(func(string) (*flow.Flow, error) { return cur, nil })
		}, `flow "loop" changed: the run's current stage no longer exists in it`},
		{"phase removed from the flow", []event.Payload{&event.PhaseStarted{Phase: "vanished"}},
			func(*harness) {}, `flow "loop" changed`},
	} {
		t.Run(c.name, func(t *testing.T) {
			capacityRetry(t, time.Hour, time.Hour)
			fl := mustFlow(t, loopFlowDoc)
			h := newHarness(t, fl)
			ctx := context.Background()
			h.envp.Capacity = 1
			h.envp.LeaveOnFailure = true
			if _, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "other"}); err != nil {
				t.Fatal(err)
			}
			left, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "r1", Name: "apo-r1"})
			if left == "" || err == nil {
				t.Fatalf("seeding the leftovers: %q, %v", left, err)
			}
			h.seed(t, "r1", slices.Concat(
				[]event.Payload{&event.RunCreated{TicketTitle: "r1", FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: "r1"}},
				c.seed,
				[]event.Payload{&event.EnvRequested{},
					&event.EnvCapacityWait{Message: "0/1 nodes are available: 1 Insufficient cpu (1 sandboxes up).", EnvID: string(left)}})...)
			resolver := h.e.resolver
			c.fault(h)
			v := recoverAndSettle(t, h, "r1")
			ef, _ := findPayload[*event.EnvFailed](h.events(t, "r1"))
			if v.State != run.Failed || v.EnvID != string(left) || !v.ProvisionFailed || ef == nil || !ef.Partial || !strings.Contains(ef.Error, c.reason) {
				t.Fatalf("r1 = %s, env %q (want %s, partial), env_failed %+v: %v", v.State, v.EnvID, left, ef, eventTypes(h.events(t, "r1")))
			}
			// Archive destroys through the project's provisioner: the
			// resolver this run could not use is back for it.
			h.e.resolver = resolver
			if err := h.e.Archive(ctx, "r1"); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(h.envp.Destroyed, left) {
				t.Errorf("archive left %s standing (destroyed %v)", left, h.envp.Destroyed)
			}
		})
	}
}

// stallResolve is a resolver whose first resolution waits for release and
// then fails with err; the ones after it resolve.
type stallResolve struct {
	resolution.Resolver
	once             sync.Once
	reached, release chan struct{}
	err              error
}

func (r *stallResolve) Resolve(ctx context.Context, projectID string) (*resolution.Resolution, error) {
	stalled := false
	r.once.Do(func() { stalled = true; close(r.reached); <-r.release })
	if stalled {
		return nil, r.err
	}
	return r.Resolver.Resolve(ctx, projectID)
}

// A recovered waiter aborted while its loop fails to take it up for a
// moment — its project not resolving, its flow not loading — ends on what its
// last try left behind, partial: archive destroys it, and so does an abort
// that asked for the archive.
func TestRecoveredWaiterAbortedDuringATransientLoadFailure(t *testing.T) {
	blip := errors.New("database blip")
	for _, load := range []string{"resolution", "flow"} {
		for _, archive := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/archive=%v", load, archive), func(t *testing.T) {
				capacityRetry(t, time.Hour, time.Hour)
				fl := mustFlow(t, loopFlowDoc)
				h := newHarness(t, fl)
				ctx := context.Background()
				h.envp.Capacity = 1
				h.envp.LeaveOnFailure = true
				if _, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "other"}); err != nil {
					t.Fatal(err)
				}
				left, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "r1", Name: "apo-r1"})
				if left == "" || err == nil {
					t.Fatalf("seeding the leftovers: %q, %v", left, err)
				}
				h.seed(t, "r1",
					&event.RunCreated{TicketTitle: "r1", FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: "r1"},
					&event.EnvRequested{},
					&event.EnvCapacityWait{Message: "0/1 nodes are available: 1 Insufficient cpu (1 sandboxes up).", EnvID: string(left)})
				// The loop has read the log when the abort lands, and its
				// load fails after it for a reason the next boot may not meet.
				reached, release := make(chan struct{}), make(chan struct{})
				if load == "resolution" {
					h.e.resolver = &stallResolve{Resolver: h.e.resolver, reached: reached, release: release, err: blip}
				} else {
					flows, once := h.e.flows, sync.Once{}
					h.e.flows = funcSource(func(name string) (*flow.Flow, error) {
						stalled := false
						once.Do(func() { stalled = true; close(reached); <-release })
						if stalled {
							return nil, blip
						}
						return flows.Get(ctx, testProject, name)
					})
				}
				if err := h.e.Recover(ctx); err != nil {
					t.Fatal(err)
				}
				<-reached
				if err := h.e.Abort("r1", archive); err != nil {
					t.Fatal(err)
				}
				close(release)
				h.e.Wait("r1")
				ef, _ := findPayload[*event.EnvFailed](h.events(t, "r1"))
				v := h.view(t, "r1")
				if v.State != run.Failed || !v.ProvisionFailed || ef == nil || ef.EnvID != string(left) || !ef.Partial {
					t.Fatalf("r1 = %s, env_failed %+v (want %s, partial): %v", v.State, ef, left, eventTypes(h.events(t, "r1")))
				}
				if archive {
					if v.ArchivedAt == nil {
						t.Fatal("the abort's archive did not happen")
					}
				} else if err := h.e.Archive(ctx, "r1"); err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(h.envp.Destroyed, left) {
					t.Errorf("archive left %s standing (destroyed %v)", left, h.envp.Destroyed)
				}
			})
		}
	}
}

// A run paused while it waits for capacity keeps what its last try left
// behind: aborted while dormant — the same engine, or one booted since —
// it records that for destruction, partial, and archive destroys it.
func TestPausedWaiterAbortedLeavesNothing(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			capacityRetry(t, time.Hour, time.Hour)
			fl := mustFlow(t, loopFlowDoc)
			h, release := fullCluster(t)
			defer close(release)
			h.envp.LeaveOnFailure = true
			h.start(t, "a")
			waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
			b := h.start(t, "b")
			waitUntil(t, "b's leftovers on the record", func() bool { return runcore.Replay(h.events(t, b), nil).CapacityLeft != "" })
			left := runcore.Replay(h.events(t, b), nil).CapacityLeft
			if err := h.e.Pause(b); err != nil {
				t.Fatal(err)
			}
			h.e.Wait(b)
			if restart {
				h = h.restart(t, fl)
				if err := h.e.Recover(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.e.Abort(b, false); err != nil {
				t.Fatal(err)
			}
			if v := h.view(t, b); !v.State.Terminal() || v.EnvID != string(left) || !v.ProvisionFailed {
				t.Fatalf("b = %s, env %q (want %s, partial)", v.State, v.EnvID, left)
			}
			if err := h.e.Archive(context.Background(), b); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(h.envp.Destroyed, left) {
				t.Errorf("archive left %s standing (destroyed %v)", left, h.envp.Destroyed)
			}
		})
	}
}

// A waiter whose sandbox runtime is withdrawn before it tries again — on
// a boot, or on play after a pause — fails on the record with what its
// last try left behind, partial, and archive destroys it.
func TestWaiterRefusedItsRuntimeLeavesNothing(t *testing.T) {
	for _, via := range []string{"recover", "play"} {
		t.Run(via, func(t *testing.T) {
			capacityRetry(t, time.Hour, time.Hour)
			fl := mustFlow(t, loopFlowDoc)
			h, release := fullCluster(t)
			defer close(release)
			h.envp.LeaveOnFailure = true
			h.start(t, "a")
			waitUntil(t, "a's agent", func() bool { return len(h.runner.SnapshotRunCalls()) == 1 })
			b := h.start(t, "b")
			waitUntil(t, "b's leftovers on the record", func() bool { return runcore.Replay(h.events(t, b), nil).CapacityLeft != "" })
			left := runcore.Replay(h.events(t, b), nil).CapacityLeft
			withdrawn := errors.New("sandbox runtime privileged is not approved on this instance")
			if via == "recover" {
				h = h.restart(t, fl)
				h.res.WorkspaceRuntimeErr = withdrawn
				if err := h.e.Recover(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := h.e.Pause(b); err != nil {
					t.Fatal(err)
				}
				h.e.Wait(b)
				h.res.WorkspaceRuntimeErr = withdrawn
				if err := h.e.Play(context.Background(), b); err != nil {
					t.Fatal(err)
				}
			}
			waitUntil(t, "b's failure", func() bool { return h.view(t, b).State.Terminal() })
			h.e.Wait(b)
			if v := h.view(t, b); v.State != run.Failed || v.EnvID != string(left) || !v.ProvisionFailed {
				t.Fatalf("b = %s, env %q (want %s, partial): %v", v.State, v.EnvID, left, eventTypes(h.events(t, b)))
			}
			if err := h.e.Archive(context.Background(), b); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(h.envp.Destroyed, left) {
				t.Errorf("archive left %s standing (destroyed %v)", left, h.envp.Destroyed)
			}
		})
	}
}

// A run that reaches provisioning while others wait for capacity waits
// behind them on the record, before it ever tries: it reads waiting, holds
// no slot, and a boot puts it back in its place.
func TestFollowerWaitsForCapacityOnTheRecord(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	fl := mustFlow(t, loopFlowDoc)
	h := newHarness(t, fl)
	ctx := context.Background()
	h.envp.Capacity = 1
	if _, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "other"}); err != nil {
		t.Fatal(err)
	}
	for id, ps := range map[string][]event.Payload{
		"r-first":  {&event.EnvRequested{}, &event.EnvCapacityWait{Message: "0/1 nodes are available: 1 Insufficient cpu (1 sandboxes up)."}},
		"r-second": {&event.EnvRequested{}},
	} {
		ps = append([]event.Payload{&event.RunCreated{TicketTitle: id, FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: id}}, ps...)
		for _, p := range ps {
			if _, err := h.store.Append(ctx, id, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	v := h.waitingForCapacity(t, "r-second")
	first := h.view(t, "r-first")
	if v.State != run.Provisioning || v.CapacityWait != capacityBehind || !v.CapacityWaitSince.After(*first.CapacityWaitSince) {
		t.Errorf("r-second = %s, %q since %v (r-first since %v)", v.State, v.CapacityWait, v.CapacityWaitSince, first.CapacityWaitSince)
	}
	h.e.mu.Lock()
	busy := h.e.busyLocked()
	h.e.mu.Unlock()
	if busy != 0 || !slices.Equal(h.line(), []string{"r-first", "r-second"}) {
		t.Errorf("busy = %d (want none), line %v", busy, h.line())
	}

	h = h.restart(t, fl)
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.line(); !slices.Equal(got, []string{"r-first", "r-second"}) {
		t.Fatalf("line after a restart = %v", got)
	}
	waitUntil(t, "the head's try", func() bool { return slices.Contains(h.envp.Asked(), "r-first") })
	if n := countEvents(h.events(t, "r-second"), event.TypeEnvCapacityWait); n != 1 {
		t.Errorf("r-second has %d capacity waits", n)
	}
	h.envp.SetCapacity(3)
	h.e.capacityFreed()
	h.e.Wait("r-first")
	h.e.Wait("r-second")
	asked := h.envp.Asked()
	if second := slices.Index(asked, "r-second"); second < 0 || slices.Contains(asked[second:], "r-first") {
		t.Errorf("asked = %v: the second tried before the first got in", asked)
	}
	for _, id := range []string{"r-first", "r-second"} {
		if v := h.view(t, id); v.State != run.Completed {
			t.Errorf("%s = %s", id, v.State)
		}
	}
}

// A boot that finds a waiter's sandbox up (it came up after the run's last
// env_capacity_wait, the restart before its env_ready) re-enters it and
// takes the run off the line: the queue moves while the run works.
func TestRecoveredWaiterWhoseSandboxIsUpLeavesTheLine(t *testing.T) {
	capacityRetry(t, time.Hour, time.Hour)
	fl := mustFlow(t, loopFlowDoc)
	h := newHarness(t, fl)
	release := make(chan struct{})
	defer close(release)
	h.runner.RunFunc = func(ctx context.Context, _ fake.RunCall) (agentport.AgentResult, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return agentport.AgentResult{}, ctx.Err()
		}
		return agentport.AgentResult{TurnsUsed: 1}, nil
	}
	ctx := context.Background()
	live, err := h.envp.Provision(ctx, envport.EnvSpec{RunID: "r-live"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []event.Payload{
		&event.RunCreated{TicketTitle: "live", FlowName: "loop", ProjectID: testProject, FlowHash: fl.Hash, Branch: "r-live"},
		&event.EnvRequested{},
		&event.EnvReady{EnvID: string(live)},
		&event.EnvCapacityWait{Message: "0/1 nodes are available: 1 Insufficient cpu."},
	} {
		if _, err := h.store.Append(ctx, "r-live", p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.store.Append(ctx, "r-queued", &event.RunCreated{TicketTitle: "queued", FlowName: "loop",
		ProjectID: testProject, FlowHash: fl.Hash, Branch: "r-queued"}); err != nil {
		t.Fatal(err)
	}
	if err := h.e.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "both agents", func() bool { return len(h.runner.SnapshotRunCalls()) == 2 })
	if v := h.view(t, "r-live"); v.State != run.Running || v.CapacityWait != "" || v.EnvID != string(live) {
		t.Errorf("r-live = %s, %q, env %q", v.State, v.CapacityWait, v.EnvID)
	}
	h.e.mu.Lock()
	busy := h.e.busyLocked()
	h.e.mu.Unlock()
	if busy != 2 || len(h.line()) != 0 {
		t.Errorf("busy = %d (want both), line %v", busy, h.line())
	}
}
