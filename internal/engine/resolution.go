package engine

import (
	"context"
	"errors"
	"fmt"

	"apothecary/internal/flow"
	"apothecary/internal/flow/actionspec"
	"apothecary/internal/project/resolution"
	"apothecary/internal/run"
	"apothecary/internal/run/runinput"
)

// preflightTicket is the per-TICKET half of preflight: a tracker action
// writes to the ticket's tracker — its source's integration: a remote
// tracker, or its owner's internal tracker — so whether that tracker
// resolves and can write is checked here, where the ticket is known, rather
// than in preflight (per project, also run without a ticket by
// PreflightProject). A run with no ticket passes (the engine skips those
// stages, visibly), and so does a flow with no tracker action.
func (e *Engine) preflightTicket(ctx context.Context, res *resolution.Resolution, fl *flow.Flow, t runinput.Ticket) error {
	if t.TicketID == "" {
		return nil
	}
	for i := range fl.Stages {
		st := &fl.Stages[i]
		if st.Type != flow.StageAction {
			continue
		}
		act := actionspec.Get(st.Action)
		if act == nil || act.Requires != actionspec.RequiresTracker {
			continue
		}
		if res.TicketTracker == nil {
			return fmt.Errorf("preflight: stage %q: action %q writes to the ticket's tracker, which this build cannot", st.ID, st.Action)
		}
		if _, _, err := res.TicketTracker(ctx, t.TicketID); err != nil {
			return fmt.Errorf("preflight: stage %q: action %q writes to ticket %s's tracker, but %w", st.ID, st.Action, ticketName(t), err)
		}
		return nil // every tracker stage writes to the same tracker
	}
	return nil
}

// ticketName is how a message names a run's ticket: its tracker key, else its
// id.
func ticketName(t runinput.Ticket) string {
	if t.SourceKey != "" {
		return t.SourceKey
	}
	return t.TicketID
}

// pinnedFlow loads the exact document a run started with (PLAN5 M19). A run
// records its flow's content hash at creation, and since v3 the document
// carries its agents — so pinning by hash means an edit to a flow (or to a
// prompt inside it) never changes a run already in flight. Recovery after a
// restart re-reads the same pinned version. The version is the run's
// owner's (flow.PinnedSource), read without its workshop.
//
// Falls back to the current document by name when the pinned version cannot
// be resolved: runs created before pinning carry no usable hash, and a
// pruned version should not strand a live run.
func (e *Engine) pinnedFlow(ctx context.Context, v run.View) (*flow.Flow, error) {
	ps, ok := e.flows.(flow.PinnedSource)
	if !ok || v.FlowHash == "" {
		return e.flows.Get(ctx, v.ProjectID, v.FlowName)
	}
	f, err := ps.GetVersion(ctx, v.UserID, v.FlowName, v.FlowHash)
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, flow.ErrNotFound) {
		return nil, err
	}
	e.log.Warn("pinned flow version is gone; falling back to the current document",
		"flow", v.FlowName, "pinned", v.FlowHash)
	return e.flows.Get(ctx, v.ProjectID, v.FlowName)
}

// resolveForRun is resolution.ForRun over the engine's resolver.
func (e *Engine) resolveForRun(ctx context.Context, v run.View) (*resolution.Resolution, error) {
	return resolution.ForRun(ctx, e.resolver, v)
}

// SettingsSource reads the §6.4 policy settings — on every admission
// decision, no cache, no watch.
type SettingsSource interface {
	Limits(ctx context.Context) (Limits, error)
}

// StaticSettings serves fixed limits (tests, envcheck).
type StaticSettings struct{ L Limits }

func (s StaticSettings) Limits(context.Context) (Limits, error) { return s.L, nil }
