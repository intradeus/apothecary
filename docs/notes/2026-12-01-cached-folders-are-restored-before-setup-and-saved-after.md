# Cached folders are restored before setup and saved after

Phase 3 of `docs/plans/cross-run-caches-plan.md`. It builds on
`2026-12-01-only-a-clean-run-writes-the-build-cache.md`: the same clean run
and write window now cover the folder caches.

## Why

On the live instance, package installs cost 20 to 30 s of every run's setup
(crazybet: `pnpm install` downloads 3,400 packages each time). The owner
wants a workshop to name folders to keep across runs, as a named Docker
volume names one: `pnpm-store:~/.local/share/pnpm/store`. There is one
cache per workshop, read by every run and written only by a clean one.

## What now

- **The rows**: `workspace.caches` on the project, as
  `[{name, path, max_size}]` (`confstore.CacheConfig`, in the JSON column,
  no migration).
  - `internal/workspace/cachefolder`, a leaf, reads them.
  - Three path forms: `~/…`, `/…`, and relative, meaning inside the
    checkout.
  - The guards refuse `/`, `~` and `/tmp` themselves; `/proc`, `/sys`,
    `/dev`, `/run`, `/var/lib/docker`, `/workspaces`, anything under
    `/apothecary` or `/opt/apothecary`, and any top-level folder; `~/repo`
    and `~/repos`; every harness's home (`~/.claude`, `~/.codex`, `~/.omp`,
    `~/.agents`, opencode's), never only its auth files; `~/.ssh`,
    `~/.gnupg`, `~/.netrc`, `~/.git-credentials`, `~/.docker`; `.git`; and
    `..`. A path that holds a refused one is refused too (`~/.config`).
  - An absolute path in a usual home (`/root/…`, `/home/<user>/…`) meets
    the same home guards as `~/…`, and a whole home is refused:
    `/home/node/.ssh` is `~/.ssh` under another spelling. The remote user's
    own home is known only in the sandbox, where `rootInit` checks each
    absolute path against it again (`cache_home_clash`) and leaves out one
    that clashes, wherever that home is.
  - Names are slugs and unique; paths of one kind do not overlap; sizes read
    as `4GiB` or `500MB`, 4GiB when none is given.
  - Checked when the workshop is saved, and again in the sandbox.
- **The gateway's store** (`workspace/gateway/caches.go`), on a claim of its
  own (`apo-gw-<project>-caches`, 20Gi like the gateway's), served to runs on
  `:5003`.
  - `GET /caches/{name}?arch=` reads a cache. `PUT …&base=<version|none>`
    writes one, with an open write window, checked again at the commit.
  - Every upload is a new version: streamed to a temporary file, hashed,
    synced, renamed to `blobs/<sha256>`. The head (`heads/<name>@<arch>.json`)
    then moves by compare-and-swap on `base`.
  - An upload that would leave less than a tenth of the volume free is
    refused. The free space is read again every 8 MiB the upload writes,
    not once before it: a workshop's caches are saved at once, and each
    upload's reading shows the others' bytes, so together they stop at the
    floor. A cache unread for 14 days, a blob no head names, and an upload
    an hour stale are swept.
  - A head whose archive is gone is dropped at the read that finds it so:
    that read is a real miss, and the next save, from none, starts the
    cache again.
  - The control API lists the heads (`GET /caches`) and deletes them
    (`DELETE /caches[/{name}]`).
- **The sandbox's side**: `apothecary-shim cache restore|save`
  (`workspace/shim/cache.go`), run by the provisioner in the sandbox
  container.
  - Restore streams the archive and unpacks it through an `os.Root` of its
    folder. An absolute or `..` name, a link pointing out, a hard link out,
    a device, a FIFO or a setuid or setgid bit refuses the whole archive,
    and the folder is removed. The exit (10) names the refused version, and
    a clean run's save replaces it (`base` = that version), so a broken
    cache heals.
  - Modes and times are kept. Folders get theirs last, so a Go module
    cache's read-only folders fill first.
  - Save walks without following a link, opens each file `O_NOFOLLOW`, and
    refuses a folder over its maximum before uploading (exit 4). A link out
    of the folder (absolute, or climbing out) is left out of the archive:
    a restore would refuse it.
- **The provisioner** (`internal/adapters/workspace/caches.go`).
  - On a run's first provision (a fresh checkout), after the clean check and
    before `up`, each folder is restored at once: one outside the checkout
    into `caches/<name>` on the run's volume, one inside it right there,
    only if git ignores it. A miss outside the checkout still gets an empty
    folder, for setup to fill.
  - The volume's `caches/` is mounted at `/apothecary/caches` (devcontainer)
    or linked there (custom, `keptLink`, beside `run` and `repos`).
  - `rootInit` makes each outside path a link onto its folder (both
    definitions). It moves in what the image held there without overwriting
    what was restored, makes missing parents as the user's, leaves a file
    alone and says so, and hands the folders to the user, walking one only
    when it is not already theirs.
  - After setup, a clean run saves each folder from the version it restored,
    or from none after a miss. It skips one restored from this very commit's
    save from the same setup: the same commit and the same setup key
    (`cacheSetupKey`: the definition, the custom one's scripts, the
    sandbox's image, the cache's row). A workshop that changes any of them
    has its next clean run save again. One over its maximum is reset (deleted on the gateway), so the next
    clean run starts it afresh.
  - Every outcome is a line in the provisioning log
    (`→ cache npm: restored 410.0 MiB (1.6 GiB unpacked, 20412 files) in 7s`,
    `a miss (none saved yet)`, `saved …`,
    `not saved (saved from this commit and setup already)`). None fails the
    provision.
  - A wake, a retry or a rebuild keeps the folders on the volume and restores
    nothing. A run provisioned before this change has no folders, and its
    paths are left as they are.
- **The write window** opens for a clean run that is a devcontainer or has
  cached folders (a custom workspace's caches). Its log line now names the
  caches, not only the build cache.

## Deviations from the plan

- **tar+gzip, not zstd.** The shim is the standard library plus two pinned
  dependencies. The run volume's disk (gp3, about 125 MB/s) bounds a
  restore, not the codec.
- **The gateway does not read the archives.** It stays standard library
  with no decompressor. The extractor is where an entry is refused, which it
  must be anyway.
- **The extractor runs as root, confined by `os.Root`**, rather than as an
  unprivileged uid: `os.Root` resolves every name, link and hard link
  beneath the folder. `rootInit` then hands the files to the user.
- **The earlier commit wins.** Of two clean runs saving from the same
  version, the second's compare-and-swap fails (`not saved (another run
  saved it meanwhile)`). The plan had the later one win. This way is simpler,
  and both are correct.
- **"Saved from this commit and setup already"** is read from the version
  the run restored (the `X-Cache-Commit` and `X-Cache-Key` it carries), not
  from a separate lookup. The plan named the commit alone; the setup key
  was added after a review found that a changed path or maximum, or a
  changed custom definition, was otherwise never saved again.
- **Moved to Phase 4**: each outcome as a run event (the settings page's
  hit rates need it); the presets, which are the settings page's.
- **Recorded as a limit, not fixed**: a custom workspace's checkout path
  names its run (`/var/lib/apothecary/runs/<run>/<run>`), so caches that
  record absolute paths (a Rust `target/`, Go's build cache) miss there.
  Package stores do not. `docs/operations.md` says so.
- **Not measured**: whether a pnpm store under `~` falls back to copying in
  a devcontainer. That needs a live run.

## Tests

- `internal/workspace/cachefolder`: every form and refusal (absolute paths
  in a home included, `TestHomeClash`), names, overlaps, sizes.
- `internal/project/confstore`: `TestValidateCaches`; the contract fixture
  round-trips `caches`. `integrations`: the resolver hands them on.
- `workspace/gateway`: save then read; a stale base; the window checked
  again at the commit; a full volume, and the free space read as an upload
  goes (`TestFloorWriterReadsTheFreeSpaceAsItGoes`); a head whose archive
  is gone dropped (`TestCachesDropAHeadWhoseArchiveIsGone`); list and delete through the control
  API, a blob two heads share kept; the sweep; malformed requests.
- `internal/adapters/egressgw`: the claim, the mount and the flags; the
  manager's list and clear.
- `workspace/shim`: a round trip keeping modes, times, links and read-only
  folders, links out of the folder left out; a dozen hostile archives, each
  refused as broken, naming its version, with nothing left behind;
  a miss, no room, a folder already full; every save outcome.
- `internal/adapters/workspace`: a clean run restores before `up` (the
  mount, the folders, `rootInit`'s links) and saves after setup from the
  right base; a broken version is replaced; the same commit with another
  setup key saves again (`TestCacheSetupKey`). A run that is not clean
  saves nothing; a kept run restores
  nothing. Every restore and save outcome as the log says it. The link
  script runs under a real shell: the image's files moved in, parents made,
  a link elsewhere replaced, a file left alone, nothing linked without its
  folder, a second run changing nothing; an absolute path in or holding the
  home left out (`TestCacheHomeClash`).
- Live (`TestLiveSandboxLifecycle`, both definitions): setup writes
  `~/.live-cache/f`. The first run misses and saves it. The second run of
  the project restores it, reads it through the link, and does not save it
  again. Not run here; CI runs it.
