# How cloud development-environment platforms make new environments start fast (prebuilds, persisted volumes, image caches)

Scope note: researched 2026-11-29. Where a doc page did not state something, it is listed under Gaps rather than filled in from memory. Renames and deprecations: Gitpod is now **Ona** (rebrand around September 2025), and **Gitpod Classic** pay-as-you-go was sunset on 2025-10-15. Its docs now live at `ona.com/docs/classic/...`. **AWS Cloud9** closed to new customers on 2024-07-25, and **Amazon CodeCatalyst** (and with it CodeCatalyst Dev Environments) is no longer open to new customers. **DevPod**'s maintenance status is unclear (see the DevPod section).

## What exactly does a GitHub Codespaces prebuild capture, when is it triggered, how long does it last, and how is it billed and stored?

### Takeaway
A Codespaces prebuild is a **snapshot of the whole dev container after `onCreateCommand` + `updateContentCommand`**: the image, the cloned source, installed dependencies and extensions. It is built by a GitHub Actions workflow and stored as a "template" in blob storage **in each region you choose**. It is triggered on every push to a configured branch (the default), only on devcontainer config changes, or on a schedule. Each prebuild configuration keeps **1–5 versions (default 2)**, and storage is billed like codespace storage ($0.07/GB-month) per region per retained version, plus the Actions minutes. GitHub's own monorepo went from about 45 minutes to about 10 seconds by combining a shallow clone, a nightly prebuilt base image and pools of prebuilt codespaces.

### Cited Findings
- **What is captured:** prebuild setup runs `onCreateCommand` and `updateContentCommand`; "No `postCreateCommand` commands are run during the creation of a prebuild." "A snapshot of the generated container is then taken and stored." Contents include "any source code, editor extensions, project dependencies, commands, and configurations". A codespace created from a prebuild runs the remaining commands (`postCreateCommand` etc.) on a fresh VM. — [About GitHub Codespaces prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds)
- **Internals (2022 beta post):** each prebuild configuration triggers a GitHub Actions workflow, managed by the Codespaces service, that builds the devcontainer configuration for later commits on that branch. "Templates are stored in blob storage in each selected region." When a user requests a prebuilt codespace, the service fetches the template and attaches it to an existing virtual machine. Public beta started 2022-02-23 after a private preview with about 50 organizations. — [Codespaces for the largest repositories just got faster (GitHub blog)](https://github.blog/news-insights/product-news/codespaces-largest-repositories-faster); GA on 2022-06-15 — [Prebuilding codespaces is generally available](https://github.blog/news-insights/product-news/prebuilding-codespaces-is-generally-available/)
- **Triggers:**
  - (a) *Every push* (default): "prebuilds will be updated on every push made to the given branch".
  - (b) *On configuration change*: only when `.devcontainer/devcontainer.json` or its referenced Dockerfile changes. It uses fewer Actions minutes but "will not guarantee that codespaces always include recently added or updated dependencies".
  - (c) *Scheduled*: a custom schedule, which risks codespaces "that do not use the latest dev container configuration changes".

  — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds)
- **Concurrency:** only one prebuild workflow run per configuration executes at a time, unless the devcontainer config changes. Older queued runs are cancelled and the most recent one runs. — [About GitHub Codespaces prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds)
- **Regions:** "By default, prebuilds are created in all of the available regions, incurring storage charges per prebuild." The advice is to enable only the regions developers use. The "Prebuild ready" label appears only when a prebuild exists for the user's region. — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds); [About prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds)
- **Versions retained ("template history"):** 1 to 5, default 2, and each retained version adds storage cost. With 1 version, "you will not get a prebuilt codespace if you go back to an older dev container configuration". — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds)
- **Billing:** "Storage of codespace prebuilds is billed in the same way as storage of active or stopped codespaces", and the prebuild workflows consume GitHub Actions minutes. — [About prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds). Storage is $0.07 per GB-month, accrued hourly, with 15 GB-month included on Free and 20 on Pro. "Generating prebuilt codespaces uses GitHub Actions runner compute." For forks, prebuild storage draws on the personal account's included storage. — [GitHub Codespaces billing](https://docs.github.com/en/billing/concepts/product-billing/github-codespaces)
- **Failure notifications:** users or teams can be emailed when a prebuild run fails, if they have failed-workflow notifications enabled. — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds)
- **Persistence after creation (separate from prebuilds):** within a codespace, only `/workspaces` survives a container rebuild. Everything else outside `/workspaces` (except `/tmp`) is "tied to the lifecycle of the container". The suggested workaround is to store files in `/workspaces` and symlink them from `postCreateCommand`. A standard rebuild reuses the Docker image cache but still re-runs `onCreateCommand`. A "full rebuild" clears containers, images and volumes. — [Rebuilding the container in a codespace](https://docs.github.com/en/codespaces/developing-in-a-codespace/rebuilding-the-container-in-a-codespace)
- **GitHub's own numbers (github/github monorepo), three layers stacked:**
  1. Shallow clone with full history fetched in the background: clone time went from 20 minutes to 90 seconds.
  2. A nightly GitHub Action that clones, bootstraps and publishes a Docker image used as the devcontainer base: new codespaces start "95%+ bootstrapped", for about 5 minutes total.
  3. "Pools of fully cloned and bootstrapped codespaces" ready to claim: about 10 seconds, against about 45 minutes originally.

  — [GitHub's engineering team has moved to Codespaces](https://github.blog/engineering/infrastructure/githubs-engineering-team-moved-codespaces/)

### Inferences
- Codespaces prebuilds snapshot the **whole container plus the cloned repo, at the VM/disk level** ("templates" attached to a VM). They are not just an image layer cache. The key is effectively (repository, branch, devcontainer config path, region). The value is "latest successful build for the newest commit", with up to N historical versions so that older configs still match.
- GitHub's own fast path layers three mechanisms: an image prebuild (nightly base image), a filesystem/VM snapshot (the prebuild template) and a pool of already-booted instances. Each removes a different cost (image build, dependency install, VM boot).
- "Every push" keeps freshness but costs Actions minutes for each push. "Config change only" is cheap but lets dependency state go stale. That is the same freshness/cost trade-off any warm-environment design faces.

### Gaps
- No doc found stating an expiry or garbage-collection period for unused Codespaces prebuild templates (beyond the retained-version count), or a size limit for them.
- No published numbers on per-template size or on the restore/attach time of a template.
- The docs do not say whether a "standard rebuild" inside an existing codespace reuses the prebuild template.

## How does the Dev Container spec split lifecycle commands to make prebuilds possible, and which commands are meant to be cache-friendly? (plus `cacheFrom`, `devcontainer build --push`, metadata labels)

### Takeaway
The spec deliberately splits setup into three ordered create-time hooks:
- `onCreateCommand` runs once on first start, and cloud services run it while prebuilding.
- `updateContentCommand` re-runs "whenever new content is available" and is the hook cloud services re-run periodically to refresh prebuilt containers.
- `postCreateCommand` runs only after the container is assigned to a user.

Only the first two can be cached, and both may only use **repo/org-scoped secrets**. User-scoped work goes in `postCreateCommand` and later hooks. Image-level caching is separate: `build.cacheFrom` passes `--cache-from` to docker build, and `devcontainer build --push` publishes a prebuilt image whose `devcontainer.metadata` label carries the config.

### Cited Findings
- `initializeCommand`: runs "on the host machine during initialization… including during container creation and on subsequent starts". "For cloud services, this is in the cloud." — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- `onCreateCommand`: "finalizes container setup when a dev container is created… execute[s] inside the container immediately after it has started for the first time." "Cloud services can use this command when caching or prebuilding a container. This means that it will not typically have access to user-scoped assets or secrets." — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- `updateContentCommand`: "executes inside the container after onCreateCommand whenever new content is available in the source tree… It will execute at least once… cloud services will also periodically execute the command to refresh cached or prebuilt containers. Like cloud services using onCreateCommand, it can only take advantage of repository and org scoped secrets or permissions." — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- `postCreateCommand`: "the last of three that finalizes container setup… happens after updateContentCommand and once the dev container has been assigned to a user for the first time. Cloud services can use this command to take advantage of user specific secrets and permissions." `postStartCommand` runs on every start and `postAttachCommand` on every attach. — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- `waitFor`: tools wait for this command before connecting. It "Defaults to updateContentCommand", so `postCreateCommand` can "happen behind the scenes afterwards". — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- `build.cacheFrom`: "one or more images to use as caches when building the image. Cached image identifiers are passed to the docker build command with --cache-from." — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- **Prebuilt images:** `devcontainer build --workspace-folder . --push true --image-name <my_image_name>:<optional_image_version>`. The aim is to "Pull an already built dev container config rather than having to build it freshly on any new machine" and to "Pin to a specific version of tools… improve supply-chain security and avoid breaks". CI automation is via the devcontainers GitHub Action and Azure DevOps task. — [containers.dev prebuild guide](https://containers.dev/guide/prebuild)
- **Metadata label:** devcontainer configuration and Feature metadata can be embedded in prebuilt images via image labels. The CLI adds the label automatically on prebuild, and it can be set manually (`LABEL devcontainer.metadata='[...]'`, with an example including `postCreateCommand`). The image's metadata "will be merged with this simplified devcontainer.json content at the time you create the container". — [containers.dev implementors reference](https://containers.dev/implementors/reference/)
- The `devcontainers/ci` action wraps `@devcontainers/cli` and exposes `imageName`, `cacheFrom` and `push` inputs for prebuilding in CI. Community examples add a `cacheTo` of `type=registry` and multi-arch `platform`. There is an open issue titled "devcontainer ci image cache is never working" (#302), so verify cache hits. — [devcontainers/ci](https://github.com/devcontainers/ci); [DEV tutorial](https://dev.to/bascodes/prebuild-dev-containers-with-github-actions-17en)
- The devcontainers CLI README lists `devcontainer build` as "Enables building/pre-building images". Lockfiles (`.devcontainer-lock.json`) are generated by default on `build`/`up`. — [devcontainers/cli README](https://github.com/devcontainers/cli/blob/main/README.md)

### Inferences
- The spec's contract for cacheable work is a two-step chain:
  - **`onCreateCommand`**: run once, heavy, repo-scoped. Typical work is toolchain installs, a first `npm ci` or `go mod download`, and builds.
  - **`updateContentCommand`**: idempotent, incremental, re-runnable on new commits. Typical work is re-syncing dependencies after a lockfile change or incremental builds.

  Anything with user identity or secrets belongs in `postCreateCommand`. A platform that wants to reuse warm state (snapshot or restored cache) can rely on that contract: it may run onCreate and updateContent ahead of time, under a service identity, and replay only post* per run.
- Two caching layers are defined independently:
  - **Image-layer caching** (`cacheFrom`, `--push`'d images with the metadata label) covers the Dockerfile and Features, but **not** what lifecycle commands write into the workspace or home directory.
  - **Filesystem snapshot** prebuilds (Codespaces, Ona) cover the lifecycle-command output.

  A "restore declared cache directories" design addresses the second layer at finer granularity.

### Gaps
- The spec does not define a cache key for prebuilt filesystem state, or how platforms should decide when `updateContentCommand` must re-run. That is left to implementations.
- Did not confirm the exact raw CLI flags for `--cache-to` / `--cache-from` on `devcontainer build` from primary CLI docs (the README does not list them).

## Gitpod / Ona prebuilds: what is snapshotted, triggers, incremental prebuilds, staleness, known problems

### Takeaway
- **Gitpod Classic** snapshotted **only `/workspace`**, after the `before`/`init` tasks. It searched the last 100 ancestor commits for a usable prebuild, and the search stopped early when the Dockerfile or task definitions changed. It supported incremental prebuilds, and unused prebuilds were garbage-collected after 7 days.
- **Ona** (current) snapshots the **Dev Container filesystem** as a cloud **volume snapshot** after `initializeCommand`, `onCreateCommand`, `updateContentCommand` and prebuild-triggered tasks. It runs daily or manually only (no per-commit trigger yet), keeps one active prebuild per environment class, and expires prebuilds after 5 days. On environment start it `git fetch`es and resets untracked files.
- Ona also has a separate **project-scoped Dev Container image cache** (ECR, keyed on a hash of the config, 30-day expiry) and AWS-only org-wide "base snapshots".

### Cited Findings
- **Classic, what is snapshotted:** "Only the `/workspace` directory is persisted from a prebuild". The home directory and other paths are not kept, and the advice is to copy them into `/workspace` or restore them in a `command` task. `init` and `before` tasks run in the prebuild, and `command` tasks do not. — [Gitpod Classic prebuilds (ona.com)](https://ona.com/docs/classic/user/configure/repositories/prebuilds)
- **Classic, triggers:** starting a workspace is the default trigger, and Gitpod then decides if a fresh prebuild is needed based on a commit interval (default 20 commits). Repos created before June 2024 use webhooks, newer ones use activity-based triggers. There are a `StartPrebuild` API, branch filters (all, default branch, glob) and a 1-hour timeout. — [Gitpod Classic prebuilds](https://ona.com/docs/classic/user/configure/repositories/prebuilds)
- **Classic, ancestor search / staleness:** "When a workspace is started, Gitpod will search the last 100 ancestor commits for a successful prebuild to use as a base." The search stops early if the referenced Dockerfile or the `before`/`init` task definitions change, since a prior prebuild is then not a valid base. Prebuilds are GC'd "after 7 days of not being used to create new workspaces". — [Gitpod Classic prebuilds](https://ona.com/docs/classic/user/configure/repositories/prebuilds)
- **Classic, history:** incremental prebuilds were introduced in 2021 (reuse a prebuild from an earlier commit to make new prebuilds faster). — [Gitpod changelog: incremental prebuilds](https://deploy-preview-2770--gitpod-kumquat.netlify.app/changelog/faster-incremental-prebuilds). In October 2023 the "incremental prebuilds", "use last successful prebuild" and "cancel prebuild on outdated commits" settings were removed in favour of defaults (skip 20 commits, search the past 100). — [Gitpod changelog: simplified prebuilds defaults](https://deploy-preview-4059--gitpod-kumquat.netlify.app/changelog/simplified-prebuilds-defaults)
- **Classic, known pain:** a 2022 issue complained that "the entire time the prebuild is running, no new workspace can be opened", and asked to start from the last successful prebuild while noting the risk of an outdated git state in an older snapshot. — [gitpod-io/gitpod#5941](https://github.com/gitpod-io/gitpod/issues/5941)
- **Classic, internals:** workspace content (backups and snapshots) was handled by ws-daemon and content-service with GCS/Minio storage backends. A comment in the daemon proto mentions also using Kubernetes volume snapshots "to store\restore workspace content instead of GCS\tar". Source is mirrored repo docs, timeline unconfirmed. — [ws-daemon api proto (mirror)](https://cocalc.com/github/gitpod-io/gitpod/blob/main/components/ws-daemon-api/daemon.proto); [content-service memory-bank (mirror)](https://cocalc.com/github/gitpod-io/gitpod/blob/main/memory-bank/components/content-service.md)
- **Ona, what is snapshotted:** "Ona snapshots the Dev Container filesystem", including installed dependencies, built artifacts, downloaded assets and file changes. Before publishing, Ona clears the executor's SCM credential, environment token and Git identity. Snapshots are stored as volume snapshots in your cloud provider (backed by S3), and storage is billed on actual data, not volume size (50 GB used on a 100 GB volume is billed as 50 GB). — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md)
- **Ona, which hooks run:**
  - Run in the prebuild: `initializeCommand`, `onCreateCommand`, `updateContentCommand`, and tasks with the `prebuild` trigger.
  - Do not run in the prebuild: `postCreateCommand`, `postStartCommand`, `postAttachCommand`, and the `postDevcontainerStart`/`postEnvironmentStart`/`postMachineStart` tasks.
  - `prebuildRequiresSuccess: true` turns task failure into prebuild failure.

  — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md)
- **Ona, triggers / keying / staleness:**
  - Schedule (daily only; Enterprise) or manual (`ona prebuild trigger`). "Prebuilds cannot be triggered on every commit (coming soon)."
  - Environments use "the most recent successful prebuild that matches their environment class", best effort. "Only the most recent successful prebuild per environment class is used."
  - Prebuilds expire after 5 days.
  - On start, "Ona fetches the latest changes from the remote repository, which resets uncommitted or untracked files", so generated files must be gitignored or written outside the workspace.

  — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md). "a successful prebuild exists for the environment class and is less than 5 days old". Schedules are staggered by up to 30 minutes. Timeout is 5 min–2 h (default 1 h). Deleting a prebuild doesn't affect environments already created from it. — [Ona prebuilds management](https://ona.com/docs/ona/projects/prebuilds-management.md)
- **Ona, cost:** you pay compute during the prebuild. Typical runtime is 5–10 minutes per project per day, about 2% of total runtime in their 20-engineer example. — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md)
- **Ona, Dev Container image cache:**
  - Key = hash of the `devcontainer.json` contents + the referenced Dockerfile contents + the digest of an `image` referenced directly in devcontainer.json. Dockerfile `FROM` base images are *not* monitored.
  - Stored in ECR in your account, same region as the runner (`gitpod-runner-{runnerID}/projects/{projectID}/image-build`). Images expire after 30 days.
  - Project-scoped and shared by all users of the project.
  - Not supported on GCP runners or Docker Compose devcontainers. Lifecycle-hook output is not cached.

  — [Ona Dev Container image cache](https://ona.com/docs/ona/runners/devcontainer-image-cache.md). Prebuilds also populate the image cache. "Base snapshots" (AWS, Enterprise) are an org-wide cache of default-image data, and "A project prebuild takes precedence when one is available." — [Ona optimizing startup times](https://ona.com/docs/ona/configuration/devcontainer/optimizing-startup-times.md)
- **Ona, startup expectations:** optimized environments start in "1-3 minutes", against "10+ minutes" unoptimized. Prebuilds are "the single biggest optimization". The recommended strategy is one fresh environment per task, discarded afterwards. — [Ona optimizing startup times](https://ona.com/docs/ona/configuration/devcontainer/optimizing-startup-times.md)
- **Renaming:** Gitpod re-founded as Ona around September 2025 ("mission control for your personal team of software engineering agents"). Classic PAYG sunset on 2025-10-15. — [Gitpod is now Ona](https://ona.com/stories/gitpod-is-now-ona); [The Register](https://www.theregister.com/2025/09/03/gitpod_rebrands_as_ona/); [Gitpod Classic PAYG sunset](https://ona.com/stories/gitpod-classic-payg-sunset)

### Inferences
- Gitpod Classic's design is the closest historical analogue to "restore declared directories". It persisted exactly one declared directory (`/workspace`), keyed by commit ancestry plus a fingerprint of the Dockerfile and task definitions. That approach showed that anything outside the persisted directory (such as `~/.cache`, `~/.npm`, `~/go/pkg/mod`) has to be explicitly relocated or symlinked.
- Ona moved to whole-filesystem volume snapshots with coarse freshness (daily, 5-day TTL) and fixes freshness at start (`git fetch` + reset). An agent-sandbox platform could copy that pattern: restore stale-but-close state, then let `updateContentCommand` catch up incrementally.
- Ona's image-cache key ignores Dockerfile `FROM` base-image drift, which shows how easily a cache key can miss an input.

### Gaps
- No primary source found with measured Gitpod/Ona snapshot sizes or restore/download times. The "large snapshot download" pitfall was not documented in sources I could retrieve.
- The Ona docs do not say whether the snapshot covers the whole disk or only the workspace volume.

## Coder: persistent volumes, templates, prebuilt workspaces, envbuilder caching, shared caches

### Takeaway
Coder's default fast-restart mechanism is **Terraform-defined persistence**: compute is ephemeral (`count = start_count`) and a home volume/PVC persists for the workspace's lifetime. Its **prebuilt workspaces** (beta in v2.22, May 2025; GA around Launch Week, July 2025; Premium) are a **pool of fully provisioned workspaces** per template-version preset, owned by a `prebuilds` system user and **transferred** to the claiming user. Pools are reconciled continuously, replaced on new template versions, and can be invalidated manually or expired by TTL. Image-level caching for devcontainers comes from **envbuilder** (Kaniko), which keeps a registry-backed layer/image cache.

### Cited Findings
- **Persistence model:** "By default, all Coder resources are persistent". Binding a resource's `count` to `data.coder_workspace.me.start_count` (0 when stopped, 1 when started) makes it ephemeral. Most templates delete compute and keep volumes. A home volume "will survive until the Workspace is deleted or the template admin changes this resource block". Pitfall: naming persistent resources after mutable values (owner name, workspace name) can recreate and wipe them, so use `owner_id` / `id` and `lifecycle { ignore_changes = all }`. — [Coder resource persistence](https://coder.com/docs/admin/templates/extending-templates/resource-persistence)
- **Kubernetes plus Docker-in-Docker example (envbox template):** a PVC mounted at `/home/coder` (`sub_path = "home"`), plus PVC subpaths for the inner Docker cache (`/var/lib/coder/docker` from `cache/docker`) and the container cache (`/var/lib/coder/containers`). A sysbox `empty_dir` and host `/lib/modules` are also mounted. — [Coder registry: envbox template](https://registry.coder.com/templates/envbox). On Kubernetes, an image's `/home` is replaced by the PVC and everything else is ephemeral (community note, tested on Coder 1.19). — [bpmct/coder-home-directory](https://awesome.ecosyste.ms/projects/github.com%2Fbpmct%2Fcoder-home-directory)
- **Prebuilt workspaces, mechanics:**
  - A `prebuilds` block on a `coder_workspace_preset` sets the instance count (provider ≥ 2.4.1). A reconciliation loop maintains the pool.
  - Prebuilds are owned by the system user `prebuilds` (in the `Everyone` group) with random names. "Only its ownership distinguishes it as a prebuilt workspace."
  - A prebuild is claimable only after its agent reports `ready`. On claim, ownership moves to the user, the name changes and `terraform apply` re-runs with the new owner.

  — [Coder prebuilt workspaces](https://coder.com/docs/admin/templates/extending-templates/prebuilt-workspaces)
- **Prebuilt workspaces, invalidation / eviction:**
  - "Prebuilt workspaces are not updated after they are provisioned." A new template version replaces the old version's prebuilds.
  - Admins can invalidate a preset from the Prebuilds tab when an external dependency changes. This affects only unclaimed prebuilds.
  - `expiration_policy.ttl` deletes unclaimed prebuilds older than the TTL, and a cron `scheduling` block scales the pool.
  - Failed builds retry with backoff. Stopped prebuilds are left alone.

  — [Coder prebuilt workspaces](https://coder.com/docs/admin/templates/extending-templates/prebuilt-workspaces)
- **Prebuilt workspaces, caveats:**
  - Claim-time drift: owner or name changes can force replacement of immutable resources, so use narrow `ignore_changes`.
  - Quotas: the `coderprebuiltworkspaces` group defaults to quota 0.
  - Prebuild bursts can starve human jobs, so isolate them on a provisioner pool with an `is_prebuild` tag.
  - Metrics are `coderd_prebuilt_workspaces_*`.

  — [Coder prebuilt workspaces](https://coder.com/docs/admin/templates/extending-templates/prebuilt-workspaces)
- **Numbers / history:** beta with v2.22 (May 19, 2025). Provisioning takes "up to 15-20 minutes in complex cases" without prebuilds and "<1 minute" with them. Re-assignment including `terraform apply` "typically does not take longer than 30 seconds". Idle pooled workspaces still reserve CPU, memory and storage. — [Coder blog: prebuilt workspaces beta](https://coder.com/blog/coder-prebuilt-workspaces-beta). GA was listed in Launch Week 2025. — [Coder launch week: instant infrastructure](https://coder.com/blog/launch-week-2025-instant-infrastructure)
- **Envbuilder caching:**
  - *Layer caching*: layers are pushed to a remote registry, and later builds fetch matching layers instead of rebuilding.
  - *Image caching*: the whole image is cached, "skipping the build process completely", except post-build lifecycle scripts.
  - The `envbuilder_cached_image` Terraform resource clones the repo, dry-runs the build and checks the cache repo, returning an image digest if one is found.
  - "caching requires push access to a registry, and may require approval from relevant infrastructure team(s)."

  — [Coder: Envbuilder security and caching](https://coder.com/docs/@v2.35.3/admin/integrations/devcontainers/envbuilder/envbuilder-security-caching/). Env vars: `ENVBUILDER_CACHE_REPO`, `ENVBUILDER_LAYER_CACHE_DIR` (local), `ENVBUILDER_BASE_IMAGE_CACHE_DIR` (read-only, Kaniko-warmer-populated base images), `ENVBUILDER_GET_CACHED_IMAGE`, `ENVBUILDER_PUSH_IMAGE`. Coder reports a coder/coder build of 36 min uncached against 40 s cached (~98%). This came from a search-result summary of the envbuilder repo and was not re-read in full. — [coder/envbuilder](https://github.com/coder/envbuilder)

### Inferences
- Coder offers three orthogonal levers: (1) the per-workspace persistent home/PVC (warm across stop/start of *the same* workspace, never shared); (2) the prebuild pool (moves the latency off the critical path, but each pooled instance is single-use and holds resources while idle); (3) registry image/layer cache (shared, image layer only).
- The envbox template's PVC subpaths for the inner Docker daemon's `/var/lib/docker` are Coder's recommended way to keep DinD image caches warm across restarts of one workspace. They are per workspace, not shared.
- A Coder prebuild is a *pre-provisioned whole workspace*, not a snapshot, so it does not amortize work across runs. Every pooled instance redoes the full setup; it only hides the wait.

### Gaps
- No Coder doc found recommending a *shared* (multi-workspace, ReadWriteMany) PVC for package caches, or describing its concurrency or poisoning trade-offs.
- Could not confirm the exact Coder release in which prebuilt workspaces went GA.

## Other platforms: DevPod, Google Cloud Workstations, AWS

### Takeaway
DevPod's "prebuild" is just a **registry image tagged `devpod-<hash of devcontainer config>`**, and its maintenance status is uncertain. Google Cloud Workstations persists a **per-workstation persistent disk at `/home`** on an ephemeral VM, and gets speed from **quick-start pools** of VM plus disk (recycled every 12 h) and **image streaming**. AWS's CDE products (Cloud9, CodeCatalyst Dev Environments) are closed to new customers.

### Cited Findings
- **DevPod:** prebuilding is "building a ready-to-use docker image out of the `devcontainer.json`". `devpod build <repo> --repository ghcr.io/org/repo` pushes it. "DevPod will generate a hash in the form of `devpod-HASH` and use this as a tag". `devpod up --prebuild-repository …` or `customizations.devpod.prebuildRepository` looks up the hash tag and builds only if it is missing. Without credentials or a match, DevPod skips the repository. — [DevPod: prebuild a workspace](https://devpod.sh/docs/developing-in-workspaces/prebuild-a-workspace)
- **DevPod status:** the repo is not archived and its README still advertises prebuilds. — [loft-sh/devpod](https://github.com/loft-sh/devpod). A forum post reports a Loft representative saying the company is "focused on other things with no plans to continue at this time". This is secondhand and undated. — [Linux Containers forum](https://discuss.linuxcontainers.org/t/proof-of-concept-incus-compose/21455?page=3). The last indexed release was v0.6.15 (2025-03-10), per an aggregator. — [ecosyste.ms](https://awesome.ecosyste.ms/projects/github.com%2Floft-sh%2Fdevpod)
- **Google Cloud Workstations:**
  - A persistent disk "mounted to the `/home` folder", created at first start. The VM is temporary, but the service "retains the persistent disk so that it can be used in future workstation sessions". The disk is deleted with the workstation unless it is configured to be retained.
  - Scheduled disk snapshot policies for backups.
  - Optional pooling of VMs *and persistent disks* for faster startup. Unassigned pool members are "automatically deleted and recreated every 12 hours", and admins set `pool_size` to 0 and back to force a refresh after an image update.
  - Image streaming "typically reduces container image pull time from minutes to seconds".

  — [Cloud Workstations architecture](https://docs.cloud.google.com/workstations/docs/architecture)
- **AWS:** Cloud9 has been unavailable to new customers since 2024-07-25. — [Cloud9 document history](https://docs.aws.amazon.com/cloud9/latest/user-guide/history.html). CodeCatalyst is "no longer open to new customers". — [CodeCatalyst dev environment docs](https://docs.aws.amazon.com/codecatalyst/latest/userguide/devenvironment-create.md)

### Inferences
- DevPod's content-hash-tagged image in a registry is the simplest prebuild keying scheme. It is the model an engine could reuse for the image layer (`hash(devcontainer.json + Dockerfile + features)` as the tag).
- Cloud Workstations shows the "persistent home disk per user plus pooled fresh VMs" pattern. Its pools go stale against image tags until recycled, which is the same staleness problem as prebuild pools.

### Gaps
- Microsoft Dev Box (image definitions, team customizations) and other CDEs (Daytona, CodeSandbox VM snapshots, Eclipse Che/OpenShift Dev Spaces backups) were not researched within budget.

## Per-user vs per-repo sharing and security: can one user's prebuild leak into or poison another's?

### Takeaway
Every platform treats a prebuild as **repo/project-scoped, built under a non-user (or designated executor) identity, and given only repo/org/project secrets**. User secrets are excluded by design, which is why the spec forbids user-scoped work before `postCreateCommand`. Image caches are shared across a project's users. Ona limits who can *write* them (push credentials only during the initial build, pull-only afterwards) and warns that prebuild executors are "trusted publishers". No platform claims to scrub secrets that build commands copy into the filesystem.

### Cited Findings
- **Spec:** onCreate and updateContent "can only take advantage of repository and org scoped secrets or permissions". postCreate is where user-specific secrets apply. — [devcontainer.json reference](https://containers.dev/implementors/json_reference/)
- **Codespaces:** prebuild-required variables must be Codespaces repository or organization secrets. "Prebuilds cannot use any user-level secrets while building your environment". If the devcontainer requests other repositories' permissions, an admin must authorize them for prebuilds. — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds). Each codespace runs on its own newly built VM. Codespace tokens are scoped to the user's repo access, and dev-environment secrets aren't injected without write access. — [Security in GitHub Codespaces](https://docs.github.com/en/codespaces/reference/security-in-github-codespaces)
- **Ona prebuilds:**
  - Org and project secrets are available, user secrets are not. Secrets granted to a prebuild reach "every environment that consumes its snapshot".
  - Ona "doesn't inspect or remove credentials that build commands copy into project files or artifacts". Prebuild executors are trusted publishers of the filesystem.
  - Interactive access (SSH, terminals, editors, ports) is disabled in prebuild environments. SCM credential, environment token and Git identity are cleared before the snapshot is published.
  - The executor is the enabling user or a service account.

  — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md); [Ona prebuilds management](https://ona.com/docs/ona/projects/prebuilds-management.md)
- **Ona image cache:** project-scoped and shared by all project users. "Only the initial Dev Container build during environment creation can push to the cache." Rebuilds of existing environments only pull, and registry credentials are short-lived and scoped to the project's cache repo. User credentials or personal secrets must stay out of image layers, using build-time secret mounts. — [Ona Dev Container image cache](https://ona.com/docs/ona/runners/devcontainer-image-cache.md)
- **Gitpod Classic:** "Prebuilds are only available to organization members". Project env vars are visible in prebuilds. — [Gitpod Classic prebuilds](https://ona.com/docs/classic/user/configure/repositories/prebuilds)
- **Coder:** prebuilds are provisioned as the `prebuilds` system user and handed to the claimant, with ownership transfer and `terraform apply` re-run with the new owner. Quota is under a dedicated group. — [Coder prebuilt workspaces](https://coder.com/docs/admin/templates/extending-templates/prebuilt-workspaces). Envbuilder cache writes need registry push access. — [Envbuilder security and caching](https://coder.com/docs/@v2.35.3/admin/integrations/devcontainers/envbuilder/envbuilder-security-caching/)
- **Related risk:** Orca Security reported that Codespaces honours repo/PR-supplied VS Code and devcontainer config, which could enable command execution and secret theft. Microsoft called this by design, bounded by trusted-repository controls. — [SecurityWeek](https://www.securityweek.com/vs-code-configs-expose-github-codespaces-to-attacks/)

### Inferences
- The poisoning vector common to all of them: whoever can make the prebuild run arbitrary repo code (a push to a prebuild-enabled branch, or a devcontainer config change) publishes the filesystem every later user starts from. Ona states this outright ("trusted publishers"). Codespaces limits it by keying prebuilds to configured branches. Ona restricts cache *writes* to fresh initial builds.
- For per-run agent sandboxes, the safe analogue is to key any shared warm state at least per repository (or project) **and** per trust level of the source branch. Write it only from a controlled, non-interactive build step with no user credentials, then restore it read-only or copy-on-write into runs. An agent run that is itself untrusted should not be able to write back to a shared cache that other runs consume.

### Gaps
- No primary doc found on whether Codespaces prebuilds can be triggered from fork PR branches, or on what token permissions the prebuild Actions workflow gets.
- No documented incident of cross-user prebuild poisoning found.

## Measured or reported start-time improvements and pitfalls

### Takeaway
The reported wins are large: GitHub's monorepo went from about 45 min to about 10 s (prebuilt base image, prebuild templates, pools), and Coder from 15–20 min to under 1 min. Coder's envbuilder cache took a 36 min build to 40 s. Ona reports 1–3 min optimized against 10+ min unoptimized. The pitfalls recur across platforms: staleness against fast-moving branches, storage cost multiplied by regions times versions, idle-pool resource cost, single-environment-class matching, everything outside the persisted directory being lost, and cache keys that miss inputs.

### Cited Findings
- Each layer cut a different part of the startup time:
  - Shallow clone: 20 min → 90 s.
  - Nightly prebuilt base image: about 5 min creation.
  - Prebuilt pools: about 10 s.
  - Overall about 45 min → about 10 s.

  The 10 s target came from research suggesting people tolerate about 10 s of waiting before losing focus. — [GitHub engineering blog](https://github.blog/engineering/infrastructure/githubs-engineering-team-moved-codespaces/)
- Coder prebuilt workspaces: "up to 15-20 minutes" down to "<1 minute", with re-assignment ≤ about 30 s. — [Coder blog](https://coder.com/blog/coder-prebuilt-workspaces-beta)
- Envbuilder: 36 min uncached against 40 s cached for coder/coder (search summary of the repo). — [coder/envbuilder](https://github.com/coder/envbuilder)
- Ona: optimized 1–3 min against 10+ min. Prebuild cost is about 5–10 min/day per project (about 2% of runtime for 20 engineers). — [Ona optimizing startup](https://ona.com/docs/ona/configuration/devcontainer/optimizing-startup-times.md); [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md)
- Vanta reported onboarding going from two days to about a minute with Codespaces prebuilds. This is a vendor testimonial. — [GitHub blog GA post](https://github.blog/news-insights/product-news/prebuilding-codespaces-is-generally-available/)
- **Pitfalls:**
  - **Staleness:** Codespaces "config change" and "scheduled" triggers can miss new dependencies. — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds). Ona has no per-commit trigger, a 5-day TTL, and resets untracked files on start. — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md). Gitpod Classic users were blocked while a prebuild ran. — [gitpod#5941](https://github.com/gitpod-io/gitpod/issues/5941)
  - **Storage cost:** per region, per retained version. — [Configuring prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/configuring-prebuilds)
  - **Idle cost:** pooled workspaces reserve CPU, memory and storage. — [Coder blog](https://coder.com/blog/coder-prebuilt-workspaces-beta). Pooled VMs hold old pre-pulled images until they are recycled. — [Cloud Workstations architecture](https://docs.cloud.google.com/workstations/docs/architecture)
  - **Matching granularity:** one prebuild per environment class per runner. — [Ona prebuilds](https://ona.com/docs/ona/projects/prebuilds.md). A Codespaces prebuild exists only for the chosen regions. — [About prebuilds](https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds)
  - **Lost paths:** anything outside `/workspace` (Gitpod Classic) or `/workspaces` (Codespaces rebuild) is lost. — [Gitpod Classic prebuilds](https://ona.com/docs/classic/user/configure/repositories/prebuilds); [Codespaces rebuild](https://docs.github.com/en/codespaces/developing-in-a-codespace/rebuilding-the-container-in-a-codespace)
  - **Incomplete keys:** Ona's image cache does not track Dockerfile `FROM` base drift. — [Ona image cache](https://ona.com/docs/ona/runners/devcontainer-image-cache.md)
  - **Claim-time Terraform drift and provisioner queue starvation.** — [Coder prebuilt workspaces](https://coder.com/docs/admin/templates/extending-templates/prebuilt-workspaces)
  - **Docker cache disk growth:** Codespaces rebuilds can accumulate a large Docker cache. — [Codespaces rebuild](https://docs.github.com/en/codespaces/developing-in-a-codespace/rebuilding-the-container-in-a-codespace)

### Inferences
- **Prebuild a warm environment vs restore declared cache directories**, as the sources frame it:
  - *Warm-environment snapshots* (Codespaces templates, Ona volume snapshots) give the biggest single win ("single biggest optimization"). But they are coarse: keyed to repo, branch or env class, rebuilt on a cadence, stale between rebuilds, stored per region and per version, and anything a build command leaves behind (including copied credentials) is published to every consumer.
  - *Pools of pre-provisioned instances* (Coder prebuilds, Cloud Workstations pools, GitHub's internal pools) hide latency without sharing state across runs, and their cost is idle capacity.
  - *Declared-directory persistence* (Gitpod Classic's `/workspace`, Codespaces `/workspaces`, Coder/Workstations home PVCs, the envbox Docker-cache PVC subpaths) is more surgical, but every platform documents the same gotcha: tooling caches outside the declared path are silently lost unless relocated.
- For one-pod-per-run agent sandboxes, the platforms suggest a layered design:
  - **Image layer:** content-hashed prebuilt devcontainer image (DevPod / Ona image cache / `devcontainer build --push` + `cacheFrom`).
  - **Filesystem layer:** a repo-scoped, service-identity-written restore of declared cache directories. It is the direct analogue of what `onCreateCommand`/`updateContentCommand` produce, so it is refreshed by re-running `updateContentCommand` incrementally on top of a stale restore, as Ona's fetch-then-update does.
  - **User/run-specific work:** stays in `postCreateCommand`.

  This is synthesis, not a pattern any single source prescribes.

### Gaps
- No independent (non-vendor) benchmarks of prebuild restore times or snapshot sizes found.
- No published data on how often prebuilds are stale at use time, or on storage spend in practice.
