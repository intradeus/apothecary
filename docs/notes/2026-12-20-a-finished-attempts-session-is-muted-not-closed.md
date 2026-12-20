# A finished attempt's session is muted, not closed

## Why

In run 01MA12FAG0QEXQZYWCQ186RH32 the review agent (`review#10`) sent an
informational `agent://all` broadcast. A build session from an earlier
attempt took it as an instruction and edited two files of the run's working
tree while the review, a read-only stage, ran. The only trace was the
reviewer's own question (`review#10/decision#1`).

How the build heard it:

- **One process, many sessions.** The sidecar's `agentHost`
  (`workspace/shim/acp.go`) keeps one ACP process per command line, with any
  number of sessions in it: build and review lived in the same
  `omp acp --yolo` process.
- **Sessions are kept on purpose.** A session leaves the host only with its
  process; the engine keeps `runcore.State.Sessions` so a stage sent back
  continues its session (`2026-10-31-one-session-per-stage.md`). Nothing
  marked a session as not its stage's turn.
- **omp routes the broadcast inside its process.** Checked in the pinned omp
  18.13.1 binary: `listVisibleTo` returns every running or idle agent but
  the sender and advisors, and delivery wakes an idle one
  (`deliverIrcMessage`). So the idle build session took a turn of its own,
  with no `session/prompt` from the sidecar, and under `--yolo` asked no
  permission.
- **The engine never saw it.** The sidecar emitted those updates with no
  turn id; the one runner following the stream, review's `drive`
  (`internal/adapters/acpagent/runner.go`), drops another session's events.
  The engine routes no agent-to-agent message itself, and neither `hold.go`
  nor parking delivers anything to an old session
  (`2026-10-14-live-agent-sessions-the-workspace-sidecar-and-acp.md`).
- **Nothing checked the tree** across a read-only stage.

## What now

**Muted, never closed.** The sidecar has a per-session muted state
(`POST /agent/mute`). The engine mutes the session an invocation ran in as
soon as that invocation returns, however it ended — completed, failed, timed
out, parked, cancelled (`muteInvoked`, `internal/engine/sessionmute.go`) — and,
as every agent stage's attempt begins, every other stage's session it keeps
(`muteOthers`: what a crash between an end and its mute left, and runs in
flight across the upgrade). The runner opens and loads every session held
(`SessionRequest.Held`): the sidecar registers it muted from the start, and
the runner unmutes it only once its setup has succeeded, just before it
drives it (`Run`, `Resume`, `Reattach`). So a session the runner never
drives stays muted: one whose `/agent/session` answer never reached it (the
call cancelled or timed out while the sidecar, which does not stop on its
caller's cancellation, went on allocating — the engine never learns its id),
one whose mode or model cannot be set, a resume whose setup fails
(`ErrSessionGone`, after which the engine opens a new session), and
`AgentModels`' throwaway session. A sidecar that predates muting ignores
`held`, and its sessions act as before. The Ask pane opens its sessions
unheld: the engine never mutes them. Muting touches no process and no
session table: no `session/close`, no stop. `reuse_session` works as before
— a stage sent back continues the same live session.

A muted session takes no turn:

- a prompt to it is refused (`errMuted`, 409): an engine bug, never a silent
  turn;
- an update from it with no turn of the engine's in flight is out of turn:
  the sidecar sends `session/cancel` for every such update (so a second wake
  close behind the first, another broadcast, is cancelled too), emits one
  `out_of_turn` event per burst (updates less than 2s apart), and never
  emits the update itself. The attempt then in flight hears of it as a
  notice naming the woken session.
  A turn already in flight as the mute landed (one the engine cancelled,
  winding down) streams as before;
- a permission it asks is refused ("denied (muted: not its turn)"), and a
  question (`elicitation/create`) is cancelled without a ping.

The Ask pane's sessions are never muted.

**The engine's own record of a read-only stage's tree.** A `read_only`
agent's attempt records each checkout's working tree on its `stage_started`
(`Trees`). As its agent raises a question, before `ping_raised`, and as its
attempt ends, before anything of it is read, the engine compares the trees
with the last ones it saw and, when they moved, appends
`working_tree_changed` (`When`: `question` | `end`, the paths per checkout,
or why they cannot be known). Best effort, like hand edits (the comparison
is now one helper, `compareTrees`), and it never fails the stage. It says
the tree changed, not who changed it: a reviewer with `allow_bash`, or a
person at the terminal, is recorded too. The run journal's attempt record
names the paths, and its history line says "the working tree changed under
it".

Rejected:

- **One process per attempt, stopped as the attempt ends.** It shuts the
  session down, and costs `reuse_session` its live session; the owner ruled
  that out (`plan_gate#1/decision#1`).
- **ACP `session/close`.** It drops the session.

## Residuals

- **The cancel is reactive.** omp still delivers the broadcast; the sidecar
  cancels the woken turn at its first update, and the sender may read
  "delivered". A model whose very first output is a tool call races the
  cancel against that tool. Whether omp 18.13.1's `session/cancel` aborts a
  wake turn was not run against a live omp here [inference from its ACP
  dispatch, which routes `session/cancel` to the agent's cancel]: the
  read-only tree check is the backstop.
- **omp task subagents.** An idle subagent is an IRC peer too; 18.13.1 wakes
  it through its own wake-turn path (`setIrcWakeTurnObserver`), not through
  an ACP session, so the sidecar cannot see or cancel it. Shutting it down
  is ruled out with the rest; the tree check records what it changes during
  a read-only stage.
- **A reused session's history** may carry the broadcast and the cancelled
  turn; its next attempt's prompt follows them.
- **Older sidecars** have no `/agent/mute`: the mute logs "cannot mute" and
  the session behaves as before until the workspace runs the new shim;
  the unmute before a resume is skipped there.
- **Runs in flight across the upgrade.** The entry sweep mutes what
  `rs.Sessions` holds; a `reuse_session: false` stage's replaced older
  sessions are not in it, and stay unmuted until their process ends.
- **`out_of_turn` reaches the log only while an attempt's `drive` follows
  the stream.** During a command or gate stage it stays in the sidecar's
  buffer; the mute and the cancel apply all the same.
- **No migration.** The new event and field are additive; an older log has no
  baseline, and its stages get no tree check.

## Tests that hold it

- `internal/engine/sessionmute_test.go`: `TestABroadcastReachesNoFinishedStageSession`
  (the ticket's: build, then a read-only review that broadcasts to every
  session of the process — no build session hears it, the tree does not
  move, the rejected build continues the same session unmuted for its turn,
  and every session is kept, muted, never stopped);
  `TestAnUnmutedSessionActingUnderAReviewIsOnTheRecord` (the incident without
  a mute: `working_tree_changed` on the review);
  `TestAParkedAttemptsSessionIsMutedUntilItsAnswer`;
  `TestAStageEntryMutesWhatACrashLeftUnmuted`; `TestAMuteFailureIsLoggedNotFatal`.
- `internal/engine/readonlytree_test.go`: the change recorded before
  `stage_completed` and before `ping_raised`, no baseline and no git for a
  writing stage, an unreadable tree said so.
- `internal/adapters/acpagent/runner_test.go`:
  `TestMutedSessionDoesNotActOnABroadcast` (the real shim and fakeacp's
  `BROADCAST`: muted, the woken session writes nothing, the attempt in
  flight gets the notice, the session stays live and `Resume` continues it;
  unmuted, it writes — the bug), `TestMutedSessionCancelsEveryWake` (two
  broadcasts 100ms apart: neither wake writes),
  `TestFailedResumeLeavesTheSessionMuted` (a resume whose session setup
  fails, then the replacement session, then a broadcast: both stay live and
  muted, neither writes), `TestFailedSetupKeepsTheSessionMuted` (the mode
  refused after `session/new`, and after `session/load` in a restarted
  process, then the replacement session, then a broadcast: the kept session
  and the replacement stay live and muted, neither writes),
  `TestAnAbandonedSessionSetupStaysMuted` (`Run` cancelled, and timed out,
  after the sidecar allocated the session but before its answer arrived,
  then the replacement's first turn and a broadcast: the abandoned session
  and the replacement stay live and muted, neither writes, and the
  replacement resumes), `TestMuteOnASidecarWithoutTheRoute` (no mute route,
  `held` ignored: sessions are driven as before).
- `workspace/shim/acp_test.go` `TestMutedSessionTakesNoTurn`,
  `TestMutedSessionReportsEachBurst`; `workspace/shim/sidecar_test.go`
  `TestSidecarMute`; `internal/workspace/sidecar/client_test.go` (mute);
  `internal/project/kinds/kinds_test.go` `TestHarnessesMuteSessions`;
  `internal/engine/journal_test.go`
  `TestTheJournalSaysTheTreeChangedUnderAnAttempt`;
  `internal/run/runcore/state_test.go` `TestReplayKeepsTheTreesARunSaw`;
  `internal/run/event/event_test.go` (the payloads' keys and round trip).
