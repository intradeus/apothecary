package engine

// A stage's session between its turns
// (docs/notes/2026-12-20-a-finished-attempts-session-is-muted-not-closed.md).
// One stage keeps one session across its attempts, so the agent sent back
// remembers what it did; and its harness keeps that session live in a
// process other stages' sessions share — where an agent's message to its
// peers (omp's in-process broadcast) wakes it, with no prompt of the
// engine's. So once an invocation returns, its session is muted: kept,
// never closed or stopped, but taking no turn until the runner is next asked
// to drive it (Resume and Reattach unmute it). Best effort: a workspace that
// cannot mute (an older sidecar) is logged, and the session acts as it
// always did.

import (
	"context"
	"errors"
	"time"

	"apothecary/internal/flow"
	"apothecary/internal/platform/logs"
	"apothecary/internal/ports/agentport"
)

// muteTimeout bounds one mute, far below a stage's timeout: a sidecar that
// does not answer it is likely gone, and its sessions with it.
const muteTimeout = 10 * time.Second

// muteSession mutes s, the session an invocation of stage stageID ran in on
// harness, once that invocation has returned — however it ended. It runs
// detached from the attempt's context: a cancelled attempt's session is
// muted too.
func (x *exec) muteSession(stageID, harness string, s agentport.SessionID) {
	if s == "" || x.rs.EnvID == "" {
		return
	}
	m, ok := x.res.RunnerFor(harness).(agentport.SessionMuter)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(x.bg, muteTimeout)
	defer cancel()
	if err := m.MuteSession(ctx, x.rs.EnvID, s); err != nil {
		msg := "could not mute a stage's agent session: another agent's message could make it act"
		if errors.Is(err, agentport.ErrCannotMute) {
			msg = "the workspace cannot mute a stage's agent session (its sidecar predates muting): another agent's message could make it act"
		}
		x.e.log.WarnContext(x.bg, msg, logs.RunID, x.rs.RunID, logs.StageID, stageID, "session", string(s), "err", x.redact.Scrub(err.Error()))
	}
}

// muteInvoked mutes the session an invocation of st ran in: the one it
// reported, else the one the stage keeps.
func (x *exec) muteInvoked(st *flow.Stage, inv invocation) {
	s := inv.res.r.Session
	if s == "" {
		s = x.rs.Sessions[st.ID]
	}
	x.muteSession(st.ID, st.Harness, s)
}

// muteOthers mutes every session the run keeps for a stage other than st,
// as st's attempt begins: what a crash between an invocation's end and its
// mute left unmuted, and a run in flight across the upgrade that brought
// muting. Muting a muted session is a no-op.
func (x *exec) muteOthers(st *flow.Stage) {
	for id, s := range x.rs.Sessions {
		if id == st.ID {
			continue
		}
		harness := ""
		if other := x.rs.Flow.Stage(id); other != nil {
			harness = other.Harness
		}
		x.muteSession(id, harness, s)
	}
}
