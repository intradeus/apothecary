# Plan: caches across runs

Status: designed 2026-11-29, revised 2026-12-01 after a spike on the live
instance. Phases 1 to 5 built 2026-12-01, each with its note in
`docs/notes/`; released when the owner cuts the next version. Read `AGENTS.md` first; every rule there applies
(conventional commits, no model ids, `task fmt`, `task check`, a note in
`docs/notes/` with each decision or deviation).

Two marks are used below:

- **verify**: not confirmed when this plan was written. Settle it in the
  phase that names it, and record what you found in that phase's note.
- **plan's choice**: a decision this plan made that the owner has not. The
  owner may overrule it.

Each phase is one pull request, in this order, and leaves the tree green and
the product working. The owner releases once the last phase is in.

## Why

A run's sandbox starts empty: its volume (the checkout, the inner
`/var/lib/docker`) dies with the run. Every run builds its devcontainer again
and downloads every package its setup installs. The project's gateway already
keeps three caches: the Docker Hub mirror (`:5000`), the devcontainer build
cache (`:5001`) and the VS Code extension gallery (`:5002`). This plan makes
the build cache work, and adds a fourth: folders the user names, saved after
setup and restored before it.

## What the live spike measured (2026-12-01)

Provisioning logs of about 40 runs on the live instance (v5.6.0, EKS), read
from each log's `[+mm:ss]` lines, plus one workspace-only run on crazybet.
Seconds:

| Step | apothecary (compose devcontainer) | crazybet (custom definition, ~2 GB repository) |
|---|---|---|
| sandbox pod ready | 14 | 14 |
| clone | 3 | 16 (once 119) |
| devcontainer build | **190 to 350** | none |
| setup | 33 (lifecycle hooks) | 4 (root script) + 30 (user script: mise 3.5, `pnpm install` of 3,400 packages, all downloaded, about 25) |
| bootstrap (extra repositories, harness) | 33 | 15 to 30 |
| first agent turn after | about 5 min | about 1.5 min |

What it showed:

- **The build cache never hits.** On every apothecary run, `:cache` is "not
  found" and `:image` imports, but no step is `CACHED`. After its build, the
  devcontainer CLI builds one more image (`vsc-…-uid`, from
  `updateUID.Dockerfile`) to align the remote user's UID, and the container
  runs that image. `pushBuildCache` pushes the container's image
  (`{{.Config.Image}}`, `internal/adapters/workspace/def_devcontainer_run.go`),
  so the cache it saves describes a two-step UID Dockerfile, never the real
  one. Here that step changes nothing ("User with UID exists (root=0)"). The
  `:cache` ref never exists because, for a compose devcontainer,
  `devcontainer up` accepts `--cache-to` and exports nothing (the CLI's
  `build` command refuses it outright). Ruled out, in a throwaway `docker:29-dind`: an image index with
  an attestation manifest still carries inline cache that hits.
- **The build cache only grows.** Each run pushes new copies of most layers,
  and nothing deletes them: apothecary's store held 61.5 GB, crazybet's
  4.9 GB.
- **Package installs cost 20 to 30 s per run.** That is the folder cache's
  gain on these two projects, more where setup also builds.
- **The clone is not worth caching**: 3 s and 16 s.

Earlier, on a laptop: `go build ./...` 37.4 s cold, 7.6 s after editing one
central package. Build caches matter more on Rust, C++ or large JavaScript
repositories.

## The threat, from the research

The research (2026-11-29, `docs/reports/Cross run cache design.md`) looked
at how GitHub Actions, GitLab, CircleCI, Vercel, Buildkite, Codespaces, Nx,
Turborepo, BuildKit, Bazel, Gradle and others cache across runs.

- **Every cache-poisoning incident had a less-trusted writer and a more
  trusted reader**: Ultralytics (December 2024), Angular dev-infra (December
  2025), Cline (2026, the writer a prompt-injected AI agent), TanStack (May
  2026). Checksums, signing and rolling entries stopped none of them. What
  stops it is a cache service that decides who may write from the writer's
  identity.
- **An agent run is a possible hostile writer.** It runs agent output,
  dependencies and repository scripts, and can be prompt-injected through a
  ticket, a merge request, a fetched page or a dependency's README. The agent
  shares the run's network identity: whatever the run may send the gateway,
  the agent may too.
- **The build cache is open to that writer today.** The registry on `:5001`
  is a plain `registry serve` with no authentication
  (`buildCacheRegistryConfig`, `workspace/gateway/registry.go`), and the
  gateway's input chain accepts every packet from the tunnel
  (`workspace/gateway/nft.go`). Any process in any run, the agent included,
  can push the project's `:image` and `:cache` refs at any time, and BuildKit
  trusts imported cache records by their key. Runs on external contributors'
  merge requests exist. The owner waived a proof (2026-12-01): the code is
  enough. Making the cache hit makes the hole worth exploiting, so Phase 1
  closes it before Phase 2 makes it work.
- **Archives served by the gateway** are the shape that works on every
  storage class. EBS cannot clone a volume per run, and two docker daemons
  never share a data directory.

## Decisions

The owner's (2026-11-29 and 2026-12-01):

1. **The user decides what is cached.** In the workshop's workspace
   settings, a list of rows `name:path`, like a named Docker volume, each with
   an optional maximum size. The name keys the cache; the path is where the
   folder appears in the workspace. Apothecary never picks or infers a path,
   and a preset only fills a row in. The same list serves devcontainer and
   custom definitions.
2. **Restore before setup starts, with no workaround around the devcontainer
   lifecycle.** A cached folder is in place and writable when the first hook
   or script runs.
3. **One cache per workshop**, read by all its runs. No cache per branch, per
   ticket or per merge request.
4. **A user change re-owns.** When the remote user changes, a restored folder
   is re-owned, not thrown away (measured: 0.04 s for about 20k files, 0.19 s
   to walk 340k).
5. **A warm-up job only if it pays**, and then folded into the build-cache
   setup the gateway already has.
6. **Branch protection is the user's.** Whether a run's credential can push
   the default branch is the repository owner's call; the docs say to protect
   it.
7. **Runs on external contributors' merge requests exist** and are handled as
   untrusted writers.
8. **A flow switch.** A top-level `cache:` takes a bool, literal or a
   parameter. Built-in flows declare `enable_cache: { type: bool, default:
   true }` and write `cache: $enable_cache`, so a project binds it and a run
   overrides it.
9. **Never a git cache, never package proxies.**
10. **Order**: the build cache works, then folder caches, then the release.

This plan's:

11. **Only a clean run writes.** A run is *clean* when its provision cloned
    the checkout itself (the run's first: a wake, a retry or a rebuild keeps
    a checkout and a pod where the agent may have left something running),
    and, right after the clone and the branch step and before anything of
    the repository has run, the checkout's tree equals the default
    branch's: `git rev-parse HEAD^{tree}` equals `git rev-parse
    origin/<default>^{tree}`, the default branch named by the workshop's
    repository settings. That holds for a fresh ticket run and for an
    `operates_on: nothing` run off the default branch; it fails for a
    merge-request head and for a branch with commits. Its setup runs the
    default branch's own code, which every run's setup runs anyway. A clean
    run writes only during its *write window*: opened by the engine at the
    check, closed when provisioning ends, before the agent's first turn; a
    window that will not close fails the provision. Every other run reads
    the caches and writes nothing. **plan's choice** (built in Phase 1)
12. **The gateway enforces it.** It attributes each request to a run by its
    WireGuard peer address (WireGuard binds a peer's inner source address to
    its key, so no secret goes into the sandbox), and the engine registers
    each run's write window over the control API, as it does the
    provisioning egress window (`PUT /runs/{run}/open`). The gateway checks
    the window when an upload starts and again when it commits. Nothing
    inside the sandbox enforces anything. **plan's choice**
13. **The save before outcomes is dropped.** With one cache per workshop
    (decision 3), it could only write the shared cache, after the agent ran.
    The one save point is right after setup, in a clean run. This revises the
    2026-11-29 decision on save points. **plan's choice**
14. **Immutable versions.** Each save writes a new version; a small head
    record per (workshop, cache name, architecture) moves to it by
    compare-and-swap. Readers resolve the head, then open its archive, and
    never see a torn one. Of two concurrent saves from the same version the
    earlier commit wins; the later one's compare-and-swap fails, which costs
    speed, never correctness (built in Phase 3; the plan had the later one
    win). **plan's choice**
15. **A clean run saves only when it is worth it**: when the cache has no
    version yet, when its head was saved from another default-branch commit,
    or after a reset. Most clean runs then restore and save nothing, and wait
    on no upload. Built as: the version a run restored carries the commit it
    was saved from and a setup key (the definition, the custom one's
    scripts, the sandbox's image, the cache's row), and a run on that same
    commit and key saves nothing. A changed row or definition saves again.
    **plan's choice**
16. **Where a folder lives.** Each cache is restored into `caches/<name>` on
    the run's volume, beside `rundir/` and `repos/`. It is mounted at
    `/apothecary/caches` in a devcontainer and linked there in a custom
    workspace, as the run directory is. Its path then becomes a link onto
    `/apothecary/caches/<name>`, made once the remote user is known: in
    `rootInit` for a devcontainer, in `customDef.Up` for a custom workspace.
    Whatever the image already holds at that path is moved into the folder,
    not hidden, as `homeReposScript` does for `$HOME/repos`. A path inside the
    checkout is restored right there, with no link. The folders live on the
    run's volume, so a rebuild or a wake keeps them without another
    download. **plan's choice**
17. **`cache: false` skips the build cache too**: no `--cache-from`, no push,
    no folder restore, no save. **plan's choice**
18. **The folder caches get a gateway volume of their own**, apart from the
    image mirror and the build cache, so one filling up never breaks the
    others. It costs one more EBS attachment per workshop. **plan's choice**

## The `name:path` row

| Path written as | Means | Example |
|---|---|---|
| `~/…` | in the remote user's home, resolved once the user is known | `go-mod:~/go/pkg/mod` |
| `/…` | that absolute path | `cypress:/opt/cypress-cache` |
| no leading `/` or `~` | inside the primary checkout | `pnpm-store:.pnpm-store` |

Stored in `WorkspaceConfig` (the `projects.workspace` JSON column, no
migration) as `caches: [{ "name": "pnpm-store", "path":
"~/.local/share/pnpm/store", "max_size": "4GiB" }]`.

Guards, checked on save (`validateCaches`, a 400 naming the row) and again
in the sandbox:

- **The name**: `[a-z0-9][a-z0-9-]{0,62}`, unique in the workshop.
- **Paths**: unique, and none inside another.
- **Refused paths**: `/`, `~` itself, the checkout itself, `/tmp`, `/proc`,
  `/sys`, `/dev`, anything under `/apothecary` or `/opt/apothecary`,
  `~/repos` and each extra checkout, and `.git` or anything inside it.
- **Credentials and harness homes**: the git credential store, and each
  harness's home (`~/.claude`, `~/.codex`, every `kinds.AuthLocator`'s
  folders), never only its auth files: those homes also hold transcripts,
  which carry ticket text.
- **A relative path** has no `..` component.
- **A path inside the checkout must be ignored by git.** The sandbox checks
  it with `git check-ignore` before restoring. An unignored path is skipped,
  and the provisioning log says why: the agent's next `git add -A` would
  commit it.

Presets the settings offer (each fills a row the user confirms):

| Preset | Row |
|---|---|
| pnpm | `pnpm-store:~/.local/share/pnpm/store` |
| npm | `npm:~/.npm` |
| yarn | `yarn:~/.cache/yarn` |
| Go | `go-mod:~/go/pkg/mod` and `go-build:~/.cache/go-build` |
| Cargo | `cargo-registry:~/.cargo/registry` and `cargo-git:~/.cargo/git` |
| pip | `pip:~/.cache/pip` |
| uv | `uv:~/.cache/uv` |
| Gradle | `gradle:~/.gradle/caches` |
| mise | `mise:~/.local/share/mise` |

What the docs say:

- **Space.** Each run unpacks its own full copy on its own volume. The
  gateway keeps the compressed archive, one current version.
- **pnpm.** pnpm hard-links from its store only when the store and
  `node_modules` share a mount. In a devcontainer a store under `~` does not
  (pnpm copies, still far faster than downloading). A store inside the
  checkout (`store-dir=.pnpm-store` in `.npmrc`, ignored by git) does.
- **Rust `target/`.** It works, but each run unpacks it in full, and cargo
  never deletes old artifacts: give it a max size, and expect it to reset to
  a fresh copy when it passes that size. Cargo rebuilds the repository's own
  crates (a fresh clone gives every file a new timestamp) and reuses the
  dependencies.
- **Output directories** (`dist/`, `.svelte-kit`, `node_modules`): the docs
  warn against them. A store restores them faster and more safely.
- **Secrets and visibility.** Everything a setup writes into a cached folder
  is readable by every run of the workshop, external merge-request runs
  included: as public as the workshop's variables.

## Phase 1: only clean runs write the build cache

Built 2026-12-01: `docs/notes/2026-12-01-only-a-clean-run-writes-the-build-cache.md`
records what was built and where it departs from what follows (a clean run
is also the run's first provision; a custom workspace opens no window yet).
"Refused at commit" was first built as a check on each request's arrival,
which let a manifest that began inside the window land after it closed; the
front door now reads a manifest whole and judges the window again before
forwarding it.

Closes the hole; lays the ground the folder caches reuse. The build cache
still misses after this phase, as it does today.

- **The clean check** (decision 11), in the sandbox pod right after the
  clone and the branch step (`ensureCheckout`, `host_k8s.go`), before `up`.
  The engine records the answer on the provisioning log and passes it down
  in the up options.
- **The write window** (decision 12) on the gateway's control API: `PUT
  /runs/{run}/write {until}` and `DELETE /runs/{run}/write`, held in
  `Routes` beside `Open`. The engine opens it after a clean check and closes
  it before `env_ready`, and on every failure path. The window has an
  `until`, so a crashed engine never leaves one open.
- **An authorizing proxy on `:5001`.** The registry child moves to loopback
  (`127.0.0.1:5011`); the gateway itself listens on `:5001` and forwards.
  `GET` and `HEAD` pass for every peer of the project. `POST`, `PUT`,
  `PATCH` and `DELETE` pass only for a peer whose run holds an open window;
  anything else gets 403. The engine's `DELETE /buildcache` is unchanged.
- **The build's writes follow.** A run that is not clean builds with
  `--cache-from` and without `--cache-to`, and skips `pushBuildCache`.
  Refusals already cost nothing (`ignore-error=true`, best-effort push); this
  only keeps the log quiet.
- **Timing.** Every new step gets a `→` line, so the log's `[+mm:ss]`
  stamps time it.
- **Tests**: the proxy's verdicts per method, peer and window, a window
  closing mid-upload refused at commit, and the window's expiry
  (`workspace/gateway`). The clean check against a temporary repository: a
  fresh branch, a branch with a commit, a fetched merge-request head. In the
  live k8s suite, a run that is not clean has its push refused, and a clean
  run's push passes.

## Phase 2: the build cache hits

Built 2026-12-01: `docs/notes/2026-12-01-the-build-cache-hits-and-is-capped.md`.

- **Push the image that was built, not the UID image**: settled,
  `devcontainer up --update-remote-user-uid-default off`. The sandbox never
  needs the UID change, because its caller is root. Measured in a
  `docker:29-dind` with CLI 0.86.0: the second build of a compose
  devcontainer reuses 0 steps with the UID step, 10 without. A spec that
  sets `updateRemoteUserUID` itself pushes nothing, and the log says why.
- **Image-based devcontainers**: settled, `--cache-to type=registry` exports
  on the sandbox's daemon, and the second build reuses 10 steps.
- **The log says what hit**: `→ build cache: 14 build steps reused`,
  counted from BuildKit's `CACHED` marks.
- **The store stops growing, by a cap rather than garbage collection.** The
  gateway's registry (distribution 2.8.3) `garbage-collect
  --delete-untagged` deletes the children of a tagged image index, which is
  every push from the sandbox's daemon (measured: the tagged image no longer
  pulls). So past its share of the gateway's volume (`--buildcache-max-percent`,
  50 by default, **plan's choice**), the gateway empties the build cache, and
  the next clean run fills it again. A store under the cap keeps its old UID
  image until the first clean run after the upgrade replaces it; the
  workshop's *Health* clears it by hand.
- **Measure** after the release, on the live instance: the build's time
  warm against cold, and the time spent pulling the cached layers from the
  gateway over the tunnel.
- **Tests**: the up arguments, the step count, the UID image refused for a
  push (`internal/adapters/workspace`); the cap (`workspace/gateway`). The
  live suite's fixture builds no Dockerfile, so it checks the log, not a
  hit.

## Phase 3: folder caches, restored and saved

Built 2026-12-01: `docs/notes/2026-12-01-cached-folders-are-restored-before-setup-and-saved-after.md`.
What follows is the plan as written. Where the build departs from it:

- tar+gzip, not zstd: the shim keeps its two pinned dependencies, and the
  disk bounds a restore, not the codec.
- The gateway stores the archives opaque; the extractor alone refuses an
  entry. It runs as root, confined by `os.Root`, not as an unprivileged uid.
- The earlier commit wins a race (decision 14).
- Restore runs on a run's first provision only (a fresh checkout); a wake,
  a retry or a rebuild keeps the folders on the volume. A run provisioned
  before the caches has no folders, and its paths are left as they are.
- The caches' volume is a fixed 20Gi, like the gateway's own: no
  provisioner setting yet.
- "The budgets follow the global, admin-set limits" is not built. Today a
  workshop's total is its caches' volume, and an upload that would leave
  less than a tenth of it free is refused.
- The outcome events and the presets moved to Phase 4.
- The two **verify** items: a custom workspace's run-named checkout path is
  recorded as a limit in `docs/operations.md`, not fixed. Whether a pnpm
  store under `~` falls back to copying in a devcontainer was not measured.
- Found by review, fixed on the branch: an absolute path in a home
  (`/home/node/.ssh`) meets the `~/…` guards, at save and again in the
  sandbox against the remote user's own home; a version the extractor
  refuses is replaced by the next clean save, and a head whose archive is
  gone is dropped; links out of the folder are left out of a save; the
  free-space floor is read as uploads go, so parallel saves stop at it
  together.

- **Settings.** `WorkspaceConfig.Caches` with the guards above, through the
  workshop's existing update route. `task api` if the schema moves.
- **The gateway's store** (decision 18): a second PVC on the gateway
  (`<gateway>-caches`, its size a provisioner setting, 20Gi by default).
  - **For runs**, a port of its own, `:5003`: `GET /caches/{name}` streams the
    head's archive, with its version, unpacked size and file count in
    headers. `PUT /caches/{name}?base=<version>` uploads a new version and
    needs an open write window.
  - **For the engine**, on the control API: `GET /caches` (each cache's head
    and provenance), `DELETE /caches/{name}`, `DELETE /caches`.
- **The commit protocol** (decision 14):
  - stream the upload to a temporary file, counting bytes against the cache's
    max size and the volume's free space, and aborting at either;
  - compute its SHA-256 and validate the archive, refusing it whole if any
    entry has an absolute name, a `..` component, a symlink or hardlink
    target outside its root, a device, FIFO or socket, or a setuid or setgid
    bit;
  - check the write window again, `fsync`, rename it into a content-addressed
    path, and swap the head by compare-and-swap on `base`;
  - a reservation expires, so a crashed writer never strands a head.
- **Provenance** on each version: the writer run, the commit and tree it was
  saved from, the image digest or the custom definition's hash, compressed
  and unpacked size, file count, time.
- **Transfer.** Each folder travels as tar+zstd, unpacked while it
  downloads, all caches in parallel, file times kept (Go trims its build
  cache by mtime).
  - The extractor is Apothecary's own Go code (an `apothecary-shim`
    subcommand; the shim is already seeded in the pod), never system tar. It
    runs in the sandbox container as an unprivileged uid and writes only
    beneath a fresh directory (`openat2` with `RESOLVE_BENEATH`).
  - The archiver runs as the remote user's uid and never follows a symlink.
- **Restore**, after the clean check and before `up` (devcontainer) or
  before the root script (custom), once per run:
  - Skip a cache that would not fit: unpacked, it must leave a quarter of the
    run's volume free (**plan's choice**). Skip a path inside the checkout
    that git does not ignore. Each skip is a miss, and the log says why.
  - Unpack into `caches/<name>`, or into the checkout for a relative path.
  - Devcontainer: `/apothecary/caches` is one more `--mount`, beside the
    shim, the tools, the run directory and the repositories. Custom: linked,
    with `keptLink`.
  - Decision 16's links are made, with the image's content moved in, and
    the folders re-owned with `chown -R -h`, on the same line as the run
    directory's.
  - Any error is a miss; setup runs cold.
- **Save**, in a clean run right after setup, inside its write window, when
  decision 15 says so: every cache in parallel. A failed save logs a line and
  never fails the provision.
- **The log**: `→ cache pnpm-store: restored 410 MB (1.6 GB unpacked) in
  7s`, `→ cache go-build: miss (none saved yet)`, `→ cache pnpm-store: saved
  415 MB in 9s`, or `→ cache pnpm-store: not saved (saved from this commit
  already)`. Each restore's and save's outcome goes on the run's events (a
  field on `env_ready`, or an event of its own: settle it here), for the
  statistics of Phase 4.
- **Limits** (**plan's choice** for the figures):
  - A cache whose unpacked size passes its max is *reset*: the next clean run
    restores nothing for it, sets up cold, and saves a small copy.
  - A cache no run has restored for 14 days is deleted.
  - The gateway volume's size is the workshop's total; a save that would
    pass it is refused.
  - The budgets follow the global, admin-set limits.
- **verify**:
  - A custom workspace's checkout path contains the run's name
    (`/var/lib/apothecary/runs/<run>/<run>`), and a devcontainer's
    (`/workspaces/<repo>`) does not. Caches that record absolute paths (a
    Rust `target/`, very likely Go's build cache) then miss on custom
    workspaces. Give the custom checkout a path that is the same in every
    run (the pod mounting the run's volume at a fixed path is one way), or
    record it as a limit in the docs. pnpm, npm, mise and Go's module folder
    do not care.
  - Whether a pnpm or uv store under `~` falls back to copying, measured on
    a devcontainer.
- **Tests**:
  - The extractor against hostile archives (each refusal above).
  - The gateway's commit protocol: the CAS race, the window closing
    mid-upload, the cap, the reservation's expiry.
  - The guards (`confstore`).
  - The restore and link script under a real shell: the image's content
    merged, a planted link not followed.
  - In the live suite, both definitions: a clean run saves, the next run
    restores, and a run that is not clean has its upload refused.

## Phase 4: cached folders in the workshop's settings

Built 2026-12-01: `docs/notes/2026-12-01-the-workshop-names-its-cached-folders-and-sees-what-they-save.md`.
Where the build departs from what follows:

- No outcome events. Hits and misses are counted by the gateway, which
  serves every restore. A restore's time stays in each run's provisioning
  log, and the page does not show it.
- The table, the presets and the clears are in the workshop's settings and
  its Health tab, as below.
- The docs went to `docs/operations.md` (*Caches*) and the field's own help,
  not a separate settings page.

- **The table** under the workspace section: name, path, max size, presets.
  A test beside the component, role tokens only
  (`docs/frontend-standards.md`).
- **Per cache**: compressed and unpacked size; last saved (commit, run,
  age); over recent runs, the hit rate and restore time, so a user can drop
  a cache that does not pay.
- **Clear**: one button per cache and one for all; the build cache's
  existing clear stays beside them.
- **Docs**: the page that documents the workspace settings gets the section
  "What the docs say" above.

## Phase 5: the flow switch

Built 2026-12-01: `docs/notes/2026-12-01-a-flow-says-whether-its-runs-use-the-caches.md`.
A wake reads the flow too, as a rebuild does: a run woken from sleep with
`cache: false` neither restores, saves nor reads the build cache.

`cache:` (decision 8):

- `docs/flow-language.md`: a row in "where a parameter is read", beside
  `run_if` and `start_held`.
- The parser, and the inspector control in the flow editor with the parameter
  picker (`cpui/src/lib/domain/flowdoc.ts`).
- `enable_cache` in every built-in flow.
- `task flows:check`.

`false` skips both caches (decision 17). `true` restores, and saves only
where the engine grants a window. The switch never adds trust.

## Open questions

- ~~The default max size of a cache the user gives none.~~ Settled in
  Phase 3: 4GiB (`cachefolder.DefaultMaxBytes`).
- The global, admin-set budgets for the caches, and a provisioner setting
  for the caches' volume size (Phase 3 built neither).
- A fixed checkout path for custom workspaces, so caches that record
  absolute paths hit there too.
- Is a release branch ever clean, with a cache of its own? Not in this plan.
- Can the settings warn when the repository's default branch has no
  protection (decision 6)? **verify** per repository host.

## Not in this plan

- A git cache or package proxies (decision 9).
- Caches per branch, ticket or merge request (decision 3).
- A warm-up job, until measurements show clean runs leave the cache cold.
- Sharing a cache across workshops or users, ever.
- A live shared `/var/lib/docker`, or any ReadWriteMany cache mount.
- Later, only if measurements call for it: a gateway action cache
  (`GOCACHEPROG`, Gradle's HTTP cache, Bazel's remote cache, sccache),
  authorized per write; copy-on-write volume forks on clusters whose storage
  class clones cheaply.

## Pointers

`workspace/gateway/registry.go`, `control.go`, `nft.go` (the gateway's
registries, control API, input chain) · `internal/adapters/egressgw/`
(`manager.go`: the build-cache refs; `host_k8s.go`: the gateway's PVC) ·
`internal/adapters/workspace/def_devcontainer.go`,
`def_devcontainer_run.go` (`up`, `pushBuildCache`), `adapter.go`
(`rootInit`, `homeReposScript`, `provisionLogger`), `def_custom.go`
(`keptLink`, `RunUserCommands`), `host_k8s.go` (`ensureCheckout`, the run
directory's folders) · `internal/project/confstore` (`WorkspaceConfig`) ·
`docs/flow-language.md` (*Parameters*) · `docs/reports/Cross run cache
design.md` · `docs/notes/2026-08-29-the-devcontainer-build-cache.md`,
`2026-11-13-no-run-reaches-another-through-the-gateway.md`,
`2026-11-30-run-files-live-outside-the-checkouts.md`
