# A read cut short is not the file

## Why

Run 01M8T6XB9NT6AK4KHD1R5WKZPN failed at `build` with `the workspace could
not be read (artifacts/plan.html): read /apothecary/run/artifacts/plan.html:
decode: illegal base64 data at input byte 198096`. The plan was there and
whole: the planner had written a large HTML file, and the engine could not
read it back.

The engine reads a workspace file as `base64 < file` on the stdout of
`kubectl exec … devcontainer exec … bash -s`. The devcontainer CLI ends
`exec` with `process.exit()` the moment the remote command exits. Node writes
to a pipe asynchronously, and what it has not handed to the pipe at exit is
dropped. So whenever the CLI's stdout is taken slower than the command
writes it, the end of the output is lost.

Measured with the pinned CLI (0.86.0), its stdout read a page at a time:

| | file | base64 on stdout | delivered |
|---|---|---|---|
| `docker exec` alone | 400 kB | 540 354 | 540 354 |
| `devcontainer exec`, on this host | 400 kB | 540 354 | 494 530 to 538 128, another length each try |
| `devcontainer exec`, in a sandbox pod | 3 MB | 4 052 632 | 4 001 792, 4 038 656, 4 034 560 |

How slow the reader is depends on the node, not on the engine: through
`kubectl exec` on a k3d cluster on one machine the same CLI delivered all of
it, twenty-two tries of twenty-two, ten of them with the engine's side
throttled — the node takes the pipe as fast as the command fills it, and
buffers. On the cluster of the run above it did not.

Two things were wrong, and the second is the worse one:

- the end of a long output was lost: a file read, and equally the last lines
  of a command's log;
- a cut was only noticed when it fell inside a base64 quantum. One on a
  quantum (one in four, with 76-column lines) decoded, and the head of the
  file was returned as the file, to a prompt, a snapshot or a schema check.
  A cut listing was a shorter listing.

That run had both. The read at `build` stopped after 200 704 bytes of stdout
(49 pages), inside a quantum: the error above. The read six minutes earlier,
for the plan gate's snapshot, stopped after 208 896 bytes (51 pages), on a
quantum: the snapshot is 154 638 bytes, ends in the middle of a script
(`…if(e.isIntersec`), and is the plan the gate showed and had approved.

The read's three tries (`2026-11-30-an-unreadable-workspace-is-not-a-missing-file.md`)
did not help: this cut is not a blip, and each try lost its end again.

## What now

- **The sandbox image's `devcontainer` is a wrapper** (`deploy/images/sandbox/devcontainer`)
  that loads `blocking-stdio.js` before the CLI: stdout and stderr are set
  blocking (`_handle.setBlocking(true)`), so a write returns once the pipe
  has taken it and `process.exit()` has nothing left to drop. The same
  slow readers with it: every byte, on this host (six of six) and in a
  sandbox pod (three of three); exit codes and stderr unchanged; 4 MB in on
  stdin and out on stdout at once, whole.
- **A read's answer ends with a mark** (`readEnd`, `:end` on a line of its
  own, printed after the file's base64 or the listing). `ReadFile` and
  `ListFiles` refuse an answer without it: `read <path>: the workspace's
  answer was cut short after N bytes`. It is retried like any read the
  workspace did not answer, then fails the stage as `infra`. A cut is never
  the file again, whatever the CLI or the transport does.

Options not taken:

- reading the file with `docker exec` instead of the CLI: it needs the
  remote user and its home (`$HOME/repo`) outside the CLI, which only the
  CLI resolves today, and it would leave command logs losing their end;
- patching the CLI's bundle, or waiting on `process.exit`: the preload is
  five lines and touches nothing of the CLI's;
- reading in chunks smaller than a pipe: several execs a file, and it rests
  on the pipe's size.

`setBlocking` is not a documented Node API. It is what the `set-blocking`
package (yargs) calls for this same loss, and the live test's slow reader
fails the day a Node release takes it away.

Not verified: the cluster of the run above with the new image. The cut was
reproduced with a slow reader, never through that cluster's kubectl. If a
read is still cut there, it now says so (the mark), and the cause is
elsewhere on the way.

A sandbox pod started from an older image keeps its CLI for as long as it
lives: a large read there now fails with the cut-short error instead of the
base64 one, or instead of passing a cut file on.

`execFS.ReadFile` (the engine's reads in the sandbox container itself)
never went through the CLI, but kubectl's stream can be cut as well, and a
cut on a quantum decoded there too: it carries the same mark.

Not marked: what the engine reads from a command's output (`git status`, the
diffs' file lists). A cut there is still a shorter answer with exit 0. With
the wrapper the CLI no longer makes one; a sandbox pod from an older image
still can.

## Tests

`internal/adapters/workspace`: `TestReadsRetryWhenTheWorkspaceDoesNotAnswer`
(a cut on a quantum, which decodes, is tried again; a cut listing too),
`TestFileOpsFailures` (`read cut`, `list cut`), `TestExecFS` (a cut read in
the sandbox). Live:
`TestLiveSandboxLifecycle` (`liveLongOutput`) writes a 3 MiB file, reads it
back through the adapter, then through the definition's exec into a reader
in the pod that takes a page at a time. The CLI's own entry point fails
that reader every time; over the k3d cluster's kubectl alone it would pass.
