# The build cache hits, and is capped

Phase 2 of `docs/plans/cross-run-caches-plan.md`. It follows
`2026-12-01-only-a-clean-run-writes-the-build-cache.md`.

## Why

On the live instance (2026-12-01) the build cache never hit. Every
apothecary run rebuilt its devcontainer in 190 to 350 s, about two thirds
of the five minutes before its agent started.

- After its build, the devcontainer CLI builds one more image over the built
  one (`vsc-…-uid`, from `updateUID.Dockerfile`), to give the remote user
  the calling user's UID, and runs the container from it. The caller in the
  sandbox is root, so the step changes nothing ("User with UID exists
  (root=0)").
- `pushBuildCache` pushes the container's image, so the cache it saved
  described that two-step build, never the real one. Import worked, and no
  step was ever `CACHED`.
- The `:cache` ref never existed: for a compose devcontainer
  `devcontainer up` accepts `--cache-to` and exports nothing (the CLI's
  `build` command is the one that refuses it, "--cache-to not supported").
  This corrects `2026-08-29-the-devcontainer-build-cache.md`, which says the
  CLI refuses it outright: `up` has passed it to every compose build since,
  and none failed.
- Each run pushed new copies of most layers and nothing deleted any:
  apothecary's store held 61.5 GB, crazybet's 4.9 GB.

## What now

- **No UID image.** `devcontainer up --update-remote-user-uid-default off`,
  so the container runs the image the build made, which carries the inline
  cache. A spec's own `updateRemoteUserUID` still wins. Its container then
  runs the UID image, and `pushBuildCache` saves nothing, saying why
  (`uidImage`), rather than push a cache that never matches.
- **The log says what hit**: `→ build cache: 14 build steps reused`, or `no
  build step reused`. `cachedSteps` counts BuildKit's `#<n> CACHED` marks as
  the output streams past (numbered per build, so each of a compose
  project's builds counts).
- **A cap, not garbage collection** (*deviation*: the plan said `registry
  garbage-collect --delete-untagged`). Past its share of the gateway's
  volume, the gateway empties the build cache (`capBuildCache`, at start and
  every ten minutes; `--buildcache-max-percent`, 50 by default) and its
  registry restarts. The next clean run fills it again.
  - The registry the gateway ships is distribution 2.8.3, and its
    `--delete-untagged` deletes the children of a tagged image index. Every
    push from the sandbox's daemon is an index (a manifest and its
    attestation). Measured in a `docker:29-dind` with that exact image: two
    pushes to one tag, 10 MB; after the collection, 1 MB, and pulling the
    tag fails (`could not fetch content descriptor … not found`). The
    collection would destroy the image the next build reads from.
  - The cap is the gateway's own flag rather than a provisioner setting:
    the gateway reads its volume's size itself.
- `DELETE /buildcache` (the workshop's *Health*) still also clears the
  extension gallery. The cap empties only the build cache
  (`wipeBuildCache`).

Measured in a `docker:29-dind` with devcontainer CLI 0.86.0 (the sandbox's)
and the docker-outside-of-docker feature, emptying the daemon between two
builds:

| Devcontainer | UID step | Second build |
|---|---|---|
| compose, multi-stage | on (before) | 0 steps reused |
| compose, multi-stage | off | 10 steps reused |
| single container, Dockerfile | off | 10 steps reused; `--cache-to` exports |

## Rollout

An existing store keeps its old `:image`, a UID image that never hits. The
first clean run after the upgrade replaces it. A store over the cap is
emptied when the gateway starts. A smaller one keeps its dead layers until
the workshop's *Health* clears it.

## Tests

- `internal/adapters/workspace`:
  - `TestProvisionThroughTheGateway`: the UID flag, and the log's count of
    reused steps.
  - `TestCachedStepsCountsWhatTheCacheSaved`, with a mark split across
    writes.
  - `TestUIDImage`.
  - `TestPushBuildCacheIsBestEffort`: a UID image is not pushed.
- `workspace/gateway`:
  - `TestCapBuildCache`: emptied past the cap and the registry restarted;
    kept under it, with no cap, or with no known volume; a failed wipe is
    reported.
  - `TestVolumeBytes`.
- Live (`liveBuildCacheWrites`): a devcontainer's log says what it reused,
  and its container never runs a UID image. The live fixture is an image
  with no Dockerfile, so it shows no hit. Not run here; CI runs it.
