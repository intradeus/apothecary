# Channel messages link to the gate

A gate mirrored to the owner's Slack, Discord or Matrix channel said what it
asked and nothing more: the owner had to find the run in the UI themselves.
`notifyport.Notification.URL` existed and every adapter already rendered it
as a link (Slack `<url|open in CPUI>`, the Discord embed's title, Matrix's
`<a href>`), and notices already filled it; the engine never did.

## What now

- **One choke point.** `Engine.notify` fills `URL` when its caller left it
  empty, from the new `engine.Config.PublicURL` (`APOTHECARY_PUBLIC_URL`,
  wired in `cmd/apothecaryd/wire.go`, trailing `/` trimmed): every gate,
  question, impasse, manual stage and phase confirmation passes through it,
  so none of them sets a link of its own.
- **Ping first, run otherwise.** A notification with a ping links to
  `/inbox/<pingId>`, which opens a pending document gate in the review
  workbench and any other ping in the inbox, selected; one without (a held
  stage, the MR watch that cannot reach the repository, a failed workspace
  destroy) links to `/runs/<runId>`. The paths are the CPUI's `to.ping` and
  `to.run` (`cpui/src/lib/core/urls.ts`), written once in
  `notificationLink`; the ids are path-escaped.
- **No origin, no link.** Unset, `PublicURL` leaves `URL` empty, as notices
  do: a relative link is not clickable in a chat (Discord shows it as text).
- **The caller's link wins.** A notification that carries its own URL keeps
  it.

## Tests

- `internal/engine/notify_test.go` `TestNotifyLinksToThePingElseTheRun`:
  ping, trailing slash, run only, neither, no origin, the caller's link,
  escaping.
- `TestHappyPathFullV4Flow`: both gates' messages link to their own pings.
- `TestStartHeldOpensInTheOwnersHands`: the held message links to the run.
