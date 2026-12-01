# Only a clean run writes the build cache

Phase 1 of `docs/plans/cross-run-caches-plan.md`. It follows
`2026-08-29-the-devcontainer-build-cache.md`, whose cache any run could
write.

## Why

The build cache on the gateway's `:5001` was a plain `registry serve`, and
the gateway's input chain accepts every packet from the tunnel. Any process
in any run, its agent included, could push the project's `:image` and
`:cache` refs at any time, and the next run's build imported them: BuildKit
trusts a cache record by its key, never by what its layer holds. Runs on
external contributors' merge requests build the contributor's Dockerfile.
Every published cache-poisoning incident had this shape, a less-trusted
writer and a more trusted reader. The owner waived a proof (2026-12-01): the
code was enough.

Phase 2 makes the cache hit (today it never does). Closing the hole comes
first, because a cache that hits is worth poisoning.

## What now

- **A clean run** (`Adapter.cleanCheckout`) is one whose provision cloned its
  checkout itself (`ensureCheckout` reports `fresh`) and whose tree equals
  the default branch's: `git rev-parse HEAD^{tree}
  refs/remotes/origin/<default>^{tree}` in the sandbox, right after the clone
  and the branch step, before anything of the repository runs.
  - The default branch comes from the workshop's repository settings
    (`EnvSpec.DefaultBranch`). Empty means no run is clean: envcheck's
    probe, an older caller.
  - **Deviation from the plan**: the plan judged the tree alone. A wake, a
    retry or a rebuild keeps the run's checkout and pod, where the agent may
    have left something running (a container on the sandbox's docker, a
    background process) that shares the pod's tunnel address. So only the
    run's first provision is clean, and a rebuild never is. The plan now
    says so.
- **The write window**: `PUT` and `DELETE /runs/{run}/write {until}` on the
  gateway's control API, kept in `Routes.Write` beside the egress window
  (`Open`), dropped with the run, expired by its deadline (`expireOpen`).
  - The adapter opens it for a clean devcontainer run (`openCacheWrite`),
    until the provision timeout, and closes it when provisioning ends, after
    `Finish`'s push and before the workspace is handed to bootstrap and the
    agent.
  - A close that still fails after three tries fails the provision
    (`closeCacheWrite`): left open, the window would let the agent push
    until its deadline. The retry keeps the checkout, so it is not clean
    and opens no window.
  - A custom workspace builds no image and opens no window yet. Phase 3's
    folder caches will use the same window.
- **The front door** (`workspace/gateway/buildcache.go`).
  - The registry child moved to loopback (`127.0.0.1:5011`); the gateway
    itself serves `:5001` and forwards to it.
  - `GET` and `HEAD` pass for anyone who reaches it. Any other method passes
    only for a run whose source address (`attributeIP`, bound to its
    WireGuard key) holds an open window. Everything else gets 403, in the
    registry API's error shape (`DENIED`), so docker and buildkit print the
    reason.
  - Every request is judged on arrival, and a manifest, the one write that
    makes a push visible, again at its commit: the front door reads it
    whole (4 MiB at most) and forwards it only if the window is still open
    then. A window that closes mid-push refuses the manifest even when its
    upload began inside it.
  - The forward keeps the client's `Host`, so an upload's `Location` points
    back at the front door.
- **The build follows**: a run that may not write builds with `--cache-from`
  only, no `--cache-to`, and `Finish` skips `pushBuildCache`. The
  provisioning log says which, and why:
  - `→ build cache: this run may save it while it provisions (a fresh checkout of the default branch)`
  - `→ build cache: this run reads it and saves nothing (its checkout was kept from an earlier provision)`
- `docs/operations.md` (*Image cache*) says who writes.

## Tests

- `workspace/gateway`:
  - `TestBuildCacheFront*`: every run reads; writes refused with no window,
    a closed window, from another run or an unknown source; the window's
    run writes; a manifest whose window closes as it arrives is refused
    (`TestBuildCacheFrontJudgesAManifestAtItsCommit`); `Location` stays on
    the front door; a down registry is a 502.
  - `TestControlOpensAndClosesARunsWriteWindow`, `TestWriteWindowsExpire`.
  - The registry's config listens on loopback.
- `internal/adapters/egressgw`: `TestOpenAndCloseRunWrite`; the wire shape
  carries `open` and `write`.
- `internal/adapters/workspace`:
  - `TestCleanCheckout`: each reason, and no tree comparison once a run is
    ruled out.
  - `TestProvisionThroughTheGateway` (a clean run: the window is open
    during the build, then closed; `--cache-to` and the push).
  - `TestARunThatIsNotCleanOnlyReadsTheBuildCache`,
    `TestACleanRunWithoutItsWindowSavesNothing`,
    `TestAWriteWindowThatWillNotCloseFailsTheProvision`.
  - `ensureCheckout`'s `fresh`.
- Live (`liveBuildCacheWrites`, in `TestLiveSandboxLifecycle` with the
  gateway): the live repository's branch is `main` and the spec names it, so
  the run is clean. A devcontainer run's log says it saved the cache, and no
  push failed. After provisioning, from the sandbox, a read of `:5001`
  answers 200 and a push 403. Not run on this branch's host (no cluster);
  CI runs it.
