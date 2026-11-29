# Disk-level / volume-level caches in fast CI providers and on Kubernetes (as an alternative to tar archive caches)

Researched 2026-11-29. Vendor docs were read live; where a page gives no date, the date is unknown, and that is flagged. "Documented" means the provider's own docs describe the behaviour. "Claim" means a marketing number without published methodology.

## 1. Per provider: unit, how a job mounts it, commit-back rules, concurrency, eviction and limits

### Takeaway
The fast providers converge on one model. A cache is a keyed, named volume with a lineage of committed generations. Each job gets a private copy-on-write fork of the newest committed generation, mounted as a local ext4 filesystem. The fork is committed back only when the job ends cleanly, and the newest commit wins (last-writer-wins, no merge). Branch or PR jobs can read the cache, and an allow-list (usually the default branch) controls which jobs may write. Unused caches are evicted after 7 to 15 days. Nobody shares one live writable disk between concurrent jobs.

### Cited Findings

**Blacksmith (sticky disks; Docker layer cache built on them)**
- The unit is a keyed disk formatted ext4. "When a GitHub Action job requests a sticky disk, the last committed snapshot will be cloned and mounted into the runner at the specified path. Once the job completes, the sticky disk will be unmounted and committed for future invocations." — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- "Every job always works on its own isolated clone of the sticky disk — jobs never share a live disk." A job may use up to 5 sticky disks. Disks are "automatically evicted after 7 days of inactivity", and each mount refreshes the last-used time. Price is $0.50/GB/month. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- Storage: snapshots live "in a Ceph cluster on local NVMe drives". Runners reach it through "Storage Agents". The docs do not say whether it is RBD. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- Docker builds: "a separate sticky disk created per `cache-key`". The builder's state (layers and cache mounts) stays on a persistent disk. The commit at the end of the job "only runs if no other steps in the job have failed or been canceled". The cache is shared by every runner in a repository. With concurrent builds the policy is "Last Write Wins (LWW)", and "it may take a few runs until all the builds have their layers committed to the cache". — [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)
- Runners get "an ephemeral authentication token" and "do not have persistent credentials to the Ceph cluster". — [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)

**Namespace (Cache Volumes; caching for GitHub runners)**
- A Cache Volume is identified by a tag and sits on local NVMe. Each committed state is a "generation". The first request creates an empty generation, and later requests fork the newest committed one, giving each instance a private copy. A node that has not yet received the newest generation forks the newest one it holds, so a job can start from a slightly older state. — [Namespace docs: cache volumes](https://namespace.so/docs/architecture/storage/cache-volumes)
- The commit happens only when the instance exits with code 0, judged by the main process's exit code. A sub-command can fail and the job can still commit. The policy is "last write wins" with no merge step. — [Namespace docs: cache volumes](https://namespace.so/docs/architecture/storage/cache-volumes)
- Size is a requested minimum of free space, for example 50 GB. If the content outgrows it, that generation still commits but the next job starts empty (a "lineage reset"). Generations are evicted "after a grace period of inactivity", and the period is not stated. Billing is in GB-hours of the requested size while attached. — [Namespace docs: cache volumes](https://namespace.so/docs/architecture/storage/cache-volumes)
- For GitHub runners the minimum cache size is 20 GB. Separate toggles cover container images (layers and the unpacked form), a git mirror, toolchains and action archives, with presets for Bazel, Turborepo, Gradle and sccache. Caches are scoped by workspace, then runner profile, then repository. "All branches, including pull requests, can read the cache", and only allow-listed branches such as `main` persist changes. A job without commit rights edits its local copy and the edits are discarded. — [Namespace docs: GitHub Actions caching](https://namespace.so/docs/solutions/github-actions/caching)

**Depot (container builds; Depot Cache)**
- Each builder has a local NVMe SSD for the layer cache, 50 GB by default and configurable from 25 to 1000 GB. Each project is an isolated cache namespace that the whole team shares. Retention is 7, 14 or 30 days, and LRU eviction applies when the limit is reached. Autoscaling launches extra builders, each with "a copy of the layer cache". The docs do not say how those copies merge back. Fork PRs from open-source repos run on builders with no access to the project cache. — [Depot docs: container builds overview](https://depot.dev/docs/container-builds/overview)
- Storage history:
  - v1 used EBS (146 MB/s write, 150 MB/s read, 3,000 IOPS).
  - "Cache v2" moved to thin-provisioned Ceph on NVMe (900 MB/s write, 1,800 MB/s read, 30k write and 62k read IOPS), mounted "in much the same way as EBS". This was a 2023 changelog item. — [Depot blog: cache v2](https://depot.dev/blog/cache-v2-faster-builds); [Depot changelog 2023-07-17](https://depot.dev/changelog/2023-07-17-cache-storage-v2)
  - "Depot Metal", the newest platform, replaces Ceph and EBS. S3 is the durability layer for disk images and snapshots, and EC2 storage servers keep them on local NVMe and serve microVM disks to compute hosts over NVMe-oF/TCP, with RAM caching of block I/O. The post is undated. — [Depot blog: announcing Depot Metal](https://depot.dev/blog/announcing-depot-metal)
- Depot Cache, the remote cache for Bazel, Turborepo, Gradle, sccache and the Actions cache, is an artifact cache, not a volume. Retention is 14 days by default, size is 25 to 500 GB or unlimited, and overage is $0.20/GB. — [Depot docs: cache overview](https://depot.dev/docs/cache/overview)

**WarpBuild (snapshot runners)**
- `snapshot.key=<alias>` in `runs-on` boots the runner VM from the latest snapshot of that alias, and from the base image when there is none. The `WarpBuilds/snapshot-save@v1` action saves explicitly, wherever you put it, and the docs' examples save only on `main` or at the end of the run. Snapshots are deleted after 15 days and are supported only on WarpBuild Cloud Ubuntu runners. Boot "can be slower than the default runners and take 45-60s". The docs say nothing about concurrent saves. For public repos, a snapshot may be reachable through its alias from a PR workflow, so the docs recommend scrubbing `~/.ssh` and `~/.aws` and running `git clean -ffdx` before saving. — [WarpBuild docs: snapshot runners](https://warpbuild.com/docs/ci/snapshot-runners)

**RunsOn (sticky disks on EBS; Magic Cache on S3)**
- A sticky disk is a dedicated EBS volume. Its state is kept as EBS snapshots, billed on changed blocks. Before the job, RunsOn restores the latest compatible snapshot to a new volume and mounts it at `/mnt/runs-on/stickydisk` (ext4). On Fleet, the disk can become ready only after the job has started. — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/)
- "RunsOn snapshots a disk only after a clean unmount." A failed or cancelled job can still advance the cache if its post step writes the clean-unmount marker. A Spot interruption, crash or failed unmount keeps the last clean generation. — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/)
- Lineages are keyed by repository, lineage name, git ref, OS and architecture. A branch restores its own latest snapshot first, then falls back to the default branch's. PRs can use that fallback without writing back to the default branch. `sticky_save: false` makes a job restore-only, which suits matrix shards and PRs. With concurrent jobs, "the last clean completion becomes the newest snapshot". Lineages idle for more than 10 days are removed. — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/)
- Self-healing: below 5% free space or inodes at job start, all caches on the disk are reset and the job runs cold. There is a 15-minute ready timeout by default. Container jobs are not supported. RunsOn advises tying the disk name to the runner image, because restored binaries may not run on another image. — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/)
- RunsOn's own guidance is to try Magic Cache first, an S3 bucket in your VPC behind the stock `actions/cache`, and to use sticky disks only if that is still too slow. — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/); [RunsOn: Magic Cache](https://runs-on.com/caching/magic-cache/)
- The legacy `runs-on/snapshot` action, before v3.2.0, "kept a directory on an EBS volume, snapshotted at the end of the job and restored by the next one", using the runner's own IAM role. — [RunsOn: snapshots (legacy)](https://runs-on.com/caching/snapshots/)

**Buildkite hosted agents (cache volumes)**
- On Linux a cache volume is local NVMe formatted ext4, mounted at `/cache/bkcache` with subdirectories linked into step paths. On macOS it is a sparse bundle image. Each job gets "a private fork of the volume as it existed at the last committed version". On exit 0 the job's final state becomes the new parent ("last write" model), and the versions attached to a failed job are abandoned. — [Buildkite docs: cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- Volumes are scoped to a pipeline within a cluster, and each step can use one volume. Branches share a volume unless its name includes `${BUILDKITE_BRANCH}`. Size is 20 GB by default and minimum. Retention is "up to 14 days maximum from their last use", without guarantee. Attachment is "best-effort" based on locality and usage, and volumes "should not be relied upon as durable data storage". For deterministic image storage the docs recommend a registry. — [Buildkite docs: cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)

**actuated (Firecracker microVM runners)**
- The documented caching is service-based, not disk-based. A registry mirror (pull-through cache) runs on the agent host and is reached over the bridge from inside the microVM, and an S3-compatible store on each server or a regional server serves the Actions cache. The docs warn that jobs land on different hosts, "so there is no guarantee the cache is populated" when the cache runs on every server. — [actuated docs: registry mirror](https://docs.actuated.dev/tasks/registry-mirror); [actuated docs: local GitHub cache](https://docs.actuated.dev/tasks/local-github-cache/); [Alex Ellis: Blazing fast CI with MicroVMs](https://blog.alexellis.io/blazing-fast-ci-with-microvms/)

**Ubicloud**
- The "transparent cache" is an accelerated backend for the stock Actions cache, Docker layer caching included, on by default. Ubicloud claims 4x faster downloads and 3x faster uploads: its blog table shows GitHub at 20-25 MB/s and Ubicloud at 80-100 MB/s down and 60-80 MB/s up. Caches unused for 7 days are removed, and runners are clean, ephemeral VMs. This is an archive cache, not a volume. — [Ubicloud docs: cache](https://ubicloud.com/docs/github-actions-integration/ubicloud-cache); [Ubicloud blog: transparent cache](https://ubicloud.com/blog/github-actions-transparent-cache); [Ubicloud changelog Dec 2024](https://ubicloud.com/docs/changelog/2024-12)

### Inferences
- Four providers implement the same semantics independently: Blacksmith, Namespace, Buildkite and RunsOn. A job forks the last committed generation, the fork commits on clean exit, the newest commit wins, and writes can be restricted to the default branch. That makes it a well-trodden design to copy rather than invent.
- Two families exist:
  - Local-NVMe and Ceph COW forks (Blacksmith, Namespace, Buildkite, Depot). The fork is near-instant, but a fork on a node without the data is a miss or an older generation.
  - Cloud-snapshot restores (RunsOn EBS, WarpBuild VM snapshots). These work anywhere in the region but pay for restore and lazy-load.
- actuated and Ubicloud chose network caches (registry mirror, S3) over disk forks. Local services are a viable middle ground.

### Gaps
- No provider documents its fork mechanism at block level: Ceph RBD clone, dm-thin, or a reflink filesystem. Blacksmith says "Ceph cluster" and "block-level snapshot" without naming RBD.
- Namespace's eviction grace period and maximum sizes are unpublished.
- WarpBuild's behaviour under concurrent saves to one alias is undocumented.
- I found no public docs on WarpBuild's non-snapshot cache internals; its cache appears to be an archive or S3 backend, but that is unconfirmed.
- I could not find an actuated engineering post on disk-level caching. Its documented approach is mirrors and S3.

## 2. Sticky disk semantics in detail (Blacksmith, compared with RunsOn's sticky disks)

### Takeaway
A Blacksmith sticky disk is a per-key ext4 volume in an NVMe-backed Ceph cluster. A job mounts a clone of the last committed snapshot, and at job end the disk is unmounted and snapshotted back. Docker builder disks commit only if no step failed or was cancelled. Concurrent jobs each get their own clone, and the last commit wins. By default any job in the repository, PRs included, can commit; "Branch Protection" restricts commits to default-branch push, schedule and dispatch jobs. Attach takes 2-4 s and commit 1-2 s, independent of size.

### Cited Findings
- Clone-on-mount, commit-on-unmount, per key, ext4, up to 5 per job, evicted after 7 days idle. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- "Disks are shared across all workflow runs in a repository by default, so a `pull_request` job can commit changes that later runs hydrate from." With Branch Protection on, "only `push`, `schedule`, or `workflow_dispatch` jobs on the default branch commit". Other jobs hydrate, and their clone is discarded without failing the job. This also covers Docker layer caches and git mirrors. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- The generic sticky-disk page does not say whether a failed job commits. The Docker-builder page says the commit "only runs if no other steps in the job have failed or been canceled". — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md); [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)
- Attach costs 2-4 s and commit 1-2 s, "regardless of state size, including a commit after about 1GiB of fresh state", which took 2 s "because it's a block-level snapshot, not an upload". Blacksmith blog, dated 2026-07-31. — [Blacksmith: The physics of Docker build caching](https://www.blacksmith.sh/blog/the-physics-of-docker-build-caching)
- In container jobs the container needs `--privileged`, `sudo` and Blacksmith env vars (`VM_ID`, `BLACKSMITH_STICKYDISK_TOKEN`…) to mount and format the disk. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- Deletion is through the dashboard (needs write access to the repo), `useblacksmith/stickydisk-delete`, or `blacksmith stickydisk delete`. A deleted key is re-created on the next mount. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- RunsOn's variant differs on three points:
  - Commit is gated on a clean unmount, not on job success.
  - Lineages are per git ref, with fallback to the default branch.
  - Restore goes through EBS snapshot to a new volume, with lazy-init or a provisioned initialization rate.

  — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/)

### Inferences
- The two commit gates differ in what they protect. "Commit on success" (Blacksmith Docker, Namespace, Buildkite) keeps a half-written cache from a failed job out of the lineage, but loses useful warm-up from jobs that fail late. "Commit on clean unmount" (RunsOn) keeps more warm state but trusts the filesystem rather than the job outcome. An AI-agent run that "fails" (the agent gave up) has usually still built a valid dependency cache, which argues for RunsOn-style clean-unmount gating plus a write allow-list.
- Size-independent commit (a block snapshot) is the decisive advantage over tar upload. It makes commit cheap enough to do on every run.

### Gaps
- Blacksmith does not document whether a generic (non-Docker) sticky disk commits after a failed job, or how two simultaneous commits are ordered beyond "last write wins" on the Docker page.
- Blacksmith does not publish its maximum disk size.

## 3. Docker layer caching on persistent disks versus registry or export caches

### Takeaway
Keeping BuildKit's or dockerd's state on a persistent or forked disk avoids the per-build serialize, upload, download and import of layer blobs that `type=gha`, `type=registry` and `type=inline` require. Blacksmith's own measurements (vendor, July 2026) show persistent state beating export backends by 10-30x on warm and change builds. In one dependency-change case the GHA export backend was slower than no cache at all: 164 s, against 19 s with no cache and 3.6 s with persistent state. Registry caching remains the portable, multi-reader-safe option, and Buildkite recommends a registry for deterministic image storage.

### Cited Findings
- Export caches (`type=gha`, `type=registry`, `type=inline`) serialize layer blobs on every build, and that transfer is the overhead a persistent builder disk avoids. — [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)
- Rust project, dependency change: mounts on persistent builder state took 3.6 s, the GHA cache backend 164 s, no cache 19 s. "the export backend was 8x slower than doing nothing, because it paid to import and export layers that the change invalidated anyway". Export backends cost "20–90 seconds of import/export per job". Persistent state wins by 10–30x on warm, source-change and dependency-change phases. On a first build with a new key, the sticky disk took 83 s against 85 s with no cache, so a cold key gains nothing. — [Blacksmith: The physics of Docker build caching (2026-07-31)](https://www.blacksmith.sh/blog/the-physics-of-docker-build-caching). These are vendor benchmarks; the full matrix is published only as an image.
- In the same post, an org-wide image store gave a 3.34 GB image "pull" in about 0.9 s, against about 129 s for builder → registry push → pull. That compares an image store with a registry round trip, not with the `type=registry` cache backend. — [Blacksmith: The physics of Docker build caching](https://www.blacksmith.sh/blog/the-physics-of-docker-build-caching)
- The GitHub Actions cache API supports "up to 10 GB for your entire repository", and network transfer "often negates any performance benefits". Depot builders have "a persistent NVMe cache disk that is up to 500 GB". The page is undated. — [Depot blog: Docker layer caching in GitHub Actions](https://depot.dev/blog/docker-layer-caching-in-github-actions)
  - RunsOn's Magic Cache page now prices a GitHub cache "with capacity raised to 50 GB", which suggests the 10 GB limit is no longer fixed. — [RunsOn: Magic Cache](https://runs-on.com/caching/magic-cache/)
- BuildKit garbage collection on the Blacksmith disk is time-based: "actively used layers are kept regardless of total cache size". Depot instead applies LRU at a storage limit and retention windows. — [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds); [Depot docs: container builds](https://depot.dev/docs/container-builds/overview)
- Buildkite: when a cache volume misses, commands like `docker pull` fall back to a slower source such as Docker Hub. For deterministic OCI image storage, use an internal registry. — [Buildkite docs: cache volumes](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- ARC (legacy RunnerSet) persists `/var/lib/docker` through `volumeClaimTemplates`, so "ARC maintain[s] a pool of PVs that are reused across runner pods". A PV "becomes `Available` only after some time after the previous runner pod that was using the PV terminated". Caching shows a benefit only after PVs cycle through the pool. On NVMe, "the disk will fill up over time and disk space will not be freed until the node is removed". — [ARC docs: using custom volumes](https://github.com/actions/actions-runner-controller/blob/master/docs/using-custom-volumes.md)
- Docker: "Make sure you use a dedicated directory for each daemon". Two daemons sharing a data directory, for example over NFS, cause hard-to-diagnose errors. — [Docker docs: daemon configuration](https://docs.docker.com/engine/daemon/)
  - An ARC issue reports a shared EFS-backed docker cache across job pods not working. — [ARC issue #3303](https://redirect.github.com/actions/actions-runner-controller/issues/3303)

### Inferences
- For DinD, the cacheable unit is the daemon's whole data-root (`/var/lib/docker`: image store, overlay2 layers, BuildKit cache). It can never be shared live between two daemons, so the only correct cross-run pattern is fork-per-run with commit-back, or a PV pool with exclusive use, which is what ARC does. That matches the providers' private-fork model.
- A registry cache, or a pull-through mirror as in actuated, is still worth keeping as the fallback on a volume miss, and as the mechanism for sharing across zones or nodes.

### Gaps
- No independent, non-vendor benchmark of `type=registry` against a persistent local BuildKit state was found. The 10-30x figure is Blacksmith's.
- The Docker docs page did not discuss forking a data-root with a block-level COW snapshot, which is safe in principle only after the daemon stops or the filesystem is frozen.

## 4. Kubernetes: CSI VolumeSnapshot and PVC clone support across drivers, clone speed, zone limits, cost and gotchas

### Takeaway
Kubernetes offers two primitives: a PVC `dataSource` naming a PVC (clone) or a VolumeSnapshot (restore). Both must be in the same namespace, since cross-namespace data sources are still alpha. Driver behaviour splits three ways:
- Instant COW, node-local: OpenEBS ZFS, TopoLVM and OpenEBS LVM on thin pools, Longhorn V2 linked-clone.
- Instant COW, network: Ceph RBD layering, which needs clone-depth management.
- Full copy or lazy hydration: Longhorn full-copy, EBS snapshot restore and EBS Volume Copies, GCE PD clones.

EBS is the worst fit for per-run fan-out. Its Volume Copies allow one in-progress copy per source and 5 per region, and snapshot restores lazy-load from S3 unless you pay for a provisioned initialization rate or Fast Snapshot Restore.

### Cited Findings

**Kubernetes core**
- A clone must be in the same namespace as its source, with the same VolumeMode and at least the source's size. It works only with CSI dynamic provisioners that implement it. "The source PVC must be bound and available (not in use)." A different StorageClass is allowed by the core docs. The clone is independent of its source afterwards. — [Kubernetes docs: CSI volume cloning](https://kubernetes.io/docs/concepts/storage/volume-pvc-datasource/)
- `CrossNamespaceVolumeDataSource` is still alpha (since 1.26), off by default, and needs the gate on kube-apiserver, kube-controller-manager and csi-provisioner. — [Kubernetes docs: volume populators and data sources](https://kubernetes.io/docs/concepts/storage/volume-populators-and-data-sources/); [Kubernetes feature gates](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/index/); [KEP-3294](https://kep.k8s.io/3294)

**AWS EBS**
- Volume Copies ("Volume Clones", launched October 2025):
  - A copy is crash-consistent, created immediately and attachable once `available`, but blocks copy from the source in the background.
  - During initialization, performance is the lowest of 3,000 IOPS and 125 MiB/s, the source's provisioned performance, and the copy's.
  - Initialization takes "up to 6 hours" for the first TiB.
  - "You can create only one volume copy from a source volume at a time. You can create subsequent copies of the same source volume only once the previous volume copy has been fully initialized." At most 5 copies may be in progress per region (`CopyVolumesLimitExceeded`).
  - The copy must be in the same AZ.
  - Cost is a one-time charge on the data written to the source, plus normal volume pricing.

  — [AWS EBS docs: copy a volume](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-copying-volume.html); [AWS What's New Oct 2025](https://aws.amazon.com/about-aws/whats-new/2025/10/amazon-ebs-volume-clones-instant-volume-copies); [InfoQ](https://www.infoq.com/news/2025/10/aws-ebs-volume-clones)
  - Cross-account copies were added in September 2026. — [AWS What's New Sep 2026](https://aws.amazon.com/about-aws/whats-new/2026/09/ebs-volume-clones-cross-account-copy/)
- Snapshot restore (lazy loading):
  - Blocks are downloaded from S3 on demand, so a restored volume "might experience increased I/O latency and decreased performance" until every block is written.
  - Fixes: a Provisioned Rate for Volume Initialization of 100–300 MiB/s, billed per GiB of snapshot data, within 10% of the requested rate 99% of the time, and supported for EBS CSI-created volumes. Example: 10 GiB of data at 300 MiB/s takes about 34 s, also when 10 volumes restore concurrently.
  - A regional quota caps the cumulative rate at 5,000 MiB/s, and a request fails when it is exceeded or capacity is short.
  - Manual pre-warming with `dd` or `fio` takes "several minutes up to several hours".
  - The provisioned rate and FSR are not supported for volume copies.

  — [AWS EBS docs: initialize volumes](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-initialize.html)
- Fast Snapshot Restore:
  - A volume created from it is fully initialized at creation.
  - It is enabled per snapshot and AZ, limited to 5 snapshots per region, and must be re-enabled on every new snapshot.
  - It costs $0.75 per hour per snapshot per AZ, minimum one hour, which is $540/month for one snapshot in one AZ.
  - Credit buckets limit how many volumes restore at full performance.

  — [AWS EBS docs: fast snapshot restore](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-fast-snapshot-restore.html)
- RunsOn's EBS price example: a 10-minute restored disk costs about $0.0031 with lazy-init and about $0.0271 at 200 MiB/s provisioned init. Snapshot retention is about $0.50/month per 10 GiB. When quota is unavailable, RunsOn falls back to lazy-init with a warning. — [RunsOn docs: sticky disks](https://runs-on.com/docs/runners/capabilities/sticky-disks/)
- EBS CSI: AWS says Volume Clones "integrate with the Amazon EBS CSI driver". I could not confirm which driver release implements PVC-to-PVC `dataSource` cloning; the pkg.go.dev feature lists name snapshots, resize and modification but not cloning. — [InfoQ](https://www.infoq.com/news/2025/10/aws-ebs-volume-clones); [aws-ebs-csi-driver on pkg.go.dev](https://pkg.go.dev/github.com/kubernetes-sigs/aws-ebs-csi-driver@v1.63.1)

**GCE PD (GKE)**
- Cloning needs the PD CSI driver at v1.4.0 or later. The source and clone must be in the same namespace and use the same StorageClass. A zonal clone must be in the source's zone; a zonal-to-regional clone must have one replica zone matching. The page does not describe clones as snapshot-based, and gives no speed or pricing. — [GKE docs: volume cloning](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/persistent-volumes/volume-cloning)

**Ceph RBD (Rook / ceph-csi)**
- RBD layering makes COW clones of a protected snapshot. A clone reads through to its parent. Flattening copies the parent's data in, and its time "increases with the size of the snapshot". — [Ceph docs: RBD snapshots and layering](https://docs.ceph.com/en/latest/rbd/rbd-snapshot/)
- ceph-csi implements a PVC clone and a snapshot through temporary snapshots and clones (clone format 2, `layering,deep-flatten`). It enforces soft and hard chain-depth limits by queueing background flattens. At hard limit minus 2, a clone or restore returns ABORT until the flatten finishes. A `maxsnapshotsonimage` cap triggers a ResourceExhausted error. Deleted images go to RBD trash. — [ceph-csi design: rbd snap/clone](https://github.com/ceph/ceph-csi/blob/devel/docs/design/proposals/rbd-snap-clone.md)

**Longhorn**
- Full-copy clones copy the data, so their time scales with volume size. Linked-clone exists only on the V2 (SPDK) engine and uses COW lvols. It allows only one replica, cannot itself be a clone source, and is recommended for short-lived use. — [Longhorn docs: CSI volume clone](https://longhorn.io/docs/latest/snapshots-and-backups/csi-volume-clone/); [SUSE docs: V2 volume clone](https://documentation.suse.com/cloudnative/storage/latest/en/longhorn-system/v2-data-engine/features/volume-clone.html)

**TopoLVM**
- Snapshots need an LVM thin pool you create yourself, plus a thin device class and the external-snapshotter. A restore uses `dataSourceRef` to a VolumeSnapshot. The doc does not cover PVC cloning. — [TopoLVM docs: snapshot and restore](https://github.com/topolvm/topolvm/blob/main/docs/snapshot-and-restore.md)

**OpenEBS LocalPV-ZFS and LVM**
- ZFS-LocalPV supports snapshot, restore and clone. A PVC clone is made by "creat[ing] an internal snapshot on the source volume ... and then creates the clone from that snapshot". The clone "will also be there on the same node where the original PV is there", in the same zpool. PVs carry node affinity. — [openebs/zfs-localpv clone.md](https://github.blesdmm.dns-dynamic.net/openebs/zfs-localpv/blob/develop/docs/clone.md) (mirror of the official repo file); [zfs-localpv FAQ](https://github.com/openebs/zfs-localpv/blob/develop/docs/faq.md); [zfs-localpv on pkg.go.dev](https://pkg.go.dev/github.com/openebs/zfs-localpv@v1.1.0)
- LVM-LocalPV lists snapshot and clone, but its limitations say "Restore from snapshot of thick volume is not supported" and "Clone of a volume from volume is not supported". — [openebs/lvm-localpv README](https://github.com/openebs/lvm-localpv/blob/develop/README.md)

### Inferences
- For "one sandbox pod per run, fork a warm base volume", node-local COW is the closest analogue to Namespace, Blacksmith and Buildkite: ZFS clones, or TopoLVM thin snapshots restored with `dataSourceRef`. A clone costs O(metadata) and is instant. The catch is locality: the run pod must be scheduled onto the node holding the base, or it misses. The design then needs a per-node base, or accepted misses, exactly as Namespace documents.
- Ceph RBD gives instant COW from any node, but it is network block storage at a throughput cost, and it needs clone-chain management. Depot moved off Ceph to NVMe-oF for its latest platform.
- On EKS with EBS:
  - Volume Copies cannot fan out: one in-flight copy per source, 5 per region.
  - The per-run path would be snapshot-restore: lazy first reads, or about $0.003-0.03 per restore for a provisioned rate, or FSR at $540 per snapshot-AZ per month, which suits only a hot base snapshot.
  - Commit-back would be "snapshot the run's volume at a clean unmount". This is the RunsOn sticky-disk design, and RunsOn still advises trying an S3 archive cache first.
- The core rule that a clone source must not be in use does not block the "fork the committed base" pattern, because the base generation is never mounted. You clone from a VolumeSnapshot of it, or from an idle PVC.

### Gaps
- Azure Disk CSI clone and snapshot behaviour was not researched within the tool budget.
- I found no measured clone latency for ZFS-LocalPV, TopoLVM or RBD, and none for GCE PD clone speed or pricing.
- ceph-csi's default clone-depth values were not confirmed from a primary source. From memory they are soft 4, hard 8 and 450 snapshots per image; this is unverified.
- It is unconfirmed whether the EBS CSI driver implements `dataSource: PersistentVolumeClaim` through CopyVolumes.
- EBS snapshot quotas and API rate limits (CreateSnapshot and CreateVolume throttling) were not pulled.

## 5. Reported performance: restore time, hit rates, comparison to actions/cache

### Takeaway
Volume forks restore in seconds regardless of size, while archives scale with size over the network. Blacksmith documents 3 s to access a 6 GB sticky disk, against about 1 min 6 s from the GitHub Actions cache at about 90 MB/s and about 15 s from its own archive cache at about 400 MB/s. Hit rate is the weak spot of node-local volumes: every provider says hit rates "start lower and improve" and treats a miss as normal. Most other numbers are vendor claims without methodology.

### Cited Findings
- For 6 GB, Blacksmith's table gives GitHub Actions Cache at 90 MB/s and about 1 min 6 s, Blacksmith's archive cache at 400 MB/s and about 15 s, and sticky disks at "3 seconds". This is vendor documentation. — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md)
- Sticky disk attach takes 2–4 s and commit 1–2 s, independent of size. Export-cache import and export take 20–90 s per job. — [Blacksmith blog (2026-07-31)](https://www.blacksmith.sh/blog/the-physics-of-docker-build-caching)
- Blacksmith customers report "2x to 40x" faster builds (self-reported). Depot claims "up to 40x faster", citing a PostHog benchmark. Both are marketing. — [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds); [Depot docs](https://depot.dev/docs/container-builds/overview)
- Ubicloud's archive cache runs at 80-100 MB/s download and 60-80 MB/s upload, against 20-25 MB/s for GitHub (vendor table). — [Ubicloud blog](https://ubicloud.com/blog/github-actions-transparent-cache)
- RunsOn's S3 Magic Cache sample job: "8184 downloads (3.2 GB, peak 1.1 GB/s)". — [RunsOn: Magic Cache](https://runs-on.com/caching/magic-cache/)
- WarpBuild snapshot-runner boot takes 45–60 s, slower than default runners. — [WarpBuild docs](https://warpbuild.com/docs/ci/snapshot-runners)
- Namespace provisions with "close to zero impact on startup latency" and accepts occasional misses rather than delays. Hit rates improve as more jobs spread data across the fleet. No figures are given. — [Namespace docs: cache volumes](https://namespace.so/docs/architecture/storage/cache-volumes); [Namespace docs: GitHub caching](https://namespace.so/docs/solutions/github-actions/caching)
- Buildkite: "Volumes used frequently with relatively static data hit more often". — [Buildkite docs](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- EBS restore with a provisioned rate initializes 10 GiB in about 34 s at 300 MiB/s. A default lazy restore has an unpredictable completion time. — [AWS EBS docs: initialize](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-initialize.html)
- Depot's storage: EBS gave about 146-150 MB/s and 3k IOPS; Ceph on NVMe gave 900/1,800 MB/s and 30k/62k IOPS (initial stress tests). Its Metal microVMs start in "sub-second" time against "under 10s" for EC2 hosts. — [Depot blog: cache v2](https://depot.dev/blog/cache-v2-faster-builds); [Depot Metal](https://depot.dev/blog/announcing-depot-metal)

### Inferences
- For a multi-GB devcontainer plus DinD image store, an archive costs size divided by throughput for restore, plus extraction, plus compression and upload on save. At 100-400 MB/s that is about 15 s to 1 min or more per 6 GB, and the cost grows with cache bloat. A COW fork costs a few seconds at any size, and commit is a metadata snapshot. The volume approach wins when the cache is large and the hit rate is high. It loses when misses are frequent, for example many nodes and cold base copies, or with EBS lazy loading.

### Gaps
- No independent third-party benchmark of volume forks against `actions/cache` was found. Every number above comes from a vendor.
- No provider publishes hit-rate statistics.

## 6. Pitfalls: cache bloat, concurrent-writer corruption, stale state leaking, security of untrusted jobs

### Takeaway
Providers handle these risks the same way:
- Private forks, so there is never a shared live writer.
- Commit on clean exit or unmount only.
- Last-writer-wins, accepting lost updates.
- Write allow-lists for the default branch, so untrusted PRs read but never write.
- Size and inode guards that reset the lineage.
- Idle eviction after 7 to 15 days.

Their remaining warnings are that PR jobs and other branches can read anything in a shared cache, and that long-lived disks bloat.

### Cited Findings
- **Concurrent writers.** Every provider forks per job ("jobs never share a live disk"), so there is no corruption from concurrent writers, only lost updates under last-writer-wins. Blacksmith's Docker cache "may take a few runs until all the builds have their layers committed". — [Blacksmith docs: sticky disks](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md); [Blacksmith docs: Docker builds](https://docs.blacksmith.sh/blacksmith-caching/docker-builds); [Namespace docs](https://namespace.so/docs/architecture/storage/cache-volumes)
  - Docker forbids two daemons on one data-root. — [Docker docs](https://docs.docker.com/engine/daemon/)
- **Partial or failed state.** Namespace and Buildkite discard a fork whose job exited non-zero. Namespace checks only the main process exit code, so a failed sub-command can still commit. RunsOn keeps the last clean generation after a crash or Spot interruption. — [Namespace docs](https://namespace.so/docs/architecture/storage/cache-volumes); [Buildkite docs](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes); [RunsOn docs](https://runs-on.com/docs/runners/capabilities/sticky-disks/)
- **Cache bloat.**
  - Namespace: content beyond the size commits, then the next job starts empty (lineage reset).
  - RunsOn: below 5% free space or inodes, every cache on the disk resets.
  - Depot: LRU at the limit, with retention windows.
  - Blacksmith's BuildKit GC keeps active layers "regardless of total cache size".
  - ARC NVMe: "the disk will fill up over time and disk space will not be freed until the node is removed".
  - Buildkite: the actual size is the last used size plus the requested size.

  — [Namespace docs](https://namespace.so/docs/architecture/storage/cache-volumes); [RunsOn docs](https://runs-on.com/docs/runners/capabilities/sticky-disks/); [Depot docs](https://depot.dev/docs/container-builds/overview); [Blacksmith Docker docs](https://docs.blacksmith.sh/blacksmith-caching/docker-builds); [ARC docs](https://github.com/actions/actions-runner-controller/blob/master/docs/using-custom-volumes.md); [Buildkite docs](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Stale state leaking.**
  - ARC: persistent volumes "leave data behind between 2 different jobs"; persistent runners make builds non-deterministic.
  - RunsOn: restored binaries may not run on a different runner image, so tie the disk to the image.
  - WarpBuild recommends `git clean -ffdx` and removing `~/.ssh` and `~/.aws` before a snapshot.

  — [ARC docs](https://github.com/actions/actions-runner-controller/blob/master/docs/using-custom-volumes.md); [RunsOn docs](https://runs-on.com/docs/runners/capabilities/sticky-disks/); [WarpBuild docs](https://warpbuild.com/docs/ci/snapshot-runners)
- **Security of untrusted writers.**
  - Blacksmith: a `pull_request` job can commit by default; Branch Protection limits commits to the default branch.
  - Namespace: commit allow-list per branch.
  - RunsOn: PRs fall back to default-branch snapshots without writing back, and `sticky_save: false` exists.
  - Depot: fork PRs get no cache access.
  - Buildkite: a job on one branch "can read or overwrite data that another branch's job wrote, so don't store anything sensitive".
  - WarpBuild: on public repos, a PR may reach a snapshot through its alias.

  — [Blacksmith docs](https://docs.blacksmith.sh/blacksmith-caching/dependencies-sticky-disks.md); [Namespace docs](https://namespace.so/docs/solutions/github-actions/caching); [RunsOn docs](https://runs-on.com/docs/runners/capabilities/sticky-disks/); [Depot docs](https://depot.dev/docs/container-builds/overview); [Buildkite docs](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes); [WarpBuild docs](https://warpbuild.com/docs/ci/snapshot-runners)
- **Credential isolation for the storage plane.**
  - RunsOn's sticky-disk isolation is on by default and strips EBS volume and snapshot permissions from runner roles; with it off, "job code can read, write, and delete other repositories' sticky-disk volumes and snapshots in the same stack".
  - Blacksmith gives runners only an ephemeral token, with no Ceph credentials.

  — [RunsOn docs](https://runs-on.com/docs/runners/capabilities/sticky-disks/); [Blacksmith Docker docs](https://docs.blacksmith.sh/blacksmith-caching/docker-builds)
- **Durability.** Buildkite says volumes "should not be relied upon as durable data storage", and attachment is best-effort. — [Buildkite docs](https://buildkite.com/docs/pipelines/hosted-agents/cache-volumes)
- **Operational limits on Kubernetes.**
  - Ceph clone-depth aborts and flattens. — [ceph-csi design](https://github.com/ceph/ceph-csi/blob/devel/docs/design/proposals/rbd-snap-clone.md)
  - EBS copies: one in progress per source, 5 per region. — [AWS docs](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-copying-volume.html)
  - FSR: 5 snapshots per region. — [AWS FSR docs](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-fast-snapshot-restore.html)
  - Longhorn linked clones: single replica, and a linked clone cannot be cloned again. — [Longhorn docs](https://longhorn.io/docs/latest/snapshots-and-backups/csi-volume-clone/)
  - ZFS clones stay on the source's node. — [zfs-localpv clone.md](https://github.blesdmm.dns-dynamic.net/openebs/zfs-localpv/blob/develop/docs/clone.md)

### Inferences
- **For an AI-agent run, commit-back is riskier than in CI.** The agent runs arbitrary commands, and with take-over a human may also run them, inside a workspace that would become the next run's base. Two rules follow, and a sketch of the resulting flow is below.
  - Commit only from a trusted, engine-controlled step. That means after the agent session ends, from a known-clean subset of paths (dependency caches, the image store), not the whole workspace or home directory.
  - Gate commits by the project's default branch or an explicit "cache-writer" run kind, the way providers gate on the default branch.
  - Possible flow: base generation → VolumeSnapshot → per-run clone PVC → run → optional commit by snapshotting the run PVC, then promoting it to base under last-writer-wins.
- **Secrets.** Anything written into the cached data-root, such as registry credentials in `~/.docker/config.json` or git credentials, leaks to every later run that forks it. WarpBuild's scrub list is the model to follow.
- **Bloat control has to be built in.** A size or inode threshold should reset the lineage (RunsOn, Namespace). BuildKit and Docker GC should run before commit. A whole data-root that accumulates per-run images grows without bound.
- **Keep a fallback.** A miss on a node without the base, or lazy-load on EBS, should degrade to a cold start, plus a registry mirror for images. It must never fail the run, which is how Buildkite and Namespace treat misses.

### Gaps
- No published post-mortems of cache poisoning through sticky disks or cache volumes were found. The risk is documented only as warnings.
- No provider documents how it checks a committed volume's consistency, such as an fsck or a freeze before the snapshot. RunsOn uses a clean-unmount marker; the others do not say.
