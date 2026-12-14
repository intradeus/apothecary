# Sandboxes reserve their full size and wait for capacity

## Why

With machines added to the cluster as worker nodes, the scheduler decides
where each sandbox goes, and it places a pod by its requests alone. A
sandbox sized 8 CPU requested 2 (a quarter of its limit), so four "8-CPU"
sandboxes landed on 8 cores. And a cluster with no room left a sandbox pod
Pending for the whole 5-minute ready wait, then failed the run, while the
engine's own limit (`MaxConcurrentRuns`) counts runs, not CPU or memory.

This corrects `2026-11-22-sandbox-sizes-are-an-admin-policy-and-a-project-setting.md`
on "CPU is requested at a quarter of it": that is now one of two modes, and
not the default.

## What now

- **CPU reservation is an instance setting** (`SandboxPolicy.CPUReservation`,
  System → Limits, migration `0024_sandbox_cpu_reservation.sql`):
  - *strict*, the default and the zero value: a sized sandbox's CPU request
    equals its limit;
  - *shared*: the old quarter (`cpuRequestShare`), with its 100m floor.

  Memory is requested at its limit in both. A field the size leaves unset
  and a ceiling limits is still requested at a floor (100m CPU, 1 GiB
  memory) in both: a ceiling is never reserved. Kubernetes adds a runtime
  class's overhead (kata: 250m, 320 MiB) on top; the Limits help says so.
  **An upgrade switches an instance to strict**: new pods reserve four
  times the CPU they did, so a cluster that fit N sandboxes fits about N/4
  and runs start waiting for capacity. Pick shared to keep the old packing.
  Existing pods keep their requests until a rebuild replaces them (the
  shape digest includes requests).
- **No room is spotted in seconds.** While `waitPodReady` waits, it reads
  the pod's `PodScheduled` condition every 2 s. A pod Unschedulable through
  a 10 s grace (`podUnschedulableGrace`; one that schedules within it
  starts the grace again) ends the wait with `envport.ErrNoCapacity` and
  the scheduler's message. `ensurePod` deletes the Pending pod, so it takes
  no room ahead of the runs waiting for it; its claim, secret and network
  policy stay for the next try. Any other start-up trouble (an image that
  will not pull, a crash loop) keeps the 5-minute wait and its error.
  Measured on k3d: the error came 13 s after the provision began.
- **A size no node could ever hold fails at once** (`podFits`, before a
  pod is made or a rebuild replaces one): the pod's requests as the
  scheduler counts them (its containers and native sidecars, or an init
  container beside the sidecars before it) plus its runtime class's
  overhead, against each schedulable node's allocatable, among the nodes
  the class's `scheduling.nodeSelector` picks. Nothing fits:
  `ErrNoCapacity{Never}`, "no node can hold … ; the largest holds …". It
  reads no taints or affinity, so it may let through a pod that cannot be
  placed (which then waits for capacity), never the reverse. It needs to
  read nodes and runtime classes: the chart adds a ClusterRole and its
  binding, named per release and namespace, unless
  `workspaces.readNodes` is false (an installer without the right to
  create cluster-level RBAC; `task chart:lint` renders both ways). Without
  them (that, or an engine outside the chart), the check is skipped and
  the provisioning log says why.
- **A run with no room waits for capacity** (`internal/engine/capacity.go`).
  It joins the capacity line, records `env_capacity_wait {message, env_id}`
  (again only when the message or what the try left behind changes) and
  holds no concurrency slot (`busyLocked`, as for idle runs). A run that
  reaches provisioning while others wait goes behind them on the record
  too, before it tries: `env_capacity_wait` "earlier runs are waiting for
  room first", unless it already waits. The event
  makes the run `provisioning` whatever it read before (a run played after
  a pause reads `running` until it waits again). The run's view carries
  `capacity_wait` and `capacity_wait_since` (the first wait's; a new
  message keeps it); `env_ready`, `env_failed`,
  `run_paused` and the run's end clear them. There is no new run state:
  the owner chose a flag on `provisioning`.
- **What a try left behind is the run's to destroy.** A cluster keeps the
  sandbox's claim, secret and network policy for the next try; `env_id`
  carries their id (`runcore.State.CapacityLeft`). A run aborted while it
  waits, before another try (a waiter a boot put back behind the head),
  or while paused in its wait (`abandonDormant`, after a restart too),
  records it on a partial `env_failed`, so archive and the reaper destroy
  it.
- **First come, first served, strictly** (the owner's choice). While anyone
  is on the line, no queued run starts (`scheduleLocked`) and a run that
  begins provisioning goes behind it. Only the head tries again: after a
  backoff of 15 s doubling to 2 min, or at once when a sandbox is destroyed
  (`destroyEnv`) or put to sleep (`sleepEnv`), or when the run before it
  got in. A small run thus waits behind a big one even where it would fit.
  Room that comes another way (a pod deleted by hand, a node joining) is
  found at the head's next try. `ErrNoCapacity` takes neither the §2 retry
  nor the line when it is `Never`.
- **A restart keeps the line**: `Recover` puts the views with
  `capacity_wait` back on it in `capacity_wait_since` order, and the head
  tries at once. A run that leaves its loop while on the line leaves the
  line (`finish`). One whose sandbox a boot finds up (it came up before
  the restart, its `env_ready` not yet on the log) leaves the line as it
  re-enters the sandbox and records `env_ready`.
- **Metrics**: `apothecary.engine.runs.waiting_capacity` is the line's
  length; `queued` stays the runs waiting for a slot.
- **Out of scope**: a rebuild or a sleeping sandbox's wake on a full
  cluster fails after about 15 s with the capacity message instead of
  after 5 minutes; they do not wait on the line.

## Tests

- `envport/size_test.go` `TestCPUReservation`; `pgstore` `TestLimits` (a
  policy saved with no mode reads strict, an unknown mode is refused by the
  schema); `httpapi` `TestSandboxSizesAreALimit`.
- `workspace/runtime_test.go` `TestSandboxResources` (both modes, unsized
  and ceiling-only sandboxes), the pod goldens (`sized-shared-sysbox-pvc`).
- `kube` `TestPodStatusUnschedulable`; `workspace` `TestParseQuantities`,
  `TestK8sNoRoomEndsTheWaitEarly`, `TestK8sBrieflyUnschedulableComesUp`,
  `TestK8sImagePullIsNotNoRoom`, `TestK8sNeverFits`, `TestPodRequests`.
- `run` `TestCapacityWait` (a played run waits as provisioning again);
  `engine/capacity_test.go` (no slot, wake on a destroy, backoff, FIFO,
  never fits, abort, recovery, one event per message, pause and play, a
  recovered waiter aborted before its turn, a paused waiter aborted, a
  follower on the record and in its place after a restart, a recovered
  waiter whose sandbox is up); `metrics_test.go` `TestSchedulerGauges`.
- Live: `TestLiveSandboxNoRoom` (`task sandbox:test:privileged`): a size
  above the largest node fails before a pod; one the largest node holds
  only empty comes back as no room in seconds, its pod gone.
