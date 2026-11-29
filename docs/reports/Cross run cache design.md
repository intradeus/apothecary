# Gate the cache's writers, not its paths

Apothecary's provisional cross-run cache gets the mechanics mostly right and the trust model wrong. User-declared paths, one store per project on the gateway, a tar+zstd stream over WireGuard, a private copy for each run, a restore before setup, and a "clear cache" button all match what GitHub, GitLab, CircleCI, Vercel, Buildkite, Blacksmith, Namespace and RunsOn ship. The design breaks at the point every published cache-poisoning incident turns on: it lets any run write the entry every later run restores. Both of its save points are open to the code that runs in the sandbox. The "after setup" save runs from a hardlink snapshot in the background while the agent is already working, and the "end of main chain" save runs after hours of agent-controlled execution. Clinejection, Ultralytics, Angular and TanStack all ran the same way: a low-trust writer (Clinejection's was a prompt-injected agent) put an entry where a more trusted reader later restored it. GitHub's fix, after two years of that, was trust-scoped write permission enforced by the cache service. Rolling last-writer-wins entries, client-side flags and checksums did not stop it. The revised design keeps the transport and storage and replaces the single rolling slot with immutable generations, one lineage per trust scope. The gateway decides who may write from the run's WireGuard identity and from write windows the engine opens and closes. The project's default scope is written only before any agent or untrusted input has touched the sandbox, or by an engine-run warm job. Agent-written state goes to a branch scope that only runs on that branch read. One step should come before any of this. Apothecary already has the same hole in its BuildKit build-cache registry on the gateway (`:5001`): it has no authentication, it is reachable from every run, and every run writes the project's single `:cache` and `:image` refs. Close that first. The speed case also needs measuring on EKS before anything is built. The laptop numbers say package stores save one to three seconds a run, and only the Go build cache (about 30 s) clearly pays.

*Sourcing.* Claims followed by a link come from the research notes, and the link is the note's own source. Claims about Apothecary's code cite the repository's `docs/notes/` or source files, which I read for this report. Sentences marked **Inference** are my reasoning, not something a source states.

## Twenty systems use three cache shapes and enforce writes in one of two places

The systems surveyed fall into three shapes.

The first is **the archive of declared paths under a key**: GitHub Actions, GitLab, CircleCI, Vercel and the Buildkite cache plugin. GitHub hashes the cached paths and the compression tool into a cache "version", so an entry restores only into a job that declared the same paths ([actions/cache](https://github.com/actions/cache)). GitLab keeps one `cache.zip` per key and refuses paths outside the project directory ([GitLab caching](https://docs.gitlab.com/ci/caching/)).

The second is **the forked volume**: Buildkite hosted agents, Blacksmith, Namespace and RunsOn. Each job gets a private copy-on-write fork of the newest committed generation, mounted as ext4, and the fork is committed back on a clean exit with the newest commit winning. Four providers built this independently ([Blacksmith](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md), [Namespace](https://namespace.so/docs/architecture/storage/cache-volumes), [Buildkite](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes), [RunsOn](https://runs-on.com/docs/runners/capabilities/sticky-disks/)).

The third is **the content-addressed action cache behind a protocol**: Bazel's AC+CAS, Gradle's HTTP cache, Nx, Turborepo, sccache, ccache, Go's GOCACHE and GOCACHEPROG, and Nix substituters. A key-to-result map points at blobs addressed by their digest ([bazel.build](https://bazel.build/remote/caching), [REAPI proto](https://raw.githubusercontent.com/bazelbuild/remote-apis/main/build/bazel/remote/execution/v2/remote_execution.proto)).

Dev-environment platforms add two coarser levers:
- **whole-environment snapshots**: Codespaces prebuild templates taken after `onCreateCommand` and `updateContentCommand` ([GitHub docs](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds)), and Ona's dev-container volume snapshots ([Ona](https://ona.com/docs/ona/projects/prebuilds.md));
- **pools of pre-provisioned workspaces**: Coder, and Cloud Workstations, which hide latency without sharing state ([Coder](https://coder.com/docs/admin/templates/extending-templates/prebuilt-workspaces)).

| System | Unit | Key and fallback | Who may write, enforced where | Eviction | Two writers on one key |
|---|---|---|---|---|---|
| GitHub Actions | tar+zstd of declared paths | exact, then prefix `restore-keys`; own branch, then default branch | since 2026: read-only tokens for untrusted triggers, plus `cache-mode` enforced by the cache service | 10 GB/repo default, 7 days idle, LRU | immutable key; the first to reserve wins |
| GitLab | `cache.zip` per key | key or `key:files`, `fallback_keys` | `-protected`/`-non_protected` suffix; `policy` is job config; presigned URLs keep bucket credentials out of jobs | none built in | overwrite |
| CircleCI | archive | template key, prefix fallback | separate cache per fork | 15 days max | first wins, later writes discarded |
| Vercel | builder-chosen paths | implicit: team, project, framework, Node, package manager, branch | successful builds only | 5 GB, one month | n/d |
| Buildkite hosted | NVMe volume fork | pipeline + name | any job that exits 0 | ≤14 days, 20 GB | last commit wins |
| Blacksmith | Ceph ext4 sticky-disk clone | key | every job by default; Branch Protection limits it to default-branch push, schedule and dispatch | 7 days idle | private clone, last writer wins |
| Namespace | NVMe volume generations | tag | allow-listed branches commit, all branches read | grace period | last writer wins |
| RunsOn | EBS snapshot lineage | repo, name, ref, OS, arch; ref, then default branch | `sticky_save: false` for PRs | 10 days idle | last clean unmount wins |
| Codespaces / Ona | container or filesystem snapshot after the cacheable hooks | repo, branch, config, region / environment class | a prebuild identity with repo or org secrets only | 1–5 versions / 5 days | one prebuild at a time / newest success |
| Bazel, Gradle, Nx, Turbo | action result → blobs | hash of the inputs | "only CI writes"; client flags, or server tokens (Nx Cloud) | implementation-specific | first to cache wins (CREEP) |
| Go GOCACHE | action → output file | action ID | filesystem permissions; a GOCACHEPROG adapter can enforce more | trims entries unused for 5 days | file locks on local disk, unsafe on NFS |
| pnpm, npm, Cargo, uv | content-addressed store directories | content hash | pnpm: for "mutually trusted" users only | prune commands; Cargo auto-GC since 1.88 | safe on local disk |

Sources for the table: [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching), [GitLab](https://docs.gitlab.com/ci/caching/), [CircleCI](https://circleci.com/docs/guides/optimize/caching/), [Vercel](https://vercel.com/docs/deployments/troubleshoot-a-build), [Buildkite](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes), [Blacksmith](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md), [Namespace](https://namespace.so/docs/solutions/github-actions/caching), [RunsOn](https://runs-on.com/docs/runners/capabilities/sticky-disks/), [Codespaces](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds), [Ona](https://ona.com/docs/ona/projects/prebuilds.md), [Gradle](https://docs.gradle.org/current/userguide/build_cache.html), [Go cache.go](https://raw.githubusercontent.com/golang/go/master/src/cmd/go/internal/cache/cache.go), [pnpm](https://pnpm.io/settings/store), [Rust 1.88](https://blog.rust-lang.org/2025/06/26/Rust-1.88.0/).

### Keys and lifetimes

Keys follow one of two models. GitHub and CircleCI use **immutable keys with prefix fallback**. Because a key can never be updated, a "rolling" cache needs a unique key on every run plus a prefix restore, and that fills the quota ([actions/cache tips](https://github.com/actions/cache/blob/main/tips-and-workarounds.md)). GitLab, Vercel and the volume providers use **mutable named slots** that stay fresh, but someone has to decide who may write them.

Eviction looks the same everywhere: an idle TTL of 7 to 15 days, a byte quota per scope, and LRU by last access. GitLab is the exception. It has no eviction of its own, and its docs say low disk "breaks caching" with "no automatic way" to free space ([GitLab caching](https://docs.gitlab.com/ci/caching/)).

### Transfer performance

Every vendor writes the same warning about speed. CircleCI says caches under 300 MB are generally fine. If the median restore takes longer than 15 s, compare it with a cold install, because "Expansion (decompression and extraction), not download, is typically the bottleneck" ([CircleCI](https://circleci.com/docs/guides/optimize/caching/)). RunsOn measured GitHub's default cache restoring 4 GB at about 121 MB/s on a 4-vCPU runner and about 69 MB/s on 2 vCPU ([RunsOn benchmark](https://runs-on.com/benchmarks/github-actions-cache-performance/)). Blacksmith reports that a 6 GB sticky disk is ready in 3 s, against about 66 s from GitHub's cache and about 15 s from its own archive cache, and that a commit takes 1–2 s at any size because it is a snapshot, not an upload ([Blacksmith docs](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md), [Blacksmith blog](https://www.blacksmith.sh/blog/the-physics-of-docker-build-caching)). Those are vendor numbers.

### What to cache

The consensus is to cache the package manager's download store and not installed trees. setup-node caches the global cache "instead of `node_modules`" ([setup-node](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md)). `npm ci` deletes `node_modules`, so restoring it first is wasted work ([dev.to](https://dev.to/mattpocockuk/how-to-cache-nodemodules-in-github-actions-with-yarn-24eh)). Practitioners measured caching `node_modules` as slower than reinstalling ([Atlassian community](https://community.developer.atlassian.com/t/caching-and-installing-node-dependencies-in-pipeline/35659)). A cache restored with a prefix fallback only grows: Bahmutov's `~/.npm` carried old packages forward and reached 8.4 GB locally ([Bahmutov](http://glebbahmutov.com/blog/do-not-let-npm-cache-snowball/)).

### Where writes are enforced

The column that matters most for Apothecary is where write permission is enforced. Bazel's `--remote_upload_local_results=false`, Gradle's `isPush`, Turbo's `remote:r` and GitLab's `policy: pull` are all **client-side**. A process that controls the client can ignore them ([bazel.build](https://bazel.build/remote/caching), [turbo run](https://turborepo.dev/docs/reference/run)). Three controls are **server-side**:
- GitHub's 2026 read-only tokens and `cache-mode`, "enforced by the cache service" ([GitHub changelog](https://github.blog/changelog/2026-09-10-control-github-actions-cache-access-with-cache-mode));
- Nx Cloud's branch-scoped writes, where a read-only token that tries to write gets a 403 ([Nx CREEP blog](https://nx.dev/blog/cve-2025-36852-critical-cache-poisoning-vulnerability-creep));
- Blacksmith's and Namespace's commit allow-lists, applied by the storage plane, where runners hold only ephemeral tokens ([Blacksmith Docker docs](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)).

**Inference:** an Apothecary sandbox is a client the agent controls, so only the second kind of control counts.

## Each poisoning incident had a low-trust writer and a privileged reader

The GitHub Actions attacks were not exotic.

- **No server checks.** The key and version are chosen by the client, and the server enforced only the branch boundary ([Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)).
- **No confined extraction.** Restore ran `tar -P`, so a poisoned archive could overwrite any file the runner user could write. Cacheract used this to rewrite `actions/checkout`'s `post:` step and re-poison itself on every hit ([Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)).
- **Eviction as a weapon.** "Cache blasting" fills the quota until LRU evicts the legitimate entry, then writes a poisoned one under the expected key ([Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)).

The real incidents followed one pattern:

| Incident | Low-trust writer | Poisoned content | Privileged reader | What was stolen or published |
|---|---|---|---|---|
| Ultralytics (Dec 2024) | an injection in a workflow | the Actions cache used by the build | the release workflow | releases published through Trusted Publishing ([PyPI](https://blog.pypi.org/posts/2024-12-11-ultralytics-attack-analysis/)) |
| Angular dev-infra (Dec 2025) | branch-name injection deploying Cacheract | the Node cache | a scheduled Renovate job | a bot PAT with `repo` and `workflow` scopes ([Khan](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)) |
| Cline (Jan 2026) | an issue-triage AI agent, prompt-injected to `npm install` from an attacker commit | `node_modules` entries, after filling the cache past 10 GB | the nightly publish | `VSCE_PAT`, `OVSX_PAT`, `NPM_RELEASE_TOKEN` ([Clinejection](https://adnanthekhan.com/posts/clinejection)) |
| TanStack (May 2026) | a `pull_request_target` pwn request | a malicious pnpm store | the release workflow | an OIDC token; 84 malicious versions of 42 packages ([InfoQ](https://infoq.com/news/2026/05/tanstack-supply-chain-attack), [Socket](https://socket.dev/blog/github-actions-cache-mode)) |

Cline's case is the one closest to Apothecary: an agent with shell tools, steered by text an attacker wrote, used its ordinary code execution to write a cache that a job holding credentials later restored. The agent needed no cache privilege of its own.

### What does not stop poisoning

Checksums do not stop it. The content stores catch torn or bit-rotted entries: REAPI checks digests on upload, Go recomputes SHA-256 in `GetBytes`, cacache verifies everything it reads, and pnpm checks modified files ([REAPI](https://raw.githubusercontent.com/bazelbuild/remote-apis/main/build/bazel/remote/execution/v2/remote_execution.proto), [Go cache.go](https://raw.githubusercontent.com/golang/go/master/src/cmd/go/internal/cache/cache.go), [cacache](https://github.com/npm/cacache), [pnpm](https://pnpm.io/settings/store)). None of them can catch a well-formed but malicious result stored under a correct key. The CREEP advisory says "encryption, access controls, and checksum validation" do not help, because the artifact is poisoned before it is hashed ([OSV GHSA-rrr2-jcr8-7q3x](https://osv.dev/vulnerability/GHSA-rrr2-jcr8-7q3x)). pnpm itself says integrity checks do "not make a store that is writable by untrusted users safe" ([pnpm](https://pnpm.io/settings/store)).

Turborepo's HMAC signing does not stop it either: any process that holds the key can sign. Nor does provenance. Ultralytics' first poisoned release carried valid PyPI attestations ([Socket](https://socket.dev/blog/github-actions-cache-mode)).

### What does stop it

The mitigations that worked are about who may write:
- untrusted runs read but never write the shared namespace;
- trusted producers populate it, including write-only warmers;
- each trust level has its own namespace and quota;
- credential-holding builds skip restores;
- extraction is confined to the declared paths;
- each entry records its writer ([GitHub changelog 2026-06-26](https://github.blog/changelog/2026-06-26-read-only-actions-cache-for-untrusted-triggers/), [Nx advisory](https://nx.app/files/cve-2025-06/), [Khan](https://adnanthekhan.com/posts/clinejection)).

Immutability alone is not one of them. First-writer-wins on an immutable key is exactly what CREEP exploits, and Cacheract predicts the keys of upcoming Dependabot PRs so that it writes first ([Nx advisory](https://nx.app/files/cve-2025-06/), [Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)).

### What this means for Apothecary

**Inference:** "all runs of one project share trust" holds for the people involved but not for the code. Each run executes agent output, dependencies and repository scripts, and any run can be prompt-injected through a ticket, a merge request, a fetched web page or a dependency's README. GitHub's branch scoping fails in exactly this case: "the ref is trusted, the executed code is not" (security notes, inference section). The agent also runs under the run's own network identity, so whatever the run's tooling can send to the gateway, the agent can send too. A capability granted to "this run" is granted to its agent, unless the engine withdraws it before the agent starts.

### The same hole already exists in the build-cache registry

This is not hypothetical for Apothecary. The gateway's build-cache registry on `:5001` is a plain `registry serve` with no proxy section and no authentication (`workspace/gateway/registry.go`). Runs reach the gateway's own address for "DNS, the image and build caches" (`docs/notes/2026-11-13-no-run-reaches-another-through-the-gateway.md`), and every run's devcontainer build exports to the single per-project `:cache` and `:image` refs (`internal/adapters/egressgw/manager.go`, `def_devcontainer.go`). That build reads the run branch's devcontainer configuration, which for a merge request is the MR head (`docs/notes/2026-11-09-the-checkout-is-on-the-run-s-branch-before-the-devcontainer.md`).

**Inference, high confidence, worth a quick proof of concept:** a run's agent, or a hostile MR's Dockerfile, can push to those refs an image or cache manifest whose cache metadata maps the default branch's layer keys to attacker layers. BuildKit's own docs say to give each trust scope its own ref, because a second export overwrites the first ([Docker cache backends](https://docs.docker.com/build/cache/backends/)). The next run's devcontainer would then be built from those layers, below every check Apothecary runs afterwards. The pull-through mirror on `:5000` is safe by construction, because "a registry in proxy mode refuses pushes" (`docs/notes/2026-08-29-the-devcontainer-build-cache.md`). It is the right model for anything whose contents come from upstream.

## Point by point: what to keep from the provisional design

| Provisional choice | Verdict | Why |
|---|---|---|
| The user declares absolute paths; the same list for devcontainer and custom definitions; no inference | **Keep, add guards** | Matches GitHub, GitLab and CircleCI. Add presets, path validation and exclusion of credential sinks. |
| One per-project store owned by the gateway, streamed over WireGuard | **Keep, but split scopes and quotas** | The project is the hard boundary everywhere. On EBS a single gateway-owned RWO volume serving archives is the realistic shape. |
| tar+zstd whole archive per path | **Keep for directories** | Works with every tool and matches EBS's sequential strength. Volume clones don't fan out on EBS. Protocol caches come later, per tool. |
| One rolling entry per path, last writer wins | **Replace** | Use immutable generations with a compare-and-swap head pointer per (scope, path), monotonic in the default branch's commit order, with caps that reset the lineage and periodic cold compaction. |
| Restore before setup via one more `--mount`; rootInit re-owns or empties | **Keep, harden** | This is the industry order (restore, then install). Extract with no-follow rules and unprivileged; watch for `EXDEV` and image-content shadowing. |
| Save 1: after setup, in the background, from a `cp -al` snapshot | **Reject as designed** | Hardlinks share inodes, so the agent can rewrite the "snapshot" before it is read. Make it synchronous and windowed, and only for runs whose setup tree is the default branch's. |
| Save 2: before outcomes, when the main chain ends normally | **Reject for the shared scope, keep for the branch scope** | This is the Clinejection writer. It is fine where the only readers already run the same untrusted branch code. |
| A "clear cache" button | **Keep, extend** | Add clearing per scope and purge by writer. Poisoned entries "can persist for months." |
| (missing) Server-side write authorization | **Add** | Use the gateway's WireGuard peer identity plus engine-controlled write windows. |
| (missing) Atomic commit, provenance, validation | **Add** | Temp file, verify, rename, CAS on the manifest; record the writer run, commit and fingerprint; validate archives on the gateway. |

### The path list holds, with three guards

User-declared paths are the norm. Vercel is the only one that infers ("It is not possible to manually configure which files are cached") ([Vercel](https://vercel.com/docs/deployments/troubleshoot-a-build)). Declaring paths explicitly avoids guessing wrong about what a tool reads, the same argument Apothecary's own build-cache note makes against a config-change detector (`docs/notes/2026-08-29-the-devcontainer-build-cache.md`). The cost is the one every declared-directory platform documents: anything outside the declared paths is silently lost (Gitpod Classic persisted only `/workspace`) ([Gitpod Classic](https://ona.com/docs/classic/user/configure/repositories/prebuilds)).

Namespace answers this with presets for Bazel, Turborepo, Gradle and sccache ([Namespace](https://namespace.so/docs/solutions/github-actions/caching)). **Inference:** a preset picker that fills in `GOMODCACHE`, `GOCACHE`, `~/.npm`, the pnpm store or `~/.cargo/registry` keeps "Apothecary never infers" true, because the user still confirms each path.

The guards matter more than the presets:
- **Refuse broad paths.** Reject `/`, `$HOME`, the workspace folder itself and `/tmp`.
- **Exclude credential sinks.** The archiver should always skip the paths where Apothecary writes credentials: the harness auth files rendered from the keeper, and the git credential line (`docs/notes/2026-10-29-model-providers-logins-and-the-keeper.md`). GitHub says never to cache credentials, because "anyone who can open a PR against the base branch can read those caches" ([GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)). WarpBuild and Ona scrub `~/.ssh`, `~/.aws` and SCM credentials before a snapshot ([WarpBuild](https://warpbuild.com/docs/ci/snapshot-runners), [Ona](https://ona.com/docs/ona/projects/prebuilds.md)).
- **Warn, don't ban, on outputs.** Keep the docs' warning against `dist/`, `.svelte-kit` and `node_modules`. CircleCI allows compile outputs only "when restore beats regeneration", and Vercel never caches `.vercel/output` ([CircleCI](https://circleci.com/docs/guides/optimize/caching/)). Cargo's `target/` for a large Rust project is the case where the user should be allowed to decide.

### The gateway store holds, and EBS rules out volume clones for now

Every system draws its hard boundary at the project, repository or pipeline. The gateway is already per-project, already reachable from every run and from no other project's runs, and already hosts two caches (`docs/notes/2026-07-30-per-project-image-mirror-in-the-gateway-keep-warm-todo-19-b.md`). Putting the store there adds no new network path. GitLab's presigned URLs and Blacksmith's ephemeral tokens show the same principle, which the gateway already follows: the sandbox never holds storage credentials ([GitLab Runner](https://docs.gitlab.com/runner/configuration/advanced-configuration/), [Blacksmith](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)).

The alternative, a per-run copy-on-write fork, is where Blacksmith, Namespace and Buildkite get their seconds-at-any-size restores. On EKS and EBS it is the worst fit:
- **No fan-out.** EBS Volume Copies allow "only one volume copy from a source volume at a time" and five in progress per region, and they stay in one AZ ([AWS EBS copy](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-copying-volume.html)).
- **Slow or costly snapshot restores.** A restore lazy-loads blocks from S3 unless you pay for a provisioned initialization rate, about $0.003–$0.03 per restore in RunsOn's example ([AWS initialize](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-initialize.html), [RunsOn](https://runs-on.com/docs/runners/capabilities/sticky-disks/)), or for Fast Snapshot Restore at about $540 per snapshot-AZ per month ([AWS FSR](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-fast-snapshot-restore.html)).
- **No cross-namespace sources.** Cross-namespace PVC data sources are still alpha ([Kubernetes](https://kubernetes.io/docs/concepts/storage/volume-populators-and-data-sources/)).

Even RunsOn, which built EBS sticky disks, tells users to try its S3 archive cache first ([RunsOn](https://runs-on.com/docs/runners/capabilities/sticky-disks/)). Node-local copy-on-write (ZFS LocalPV, TopoLVM thin pools) forks in O(metadata), but the clone stays on the source's node ([zfs-localpv](https://github.blesdmm.dns-dynamic.net/openebs/zfs-localpv/blob/develop/docs/clone.md)), so pods would have to be scheduled onto the right node or accept misses, as Namespace does. **Inference:** keep the archive design, and treat volume forks as a later option for clusters whose storage class supports cheap clones. k3d's default local storage is not such a class.

Two corrections:
- **Give the path cache its own volume, or hard per-store quotas.** Apothecary's build-cache note records the box hitting 100% full during an A/B test (`docs/notes/2026-08-29-the-devcontainer-build-cache.md`). **Inference:** a run that fills a store shared with the image mirror degrades every other run's pulls.
- **Expect EBS to set the throughput ceiling.** Depot measured its EBS-backed cache at about 146–150 MB/s and 3,000 IOPS ([Depot cache v2](https://depot.dev/blog/cache-v2-faster-builds)). **Inference:** several runs restoring a multi-GB build cache at once split that bandwidth unless the archive sits in the gateway's page cache. One large sequential file is the access pattern EBS handles best; a per-file CAS on the same volume would be bound by IOPS.

### Whole archives fit directories; protocol caches fit build systems

The archive inherits the integrity of the weakest tool it carries. Cargo's `target/`, uv environments and BuildKit mounts are trusted as they lie on disk. That is the research notes' own inference, consistent with BuildKit's statement that a build must work whatever the cache directory holds ([BuildKit reference](https://github.com/moby/buildkit/blob/master/frontend/dockerfile/docs/reference.md)). It is also all-or-nothing: a 2 GB GOCACHE is downloaded in full even when the run builds one package.

Protocol caches fetch only what the build asks for, and each write can be refused per credential. That is how Nx Cloud scopes branch writes ([Nx](https://nx.dev/blog/cve-2025-36852-critical-cache-poisoning-vulnerability-creep)). They are latency-bound, with one request per blob or action, and Go's GOCACHEPROG requires the helper to hand back a local file path for every hit, so it is "an adapter you write, not a URL you point at" ([cacheprog](https://pkg.go.dev/cmd/go/internal/cacheprog)).

**Inference:** for Apothecary that means archives now, for the path list. A gateway-side action-cache endpoint (GOCACHEPROG, Gradle HTTP, Bazel REAPI, a Turbo- or Nx-compatible API, sccache WebDAV) is worth building only if measurements show build caches that are large and mostly unused per run. The protocol's best feature for Apothecary is that the gateway would judge each write, not each archive.

### Rolling last-writer-wins should become lineages of immutable generations

Both keying models fail when trust is mixed: first-writer-wins on immutable keys is CREEP, and an overwritable slot is poisonable by anyone who can write it. Within a single trust class, though, the volume providers' model is sound: each commit creates a new immutable generation, a head pointer moves to the newest one, and losing a concurrent writer's update costs performance, not correctness ([Namespace](https://namespace.so/docs/architecture/storage/cache-volumes), [Buildkite](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)).

"One rolling entry per path" is close to this. What it lacks:
- **Generations kept briefly**, so a bad commit can be rolled back and a restore in progress isn't torn.
- **One head per trust scope**, never one head for the whole project.
- **Monotonic ordering for the default scope.** **Inference:** refuse a commit whose source commit is older than the head's, so a slow run built from last week's default branch cannot overwrite today's.
- **Bloat control.** A rolling cache of a package store only grows ([Bahmutov](http://glebbahmutov.com/blog/do-not-let-npm-cache-snowball/)). Namespace resets the lineage when content outgrows its size, and RunsOn resets below 5% free space or inodes ([Namespace](https://namespace.so/docs/architecture/storage/cache-volumes), [RunsOn](https://runs-on.com/docs/runners/capabilities/sticky-disks/)). Apothecary's own CI already compacts: it saves the Go build cache from main once a week, keyed on the ISO week (`docs/notes/2026-11-12-a-merged-pull-request-is-not-tested-again-caches-pins.md`). A periodic cold rebuild gives the exact-fit cache that Bahmutov's exact-key advice aims for.
- **Preserved mtimes.** Go trims entries unused for five days by mtime and Cargo GCs by an access database, so an archive round-trip that drops mtimes confuses their GC ([Go cache.go](https://raw.githubusercontent.com/golang/go/master/src/cmd/go/internal/cache/cache.go), [Rust 1.88](https://blog.rust-lang.org/2025/06/26/Rust-1.88.0/)).

Key each lineage by (project, scope, declared path, arch). Record the devcontainer image digest or custom-definition hash as provenance rather than as part of the key. **Inference:** the content stores and GOCACHE already key on their toolchain and miss safely across versions, while an image digest in the key would mean a branch with a changed Dockerfile never hits. RunsOn's warning that "restored binaries may not run on another image" applies to `target/`-style outputs, so offer "reset on image change" per path for those ([RunsOn](https://runs-on.com/docs/runners/capabilities/sticky-disks/)).

### Restoring before setup holds; extraction must be confined and unprivileged

Restoring before install is universal (CircleCI, Vercel, GitHub), and the dev-container spec makes `onCreateCommand` and `updateContentCommand` the cacheable hooks, which cloud services run ahead of time with repository-scoped secrets only ([devcontainer.json reference](https://containers.dev/implementors/json_reference/)). Mounting the restored directory before `devcontainer up` and letting `run-user-commands` reconcile it fits that contract. So does unpacking before `on_workspace_create.as_user` for custom definitions. Re-owning is cheap (0.04 s for 20k files, measured), so keep it, using `lchown` with no symlink following.

The extraction step is where Cacheract lived. GitLab stopped following symlinks while caching in Runner 18.1 ([GitLab YAML](https://docs.gitlab.com/ci/yaml/)), and Khan's proposed fix for GitHub was to confine extraction to the configured paths ([Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)).

**Inference, concrete rules:**
- **On commit, the gateway validates every archive and refuses it whole** if any entry has an absolute name, a `..` component, a symlink or hardlink target outside the root, a device, FIFO or socket, or a setuid or setgid bit. That way a bad archive is never stored.
- **The sandbox-side extractor** is Apothecary's own Go code using `openat2(RESOLVE_BENEATH)`, not system tar. It writes only inside a fresh directory and runs as an unprivileged uid.
- **The archiver** runs as the workspace user, not root, and never follows symlinks. In a custom definition the agent shares the filesystem with the archiver, so a root archiver is exposed to symlink-swap races.

Two mechanical caveats are worth testing. Both are **Inference**:
- **Hardlinks across mounts.** `link(2)` fails with `EXDEV` across mount points even on the same filesystem, so a pnpm or uv store bind-mounted separately from the checkout will copy instead of hardlinking. pnpm documents that it copies when the store is not on the same disk ([pnpm](https://pnpm.io/settings/store)).
- **Image content hidden by the mount.** A bind mount over a path the image already populates, such as a Dockerfile that pre-fills `/go/pkg/mod`, hides that content on a cache miss.

### The hardlink background save is the design's worst flaw

`cp -al` creates new directory entries for the same inodes. It protects the snapshot against tools that replace files by rename, but not against a process that opens a file and writes in place, or that runs `chmod` on it. **Inference:** because the upload runs in the background while the agent starts, an injected agent can change the bytes of any snapshotted file before the uploader reads them, and the poisoned bytes then go into the project-wide entry under the "trusted" save point. It doesn't need to win a narrow race: a multi-hundred-MB upload over a tunnel leaves seconds to minutes.

Even without that race, "after setup" is trusted only when setup ran trusted code:
- A ticket's later runs check out a branch that earlier agents already committed to.
- A merge-request run checks out the MR head (`docs/notes/2026-11-09-…`).
- In both cases setup executes agent-authored or external code before the save.
- Branch names carry ticket titles (`{type}/{key}-{title}`), the shape of Angular's `head_ref` injection ([Khan](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)) if any setup script interpolates them unsafely.

The fix has four parts:
- **Allow the save only when the tree is the default branch's.** The engine knows whether the run's checkout tree equals a default-branch commit at provision time (a fresh ticket branch, or an `operates_on: nothing` run with no commits yet) and whether every restored entry came from the default scope.
- **Make it synchronous.** Upload before the shim hands control to the agent's first turn, or snapshot with a true copy-on-write (a reflink on a filesystem that supports it).
- **Run it in a gateway write window.** The engine opens the window over the control API at provision and closes it before the agent starts. Uploads still in flight are aborted.
- **Price it.** **Inference:** the cost is the upload time, a few seconds for a few hundred MB, once per new ticket.

Codespaces, Ona and Gitpod draw the same line: the snapshot is taken after the cacheable hooks and before the environment is handed to a user ([GitHub docs](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds), [Ona](https://ona.com/docs/ona/projects/prebuilds.md)).

### End-of-chain saves belong to the branch, not the project

Saving when the main chain finishes normally is GitLab's `when: on_success` and Buildkite's exit-0 commit. As a gate on quality it is reasonable, and RunsOn's clean-unmount variant keeps more of the warm-up work. As a gate on trust it is nothing: it means "the agent finished", and a prompt-injected agent finishes too. Clinejection's poisoning happened in a job that succeeded ([Clinejection](https://adnanthekhan.com/posts/clinejection)).

Keep this save point, but make it write a **branch scope**, read by later runs on the same branch before the default scope. That is GitHub's model ("read down the trust chain, write only to your own scope": own branch, then default, never siblings) ([GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)), and Nx Cloud's (feature branches write branch-scoped caches and read the shared one) ([Nx](https://nx.dev/blog/cve-2025-36852-critical-cache-poisoning-vulnerability-creep)).

**Inference:** a branch scope written by that branch's runs exposes later runs to nothing they don't already execute, because they run the same branch's code. That makes it safe to let branch-scope writes happen at any time in the run, not only at the end.

Delete a branch scope when its ticket closes or its MR merges. GitHub recommends deleting PR caches on close because they crowd out the default branch's ([tips](https://github.com/actions/cache/blob/main/tips-and-workarounds.md)).

The cost is real. **Inference:** a Go build cache that an agent warmed over a long run never reaches the default scope. Only setup, or a warm job, can fill it. If the project's setup hooks don't build, the trusted default cache holds modules and no build outputs, and the 30 s win comes only from a warm job (next section) or from a "warm command" the user adds to setup.

### Restoring into runs that hold credentials is fine once writers are trusted

GitHub says to avoid restoring caches into runs with secrets, and Khan, Cline, setup-node and PyPI all advise skipping caches in release builds ([GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching), [setup-node](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md), [PyPI](https://blog.pypi.org/posts/2024-12-11-ultralytics-attack-analysis/)). Every Apothecary run holds credentials in its sandbox: a repository credential on every git command of the clone, and harness access tokens pushed by the keeper (`docs/notes/2026-11-09-…`, `docs/notes/2026-10-29-…`). A literal "never restore where credentials are" would mean no cache at all.

**Inference:** the danger in every incident was the asymmetry between a weak writer and a strong reader. If the default scope is written only from default-branch setup or a warm job, restoring it into a credentialed run exposes that run only to code it would run anyway once setup executes the default branch's hooks. That holds wherever the run's setup resolves from the default branch's lockfiles. Branch scopes are read only by runs on that branch.

Two things remain:
- The credential-sink exclusion above, so that no run's token ever lands in an entry.
- A per-flow or per-stage `cache: none` for flows that hold stronger authority than an ordinary run, such as a flow whose MCP servers carry project secrets, or one that merges or releases. That is GitHub's `cache-mode: none`, which Socket recommends for "AI agent workflows that process untrusted issue or PR text" ([Socket](https://socket.dev/blog/github-actions-cache-mode)). Project secrets reach only flow MCP servers today (`docs/notes/2026-11-24-workspaces-get-size-hints-and-project-variables.md`), which narrows this but does not remove it.

**Inference:** the stakes are concrete. A poisoned toolchain in one run would let an injected agent read every later run's repository token and model tokens, and tamper with what those runs commit, which is a supply-chain path into the repository itself.

### The gateway can tell runs apart

Every run is a WireGuard peer with its own `/32` on the project's gateway, and the gateway already protects that subnet so runs cannot reach each other (`docs/notes/2026-11-13-…`). **Inference:** WireGuard's cryptokey routing binds a peer's inner source address to its key, so the gateway can attribute each cache request to a run with no secret placed in the sandbox. The engine registers each run's grant over the bearer-authenticated control API:
- which scopes the run may read;
- which branch scope it may write;
- whether, and until when, it may write the default scope.

The gateway enforces the grant per request, the way GitHub's service enforces `cache-mode`. Because the agent shares the run's identity, the default-scope grant must be time-boxed and revoked by the engine before the agent starts. No in-sandbox flag can stand in for that revocation.

### Atomic commit, provenance and quotas are missing

GitHub's reserve-upload-commit flow strands a key when a save dies between reservation and upload ("Unable to reserve cache…"), and GitLab gives no atomicity guarantee at all ([setup-python#826](https://github.com/actions/setup-python/issues/826), [GitLab caching](https://docs.gitlab.com/ci/caching/)). **Inference, the commit protocol:**
- **Upload.** Stream to a temp file on the gateway volume, counting bytes against the cap and aborting at it. GitLab's `MaxUploadedArchiveSize` is the precedent ([GitLab Runner](https://docs.gitlab.com/runner/configuration/advanced-configuration/)).
- **Validate.** Compute SHA-256 and run the tar validation above.
- **Store.** `fsync`, then rename into a content-addressed blob path.
- **Publish.** Swap the scope's small JSON head manifest by write-and-rename with compare-and-swap on the previous generation id.
- **Read.** Readers resolve the manifest, then open the blob, so they never see a torn entry. An unlinked blob stays readable to restores already holding it open.
- **Expire.** Reservations expire, so a crashed writer never strands a key.

Each generation should record:
- the writer run, its trust class and its scope;
- the ref, commit and tree hash;
- the image digest or definition hash;
- the hashes of the lockfiles the user names;
- size, file count and time.

Expose a purge by writer. Nx's advisory asks for exactly this record, and incident responders needed it: re-releasing did not remove the Ultralytics backdoor ([Nx advisory](https://nx.app/files/cve-2025-06/), [Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)).

Quotas must be per trust namespace. GitHub's November 2025 eviction change was "a gift" to attackers because one run could flush the cache ([Khan](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)), and a 10 TB quota does not stop flushing. **Inference:** reserve the default scope's share, let branch scopes compete for the rest under LRU with a 7–14 day idle TTL (the industry range), and never let a branch write evict a default entry. Both the project total and each scope's share should follow Apothecary's global, admin-set limits.

### For small package stores, the speed case is thin

The user's laptop numbers:

| Measured on a laptop | Cold | Warm | Saved |
|---|---|---|---|
| `npm ci` | 4.3 s | 2.8 s | **1.5 s** |
| `go mod download` (361 MB, 17.7k files) | 3.8 s | (no warm figure) | at most 3.8 s, minus the restore |
| `go build ./...`, one central package edited | 37.4 s | 7.6 s | **29.8 s** |

**Inference:** restoring the 361 MB module cache costs fetch plus zstd plus creating 17.7k files. At RunsOn's measured 121 MB/s that is about 3 s, and at 400 MB/s about 1 s, before extraction ([RunsOn benchmark](https://runs-on.com/benchmarks/github-actions-cache-performance/)). So the module cache saves somewhere between nothing and two or three seconds, and could lose if the tunnel falls back to `wireguard-go` (`docs/notes/2026-11-23-the-gateway-falls-back-to-wireguard-go-too.md`) or the sandbox's disk is slow at small-file creation. That is CircleCI's "compare against a cold install" case, and uv's docs say outright that re-downloading pre-built wheels is often faster than restoring them ([uv](https://docs.astral.sh/uv/concepts/cache/)). Against runs that last hours, a 1.5 s saving is noise. The 30 s Go build win is real, and so are the larger repositories (Rust, C++, big JS monorepos) where cold builds take many minutes. A Go build cache's size has not been measured yet, though, and at EBS's ~150 MB/s a 2 GB archive would spend about 13 s of the 30 s.

**Inference:** when downloads are the slow part, a better tool is a per-project pull-through proxy on the gateway for Go modules and npm, the same shape as the Docker Hub mirror. The research notes reach the same idea in their own inference: the registry itself, behind the egress gateway or a pull-through mirror, as the "remote cache" for package stores. actuated chose service-based mirrors over disks ([actuated](https://docs.actuated.dev/tasks/registry-mirror)). Its decisive property is that the gateway fetches the contents from upstream and runs never upload them, so runs cannot poison it. Lockfile-pinned packages are then still checked by the package manager's own integrity hashes. Fully cold runs become warm-network runs, and nothing is written by agent-controlled code. It shares the Docker Hub mirror's known carve-out: the gateway's own upstream fetch bypasses the SNI policy (`docs/notes/2026-07-30-…`).

## The revised design, in four phases

**Phase 0, close the existing hole and measure.**
- **Lock down the build-cache registry.** Give `:5001` the same trust model as the new cache. Split the refs into `default/{cache,image}` and `branch/<name>/{cache,image}`. Authorize pushes at the gateway by WireGuard peer, allowing a default-ref push only from a run whose devcontainer configuration and build context come from the default branch, during provisioning.
- **Add timing.** Record per-hook setup durations and cache hit or miss per path, so every later choice can be checked against data.
- **Measure on EKS.** Run the measurements in the last section before writing any path-cache code.

**Phase 1, a trusted default scope read by everyone.**
- **What it stores.** User-declared paths, with presets and guards; one default-scope lineage per path, as immutable generations behind a compare-and-swap head; caps that reset the lineage, a 14-day idle TTL and a periodic cold compaction.
- **Who reads.** Every run restores the default scope before setup through a confined, unprivileged extractor, falling back to a miss on any error. Gradle disables its remote cache after three failures and GitHub treats a stuck segment as a miss ([Gradle](https://docs.gradle.org/current/userguide/build_cache.html), [tips](https://github.com/actions/cache/blob/main/tips-and-workarounds.md)).
- **Who writes.** Only runs whose setup tree is a default-branch commit and whose restored inputs were themselves default-scope. They save synchronously before the agent's first turn, inside an engine-opened gateway window, with the monotonic-commit rule.
- **What else.** The gateway validates every archive and records provenance. The UI shows each entry's size, writer, commit and age, plus clear-scope and purge-by-writer. A per-flow `cache: none` covers high-authority flows.
- **What it gains.** This phase alone fixes the trust model, because no agent-executed byte ever reaches a shared reader.

**Phase 2, branch scopes and a warm job.**
- **Branch scopes.** Each ticket branch or MR gets a scope, writable by its runs at any time and saved at the end of the chain, read before the default scope, with its own quota, and deleted when the ticket closes or the MR merges.
- **Warm job.** An engine-run job (no agent, no ticket text, no take-over, a read-only clone credential, no harness tokens) runs setup and an optional user "warm command" (for example `go build ./... && go vet ./...`) on the default branch head, on a push the engine sees or on a schedule. It writes the default scope with nothing else running in the sandbox. This is Codespaces' prebuild and GitHub's "trusted `push` workflow populates the cache". Ona prices it at 5–10 minutes a project a day ([Ona](https://ona.com/docs/ona/projects/prebuilds.md)).
- **Package proxies.** Add GOPROXY and npm pull-through proxies on the gateway if Phase 0 shows that downloads, not builds, dominate setup.

**Phase 3, only if measurements call for it.**
- **A gateway action cache.** A per-write-authorized endpoint for GOCACHEPROG, Gradle, Bazel or sccache when build caches grow past what a whole archive restores quickly.
- **Copy-on-write volume forks.** Per-run forks of the inner Docker data-root, or of the cache, on clusters whose storage class makes clones cheap and local. Never a live shared `/var/lib/docker`: Docker requires "a dedicated directory for each daemon" ([Docker docs](https://docs.docker.com/engine/daemon/)).

## Open questions and what to measure first

These are the choices only the user can make:
- **Is a dedicated warm job acceptable?** It costs one sandbox for a few minutes per default-branch push or per day. Without it, the default scope warms only from the first run of new tickets, and holds build outputs only if setup builds.
- **What can a run's repository credential do?** If it can push to the default branch, a poisoned cache is one step from the repository itself, and Phase 0 is urgent rather than tidy.
- **Do merge-request runs on external contributors' MRs exist?** If so, should they even read the default scope? Reading is safe as long as caches hold no secrets.
- **Which flows hold more authority than an ordinary run** (MCP servers with project secrets, merging, releasing), and so need `cache: none`?
- **Should take-over runs write their branch scope?**
- **Should a non-default source branch, such as a release branch, count as a trusted ref with a scope of its own?** Or should only the default branch be trusted?
- **What budgets apply?** The per-project and per-scope byte budgets, and the idle TTLs.

Measure on the live EKS deployment, not the laptop, in this order:

| What to measure | Why it decides something |
|---|---|
| Per-hook setup time on two or three real projects, cold, split into download time and build time | Shows whether the gain is in package stores (proxies win), build caches (archives or action caches win) or neither |
| Gateway → sandbox throughput over kernel WireGuard and over `wireguard-go`, single and five concurrent | Sets the restore ceiling; RunsOn's 69–121 MB/s is GitHub's figure, not ours |
| Gateway EBS read throughput, cold versus page-cached, under concurrent restores | Decides whether multi-GB archives are viable on the gateway's volume |
| Restore wall time (fetch + zstd + extract + re-own) for the 361 MB / 17.7k-file module cache and a real GOCACHE, against their cold equivalents | The CircleCI test: cache a path only if (cold − warm) exceeds restore plus amortized save |
| GOCACHE and package-store size after one setup and after ten rolling generations | Measures bloat and sets the reset caps and the compaction cadence |
| Hit, partial-hit and miss rates per path over a week of real runs | GitHub's `cache-hit` reports only exact matches; hit rate has to be measured explicitly ([GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)) |
| A proof of concept pushing to `:5001` from inside a run | Confirms or refutes the Phase 0 hole before anyone builds on the registry's trust |

## Conclusion

The provisional design treated the cache as a storage problem: which bytes, where, how fast. The research says it is an authorization problem, and the storage choices are nearly settled by the deployment. EBS rules out volume forks, so the gateway serves archives. Agent sandboxes make every run a potential hostile writer, so the gateway must decide, from the run's identity and the engine's timing, who writes each scope. Once the writer side is gated, the hard industry rules soften. Restoring into credentialed runs becomes acceptable. Rolling heads become safe within a scope. Package stores are no longer the hazard; they are just the weak speed case.

The surprising finding is that Apothecary's most valuable cache and its most dangerous one are the same: the build cache. That holds both for the devcontainer image cache it already runs and for the Go build cache that gave the one measured win worth having. Both are key-to-result maps that no checksum can vet, and both are currently written by whoever ran last. Phase 0 is therefore not a prerequisite to the new feature. It is the fix for a hole the codebase already has.
