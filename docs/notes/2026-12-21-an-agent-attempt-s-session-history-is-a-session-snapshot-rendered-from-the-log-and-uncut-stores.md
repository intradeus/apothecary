# An agent attempt's session history is a session snapshot rendered from the log and uncut stores

## Why

An agent stage attempt kept only what its agent said (`<stage>.log`, the
harness's own output). The rest of the session — the prompts, the
reasoning, every tool call with its input and output, the edits, the plans,
the holder's messages, the questions and their answers, the notices — was
on the event log, capped for replay (prompts 32 KiB, messages 64 KiB,
thoughts 16 KiB; the workspace sidecar caps tool input and output at 16 KiB
and diffs at 32 KiB before anything leaves the workspace), and nowhere as
one file to download, audit or share.

The run's owner chose (plan, `plan#1/decision#1`):

- **full fidelity**: nothing is cut but where a hard limit forces it, and
  each cut is on record;
- **the log stays as it is**: replay, the live session view and the short
  log keep reading the capped transcript; the history is persistence added
  beside it;
- **JSON Lines only**, as a new snapshot kind `session`, with a viewer of
  its own that a person reads easily.

## What now

- **The artifact.** Every stop of an agent attempt captures
  `<stage>.session.jsonl` (`application/x-ndjson`, kind `session`, the
  stage and the attempt): a `header` line, one line per session entry in
  log order, a `cut` line after each entry something was cut from, an `end`
  line with the outcome and every cut. The format is in
  `internal/engine/sessionhistory.go` (and read by
  `cpui/src/lib/review/sessionHistory.ts`). A stop is any way out of
  `stageAgent` once its `stage_started` is on the log: its end, a park on
  a question or on a holder, a pause, an abort, a shutdown, a budget
  pause, an outcome, a re-entry that fails before its agent runs (its MCP
  servers no longer resolve). A park or a pause captures the attempt so
  far (`over: false`); the latest snapshot of an attempt is the whole of
  it. A stop with nothing new since the attempt's last capture (a
  re-entry that parks again at once), or an attempt that never prompted
  its agent, captures nothing. A question's record holds what it asked
  whole (its form's fields, options, defaults and bounds, its answer
  kind), and the viewer labels its answer's ids by it: a harness's own
  elicitation reaches `ask_human` with no tool call to carry it.
- **Rendered from the log**, from the attempt's `stage_started`
  (`runcore.State.StartedSeq`) to its end: the log is the one complete
  order across restarts, parks and re-entries.
  Raising the log's caps would make replay and the live stream carry
  megabytes; streaming the full payloads would grow the sidecar's
  in-memory buffer and the live view alike. Neither is touched.
- **Uncut texts, where they originate.** A prompt, message or thought the
  log cuts is written whole (redacted) to `<RunsDir>/sessions/<run>/<ref>`
  before its event, which names it (`uncut`, `bytes`); the run's directory
  goes when the run ends (the run loop's terminal defer, and a dormant
  abort). A tool payload the sidecar cuts is written whole to a spool file
  in the workspace (`/apothecary/sidecar-spool/<session>/<call>.json`,
  beside `sidecar.log`, under a per-payload ceiling of 8 MiB), and the
  event carries its original sizes and the spool's path (`cut`); the
  capture reads it back under a bounded timeout. The event names the
  spool only while it holds every cut payload as the call last reported
  it: a later update whose spool write failed leaves the file an earlier
  copy, which would pass for the whole of the later payload. An uncut
  text that cannot be read (no runs directory, a workspace gone, a spool
  over its ceiling, a spool write that failed), and an older sidecar's
  `[N bytes elided]` marker, is a `cut` line with the kept and original
  sizes and the reason.
- **Redaction before encoding.** Every string of the history, nested ones
  (a form, an answer's values) included, is scrubbed before it is
  JSON-encoded, and the encoder does not escape HTML: a secret holding a
  quote, a backslash, a control character or `<` would otherwise be
  escaped past the store's scrub, which runs again over the file. The
  log's events are copied, never scrubbed in place: the log stays as
  recorded.
- **The size cap.** `APOTHECARY_SNAPSHOT_MAX_BYTES` bounds a history as it
  bounds every capture, but the store never cuts a history's tail: the
  longest texts are shortened first (head and tail kept), each with a
  `cut` line, then the earliest entries go, as one `cut` line, until it
  fits. The header and the end are always there; a cap too small for even
  them stores no history and logs a warning.
- **Never the run's failure.** A history that cannot be built or stored is
  a warning in the log; no `snapshot_captured` is appended.
- A same-boot `gap` from the sidecar (its buffer dropped events), silently
  skipped before, is now a notice on the transcript, so the loss is on
  the record.
- **The UI.** The record and the artifacts library list session histories
  (their own filter, the attempt's ref chip); the run's zip puts them
  under `sessions/<stage>-<attempt>/`; the document page renders one with
  `sessionHistory.ts`: a summary, a heading per turn, prompts and thoughts
  folded, tool calls with fenced input and output and `diff` blocks, plans
  as checklists, the rest as callouts, every cut a visible marker. A line
  it cannot read is shown as written.

Out of scope, as before: a harness profile's role preamble (prepended
inside the ACP runner, never recorded as `agent_prompted`), and the ask
pane's sessions (no stage attempt; its sidecar runs with `--spool off`).

## Tests

- `internal/engine/sessionhistory_test.go`: the whole attempt in order;
  the texts the log cuts held whole (and, with no runs directory, as cuts);
  tool payloads from the spool, a missing spool and an older sidecar's
  marker as cuts, and a stale spool never read back; every outcome (output
  contract, timeout, harness error, abort before `run_abandoned`, pause
  then play, park then answer, an empty re-entry, a re-entry that fails on
  a deleted MCP secret, an attempt that never prompted); one history per
  attempt; a take-over; a harness's own elicitation; redaction, a
  JSON-escaped secret included, in answers and metadata too; the size cap,
  entries dropped and a cap below the header and end; a store that
  refuses the history; the uncut store's removal.
- `workspace/shim/acp_test.go` (`TestToolSpool`), `internal/adapters/acpagent`
  (`TestDriveMapsEvents`, `TestBufferGapIsANotice`).
- The `session` kind through `filestore`, `eventtest`, `pgstore`
  (migration `0027_snapshot_session.sql`) and `httpapi`; the viewer in
  `cpui/src/lib/review/sessionHistory.test.ts`.
