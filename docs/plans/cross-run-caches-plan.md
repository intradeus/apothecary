# Plan: caches across runs

Status: designed 2026-11-29 and 2026-11-30, nothing built. Read `AGENTS.md`
first; every rule there applies (conventional commits, no model ids, `task
fmt`, `task check`, a note in `docs/notes/` with each decision or deviation).

Two marks are used below:

- **verify**: not confirmed when this plan was written. Settle it in the
  phase that names it, and record what you found in that phase's note.
- **plan's choice**: a decision this plan made that the owner has not. The
  owner may overrule it.

Each phase is one pull request, in this order. A phase leaves the tree green
and the product working. Phase 0 fixes a hole that exists today, so it ships
whatever is decided about the rest.

## Why

A run's sandbox starts empty. Its volume (the checkout and the inner
`/var/lib/docker`) dies with the run. Three caches outlive it today, all in
the project's gateway: the Docker Hub pull-through mirror (`:5000`), the
BuildKit build cache (`:5001`) and the VS Code extension gallery (`:5002`)
(`docs/notes/2026-07-30-per-project-image-mirror-in-the-gateway-keep-warm-todo-19-b.md`,
`docs/notes/2026-08-29-the-devcontainer-build-cache.md`). Everything the
repository's tooling downloads or compiles after the image is built starts
from nothing: Go modules and the Go build cache, the npm or pnpm store, pip,
cargo, Gradle.

Measured on a laptop (fast link), this repository:

| Step | Cold | Warm | Saved |
|---|---|---|---|
| `npm ci` (cpui) | 4.3 s | 2.8 s | 1.5 s |
| `go mod download` (361 MB, 17.7k files) | 3.8 s | (not measured) | at most 3.8 s, less the restore |
| `go build ./...` | 37.4 s | 7.6 s after editing one central package | about 30 s |

Package downloads save seconds; content-addressed build caches save tens of
seconds here, and minutes on Rust, C++ or large JavaScript repositories.
Restoring an archive is not free, so Phase 0 measures before Phase 1 builds.

## What the research changed

A survey of how GitHub Actions, GitLab, CircleCI, Vercel, Buildkite,
Codespaces, Ona, Coder, Blacksmith, Namespace, Depot, RunsOn, BuildKit, Bazel,
Gradle, Nx, Turborepo, Go, Nix and the package stores cache across runs
(2026-11-29) found the storage questions nearly settled by the deployment and
the trust question open:

- **Every cache-poisoning incident had a less-trusted writer and a more
  trusted reader**: Ultralytics (December 2024), Angular dev-infra (December
  2025), Cline ("Clinejection", 2026, where the writer was a prompt-injected
  AI agent) and TanStack (May 2026). Checksums, signing and rolling entries
  stopped none of them. What stops it is a cache service that decides who may
  write from the writer's identity: GitHub's server-enforced `cache-mode`
  (2026), GitLab's protected-branch cache split, Nx's deprecation of its
  shared-storage cache plugins after CVE-2025-36852.
- **An agent run is a possible hostile writer.** It executes agent output,
  dependencies and repository scripts, and can be prompt-injected through a
  ticket, a merge request, a fetched page or a dependency's README. The agent
  shares the run's network identity, so anything the run may send to the
  gateway, the agent may send too.
- **EBS rules out per-run volume clones for now.** EBS copies one volume from
  a source at a time (five per region), snapshot restores load lazily from
  S3 unless paid for, and cross-namespace PVC sources are alpha. Copy-on-write
  forks (ZFS, TopoLVM thin pools, Ceph RBD) are a later option where the
  storage class has them. Archives served by the gateway are the shape that
  works everywhere.
- **Two docker daemons never share a data directory**, so `/var/lib/docker`
  is never a shared cache, only a private copy.

## What the tree says (checked 2026-11-30)

- The build-cache registry on `:5001` is a plain `registry serve` with no
  authentication (`buildCacheRegistryConfig`, `workspace/gateway/registry.go`).
  Runs reach the gateway's own address for DNS and the image and build caches
  (`docs/notes/2026-11-13-no-run-reaches-another-through-the-gateway.md`).
  Every run's devcontainer build reads and writes the project's single
  `:cache` and `:image` refs (`internal/adapters/egressgw/manager.go`), and a
  merge-request run builds the MR head's devcontainer
  (`docs/notes/2026-11-09-the-checkout-is-on-the-run-s-branch-before-the-devcontainer.md`).
  Runs do happen on external contributors' merge requests (a review flow).
  **verify** (Phase 0): a run, or a hostile MR's Dockerfile, can push a cache
  manifest to those refs that the next run's build imports.
- The engine runs `devcontainer up --skip-post-create --skip-post-attach`
  with `--mount` binds for the shim and the tools bundle, then `rootInit` as
  root (the remote user gets the checkout and the shim directory), then
  `devcontainer run-user-commands`, the spec's lifecycle hooks
  (`internal/adapters/workspace/def_devcontainer.go`,
  `internal/adapters/workspace/devcontainer.go`). The restore fits between the
  clone and `up` with no change to that order.
- A custom definition runs `on_sandbox_start.as_root`, then
  `on_workspace_create.as_user`, in the sandbox itself.
- Each run is a WireGuard peer with its own `/32` on the project's gateway,
  and the engine drives the gateway over a bearer-authenticated control API.
- Every run's sandbox holds credentials: the repository credential on the
  clone's git commands and the harness tokens the keeper pushes
  (`docs/notes/2026-10-29-model-providers-logins-and-the-keeper.md`).
- Flow parameters resolve in three layers (the flow's default, the project's
  binding, the run's override), recorded on `run_created`
  (`docs/flow-language.md`, *Parameters*).

## Decisions

The owner's (2026-11-29):

1. **The user decides what is cached.** A list of absolute paths inside the
   workspace, with an optional size cap each, in the project settings under
   the workspace section. Apothecary never picks or infers a path. The same
   list serves devcontainer and custom definitions: both are a setup.
2. **Restore before setup starts, with no workaround around the devcontainer
   lifecycle.** A restored path is in place and writable when the first hook
   runs.
3. **Save points**: right after setup, and before outcomes when the run's
   main chain ends in the normal course of the flow (not after a take-over,
   an abandon or a failure).
4. **A user change re-owns.** When the image's remote user changes, a
   restored path is re-owned rather than thrown away (measured: 0.04 s for
   about 20k files, 0.19 s to walk 340k).
5. **A warm-up job only if it pays**, and then folded into the build-cache
   setup the gateway already has.
6. **Branch protection is the user's.** Whether a run's credential can push
   the default branch is the repository owner's call; the docs say to protect
   it.
7. **Runs on external contributors' merge requests exist** and must be
   handled as untrusted writers.
8. **A flow switch.** A top-level `cache:` takes a bool, literal or a
   parameter. Built-in flows declare `enable_cache: { type: bool, default:
   true }` and write `cache: $enable_cache`, so a project binds it and a run
   overrides it.

This plan's, from the research:

9. **Writes are granted per run, by the engine, and enforced by the gateway.**
   The gateway attributes each request to a run by its WireGuard peer
   address: WireGuard binds a peer's inner source address to its key, so no
   secret goes into the sandbox. The engine registers each run's grant over
   the control API: the scopes it may read, the branch scope it may write,
   and whether, and until when, it may write the default scope. No flag
   inside the sandbox enforces anything. **plan's choice**
10. **Two scopes.** The *default scope* is read by every run of the project
    and written only by trusted setups (decision 12). A *branch scope* (one
    per ticket branch or merge request) is read first by runs on that branch
    and written by them. A branch scope's readers run the same branch's code,
    so its writes expose them to nothing new. Runs never read a sibling
    branch's scope. **plan's choice**
11. **Immutable generations, not one rolling entry.** Each save creates a new
    generation; a small head manifest per (project, scope, path,
    architecture) moves to it by compare-and-swap. Readers resolve the head,
    then open the blob, and never see a torn entry. Two saves of the same
    scope: the later commit wins, and losing the other costs speed, not
    correctness. In the default scope a commit whose source commit is older
    than the head's is refused. The devcontainer image digest or the custom
    definition's hash is recorded as provenance, not keyed: the package
    stores and `GOCACHE` already miss safely across toolchains, and a key on
    the image would mean a branch with a changed Dockerfile never hits.
    **plan's choice**
12. **The post-setup save goes to the default scope only from a trusted
    setup**: the run's checkout tree equals a default-branch commit (a fresh
    ticket branch, or an `operates_on: nothing` run with no commits yet), and
    every path it restored came from the default scope. Such a save is
    synchronous: it finishes before the agent's first turn, inside a write
    window the engine opens at provision and closes before the agent starts,
    aborting any upload still in flight. Any other run's post-setup save goes
    to its branch scope, in the background. This revises decision 3 for the
    default scope. A background save from a hardlinked (`cp -al`) snapshot is
    not safe there: hardlinks share file contents, so the agent could rewrite
    the bytes before the upload reads them. **plan's choice**
13. **The save before outcomes writes the branch scope only.** "The chain
    finished" says the agent finished, and a prompt-injected agent finishes
    too. This keeps decision 3's save point and changes where it writes.
    **plan's choice**
14. **Re-owning (decision 4)** happens in `rootInit` with `lchown`, never
    following a symlink, and only when a path's root is not the remote user's.
    If it fails, the path is emptied and the setup runs cold.
15. **Restoring into runs that hold credentials is fine** once only trusted
    setups write the default scope: it exposes a run only to code it would run
    anyway when its setup executes the default branch's hooks. `cache: false`
    (decision 8) covers flows holding more authority than an ordinary run.
16. **Guards on the path list.** Refuse `/`, `$HOME`, the workspace folder
    and `/tmp`. Always exclude the paths where Apothecary writes credentials
    (the harness auth files, the git credential line), whatever the user
    declares. Offer presets the user confirms (`~/go/pkg/mod`,
    `~/.cache/go-build`, `~/.npm`, the pnpm store, `~/.cargo/registry`), which
    keeps decision 1 true. The docs warn against output directories (`dist/`,
    `.svelte-kit`, `node_modules`). **plan's choice**

## Phase 0: close the build-cache hole, and measure

No path cache yet.

- **verify** the hole first, on a throwaway k3d cluster, or on the live
  instance with the owner's go-ahead: from inside a run, push a cache
  manifest to the project's `:cache` ref, and check whether the next run's
  devcontainer build imports it.
- **The build-cache registry gets the trust model of decisions 9 and 10.**
  Split its refs into `default/{cache,image}` and
  `branch/<name>/{cache,image}`. The gateway authorizes each push by WireGuard
  peer against the engine's grant: a push to the default refs only from a run
  whose devcontainer configuration and build context come from the default
  branch, during provisioning; a run's own branch refs otherwise. Every run
  reads `default/`; a run on a branch reads its branch refs first.
  `pushBuildCache` and `--cache-from`/`--cache-to` change with it
  (`internal/adapters/workspace/def_devcontainer.go`).
- **Timing.** Record each setup hook's duration on the provisioning log and
  the run's events, so the next phases are judged on data.
- **Measure on the live deployment (EKS)**, not the laptop:

  | Measure | Decides |
  |---|---|
  | Setup time per hook on two or three real projects, cold, split into download and build | whether the gain is in package stores, build caches or neither |
  | Gateway → sandbox throughput over kernel WireGuard and `wireguard-go`, one and five concurrent | the restore ceiling |
  | The gateway volume's read throughput, cold and page-cached, under concurrent restores | whether multi-GB archives are viable there |
  | Restore wall time (fetch, decompress, extract, re-own) for a module cache and a real `GOCACHE`, against their cold time | cache a path only if cold − warm exceeds restore plus the amortized save |
  | `GOCACHE` and package-store size after one setup and after ten generations | the reset caps and compaction cadence |

The note records the proof-of-concept result and the numbers.

## Phase 1: the path list and the trusted default scope

- **Settings.** The project's workspace section gets the path list (decision
  1), its caps, the presets and the guards (decision 16). A test beside the
  component, role tokens only (`docs/frontend-standards.md`).
- **Storage.** A volume of its own on the gateway (a PVC on Kubernetes, a
  docker volume on a docker host), never shared with the image mirror's or
  the build cache's: a run filling it must not degrade every run's pulls.
  The commit protocol of decision 11:
  - stream the upload to a temp file, counting bytes against the cap and
    aborting at it;
  - compute its SHA-256 and validate it, refusing the whole archive if any
    entry has an absolute name, a `..` component, a symlink or hardlink
    target outside the root, a device, FIFO or socket, or a setuid or setgid
    bit;
  - `fsync`, rename into a content-addressed path, then swap the head
    manifest by compare-and-swap on the previous generation;
  - a reservation expires, so a crashed writer never strands a head.
- **Provenance** on each generation: the writer run, its scope, the ref, the
  commit and the tree hash, the image digest or definition hash, size, file
  count and time.
- **Transfer.** The gateway streams each path as tar+zstd, the sandbox
  extracting while it downloads, all paths in parallel, file mtimes kept
  (Go trims its build cache by mtime). The extractor is Apothecary's own Go
  code, writing only beneath a fresh directory (`openat2` with
  `RESOLVE_BENEATH`) as an unprivileged uid, never system tar. The archiver
  runs as the workspace user and never follows a symlink.
- **Restore.**
  - Devcontainer: each path's entry is extracted into a sandbox directory
    before `up` and passed as one more `--mount`, beside the shim and tools
    mounts. `rootInit` re-owns (decision 14). The hooks then run as today.
  - Custom definition: extracted into the paths before
    `on_workspace_create.as_user`.
  - Any error is a miss; the setup runs cold and the log says why.
  - **verify**: a pnpm or uv store mounted apart from the checkout cannot
    hardlink across the mount (`EXDEV`) and falls back to copying; and a mount
    over a path the image already fills hides that content on a miss. Settle
    whether either needs handling.
- **Save.** The post-setup save to the default scope from a trusted setup,
  synchronous, inside the engine's write window (decisions 9 and 12). Runs
  that are not trusted setups save nothing in this phase.
- **Flow switch** (decision 8). `cache:` in `docs/flow-language.md` (a row in
  "where a parameter is read", beside `run_if` and `start_held`), the parser,
  its inspector control in the flow editor with the parameter picker
  (`cpui/src/lib/domain/flowdoc.ts`), `enable_cache` in every built-in flow,
  and `task flows:check`. `false`: no restore, no save. `true`: restore what
  the run's scope allows, save only where the engine grants it. The switch
  never adds trust.
- **Limits.** A per-path cap and a per-project budget, with the default
  scope's share reserved; a lineage reset when an entry outgrows its cap; a
  14-day idle expiry; a periodic cold rebuild that compacts the lineage
  (this repository's CI already saves the Go build cache from main once a
  week, `docs/notes/2026-11-12-a-merged-pull-request-is-not-tested-again-caches-pins.md`).
  The budgets follow the global, admin-set limits. **plan's choice** for the
  figures.
- **UI.** Each path's size, restore time, hit or miss, writer, commit and age,
  in the project's workspace settings, so a user can drop a path that does not
  pay; a clear button per scope; a purge of everything one run wrote.

## Phase 2: branch scopes, and the warm-up job if it pays

- **Branch scopes** (decision 10): one per ticket branch or merge request,
  read before the default scope, written by the post-setup save of a run that
  is not a trusted setup (in the background) and by the save before outcomes
  (decision 13). Their own quota: a branch write never evicts a default entry.
  Deleted when the ticket closes or the merge request merges or closes. A
  merge-request run from an external contributor reads the default scope and
  writes only its own branch scope.
- **The warm-up job** (decision 5), only if Phase 0's numbers show the
  default scope stays cold without it, for example when setup downloads but
  does not build. It extends the build-cache setup: an engine-run sandbox
  with no agent, no ticket text and no harness tokens, on the default
  branch's head, triggered by a push the engine sees or by a schedule. It
  builds the devcontainer (pushing `default/` build-cache refs), runs setup
  and an optional user warm command (for example `go build ./...`), and
  saves the default scope, nothing else running in the sandbox.
- **Package proxies**, only if Phase 0 shows downloads dominate setup: a Go
  module proxy and an npm mirror on the gateway, shaped like the Docker Hub
  mirror. Runs never upload into them, so they cannot be poisoned; they
  share that mirror's documented carve-out (the gateway's own upstream fetch
  bypasses the egress policy).

## Phase 3: only if measurements call for it

- A gateway action cache (`GOCACHEPROG`, Gradle's HTTP cache, Bazel's remote
  cache, sccache), authorized per write, when build caches grow past what a
  whole archive restores quickly.
- Copy-on-write volume forks of the inner docker data or of the caches, on
  clusters whose storage class clones cheaply on the node.

## Open questions

- Does a take-over run write its branch scope?
- Is a non-default source branch (a release branch) trusted like the
  default branch, with a scope of its own?
- The byte budgets and idle expiry (Phase 1's figures).
- Can the project settings warn when the repository's default branch has no
  protection (decision 6)? **verify** per repository host.

## Not in this plan

- Caching output directories (`dist/`, `.svelte-kit`, `node_modules`).
- Sharing a cache across projects or users, ever.
- A live shared `/var/lib/docker`, or any ReadWriteMany cache mount.
- Gateway package proxies before Phase 0's numbers ask for them.

## Pointers

`workspace/gateway/registry.go` (the gateway's registries) ·
`internal/adapters/egressgw/manager.go` (the build-cache refs) ·
`internal/adapters/workspace/def_devcontainer.go` and `devcontainer.go`
(`up`, `rootInit`, `run-user-commands`) · `docs/flow-language.md`
(*Parameters*) · `docs/notes/2026-08-29-the-devcontainer-build-cache.md` ·
`docs/notes/2026-11-13-no-run-reaches-another-through-the-gateway.md`

## First: three checks before any code

Both feed Phase 0, and neither changes the tree.

1. **The `:5001` hole.** On a throwaway k3d cluster (the host needs free
   disk first: below 10% free, the kubelet refuses pods), or on the live
   instance with the owner's go-ahead:
   - start a run of a project with the gateway and the build cache on;
   - from inside the run's workspace, push an image or cache manifest to the
     project's `:cache` (or `:image`) ref on the gateway's `:5001`;
   - start a second run of the same project and read its provisioning log:
     does its devcontainer build import what the first run pushed?
   - Confirmed: Phase 0's registry fix comes first, on its own branch. Refuted:
     record why in the note, and Phase 0 keeps only the timing and the
     measurements.
2. **Measurements on the live instance.** From the events of a few recent
   runs (`GET /api/runs/{id}`, the run's event stream from `after_seq=0`),
   each provision's time split into clone, `devcontainer up`, the build,
   each lifecycle hook and the first agent turn. Then, in one run on the live
   cluster: the gateway → sandbox throughput over the tunnel, and the size of
   a real `GOCACHE` and package store after setup. These decide whether
   Phase 1 is worth building, and which paths it should recommend.

3. SHOULD WE ADD A GIT REPO CACHE ?? Cloning can take a while (some projects take 1-2 min)