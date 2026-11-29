# CI path/archive caches across runs: GitHub Actions, GitLab CI, CircleCI, Vercel, Buildkite

Researched 2026-11-29. Systems: GitHub Actions cache (actions/cache + @actions/toolkit cache), GitLab CI `cache:` (+ GitLab Runner distributed cache), CircleCI `save_cache`/`restore_cache`, Vercel build cache, Buildkite (hosted-agent cache volumes + cache-buildkite-plugin). Primary docs preferred; secondary sources flagged.

## Unit of caching: what is stored, how, and where

### Takeaway
Four of the five systems are "archive of declared paths under a key" (one tar/zip blob per key, compressed, in provider object storage or runner disk). Buildkite hosted agents are the outlier: a mounted, versioned NVMe filesystem volume (copy-on-write forks, no archive step).

### Cited Findings
- **GitHub**: `path` is one or more files/dirs/globs, absolute or workspace-relative; one cache entry per key. — [GitHub docs: dependency caching](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub**: files are compressed with zstd if installed, otherwise gzip (toolkit). — [actions/toolkit cache README](https://github.com/actions/toolkit/tree/main/packages/cache)
- **GitHub**: the cache "version" is a hash of the compression tool and the cached `path`s; different versions never match, so a `windows-latest` cache cannot restore on `ubuntu-latest` (unless `enableCrossOsArchive: true`, default false). — [actions/cache README](https://github.com/actions/cache)
- **GitHub**: on Windows restore was slow because of tar plus gzip; zstd was disabled on Windows due to bsdtar/libarchive issues (v3.2.1 switched to GNU tar+zstd, v3.2.2 reverted). Secondary/mirror source of actions/cache docs. — [actions/cache workarounds (mirror)](https://github.com/billogram/github-actions-cache/blob/main/workarounds.md)
- **GitLab**: caches are archived in a single `cache.zip`; paths are relative to the project dir and cannot point outside it; up to four caches per job. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **GitLab**: `cache:paths` includes files even if untracked or in `.gitignore`; `cache:untracked: true` caches all untracked files (default false). Since GitLab Runner 18.1, symlinks are no longer followed while caching. — [GitLab CI YAML reference](https://docs.gitlab.com/ci/yaml/)
- **GitLab**: default local storage: shell executor `/home/gitlab-runner/cache/<user>/<project>/<cache-key>/cache.zip`; Docker executor under a Docker volume `/var/lib/docker/volumes/<volume-id>/_data/...`. Distributed cache uses S3 (GitLab.com instance runners use it). — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **GitLab Runner** `[runners.cache]` `Type`: `s3`, `gcs`, `azure`; `Shared` (default `false`) enables sharing between runners; `MaxUploadedArchiveSize` limits upload bytes. Uploads/downloads go via pre-signed URLs signed by the runner so storage credentials never reach the job environment. With `FF_HASH_CACHE_KEYS` (Runner 19.0+) objects live at `[path/][runner/<token>/]project/<project_id>/<shard>/<hash>/cache.zip`. — [GitLab Runner advanced configuration](https://docs.gitlab.com/runner/configuration/advanced-configuration/)
- **GitLab Runner** compression: `CACHE_COMPRESSION_FORMAT` = `zip` (default), `tarzstd`, `zipzstd`; `CACHE_COMPRESSION_LEVEL` = `fastest|fast|default|slow|slowest` (requires `FF_USE_FASTZIP`). — [Runner advanced configuration](https://docs.gitlab.com/runner/configuration/advanced-configuration/); [Configure runners](https://docs.gitlab.com/ci/runners/configure_runners/)
- **GitLab**: cache is stored on the runner/its object storage, not in paid GitLab storage (contrast: artifacts, 30-day default expiry). — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **CircleCI**: `save_cache` writes listed paths under a key; no globbing in `paths`; relative to `working_directory` or absolute. Archive format/compression not documented. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **Vercel**: one build cache per cache key; contents are builder outputs (see Vercel section), `.vercel/builders`, `.vercel/cache`; storage format not documented. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- **Buildkite hosted agents**: cache volumes are external volumes attached to hosted agent instances, scoped to a cluster; on Linux NVMe formatted as a regular filesystem (e.g. ext4), on macOS sparse bundle disk images. Mounted at `/cache/bkcache`; the agent links configured paths into it (`cache: "node_modules"` → `./node_modules` → `/cache/bkcache/node_modules`). Attached best-effort, "should not be relied upon as durable data storage". — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Buildkite** special volumes: container cache volumes (Docker images, not build cache; Linux only; `pipeline-slug/container-cache`) and Git mirror volumes (`buildkite-git-mirror-...`), enabled per cluster. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Buildkite cache plugin**: archive model; backends `fs` (default, local folder `/var/cache/buildkite`, "quite limited" because not shared), `s3`, `gcs`, `azure`, or custom `cache_X` script implementing `exists`/`get`/`save`. Compression `none` or wrapper `tgz`, `zip`, `zstd`; save and restore must use the same compression or it is a miss. The plugin positions itself as "durable storage and content-based invalidation" vs cache volumes. — [cache-buildkite-plugin](https://github.com/buildkite-plugins/cache-buildkite-plugin)

### Inferences
- The volume model (Buildkite) maps naturally onto Kubernetes PVC snapshots/clones (CSI VolumeSnapshot + clone per run) and avoids tar/untar cost; the archive model maps onto object storage + presigned URLs (GitLab's design keeps bucket credentials out of the untrusted job, a directly reusable pattern for agent pods).
- GitLab's switch to not following symlinks (18.1) is a security hardening hint: an archiver run over untrusted paths must not follow symlinks out of the workspace.

### Gaps
- CircleCI and Vercel archive format/compression are not publicly documented.
- GitHub's exact backend storage (Azure Blob is widely reported) is not stated in the primary docs I read.

## Keying: exact semantics, fallback/prefix keys, immutability, rolling caches

### Takeaway
GitHub and CircleCI: exact key first, then ordered prefix fallbacks picking the most recent match; keys are immutable once written (rolling cache = unique key per run + prefix restore). GitLab: exact key, then up to ordered `fallback_keys`, then a global fallback; keys are effectively overwritable (every push re-uploads). Vercel: an implicit key with no user control. Buildkite volumes: a name, with last-successful-write-wins versions.

### Cited Findings
- **GitHub** lookup order: exact `key` + version in current branch; then prefix match of `key`; then `restore-keys` in order (partial match restores "the most recent cache" for that prefix); then the same steps on the default branch. Exact match ⇒ `cache-hit=true`; otherwise a miss and a new cache is saved if the job succeeds. Keys up to 512 chars. "You cannot change the contents of an existing cache." — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub** `cache-hit` output: `'true'`/`'false'` for exact match; empty string on full miss. `lookup-only` checks existence and skips download; `fail-on-cache-miss` (default false). — [actions/cache README](https://github.com/actions/cache)
- **GitHub** rolling cache pattern: "A cache today is immutable and cannot be updated"; use `key: primes-${{ runner.os }}-${{ github.run_id }}` with `restore-keys: primes-${{ runner.os }}`; this creates a new cache every run and consumes quota. — [actions/cache tips-and-workarounds](https://github.com/actions/cache/blob/main/tips-and-workarounds.md)
- **GitHub** `hashFiles()` in `key` creates a new cache when dependency files change. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitLab** `cache:key`: default `default`; cannot contain `/` or be only `.`. `cache:key:files`: key from the SHA of listed file contents, up to 2 files historically, "changed to 10 in GitLab 19.5" behind flag `increase_ci_cache_key_files_limit` (disabled by default); missing files ignored, none existing ⇒ `default`; no CI variables. `cache:key:prefix` prepends to the SHA (no file ⇒ e.g. `rspec-default`). `cache:key:files_commits`: key from latest commit of up to two files (changes even if content identical), not combinable with `files`. — [GitLab CI YAML reference](https://docs.gitlab.com/ci/yaml/)
- **GitLab** fallbacks: `fallback_keys` searched in order (the caching page says up to five per cache; the YAML reference page I read did not state a max — minor discrepancy); then global `CACHE_FALLBACK_KEY`; extraction stops at first hit; if none match the job runs without cache and creates one under the main key. — [GitLab caching](https://docs.gitlab.com/ci/caching/); [YAML reference](https://docs.gitlab.com/ci/yaml/)
- **GitLab**: "Same key with different paths overwrites the cache. Use unique keys per job." Clearing: change the key, or "Clear runner caches" (Developer role+), which increments an internal `cache-<index>`; old caches are not deleted and must be removed from runner storage manually. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **CircleCI**: a key list is one cache with fallbacks; exact match then each later key, matched by **prefix**; most recent among multiple matches; "the restored cache may differ from your current dependencies". Keys ≤ 900 chars; prefixes should use only `[a-zA-Z0-9-_]`. Templates: `{{ checksum "file" }}` (base64 SHA256 of contents, primary choice), `{{ .Branch }}`, `{{ arch }}` (e.g. `linux-amd64-6_62`), `{{ .Environment.var }}`, `{{ epoch }}`/`{{ .BuildNum }}`/`{{ .Revision }}` (rotate every run/commit — "almost always wrong"). — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **CircleCI**: caches immutable on write; a later write to the same key "is silently discarded". Clearing = bump version prefix (`v1`→`v2`) in **both** restore and save; caches cannot be deleted directly. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **Vercel** cache key derived from: account/team, project, framework preset, root directory, Node.js version, package manager, Git branch. "It is not possible to manually configure which files are cached." — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- **Buildkite volumes**: identified by pipeline + `name` (default pipeline slug; letters/digits/hyphens, ≤100 chars, `${BUILDKITE_*}` interpolation); one volume per step. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Buildkite plugin** levels, most to least specific: `file` (hash of `manifest` files/folders), `step`, `branch`, `pipeline`, `all`; restore checks levels in order up to the configured `restore` level and stops at the first found; `save` can write one artifact under several levels; `force` overwrites an existing cache; `key-extra` for matrix differentiation. — [cache-buildkite-plugin](https://github.com/buildkite-plugins/cache-buildkite-plugin)

### Inferences
- Two schools: immutable content-addressed keys + prefix fallback (GitHub, CircleCI, Buildkite plugin `file` level) vs mutable named slots (GitLab key, Vercel per-branch cache, Buildkite volumes). Immutable keys make cache poisoning and races harder but require a "rolling" unique-key trick and bloat quota; mutable slots stay fresh but need a policy for who may write.
- Buildkite plugin's level ladder (file→step→branch→pipeline→all) is the clearest expression of "exact, then progressively broader fallbacks" and translates directly to lockfile-hash → branch → project.

### Gaps
- GitLab's hash algorithm for `key:files` beyond "SHA" is not specified in the page read.

## Scoping and isolation: branches, protected refs, forks/PRs, who may read vs write

### Takeaway
GitHub scopes by ref with read-down to the default branch (and PR base), and since June/Sept 2026 issues read-only default-branch cache tokens to low-trust triggers plus a `cache-mode` permission. GitLab splits caches by protected vs non-protected by default. CircleCI isolates per fork. Vercel and Buildkite volumes isolate per project/pipeline only, with branches sharing unless named apart.

### Cited Findings
- **GitHub**: a run restores from its current branch and the default branch; a PR run also from its base branch (including base branches in forked repositories). Not accessible: child/sibling branches, other tags. PR-created caches are saved to the merge ref (`refs/pull/.../merge`) and only re-runs of that PR can restore them. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub (new, 2026)**: only `push`, `workflow_dispatch`, `repository_dispatch`, `delete`, `registry_package`, `page_build`, `schedule` can write default-branch scope; others (`pull_request_target`, `issue_comment`, `workflow_run`, …) get read-only; `pull_request` unaffected (merge-ref scoped). A read-only save fails with a warning but the job succeeds. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching); announced in [GitHub changelog 2026-06-26: Read-only Actions cache for untrusted triggers](https://github.blog/changelog/2026-06-26-read-only-actions-cache-for-untrusted-triggers/) (I saw this post's title and a search summary of it; I did not fetch the page)
- **GitHub `cache-mode` (GA 2026-09-10)**: `read` / `write` / `write-only` / `none`, at workflow or job level (job overrides); enforced by the cache service; a called reusable workflow cannot get more than its caller; declaring write on a low-trust event adds a warning annotation. `ACTIONS_CACHE_MODE` env is exposed only to JS/Docker actions. — [GitHub changelog: cache-mode](https://github.blog/changelog/2026-09-10-control-github-actions-cache-access-with-cache-mode); [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub security guidance**: don't write tokens/credentials to cached paths, since "anyone who can open a PR against the base branch can read those caches"; treat caches as untrusted, since they are not signed or verified and can alter files that later execute; avoid restoring into runs with secrets/elevated permissions; save from trusted triggers only. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitLab**: by default caches are not shared between protected and unprotected branches; keys get `-protected` when the pipeline is for a protected branch/tag **and** started by a Maintainer/Owner, else `-non_protected`; tag pipelines use the tag's protection. The global fallback key is exempt from the suffix. The setting "Use separate caches for protected branches" can be cleared, but only where all Developer-role users are highly trusted. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **GitLab** `cache:unprotect: true` (default false) lets users without protected-branch access read and write cache keys used by protected branches. — [GitLab YAML reference](https://docs.gitlab.com/ci/yaml/)
- **CircleCI**: PRs from the same fork share a cache with each other and with the main repo; PRs from different forks have separate caches; enabling env-var sharing lets the original repo and all forks share caches. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **Vercel**: a new branch has no cache, so its first preview build uses the last production deployment's cache, then gets its own branch cache. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- **Buildkite volumes**: isolation at pipeline level only; volumes cannot cross pipelines; within a pipeline a job on one branch can write data later read by other branches, so the docs say to include the branch in the name to keep branches apart. PR-specific isolation not described. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)

### Inferences
- Every system draws its hard boundary at the project/repository/pipeline level; within it, the industry trend (GitLab protected split, GitHub's 2026 read-only tokens and cache-mode) is a *trust tier* split: low-trust writers may read the trusted cache but write only to their own scope. For agent runs that execute untrusted code, the analogue is: runs read a project's "blessed" cache; whether they may write back to it should be an explicit policy, with per-run/per-branch scopes for writes.
- GitHub's statement that caches are unsigned and "can alter files that later execute" is the documented poisoning threat model the consumer should adopt.

### Gaps
- GitLab behaviour for fork merge-request pipelines specifically was not covered in pages read.

## Policies: who restores, who saves, and when

### Takeaway
GitLab has the richest declarative policy (`policy: pull|push|pull-push`, `when: on_success|on_failure|always`, `unprotect`); GitHub splits restore and save into separate actions plus `lookup-only` and (2026) `cache-mode`; CircleCI/Buildkite plugin are explicit steps; Vercel saves only on successful builds, with env-var opt-outs.

### Cited Findings
- **GitLab** `cache:policy`: `pull`, `push`, `pull-push` (default); `pull` suggested for many parallel jobs sharing a cache. `cache:when`: `on_success` (default), `on_failure`, `always`. `cache: []` disables. — [GitLab YAML reference](https://docs.gitlab.com/ci/yaml/); [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **GitHub**: `actions/cache/restore` and `actions/cache/save` give granular control; save takes `cache-primary-key` from restore. For low-trust workflows use `actions/cache/restore` read-only and keep the default-branch cache fresh from a trusted `push` workflow. — [actions/cache README](https://github.com/actions/cache); [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub** the combined `actions/cache` saves in a post-step only on a miss and only if the job succeeds. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **CircleCI**: restore before install, save after; don't cache a failed install (later jobs restore a broken cache; only fix is a new key). Order jobs so one upstream job writes and downstream jobs read. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **Vercel**: restored before install/build; "successful builds will update the cache and failed builds will not modify the existing cache". `VERCEL_FORCE_NO_BUILD_CACHE=1` skips restore (a successful build still uploads); `VERCEL_FORCE_NO_BUILD_CACHE_UPLOAD=1` skips upload. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- **Buildkite volumes**: commit only on exit code `0`; failed jobs' versions are abandoned. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Buildkite plugin**: `soft-fail` (default false) turns operational failures into warnings; otherwise missing paths/network/permission errors fail the build; `retries` default 1. — [cache-buildkite-plugin](https://github.com/buildkite-plugins/cache-buildkite-plugin)

### Inferences
- Consensus default: save only on success; cache failures should degrade to a miss rather than fail the job (GitHub read-only save warns, setup-go warns and continues, Buildkite plugin has an opt-in soft-fail).
- For hours-long agent runs, "save on success" is ambiguous (an agent run may "succeed" with a polluted tree); GitLab's `when:` and GitHub's split save step show that save timing is usually a user-visible choice.

### Gaps
- None significant.

## Eviction: size limits, TTLs, LRU, local cleanup

### Takeaway
GitHub: 10 GB/repo free (since Nov 2025 pay-as-you-go beyond, up to 10 TB), 7-day idle eviction, LRU by last access, now enforced hourly. CircleCI: 15-day max retention, configurable 1–15 d. Vercel: 5 GB, one month. Buildkite volumes: ≤14 days since last use, default 20 GB. GitLab: none built in; runner disk/S3 lifecycle rules are the operator's job.

### Cited Findings
- **GitHub**: entries not accessed in "over 7 days" removed; no limit on count; "By default, the limit is 10 GB per repository"; beyond is billed; at the max it evicts "in order of last access date, from oldest to most recent", saving the new cache first then evicting (can cause thrashing). User-owned repos can go to 10 TB; org/enterprise limits from settings; over budget ⇒ cache becomes read-only. Illustrative cost if fully used: 50 GB $2.80/mo, 200 GB $13.30, 1000 GB $69.30. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub (changed Nov 2025)**: caches can exceed 10 GB per repo pay-as-you-go; all repos keep 10 GB free; needs Pro/Team/Enterprise. — [GitHub changelog 2025-11-20](https://github.blog/changelog/2025-11-20-github-actions-cache-size-can-now-exceed-10-gb-per-repository/) (via search summary); enterprises up to 10,000 GB per repo per search summary of docs.
- **GitHub (changed Sept 2025)**: size eviction ran every 24 h; changed to every hour (post "New date for enforcement of cache eviction policy"; exact effective date not confirmed). — [GitHub changelog 2025-09-29](https://github.blog/changelog/2025-09-29-new-date-for-enforcement-of-cache-eviction-policy/) (via search summary)
- **GitHub**: PR caches are branch-scoped and can crowd out default-branch caches; recommended workflow on PR close: `gh cache list --ref` + `gh cache delete` (needs `actions: write`). — [tips-and-workarounds](https://github.com/actions/cache/blob/main/tips-and-workarounds.md)
- **GitHub** rate limits: 200 uploads/min and 1500 downloads/min per repo; `Retry-After` header on excess. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **CircleCI**: default retention 15 days, which is also the maximum; org default under Plan > Usage Controls; per-job `retention: caches:` `1d`–`15d`. Old caches expire, not deleted on key change. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **Vercel**: max build cache 5 GB for every build machine type; retained one month, per build cache key. — [Vercel limits](https://vercel.com/docs/limits)
- **Buildkite volumes**: retained "up to 14 days maximum from their last use", not guaranteed, may be removed earlier; default and minimum size 20 GB; on a hit size = last used size + specified size. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **GitLab**: low runner disk or full S3 bucket breaks caching and there is "no automatic way" to free space; S3 lifecycle rules configured on the object store. Cleared caches are not deleted. — [GitLab caching](https://docs.gitlab.com/ci/caching/)

### Inferences
- Idle-TTL + per-scope byte quota + LRU-by-last-access is the de facto standard (GitHub, Buildkite, Vercel, CircleCI's fixed TTL). GitHub's "save first, then evict" can thrash when one entry is near the quota.
- GitLab's lack of built-in eviction is a known operational pain; a new design should ship eviction from day one.

### Gaps
- No documented size limit per cache entry for CircleCI; GitHub has no per-entry cap in docs read (quota-bounded only).

## Concurrency: two writers on one key

### Takeaway
CircleCI and GitHub: first writer wins, later writes are discarded/fail (GitHub historically with "Unable to reserve cache"). GitLab and the Buildkite plugin: last writer overwrites. Buildkite volumes: per-job forks, last successful commit becomes the parent.

### Cited Findings
- **CircleCI**: first job to write a key wins; parallel jobs writing the same key produce non-deterministic results; fix with per-job keys or explicit ordering. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **GitHub**: immutability means a second save of an existing key fails; the error "Unable to reserve cache with key …, another job may be creating this cache" also appears when a previous save failed between reservation and upload, leaving the key unusable; commenters report a version-prefix key bump as workaround, not always effective. Community sources only. — [shivammathur/cache-extensions#22](https://github-redirect.dependabot.com/shivammathur/cache-extensions/issues/22); [setup-python#826](https://redirect.github.com/actions/setup-python/issues/826); [Qiita write-up](https://qiita.com/HAZI/items/93c736bd55eef270421c)
- **Buildkite volumes**: multiple versions can be used at once; first request creates an empty version; later jobs get a fork of the last committed parent (private copy); on exit `0` the job's final state becomes the new committed parent (last-write model); failed jobs abandoned. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Buildkite plugin**: keys content-addressed so parallel agents compute the same key; a save can overwrite an object mid-download, giving S3 "did not match expected ETag"; retries fix it because contents are identical. — [cache-buildkite-plugin](https://github.com/buildkite-plugins/cache-buildkite-plugin)
- **GitLab**: concurrent Docker runners use unique volume names (so caches are not shared); fix by mapping one host dir to `/cache` or distributed caching. — [GitLab caching](https://docs.gitlab.com/ci/caching/)

### Inferences
- Buildkite's fork-on-attach + commit-on-success is the closest existing design to "each agent pod gets a CoW clone of the project cache; a successful run may promote its clone". Note it silently drops all but the last concurrent writer's changes.
- GitLab overwrite-on-push semantics are inferred from "same key ... overwrites the cache" and pull-push default; no documented locking.

### Gaps
- I found no primary doc on GitHub cache service v2's exact reservation semantics or error text after the 2025 rewrite.

## Transfer performance and backend changes

### Takeaway
GitHub rewrote its cache backend (v2 service, rollout from 2025-02-01, legacy shut off 2025-04-15); restores are segmented downloads with a 10-minute per-segment timeout. Every vendor warns large caches can lose to a fresh install, because extraction rather than download is typically the bottleneck.

### Cited Findings
- **GitHub v2 service**: "gradually roll out as of February 1st, 2025", legacy service sunset; use actions/cache v4.2.0+ or v3.4.0+; self-hosted runners ≥ 2.231.0; actions/cache v5 needs runner 2.327.1+, Node.js 24. — [actions/cache README](https://github.com/actions/cache)
- **GitHub**: toolkit backend "rewritten from the ground up", integrating v2 APIs (toolkit cache 4.0.0). — [toolkit cache README](https://github.com/actions/toolkit/tree/main/packages/cache)
- **GitHub timeline**: announced Sept 2024 (v1–v2 of actions/cache deprecated); brownouts 2025-02-04 and 2025-02-11; full shutdown 2025-04-15. Docker Buildx ≥ v0.21.0 / BuildKit ≥ v0.20.0 needed for the GHA cache backend. — [GitHub changelog 2024-09-16](https://github.blog/changelog/2024-09-16-notice-of-upcoming-deprecations-and-changes-in-github-actions-services); [2024-12-05](https://github.blog/changelog/2024-12-05-notice-of-upcoming-releases-and-breaking-changes-for-github-actions/); [2025-03-20](https://github.blog/changelog/2025-03-20-notification-of-upcoming-breaking-changes-in-github-actions/) (dates via search summaries)
- **GitHub segments**: `SEGMENT_DOWNLOAD_TIMEOUT_MINS` default 10; since v3.0.8 a stuck segment is aborted and the job proceeds as a miss. Segment size: tips doc says 1 GB (32-bit runner) / 2 GB (64-bit); toolkit README says "now 128MB" — **conflicting sources**, the toolkit figure is likely newer. — [tips-and-workarounds](https://github.com/actions/cache/blob/main/tips-and-workarounds.md); [toolkit cache README](https://github.com/actions/toolkit/tree/main/packages/cache)
- **CircleCI**: caches under 300 MB are generally fine; if P50 restore > 15 s compare against a cold install; "Expansion (decompression and extraction), not download, is typically the bottleneck". — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **GitLab**: `CACHE_REQUEST_TIMEOUT` caps cache upload/download per job, default 10 minutes; `TRANSFER_METER_FREQUENCY` prints transfer rate. Fastzip + zstd formats available to speed archiving. — [Configure runners](https://docs.gitlab.com/ci/runners/configure_runners/); [Runner advanced config](https://docs.gitlab.com/runner/configuration/advanced-configuration/)
- **GitLab** cache vs artifacts: cache avoids the network transfer when the runner isn't near the GitLab instance. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **Buildkite volumes**: access is non-deterministic; e.g. `docker pull` may be served from the volume, a remote builder or the network depending on hit rate. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Windows**: slow restores attributed to tar + gzip (zstd disabled on Windows). Mirror source. — [workarounds mirror](https://github.com/billogram/github-actions-cache/blob/main/workarounds.md)

### Inferences
- For large dependency trees (hundreds of thousands of small files, e.g. node_modules) archive extraction dominates; this argues for package-manager download caches (fewer, bigger files) or a mounted-volume model over tarballs.

### Gaps
- No vendor publishes typical restore throughput numbers (MB/s); I found no primary benchmark.

## Known pitfalls and official guidance on what to cache

### Takeaway
Cache the package manager's download store (e.g. `~/.npm`, pip cache, pnpm store, Go module cache), not installed trees, and never secrets. Key on lockfile hashes, version-prefix keys for manual busting, and keep rotating keys out. Bloat comes from per-run keys and PR-branch caches.

### Cited Findings
- **CircleCI**: prefer download caches (`~/.npm`, `~/.cache/pip`) over installed envs; `node_modules`/`venv`/`vendor/bundle` safe to restore partially only with an exact lockfile; avoid caching `.git`, project root, build output (`target/`, `dist/`, `build/`), generic tools (put those in the image); cache compile outputs only when restore beats regeneration; split unrelated dirs into separate keys; prune before saving (`node-prune`). Clear caches when changing dependency manager/runtime versions, removing deps, or after corruption. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **setup-node**: caches the global package-manager cache "instead of `node_modules`, so cache can be reused between different Node.js versions"; needs a lockfile for the key; npm automatic caching on by default when `packageManager` names npm (`package-manager-cache: false` to disable); pnpm v6.10+ supported (path via `pnpm store path`). — [setup-node advanced usage](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md)
- **setup-go**: caching enabled by default ("built-in caching and restoration for Go modules and build outputs"); key from `go.mod` hash by default in v6 (use `cache-dependency-path` for `go.sum`/multiple files); on failure it warns and continues. — [actions/setup-go](https://github.com/actions/setup-go)
- **GitHub** recommends setup-* built-in caching (node: npm/Yarn/pnpm; python: pip/pipenv/Poetry; java: Gradle/Maven; ruby; go; dotnet NuGet). — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitHub**: never put tokens/credentials in cached paths; caches unsigned. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **GitLab**: caches are restored before artifacts, so a shared path may be overwritten; clearing forces refetch, so pin dependency versions to avoid pulling unreviewed upstream releases. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- **CircleCI**: rotating keys (`epoch`, `BuildNum`, `Revision`) create a never-reused cache every run (bloat); rebased commits predating a key bump may write under the old key. — [CircleCI caching](https://circleci.com/docs/guides/optimize/caching/)
- **Buildkite**: don't put anything in a shared volume another branch shouldn't read or replace. — [Buildkite cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Vercel**: never caches `.vercel/output` (restoring it would make the next deployment look prebuilt). — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)

### Inferences
- Lockfile-hash keys miss on every dependency change; prefix fallback (restore last cache with any lockfile) recovers most of the benefit when caching a download store, since the package manager reconciles. With installed trees a partial restore is riskier.
- Agents running untrusted code can write anything into a cached path, so a write-back cache is a persistence vector across runs within a project; GitHub's "treat caches as untrusted" applies directly.

### Gaps
- No primary npm-docs statement fetched (guidance came via setup-node and CircleCI).

## Vercel build cache specifics

### Takeaway
Vercel caches automatically, with no user path config. It keys on account, project, framework preset, root dir, Node version, package manager and branch; it seeds new branches from production; it keeps at most 5 GB for one month; and it updates only on successful builds. Opt-outs: redeploy without cache, `vercel --force`, env vars, API `forceNew`.

### Cited Findings
- Cached: builder output. `@vercel/node` caches every `node_modules` and `.yarn/cache` (`**/{node_modules,.yarn/cache}/**`); framework builders add preset files (e.g. Next.js `.next/cache`; the per-framework list did not render in the fetched page); `@vercel/static` adds nothing. Also everything under `.vercel/builders` and `.vercel/cache` (except pnpm's dir, where only `lockfile-verified.jsonl` is kept). Never `.vercel/output`. Correct framework preset matters for caching. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- pnpm: Vercel points pnpm's cache dir at `.vercel/cache/pnpm` (`pnpm_config_cache_dir` on pnpm 11+, `npm_config_cache_dir` older); registry metadata, `dlx`, checksums dropped; keeps lockfile verification verdict to skip re-verify. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- Key: team/account + project + framework preset + root directory + Node.js version + package manager + Git branch; a new branch's first preview uses the last production deployment's cache. All Vercel Functions in a build share one cache. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- Limits: 5 GB for every machine type including Elastic; retained one month per key; build max 45 min. — [Vercel limits](https://vercel.com/docs/limits); [troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)
- Invalidation: Redeploy with "Use existing Build Cache" unchecked; `vercel --force`; `VERCEL_FORCE_NO_BUILD_CACHE=1` (skip restore); `VERCEL_FORCE_NO_BUILD_CACHE_UPLOAD=1` (skip upload); `TURBO_FORCE=true` (skip Turborepo remote cache); API `forceNew=1`. Redeploy without cache also excludes Turborepo/Nx remote cache. — [Vercel: troubleshoot a build](https://vercel.com/docs/deployments/troubleshoot-a-build)

### Inferences
- Vercel's key includes the toolchain (Node version, package manager, framework). That gives implicit invalidation on toolchain change, which GitHub only gets by putting `runner.os`/versions into the key. The "seed new branch from production cache" behaviour is the same idea as GitHub's default-branch fallback.

### Gaps
- The per-framework cached-path table did not render in the fetch; `.next/cache` for Next.js is from general knowledge, not a quoted source here.
