# The workshop names its cached folders and sees what they save

Phase 4 of `docs/plans/cross-run-caches-plan.md`. It follows
`2026-12-01-cached-folders-are-restored-before-setup-and-saved-after.md`,
which gave the API `workspace.caches` and nothing to edit it with.

## What now

- **The settings** (*Workspace → Cached folders*, `WorkspaceCachesField`):
  - One row per folder (name, the `:`, path, maximum size), with what the
    engine would refuse said beside the row before a save
    (`cacheFolderIssues`: the name's slug, a name used twice, an empty or
    whole-home path, `..`, a size that does not read). The engine's own
    guards still decide, and its 400 names the row.
  - Presets (pnpm, npm, Yarn, Go, Cargo, pip, uv, Gradle, mise) add their
    rows once, and grey out when the list names them all. Nothing is ever
    added unasked.
  - The help says what a path means in each form, that a run on a fresh
    checkout of the default branch saves, and the quarter of the volume a
    restore leaves free.
- **The Health tab** (*Cached folders*, `FolderCachesCard`):
  - Every folder the settings name, then every one the gateway still keeps
    that they no longer name (`summarizeCaches`), one line per name with its
    architectures folded.
  - Each line shows the archive's size, the folder's unpacked size and file
    count, when it was last saved, from which commit, and by which run (a
    link). It shows how many reads found it (`75% (3 of 4 runs)`) and when
    it was last read.
  - A clear button per cache, and *Clear all*, each confirmed.
- **The API**: `GET /api/projects/{id}/caches` (the gateway's heads, the
  bytes it holds, the misses by name), and `DELETE /api/projects/{id}/caches`
  and `DELETE /api/projects/{id}/caches/{name}`. They follow the build
  cache's routes: an optional provisioner capability
  (`envport.FolderCacheController`), reached through `wsinfo`, 503 when the
  provisioner has none.
- **The gateway counts** each read that found a version (a head's `hits`)
  and each that found none (`misses.json`, by name), and starts a cleared
  cache's count afresh. A `HEAD` counts as neither.

## Deviations from the plan

- **Hits and misses are the gateway's counts, not run events.** Phase 3
  moved "each outcome as a run event" here, for the hit rates. The gateway
  serves every restore, so it counts them without a new event type, a
  change to the provisioner port, or a fold. What it cannot see, a
  restore's time on the sandbox's side, stays in each run's provisioning
  log (`→ cache npm: restored … in 7s`), and the page does not show it.
- An agent can read a cache, so it can inflate the counts. The counts steer
  a person's choice of what to cache and decide nothing.

## Tests

- `workspace/gateway`: `TestCachesCountHitsAndMisses`.
- `internal/workspace/wsinfo`: `TestFolderCaches`. `internal/httpapi`:
  `TestFolderCachesAPI` (no capability, a listing, both clears, an
  outage).
- `cpui`: the domain (`cacheFolders.test.ts`: presets, issues, the save's
  trimming, the summary and the hit rate), the mappers and the client both
  ways, `WorkspaceCachesField` (presets, editing, issues), `FolderCachesCard`
  (listing, a cache no longer named, clearing one and all, a dismissed
  dialog, a failure and its retry, a provisioner with none, a viewer), and
  `ProjectForm`'s round trip carrying `caches`.
