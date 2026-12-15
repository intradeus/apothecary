package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"apothecary/internal/platform/logs"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run/event"
)

// The capacity line: runs whose sandbox no machine had room for
// (envport.ErrNoCapacity), first come first served. A run on it stays
// provisioning, holds no concurrency slot (busyLocked) and records why it
// waits (env_capacity_wait). Only its head tries again: on its backoff, or
// at once when room may have freed (a sandbox destroyed or put to sleep,
// the head before it in). While anyone is on it, no queued run starts
// (scheduleLocked), and no run starting provisioning goes ahead of it: a
// waiting 8-CPU run is never starved by smaller ones taking the room first.
//
// State lives on Engine under e.mu: capacityLine, the line's run ids in
// order, and capacityWake, closed and replaced on each broadcast.

// capacityRetryMin/Max bound the head's backoff between tries: doubling
// from the first, never above the second. Variables for tests.
var (
	capacityRetryMin = 15 * time.Second
	capacityRetryMax = 2 * time.Minute
)

// capacityBehind is why a run waits that has not tried yet: runs before it
// wait for room, and it tries in its turn.
const capacityBehind = "earlier runs are waiting for room first"

// capacityFreed tells the line that room may have freed: the head tries
// again now rather than at the end of its backoff.
func (e *Engine) capacityFreed() {
	e.mu.Lock()
	e.capacityBroadcastLocked()
	e.mu.Unlock()
}

func (e *Engine) capacityBroadcastLocked() {
	if e.capacityWake != nil {
		close(e.capacityWake)
		e.capacityWake = nil
	}
}

// capacityTurn is the channel the next broadcast closes, and whether runID
// heads the line.
func (e *Engine) capacityTurn(runID string) (<-chan struct{}, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.capacityWake == nil {
		e.capacityWake = make(chan struct{})
	}
	return e.capacityWake, len(e.capacityLine) > 0 && e.capacityLine[0] == runID
}

// joinCapacityLine puts runID at the end of the line (where it is, if on it
// already) and gives back its concurrency slot.
func (e *Engine) joinCapacityLine(ctx context.Context, runID string) {
	lim := e.limits(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Contains(e.capacityLine, runID) {
		e.capacityLine = append(e.capacityLine, runID)
	}
	if h := e.handles[runID]; h != nil {
		h.capacity = true
	}
	e.scheduleLocked(lim)
}

// leaveCapacityLine takes runID off the line and back onto its slot; the
// next run on it tries at once, and with the line empty the queue moves.
func (e *Engine) leaveCapacityLine(ctx context.Context, runID string) {
	lim := e.limits(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	if i := slices.Index(e.capacityLine, runID); i >= 0 {
		e.capacityLine = slices.Delete(e.capacityLine, i, i+1)
	}
	if h := e.handles[runID]; h != nil {
		h.capacity = false
	}
	e.capacityBroadcastLocked()
	e.scheduleLocked(lim)
}

// capacityLineBusy: someone is on the line (runID itself, back on it after
// a restart, or runs ahead of it): a run provisions only in its turn.
func (e *Engine) capacityLineBusy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.capacityLine) > 0
}

// awaitCapacity waits for runID's turn to try: at the head, after backoff
// or at the first broadcast; behind it, until a broadcast makes it the
// head. ctx ending is its cause.
func (e *Engine) awaitCapacity(ctx context.Context, runID string, backoff time.Duration) error {
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	for {
		wake, head := e.capacityTurn(runID)
		var due <-chan time.Time
		if head {
			due = timer.C
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-due:
			return nil
		case <-wake:
			if _, head := e.capacityTurn(runID); head {
				return nil
			}
		}
	}
}

// provisionInLine provisions the run's sandbox, waiting for capacity when
// no machine has room: on the line, in its turn, until it is in, another
// error ends it, or the run's context does. It returns what the last try
// left behind, as Provision does — or, ended before a try left anything,
// what an earlier one did (the run's env_capacity_wait). A sandbox no node
// could ever hold fails at once. An error other than no room gets one
// more try (§2).
func (x *exec) provisionInLine(ctx context.Context, spec envport.EnvSpec) (envport.EnvID, error) {
	e, runID := x.e, x.rs.RunID
	try := func() (envport.EnvID, error) {
		id, err := x.res.Envp.Provision(ctx, spec)
		var full *envport.ErrNoCapacity
		if err != nil && !errors.As(err, &full) && x.ctx.Err() == nil {
			id, err = x.res.Envp.Provision(ctx, spec) // §2: failed after 1 retry
		}
		return id, err
	}
	joined := false
	defer func() {
		if joined {
			e.leaveCapacityLine(x.bg, runID)
		}
	}()
	if e.capacityLineBusy() {
		// Behind runs already waiting (or back on the line after a
		// restart): its turn first. It waits for capacity as they do, on
		// the record — the run reads waiting, holding no slot, and a boot
		// puts it back in its place (Recover orders the line by when each
		// began to wait). One already waiting keeps its words and its time.
		joined = true
		e.joinCapacityLine(x.bg, runID)
		if x.rs.View.CapacityWait == "" {
			if err := x.append(&event.EnvCapacityWait{Message: capacityBehind}); err != nil {
				return x.rs.CapacityLeft, err
			}
		}
		if err := e.awaitCapacity(x.ctx, runID, 0); err != nil {
			return x.rs.CapacityLeft, err
		}
	}
	backoff := capacityRetryMin
	for {
		id, err := try()
		if err != nil && id == "" {
			id = x.rs.CapacityLeft
		}
		var full *envport.ErrNoCapacity
		if err == nil || !errors.As(err, &full) || full.Never || x.ctx.Err() != nil {
			return id, err
		}
		if !joined {
			joined = true
			e.joinCapacityLine(x.bg, runID)
		}
		if full.Message != x.rs.View.CapacityWait || id != x.rs.CapacityLeft {
			if aerr := x.append(&event.EnvCapacityWait{Message: full.Message, EnvID: string(id)}); aerr != nil {
				return id, aerr
			}
		}
		e.log.InfoContext(x.bg, "waiting for capacity", logs.RunID, runID, "reason", full.Message, "retry_in", backoff)
		if err := e.awaitCapacity(x.ctx, runID, backoff); err != nil {
			return id, err
		}
		backoff = min(backoff*2, capacityRetryMax)
	}
}
