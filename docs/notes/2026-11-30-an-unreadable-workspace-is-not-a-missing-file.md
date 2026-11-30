# An unreadable workspace is not a missing file

## Why

Run 01M8K1FX17WSA5ZXVMQDDWA0JG was abandoned at `mr` with `input_missing:
declared input(s) not readable: artifacts/mr.md`. `redact` had written the
file six seconds earlier (its output snapshot was captured), nothing between
the two stages touches it, and a retry of `mr` found it. Users had hit the
same thing several times.

Two faults combined:

- the engine's port checks (`checkFiles`, `missingPaths`) counted any
  `ReadFile`/`ListFiles` error as "not there", when only `fs.ErrNotExist` (and
  a symlink escaping the checkout) says anything about the file;
- the adapter retried an exec that failed to *run* (`runWith`, three tries),
  but not a read that ran and came back with nothing usable: kubectl exiting
  without the command's exit code, or a stream cut mid-file that does not
  decode.

So one blip on a kubectl exec became an `input_missing` failure, which took
`on_fail` and, with none, abandoned the run. On the output side it was worse:
an agent's output that could not be read failed the output contract, took
`on_fail` back to the agent, and the retry cleared the file the agent had
written before running it again.

## What now

- `envport.ErrOutsideCheckout` names the escape answer; `ReadFile` and
  `ListFiles` document that only it and `fs.ErrNotExist` are answers about
  the file.
- The adapter retries such reads (`retryRead`: three tries, 1s then 3s
  apart). Reads change nothing, so this is safe. An exec that never ran is
  left to `runWith`, so the two retries do not multiply.
- The engine tells absent from unreadable (`absent`). An unreadable input or
  output fails the stage with `infra` and fails the run: no edge is taken, and
  a retry resumes at that stage. `create_mr`, `ticket_comment` and
  `ticket_set_field`, which read their body directly, do the same. Recovery of
  an open `infra` stage failure also fails the run, where it used to take
  `on_fail`.

## Tests

`internal/adapters/workspace`: `TestReadsRetryWhenTheWorkspaceDoesNotAnswer`.
`internal/engine`: `TestUnreadableInputFailsTheRunNotTheStage`,
`TestUnreadableOutputFailsTheRunWithoutRetryingTheAgent`,
`TestRecoveryFailsTheRunOnAnOpenInfraFailure`. The fake provisioner's
`ReadErr` hook stands in for the workspace that does not answer.
