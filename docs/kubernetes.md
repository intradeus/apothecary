# Kubernetes

The cluster side in full; the README has the summary. A fresh Ubuntu box is set up
end to end by `deploy/k3s/install.sh` ([its guide](../deploy/k3s/README.md)).

Apothecary runs on any Kubernetes cluster, k3s included, from the Helm
chart in `charts/apothecary`. The chart deploys the engine (and,
optionally, a Postgres). The engine then creates every workspace object
itself, in a namespace of its own:

- **one sandbox pod per run**: Ubuntu LTS with docker, git and the
  devcontainer CLI, unprivileged under a sysbox `RuntimeClass` (in a user namespace of
  its own) by default, with the run's checkout and inner docker state on a
  volume. Compose devcontainers run verbatim inside it;
- **one egress gateway per project** (a Deployment). Each sandbox pod's
  default route is a WireGuard tunnel to it, and a
  network policy lets the pod send nothing but that tunnel and HTTP to the
  engine — so the gateway, which judges by TLS SNI / HTTP Host and records
  every denial, is the only way out. The cluster's own pod and service ranges
  and cloud metadata are never reachable through it;
- **one browser pod per project** (Microsoft's Playwright MCP image, pinned by
  the engine, with the shim seeded in), reaching the engine's session proxy
  only.

## Cluster requirements

- **NetworkPolicy enforcement** (k3s has it built in; most CNIs do; on EKS,
  the VPC CNI's network policy support). Without it the sandbox could route
  around its gateway, and any pod could dial a sandbox. The provisioner's
  Test checks it: a pod under a sandbox's egress rule must reach the
  engine, and one under a policy that allows no egress must not. The
  tunnel inside the pod is the way to the gateway, not the lock: a root
  process in a workspace with Docker on (or any privileged sandbox) can
  tear it down, and the policy is what then holds it.
- The **`wireguard` kernel module** on the nodes (in-tree since Linux 5.6;
  loaded on demand). Where a kernel has none (a Kata guest's, or the nodes
  of a k3d cluster inside a Kata workspace), the sandbox and the gateway
  each run `wireguard-go` instead, on their own, with no privilege beyond
  their existing manifests: it needs a TUN device, which they make with
  the runtime's default `CAP_MKNOD` when none is handed out. An assistant
  pod cannot make one (its user namespace refuses `mknod`), so it needs the
  module, or a TUN device handed in: see
  [The assistant's tunnel](#the-assistants-tunnel). The gateway carries all
  of a project's runs, so userspace costs it CPU and throughput the module
  does not: keep the module where the nodes can have it.
- Nodes may confine `/usr/bin/wg` with AppArmor (Ubuntu 26.04 ships
  `/etc/apparmor.d/wg`, which also attaches to a privileged container's `wg`):
  nothing to do, the tunnel reads its key from `/etc/wireguard`, the one place
  that profile allows. Sandbox images up to v3.0.0 read it from
  `/secrets/wg` and their `wg` init container fails with
  `fopen: Permission denied`; upgrade, or allow that path on the node
  (`echo '/secrets/wg/** r,' | sudo tee -a /etc/apparmor.d/local/wg && sudo
  apparmor_parser -r /etc/apparmor.d/wg`).
- **[sysbox](https://github.com/nestybox/sysbox) on the nodes that run
  sandboxes**, for the chart's default runtime (`workspaces.runtime:
  sysbox`, RuntimeClass `sysbox-runc`; the others are in
  [Sandbox runtimes](#sandbox-runtimes)). The RuntimeClass's own scheduling
  (`nodeSelector`, `tolerations`) places sandbox pods on those nodes. This is
  also what opens the [daemon door](../README.md#docker-in-workspaces) under
  `APOTHECARY_WORKSPACE_DOCKER=auto`. A cluster of your own without sysbox
  (k3d, a dev box) can run sandboxes privileged instead
  (`workspaces.runtime: privileged`): sandbox root is then root on its node.
  Under a runtime class the sandbox pod
  is also created with `hostUsers: false`, sysbox's documented pod shape on
  Kubernetes: a user namespace of the pod's own, made by the kubelet and
  adopted by sysbox. Without it sysbox still makes one for the container,
  but containerd has set up the pod's network namespace before that, and
  the sandbox sysctls it then writes fail from a user namespace that does
  not own it — `ip_unprivileged_port_start: permission denied`, and the pod
  never starts. So the cluster needs Kubernetes user namespaces (on by
  default since 1.33): **containerd ≥ 2.0.5** (or CRI-O), **sysbox ≥ 0.7**
  (an older `sysbox-runc` answers no `features` and the kubelet rejects the
  pod: `RuntimeClass handler "sysbox-runc" does not support user
  namespaces`), a kernel ≥ 6.3, and idmapped mounts on the workspace
  storage class (ext4, xfs, btrfs; one more reason NFS is out).
- **AppArmor on Ubuntu nodes** meets sysbox twice:
  - **`fusermount3` (Ubuntu 25.04 and later, 26.04 included).**
    `/etc/apparmor.d/fusermount3` lets FUSE mount under a few trees only,
    and sysbox-fs mounts the virtualised `/proc` and `/sys` of every
    container under `/var/lib/sysboxfs` — so no sandbox starts at all
    (`failed to pre-register with sysbox-fs`; `journalctl -u sysbox-fs`
    says `fusermount3: mount failed: Permission denied`, the kernel log
    `apparmor="DENIED" operation="mount" profile="fusermount3"`). Allow
    sysbox's mounts in the profile's local override, with the rules its
    maintainers give, and reload:

    ```sh
    sudo tee -a /etc/apparmor.d/local/fusermount3 <<'EOF'
    # allow Sysbox to create fuse mounts
    mount fstype=@{fuse_types} options=(nosuid,nodev,rw) -> /var/lib/sysboxfs/**/,
    mount fstype=@{fuse_types} options=(nosuid,nodev,ro) -> /var/lib/sysboxfs/**/,
    umount /var/lib/sysboxfs/**/,
    EOF
    sudo apparmor_parser -r /etc/apparmor.d/fusermount3 && sudo systemctl restart sysbox
    ```

    The kernel log then still shows one `fusermount3` denial of
    `dac_override` per sandbox start: harmless, the profile withholds that
    capability on purpose and the rules above do not grant it.

  - **Unprivileged user namespaces (24.04 and later).**
    `kernel.apparmor_restrict_unprivileged_userns=1` lets only a process
    that is root on the host, or runs under a profile allowing it, create
    a user namespace. sysbox and a privileged sandbox are host root and
    unaffected; under sysbox nothing in a sandbox is — that is the point —
    so a tool in the workspace that sandboxes itself with a user namespace
    of its own (a harness's bubblewrap command sandbox, Chrome, rootless
    podman, docker's userns-remap) is denied: `bwrap: setting up uid map:
    Permission denied` in the run, `apparmor="DENIED"
    operation="userns_create" profile="unconfined"` in the node's kernel
    log. Lift it (`echo kernel.apparmor_restrict_unprivileged_userns=0 |
    sudo tee /etc/sysctl.d/60-apothecary-userns.conf && sudo sysctl
    --system`), or ship a profile with a `userns,` rule for each such
    binary (it attaches by the binary's path, as the `wg` profile above
    does).
  - **Unconfined profile changes (Ubuntu 26.04).**
    `kernel.apparmor_restrict_unprivileged_unconfined=1` turns a profile
    change by an unconfined process without `CAP_MAC_ADMIN` into a stack.
    runc drops the container's capabilities before the profile applies at
    `execve`, so every container's first process runs as
    `cri-containerd.apparmor.d//&unconfined` instead of
    `cri-containerd.apparmor.d` (`kubectl exec` processes still get the
    plain label). The profile lets a container signal only the plain
    label, so these processes cannot be signalled at all, not even by
    their own threads. A Go binary that changes user, such as `gosu` in
    the `postgres` image, waits forever on its own threads: the
    Postgres pod stays Running and never Ready, with `gosu` at 100% CPU
    as PID 1 and no logs, and the engine crash-loops on `connection
    refused`. The kernel log has `apparmor="DENIED" operation="signal"
    profile="cri-containerd.apparmor.d"
    peer="cri-containerd.apparmor.d//&unconfined"`, and `cat
    /proc/<pid>/attr/current` on the node shows the stacked label. Lift it
    (`echo kernel.apparmor_restrict_unprivileged_unconfined=0 | sudo tee
    /etc/sysctl.d/60-apothecary-apparmor.conf && sudo sysctl --system`),
    then restart the pods started under it: a running container keeps the
    label it started with. The user namespace restriction above stays in
    force.
- **sysbox (and containerd, k3s) must not restart while sandboxes run.**
  sysbox-fs loses track of the running containers, and every exec into
  them fails from then on: `OCI runtime exec failed: … unsafe procfs
  detected: openat2 fsmount:fscontext:proc/thread-self/fd/: operation not
  permitted`. Ubuntu's `needrestart` restarts services on its own after
  unattended upgrades (libc, systemd), so exclude them from it
  (`deploy/k3s/install.sh` writes this file) and restart them only with no
  run active:

  ```sh
  sudo mkdir -p /etc/needrestart/conf.d
  sudo tee /etc/needrestart/conf.d/apothecary.conf <<'EOF'
  $nrconf{override_rc}{qr(^sysbox)} = 0;
  $nrconf{override_rc}{qr(^containerd)} = 0;
  $nrconf{override_rc}{qr(^k3s)} = 0;
  EOF
  ```

  If it happens anyway, the run's workspace shows **broken**: Rebuild (or
  the engine's recovery of a run it restarted under) replaces the pod,
  keeping its volume — the checkout, agent commits and inner docker state.
  With `storage: emptydir` the checkout goes with the pod.
- **The assistant** (chart `assistant.enabled`, on by default) runs one pod
  per person who uses it, in the workspaces namespace, beside that person's
  own egress gateway and volume (`assistant.volumeSize`, `storageClass`).
  The pod runs unprivileged in a user namespace of its own (`hostUsers:
  false`, so Kubernetes user namespaces, as above, on any node it lands
  on), and each conversation runs under **Landlock ABI 6 or later: Linux ≥
  6.12** with Landlock among the node's LSMs (`cat
  /sys/kernel/security/lsm`). On an older kernel the pod starts but every
  question is refused with the reason, rather than run unconfined. A
  person's pod stops after `assistant.idle` unused (default 30m) and their
  volume is deleted after `assistant.volumeDays` unused (default 30; 0
  never). Turn it off with `--set assistant.enabled=false`. Its tunnel
  wants the `wireguard` module on the node:
  [The assistant's tunnel](#the-assistants-tunnel).
- A **local or block storage class** for workspace volumes: the inner docker
  daemon cannot run on NFS.
- Clusters whose pod or service ranges differ from k3s's defaults:
  `--set workspaces.protectCIDRs=<pods>,<services>,169.254.0.0/16`.
- **On EKS:**
  - Sandbox nodes are a managed node group on an Ubuntu EKS AMI with
    `sysbox-deploy-k8s`, labelled and tainted for sandboxes. Check
    sysbox's supported OS and kernel list against the AMI. Bottlerocket is
    not supported.
  - EBS volumes are single-zone, so use a `WaitForFirstConsumer` gp3
    StorageClass.
  - An ALB in front of the engine needs
    `alb.ingress.kubernetes.io/target-type: ip`, because the engine's
    Service is ClusterIP.
  - Images can be mirrored to ECR with `image.overrides`.
  - **Kata on EKS needs KVM on the sandbox nodes**, which ordinary EC2
    instances do not expose: bare-metal instances (`*.metal`), or an
    instance type that offers nested virtualization with it turned on (C8i,
    M8i or R8i; in the launch template, or Karpenter's
    `cpuOptions.nestedVirtualization`). amd64 only: the pinned Kata release
    is amd64's, so no Graviton. On any other node a Kata sandbox never
    starts. Not tried yet: check that a Kata pod reaches ClusterIP services
    (sandboxes reach the engine and their gateway that way) before relying
    on it.

### The assistant's tunnel

An assistant pod's only way out is a WireGuard link to the person's
gateway, made by its `tunnel` container: the kernel's `wireguard` module
when the node has it, else `wireguard-go`, which needs a TUN device. The
pod is user-namespaced (`hostUsers: false`), so it cannot make that device
itself, and on a plain runc node it cannot mount the node's either: the
runtime ID-maps every volume of a user-namespaced pod, a devtmpfs `/dev`
takes no ID-mapped mount, and the pod never starts (`StartError: … failed
to set MOUNT_ATTR_IDMAP on /dev/net/tun`). So the pod gets a device only
when it needs one. `assistant.tunnel` chooses how:

- **`auto`** (the default): the first time it starts a pod, the engine runs
  one short-lived pod shaped like the tunnel, with no device, that asks the
  kernel for a WireGuard link. If the kernel makes the link, pods get no
  device. If not, they are built as in `userspace`. The engine keeps the
  answer until a tunnel fails, then asks again. On a cluster whose nodes
  differ (some with the module, some without), choose the mode yourself.
- **`kernel`**: never a device. A node without the module fails the tunnel,
  and the assistant panel says why.
- **`userspace`**: always a device. The kernel's link is still tried first.
  The device is the node's `/dev/net/tun` as a `hostPath`, which works
  where the runtime does not ID-map it (a node whose `/dev` is a tmpfs,
  such as a k3d node) and fails on a runc node as above. Or, with
  `assistant.tunResource`, a device plugin hands it in: the tunnel then
  asks for one unit of that extended resource, the runtime creates the
  device, and no volume is mounted. For example,
  [generic-device-plugin](https://github.com/squat/generic-device-plugin)
  with `--device '{"name": "tun", "groups": [{"paths": [{"path":
  "/dev/net/tun"}]}]}'` serves `squat.ai/tun`, and
  `--set assistant.tunnel=userspace --set assistant.tunResource=squat.ai/tun`
  uses it. This path has not been tried on runc 1.4 with containerd 2.3
  yet. Check it on one node first.

A pod that cannot start (a container the runtime refuses, an image it
cannot pull, a crash loop) fails its start within about a minute, and the
assistant panel shows the runtime's message, rather than staying on
"starting your assistant".

## Sandbox runtimes

What isolates a run's sandbox. The deployment names a default
(`workspaces.runtime`) and the runtimes its nodes run
(`workspaces.runtimes`); an admin may narrow those on the provisioner
(System → Provisioner, whose Test starts a pod under each), and a workshop
picks among them (Settings → Workspace).

| Runtime | Isolation | Nodes need | Storage | Stops when idle |
|---|---|---|---|---|
| `sysbox` (default) | containers in a user namespace of the pod's own; root in the sandbox is an unprivileged uid on the node | sysbox ≥ 0.7, containerd ≥ 2.0.5, kernel ≥ 6.3 ([above](#cluster-requirements)) | `pvc` or `emptydir` | with `pvc` |
| `kata` | a VM per sandbox (Kata Containers, Cloud Hypervisor); the sandbox is privileged inside its own guest kernel, never on the node | KVM (`/dev/kvm`), Kata ≥ 4.4 with a `kata` RuntimeClass | a raw-block claim from the provisioner's VM storage class, else disks of its own in its VM | with a VM storage class |
| `userns` | plain runc in a user namespace of the pod's own; root in the sandbox is an unprivileged uid on the node, with no seccomp or AppArmor in the sandbox | containerd ≥ 2.1, kernel ≥ 6.3, Kubernetes ≥ 1.36, a `runc-userns` handler ([below](#the-userns-runtime)) | `pvc` or `emptydir` | with `pvc` |
| `privileged` | none: sandbox root is root on its node | nothing | `pvc` or `emptydir` | with `pvc` |

All four run docker inside, compose and k3d included. User-namespaced pods
on a cluster inside the sandbox run under `kata` and `privileged`, and under
`userns` where the nodes' kubelets give a pod more than 65536 ids ([nested
user namespaces](#nested-user-namespaces)); never under `sysbox`. A
workshop that sets its workspace up itself ([custom](custom-workspace.md))
runs under any but `privileged`: its root script runs in the sandbox itself.

### Installing Kata

Kata is the cluster's to install; the chart only makes its RuntimeClass,
when asked (step 4). On a one-node k3s
box, `deploy/k3s/install.sh --kata` does steps 1 to 4 below and step 5's
chart setting, and smoke-tests a Kata pod. `deploy/kata/rig.sh` is another
worked example (a throwaway k3s node in docker, what `task
sandbox:test:kata` and CI run on). Both take the release and its checksum
from `deploy/kata/kata.env`, and step 2's edits from
`deploy/kata/configure.sh`. On a real node by hand:

1. Unpack Kata's static release (`kata-static-<version>-amd64.tar.zst`)
   into `/opt/kata`.
2. Copy `share/defaults/kata-containers/runtime-rs/configuration-clh-runtime-rs.toml`
   to `configuration-apothecary.toml` beside it and set:

   ```toml
   emptydir_mode = "block-plain"          # each emptyDir an ext4 disk in the guest
   static_sandbox_resource_mgmt = true    # the VM is the pod's limits, no more
   reclaim_guest_freed_memory = true      # freed guest memory goes back to the node
   mem_agent_enable = true
   memcg_period_secs = 30
   compact_period_secs = 30
   ```

3. Add the runtime to containerd (k3s: in
   `/var/lib/rancher/k3s/agent/etc/containerd/config-v3.toml.tmpl`, after
   `{{ template "base" . }}`):

   ```toml
   [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.kata]
     runtime_type = "io.containerd.kata.v2"
     runtime_path = "/opt/kata/runtime-rs/bin/containerd-shim-kata-v2"
     privileged_without_host_devices = true
     [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.kata.options]
       ConfigPath = "/opt/kata/share/defaults/kata-containers/runtime-rs/configuration-apothecary.toml"
   ```

   `privileged_without_host_devices` is what keeps a privileged sandbox
   from the node's devices: it gets its VM's.
4. Create the RuntimeClass, with the VM's own memory and CPU as overhead
   (the scheduler counts it, the pod's cgroup holds it):

   ```yaml
   apiVersion: node.k8s.io/v1
   kind: RuntimeClass
   metadata: {name: kata}
   handler: kata
   overhead:
     podFixed: {cpu: 250m, memory: 320Mi}
   ```

   Add a `scheduling` block if only some nodes have Kata. Or let the chart
   make it: `workspaces.kataRuntimeClass.create=true`, with the Kata
   nodes' labels in its `nodeSelector` and their taints in its
   `tolerations` (`charts/apothecary/ci/kata-values.yaml`). The class is
   cluster-wide, so one release per cluster makes it; leave it off where
   `install.sh --kata` made its own.
5. Deploy with `--set workspaces.runtimes='{sysbox,kata}'` (or
   `workspaces.runtime=kata` for Kata by default), and on the provisioner
   set a `storage_size`. Its storage (`pvc` by default) stays the other
   runtimes'. A Kata RuntimeClass of another name goes in the provisioner's
   runtime class as `kata=<class>` (a class alone is the default
   runtime's).
6. For Kata sandboxes that survive their pod (stopping when idle, a node
   restart), set the provisioner's **VM storage class** to a class that
   provisions raw block volumes (`volumeMode: Block`: EBS gp3, TopoLVM,
   Longhorn, Ceph RBD; k3s's `local-path` cannot). Each Kata sandbox then
   gets the run's claim (`storage_size`) as one disk in its VM, which the
   sandbox formats on first use and mounts for its checkout and inner
   docker. Without it, a Kata sandbox gets two emptyDirs of its own, disks
   in its VM that go with its pod. A filesystem claim is never used for
   Kata: it would reach the VM over virtio-fs, where docker cannot keep its
   layers.

**Kata sandboxes must be sized** (System → Limits sets a default, a workshop
its own): an unsized one is refused, not given Kata's 2 GB default. Without
a VM storage class, each of a Kata sandbox's two disks (checkout, inner
docker) holds up to `storage_size`: the guest sees the node's whole disk,
and the kubelet evicts the pod once either holds more (CI's kata suite
checks it), so leave the node's disk room for that. With one, the claim's
size is the disk's.

**On EKS**, see [the EKS requirements](#cluster-requirements): Kata needs
KVM on the sandbox nodes.

### The userns runtime

Plain runc, in a Kubernetes user namespace of the pod's own (`hostUsers:
false`), with the pod's cgroup writable: docker, compose and k3d nest on the
node's kernel with nothing installed on the node but a containerd handler.
The sandbox container gets `procMount: Unmasked`, the capabilities
`SYS_ADMIN, NET_ADMIN, MKNOD, SYS_RESOURCE, SYS_PTRACE` (its user
namespace's, never the node's), and seccomp and AppArmor `Unconfined`. The
tunnel's `wg` container gets `NET_ADMIN` and a writable `/proc/sys`
(`procMount: Unmasked`, AppArmor `Unconfined`) for its interface's sysctls.
Its docker daemon runs containers through `apo-runc`
(`workspace/aporunc`), which gives a privileged container a read-only sysfs
of its own (the kernel refuses a writable one inside a user namespace), and
a container with no CPU quota the sandbox's own, so that Go's `GOMAXPROCS`
and Node's `os.availableParallelism()` in it count the sandbox's CPUs, not
the node's.

**The trade-off.** Isolation rests on the user namespace alone. With
seccomp and AppArmor off for the sandbox container, the whole kernel API is
reachable from it, so a kernel bug is a wider door than under sysbox's
filtering, and much wider than Kata's VM. Use it for your own projects, not
for code you do not trust.

1. The handler, on every node that runs userns sandboxes (k3s: in
   `/var/lib/rancher/k3s/agent/etc/containerd/config-v3.toml.tmpl`, after
   `{{ template "base" . }}`; containerd ≥ 2.1):

   ```toml
   [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.'runc-userns']
     runtime_type = "io.containerd.runc.v2"
     cgroup_writable = true
     [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.'runc-userns'.options]
       SystemdCgroup = true
   ```

   The pod gets its cgroup through systemd's delegation, so the kubelet and
   containerd must use the **systemd cgroup driver**. Under the cgroupfs
   driver the cgroup is mounted read-write but stays the node root's, and
   the sandbox refuses to start. **Never run a pod under this handler
   without `hostUsers: false`**: a pod in the node's own users with a
   writable cgroup could raise its own limits. The engine builds every
   userns pod with `hostUsers: false`, and the sandbox refuses to start in
   the node's users.
2. The RuntimeClass (handler `runc-userns`), or let the chart make it:
   `workspaces.usernsRuntimeClass.create=true`, with a `nodeSelector` when
   only some nodes have the handler (`charts/apothecary/ci/userns-values.yaml`).
3. The workspaces namespace at the Pod Security level `privileged`, the
   chart's default: `Unmasked` and `Unconfined` are refused below it.
4. The **`wireguard`** kernel module on those nodes: a sandbox in a user
   namespace cannot make a TUN device, so there is no `wireguard-go`
   fallback.
5. Deploy with `workspaces.runtime=userns` (or `workspaces.runtimes`
   including it). The provisioner's Test starts a pod shaped as a userns
   sandbox.

`deploy/userns/rig.sh` is a worked example: a throwaway k3s node under
systemd in docker, with the handler and the kubelet setting below, what
`task sandbox:test:userns` runs on.

#### A project's own cluster in the sandbox

A kubelet in a user namespace needs the `KubeletInUserNamespace` feature
gate, or it stops at what the namespace refuses it:

- k3d: `--k3s-arg '--kubelet-arg=feature-gates=KubeletInUserNamespace=true@server:*'`;
- kind: a `KubeletConfiguration` patch with `featureGates:
  {KubeletInUserNamespace: true}` on each node.

A privileged pod on that cluster also needs the nested node's runc to be
`apo-runc`, for the same sysfs reason as the sandbox's own containers. The
sandbox has it at `/usr/local/bin/apo-runc`. For k3s, mount it into the node
and set it as containerd's runc with a drop-in in
`/var/lib/rancher/k3s/agent/etc/containerd/config-v3.toml.d/`:

```toml
version = 3
[plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.runc.options]
  BinaryName = "/bin/apo-runc"
```

`deploy/userns/nested-node.Dockerfile` is a k3s node image that does all
of this inside a user namespace, and nothing elsewhere. `task k8s:cluster`
uses it in a userns workspace.

#### Nested user namespaces

A user-namespaced pod on a cluster inside the sandbox needs ids of its own
beyond the sandbox's 65536, which the node's kubelet gives only when told:

1. On each node that runs userns sandboxes, the kubelet's setting (k3s: a
   drop-in in `/var/lib/rancher/k3s/agent/etc/kubelet.conf.d/`):

   ```yaml
   apiVersion: kubelet.config.k8s.io/v1beta1
   kind: KubeletConfiguration
   userNamespaces:
     idsPerPod: 4194304
   ```

   and a range that holds a multiple of it, above the node's own users, in
   `/etc/subuid` and `/etc/subgid`: `kubelet:65536:268435456` (64 pods).
2. On the provisioner, **Nested user namespaces** on (`nested_user_namespaces`),
   only once every such node has the setting. A workshop that needs user
   namespaces inside may then keep `userns` instead of `kata`. A provision
   on a node without the setting says so in the workspace log.
3. The nested node needs a `kubelet` range above the sandbox's first 65536
   ids (a `kubelet` user and a `getsubids` that answers it), `max-pods` that
   fits that range, and its kubelet's and containerd's state on tmpfs (an
   idmapped mount needs a filesystem mounted inside the user namespace).
   `deploy/userns/nested-node.Dockerfile` does it. **Its images are then
   held in memory** and count against the sandbox's memory limit.

**The hazard.** A kubelet refuses to start (`wrong user namespace length`)
while any user-namespaced pod on its node runs with another mapping length
than its `idsPerPod`, wider or narrower. A change of `idsPerPod`, either
way, is therefore made with no such pod on the node:

1. Find every user-namespaced pod on the node: sandboxes under `sysbox` and
   `userns`, and assistant pods (`kubectl get pods -A
   --field-selector spec.nodeName=<node> -o json`, those with
   `"hostUsers": false`).
2. Stop them: sleep the sandboxes or end their runs, and drain the node.
3. Change the drop-in and the `/etc/subuid` and `/etc/subgid` ranges, then
   restart the kubelet (k3s: the k3s service).
4. If the kubelet is already crash-looping on that error, put the old value
   back first, start it, then follow the order above.

**On EKS**, documented and not yet tried: the handler goes in the node
group's containerd configuration and the kubelet setting in its bootstrap
(the launch template's user data); no special instance type is needed.
Check that the node AMI's containerd is 2.1 or later, and that the kubelet
uses the systemd cgroup driver, before relying on it.

### Sizing

A sandbox's size (CPUs, memory) is its pod's limits: the workshop's own,
else the instance default, never above the instance ceiling (System →
Limits). A sized pod requests all of its memory, and its CPUs as the
instance's **CPU reservation** says (System → Limits):

- **strict** (the default): all of them. The scheduler places a sandbox
  only on a node with its whole size free, so a node is never
  oversubscribed, and a full cluster makes runs wait for capacity.
- **shared**: a quarter of them (at least 100m). More sandboxes fit on a
  node, since sandboxes mostly wait on people and agents, but a node may
  not have every sandbox's CPU at once. An instance upgraded from before
  the setting is strict; choose shared to keep the packing it had.

The scheduler plans by these requests.

**When no node has room**, the sandbox's pod stays Pending, Unschedulable.
The engine sees that within about 15 seconds (a 10-second grace: the
scheduler may still place it), deletes the Pending pod and puts the run
in *waiting for capacity*: still provisioning, on the run page with the
scheduler's words ("0/3 nodes are available: 3 Insufficient cpu"),
holding no concurrency slot. Waiting runs keep their order: while one
waits, no newer run starts provisioning, and only the first retries, from
every 15 seconds up to every 2 minutes, and at once when another sandbox
is destroyed or stopped. A sandbox bigger than any node could hold even
empty (its size, its sidecars and its runtime class's overhead, against
each schedulable node the class may run on) fails at once, naming the
largest node. That check reads the cluster's nodes and runtime classes:
the chart grants the engine `get`/`list` on `nodes` and `get` on
`runtimeclasses` (a ClusterRole named per release and namespace). Without
them the check is skipped, the provisioning log says so, and such a run
waits for capacity instead. An installer without the right to create
cluster-level RBAC sets `workspaces.readNodes: false`, beside
`workspaces.createNamespace: false` and no RuntimeClass created: the
chart then renders only namespaced objects. Any other start-up trouble (an image that
will not pull, a container that crash-loops) still fails the run after 5
minutes.

Under **Kata**, the RuntimeClass overhead comes on top of each pod, and the
VM is the limit: the guest gets exactly the memory and one vCPU more than
the CPUs. A node with 64 GiB holds about seven 8 GiB Kata sandboxes once the
overhead and the system's share are counted. Under sysbox, userns and privileged an
unsized sandbox may use what the node has, or, under a ceiling, up to the
ceiling: it is limited there and requests only 100m and 1 GiB, so a large
ceiling never makes it unschedulable. Under Kata an unsized sandbox is
refused (a ceiling alone does not size a VM). Each sandbox's tunnel and
relay sidecars request 10m and 32 MiB more.

A new size or runtime applies to the next run's sandbox, or a rebuild: a
rebuild replaces the pod when its shape changed and the run's checkout is
on its claim (`pvc`, or a Kata sandbox's block claim). On `emptydir`
storage, Kata without a VM storage class, and between Kata and another
runtime (a disk for one, a filesystem for the other), a rebuild keeps the
pod and says the change waits for the next run.

The run page's graphs show what a sandbox reached against its limit, and a
workshop's Settings → Workspace lists its recent runs' peaks: the evidence
for its size. A process killed at the memory limit, or the sandbox
container killed and restarted, is told in the run's workspace log.

### Size hints and workspace variables

A sandbox's tools cannot always tell how big it is: under sysbox, `nproc`
and Node's `os.cpus()` report the node's CPUs, whatever the limit, and a
test runner that sizes its workers from them (jest's `maxWorkers: "50%"`)
starts far more than the sandbox can hold. So every process in a workspace
gets the sandbox's size as hints:

| Variable | Value | Unset when |
|---|---|---|
| `APO_CPUS` | the pod's CPU limit, rounded up to whole CPUs (`4000m` → `4`, `1500m` → `2`) | the sandbox has no CPU limit |
| `APO_MEMORY_MIB` | the pod's memory limit in MiB | it has no memory limit |

The limit is the workshop's size, else the instance default, else the
ceiling (which limits an unsized sandbox). Under Kata the hint is the limit
too, not the guest's vCPU count, which Kata pads with one of its own. The
hints are the limits of the pod the sandbox runs as, so like the size they
change when the pod is made again (the next run, or a rebuild that replaces
it), never on a live one.

Under the userns runtime, the sandbox's inner containers (the workspace, a
compose service, a k3d node and its pods) also get the sandbox's CPU limit
as a quota of their own when they have none, from `apo-runc`. A runtime that
reads its cgroup's `cpu.max` (Go's `GOMAXPROCS`, Node's
`os.availableParallelism()`, the JVM) then sizes itself to the sandbox.
`nproc`, `/proc/cpuinfo` and Node's `os.cpus()` still count the node's
CPUs, under every runtime: for those, the hints.

A workshop sets its own variables in Settings → Workspace → Environment
variables (`workspace.env` in the project API): `JEST_MAX_WORKERS=2`, or
`NX_PARALLEL=${APO_CPUS}`. `${APO_CPUS}` and `${APO_MEMORY_MIB}` in a value
expand to the hint (empty without one); nothing else expands. Names are
`[A-Za-z_][A-Za-z0-9_]*`. The `APOTHECARY_` and `APO_` prefixes are the
engine's, and so are `PATH`, `HOME`, `TERM`, `COLORTERM`, the harness's
launch and broker variables and the provider keys: all refused. At most 64
variables, 4 KiB a value. They are plain configuration, shown back by the
API and the form: credentials go in the workshop's secrets.

Both reach every process in the workspace: command stages, the harness and
the shells it opens, the run's terminal, SSH sessions, services, and the
browser editor. Last wins: the repository's `containerEnv` and `remoteEnv`,
then the hints, then the workshop's variables. A changed variable reaches
the next process started in a live workspace, with no rebuild. The browser
editor is the exception: it keeps what it had when it started, until the
sandbox is made again. The workspace log says, at each provision, which
hints and variables were set.

### Stopping idle sandboxes

A sandbox nobody uses (no stage working, no terminal, editor, exposed port,
SSH session or question to the assistant) can be stopped after a period:
System → Limits sets the instance default (empty: never), a workshop its
own or never. The pod is deleted; its volumes and the gateway stay, and the
sandbox still counts toward `max_environments`. Its next use (a stage, the
terminal, the editor, a port, SSH, the run page's **Wake**) starts a pod on
the same volumes in seconds; processes it ran start again from the
project's hooks. With `emptydir` storage, or under Kata without a VM
storage class (its disks are then its VM's own), there is nothing to keep,
so those sandboxes are never stopped: the form says why for the workshop's
runtime, and refuses minutes there.

## A local cluster

With [k3d](https://k3d.io) and [helm](https://helm.sh) installed:

```sh
task k8s:cluster    # a k3d cluster + image registry; never touches ~/.kube/config
task k8s:images     # build the six images from the working tree, push as :local
task k8s:deploy     # helm install with charts/apothecary/ci/k3d-values.yaml
# → http://apothecary.localhost:8090
task k8s:test-live  # the k8s suite and the privileged sandboxes' against the cluster
task k8s:down
```

Every kubectl call these tasks make names `deploy/.k3d-kubeconfig`
explicitly; `task k8s:kubectl -- get pods -A` is the shortcut. A docker
daemon on the containerd image store (the default of a fresh Docker 29
install) pushes to the registry over HTTPS unless `/etc/docker/daemon.json`
lists `k3d-registry.localhost:5111` under `insecure-registries`;
`task k8s:images` checks and says so.
