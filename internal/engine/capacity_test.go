package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/adapters/fake"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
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
