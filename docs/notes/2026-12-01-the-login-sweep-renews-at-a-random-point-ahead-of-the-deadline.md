# The login sweep renews at a random point ahead of the deadline

## Why

The plan (`docs/plans/model-providers-plan.md`, "Tick") has the keeper
refresh a login once it is within 30 minutes of expiry, and a ChatGPT login
with no expiry once it is 5 days old, on a one-minute ticker. That puts every
refresh at a fixed offset from the sign-in and in step with the engine's
clock: every login of a provider is renewed the same way, at the same moment
of its life, every time. That is a machine's signature on these vendors' CLI
endpoints, and it bunches refreshes together.

A fixed window does not fit either: tokens live from an hour (Google) to
eight hours (Anthropic) to days. Thirty minutes is ample slack on an
eight-hour token and almost none on an eight-day one, where a provider
outage at the wrong moment would let it lapse.

## What now

- `Keeper.Fresh` is unchanged: what a harness renders into a workspace still
  holds a token with more than `Margin` (30 min) left, or a ChatGPT login
  under `StaleAfter` (5 days) old. That is the guarantee; the jitter never
  weakens it.
- The sweep renews **early**, at a point of each token's own, while between
  `LeftMin` and `LeftMax` (20% and 45%) of its lifetime is left: an 8-day
  token with 1.6–3.6 days to go, an 8-hour one with 1.6–3.6 hours. The
  lifetime is the credential's `last_refresh` to its expiry. Never later
  than the margin, so a one-hour Google token is still renewed at 30 minutes
  left. With no `last_refresh` the lifetime is unknown and the sweep keeps
  to the margin.
- An age-based ChatGPT login (no expiry) is renewed up to `StaleSpread`
  (1 day) ahead of `StaleAfter`, so at 4–5 days, well inside codex's 8.
- The point is a hash of the credential id and the instant naming its current
  token (its expiry, or its last refresh) under a seed drawn at boot
  (`hash/maphash`): stable across the minute-by-minute sweeps, so it is not
  re-rolled each tick (which would pull every renewal to the window's early
  edge), new for each new token, and different after a restart.
- `Run` waits between half and one and a half of its interval between
  sweeps, instead of ticking on a fixed one-minute beat.

The window is a share of the lifetime left, not of it used: renewing at
20–45% used would refresh several times as often as the vendor CLIs do,
which renew near expiry.

## Tests

`internal/account/logins/keeper_more_test.go`:
`TestSweepRenewsAheadOfTheDeadline` (sweep vs Fresh on each side of a
token's point for 8-day, 8-hour and 1-hour tokens, the window's edges, an
unknown lifetime, ChatGPT, an empty window), `TestRollIsStablePerToken`,
`TestWanderStaysAroundTheInterval`.
