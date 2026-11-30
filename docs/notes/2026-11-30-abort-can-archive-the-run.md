# Abort can archive the run

## Why

Aborting a run used to only abandon it: freeing its workspace took a second
visit, once the run had settled, to click **Archive** and confirm again.
The abort dialog now offers both, checked by default, and the Runs list's
Finished tab archives every run it shows in one go.

The abort's archive cannot be a second call from the UI. `Engine.Abort`
cancels an active run's loop and answers 202 before the loop has ended, and
`Engine.Archive` refuses a run whose loop still runs ("still active; abort
it first") or that is not terminal. So the server archives, once the run is
terminal.

## What now

- `POST /api/runs/{id}/abort` takes an optional body `{"archive": true}`
  (`httpapi.AbortRequest`). No body, or `{}`, aborts as before: the terminal
  client and older clients are unchanged. The MCP `abort_run` tool gains the
  optional `archive` argument.
- `Engine.Abort(runID, archive)`:
  - a run without a loop (queued, paused, parked on a human) is abandoned
    and scrubbed there and then, then archived through the same archive
    step as the loop's (`Engine.archive`). The
    abandon happens under `Engine.wakeMu`, which every admission of a
    dormant run now holds (`RetryRun` and `Play` joined the wakes): a loop
    one of them started since `cancelLoop` looked is aborted as a loop
    instead. Until the archive is done the run sits in `Engine.settling`,
    and `RetryRun` refuses it as still active: a retry between the
    abandon and the archive would otherwise start a loop the archive then
    refuses, leaving the run running and unarchived. `Archive` refuses it
    too, and judges its guard (a loop, settling, the run terminal) under
    `wakeMu`: another session's archive (or **Archive all**, which sees
    the run finished) would otherwise destroy the workspace before the
    abort's scrub and leave the abort to fail on a run already archived.
    `Pause` of a parked
    run reads and judges the run under the same guard as it appends
    `run_paused`: read before the abandon and written after it, that
    `run_paused` would take the abandoned (even archived) run back to
    paused;
  - a run with a live loop is marked (`runHandle.archiveOnExit`, under
    `Engine.mu`, in the same critical section as the cancel, and only when
    the loop will act on the abort: `cancelLoop`'s `onLoop`). The loop's
    terminal defer, after the secrets scrub and the services' stop, takes
    the same archive step (`Engine.archive`, which `Archive` calls past its
    guard against a live loop). It runs before `finish`, so until it is done
    the run stays active to every other verb and `Engine.Wait` covers it.
  - One archive path: `RunArchived`, then `reclaimEnv`, then the uploads.
    A destroy that fails is on the timeline, the reaper retries it, and
    **Destroy workspace** stays, exactly as for a manual archive.
- An abort taken is an abort kept. `cancelLoop` used to report "the loop
  will act on it" while a pause had already reached the loop (the context
  keeps the first cause) or while the loop was writing an end of its own
  (`run_completed` set no `leaving`): the 202 then abandoned nothing, and
  with the archive asked it archived a completed run. So:
  - the handle records the cause that reached the loop first
    (`runHandle.cause`, set by `cancelLoop` and `Shutdown` under
    `Engine.mu`); a verb whose cause lost waits the loop out and takes the
    dormant path (abort after a pause: abandoned and archived at once;
    pause after an abort: refused);
  - the loop commits to an end of its own (`run_completed`, `run_failed`,
    `run_abandoned`, `env_failed`) under the same lock as it writes it
    (`exec.commitEnd`): an abort after that waits and gets 409; one the
    loop took before writes `run_abandoned` ("aborted by user") in place
    of the loop's end (`env_failed` is kept, its leftovers matter);
  - a loop that exits on anything else with an abort taken (an outcome,
    a budget pause, a fault) ends the run abandoned in its terminal defer.
  - a loop still reading the run's log takes no cause (`runHandle.loading`):
    `cancelLoop` waits until the read is done. A loop whose read fails
    leaves before its terminal defer stands, so a cause handed to it was
    lost (the 202 abandoned and archived nothing); now the verb waits it
    out and takes the dormant path, which settles the run or reports the
    store's error.
- A run already terminal still answers 409 (`ErrRunNotActive`) and is not
  archived: the abort is refused before the archive is considered.
- An abort that reaches a workspace while it bootstraps or runs its egress
  probe, after `Provision` returned, records that workspace the way an
  abort in the middle of provisioning records the leftovers
  (`provisionStopped`: `env_failed`, partial). Before this, the workspace
  went unrecorded, so the archive found no env id and nothing destroyed
  it.
- The intent is not persisted. An engine restart between `RunAbandoned` and
  `RunArchived` leaves the run abandoned with its workspace kept — what an
  abort without the archive leaves — and the person archives it by hand.
  Persisting it would need an event field and recovery work out of
  proportion.
- **Archive all** (`ArchiveAllButton`, `archiveAll.ts`) is client-only: N
  calls of the existing `POST /api/runs/{id}/archive`, 4 at a time, each
  under its own `authz.RunOperate`; a failure is counted, never stops the
  rest. It archives the runs the Finished tab shows (workshop, search and
  outcome/archived filters applied) that are not archived **and** sit in a
  workshop where the person may `run:operate` (the owner's "operable"
  decision): a run they could not archive is not counted, so the count is
  what will be archived.
- The confirm dialog takes an optional checkbox (`ConfirmOptions.check`,
  `confirmWithCheck` resolving `{ ok, checked }`; its `body` replaces the
  dialog's while checked). `confirmDialog` still resolves a boolean. Focus
  still rests on the action (`Modal`'s new `initial`).
- The abort dialogs name the workspace when the run carries its id. A live
  run without one may be provisioning a workspace it has not published
  yet, so the dialogs say what becomes of "any workspace it has" rather
  than promise there is none (`run.stop.noEnv` is gone).

## Tests

- `internal/engine/verbs_test.go` `TestAbortCanArchive`: an active, a
  paused and a queued run each end abandoned and archived, the workspace
  scrubbed then destroyed; without the archive the workspace stays and
  retry works; a failed destroy stays on record; a finished run is refused
  and not archived; an abort while the loop is writing `run_completed` is
  refused, one taken just before it ends the run; abort after a pause
  waits and ends the paused run; pause after an abort is refused; a retry
  held between the abandon and the archive is refused and the run archived;
  so is an archive held there, which destroys nothing before the scrub;
  a play that got in first is aborted as a loop; a pause of a parked run
  that read it before the abort is waited for, and the run still ends
  abandoned and archived; an abort while the loop reads a log it then
  cannot read waits, and the run still ends abandoned and archived.
- `internal/engine/faults_test.go`
  `TestAbortDuringBootstrapArchivesTheWorkspace`: an abort with the archive
  while bootstrap holds its first write destroys the workspace.
- `internal/httpapi/server_test.go` `TestAbortCanArchive` and
  `TestAbortAndArchiveAndCapacity`: no body, `{}` and `{"archive": true}`.
- CPUI: `confirm.svelte.test.ts`, `ConfirmHost.test.ts`, `Modal.test.ts`,
  `RunControls.test.ts`, `StartRunPanel.test.ts` (a provisioning run with
  no workspace id in both), `api/index.test.ts`,
  `archiveAll.test.ts`, `ArchiveAllButton.test.ts`, and the runs page's
  `routes/runs/page.test.ts`.
