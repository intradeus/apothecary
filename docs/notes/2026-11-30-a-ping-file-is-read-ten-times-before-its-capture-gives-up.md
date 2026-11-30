# A ping file is read ten times before its capture gives up

Follows 2026-11-30-an-unreadable-workspace-is-not-a-missing-file.

## Why

The gate of run 01M8PP1ZZ5MH43G5SZT7ST6WKT (ping
01M8PRK10AT8BNARXFTX4TNRSX) showed "artifacts/plan.html was not captured
when the ping was raised". The run's log shows the same workspace failing to
read that file five times in an hour, each time briefly. The plan stage's
output was captured, then reported unreadable two seconds later, twice. A
later stage's input was reported missing. And at 17:38:36 the gate's capture
of the file failed.

The earlier note's fix (the adapter tries a read three times, and the engine
tells "unreadable" from "missing") covers the stages. It only partly covers
the capture. `publishPingFiles` runs once, when the ping is raised. A read
that still failed was logged and dropped, and the ping showed "not captured"
for good. A gate's document is the one a person approves, and with no
capture they approve it unseen.

## What now

`publishPingFiles` reads each file up to `pingFileTries` (10) times,
`Config.PingFileRetry` (1s) apart, before it gives up (`readPingFile`). It
retries every failure but a symlink escape, which gives the same answer each
time. "Not there" is retried too: a gate's file was just checked as written
by the stage before it, and on the released engine a workspace that answered
badly said a file was missing when it was there. Each read is also retried by
the adapter when the workspace does not answer at all.

The retries happen at the moment of capture, never later from the gate page.
A ping file may be captured where no gate page will ever ask for it (an
agent's question), and a capture taken later is no longer the moment the
ping was raised. The cost is a delay in the ping's notification, up to about
ten seconds plus the reads, and only when reads fail. The ping itself is
recorded first, so the run is never blocked on it.

## Tests

`internal/engine`: `TestPingFileCaptureTriesAgain`. A gate's file that fails
nine reads is captured on the tenth. One that never reads is given up on
after exactly ten, and the gate still opens.
