# The assistant tunnel falls back to wireguard-go too

Follows 2026-11-22-the-sandbox-tunnel-falls-back-to-wireguard-go and
2026-11-23-the-gateway-falls-back-to-wireguard-go-too, which gave the sandbox
and the gateway a `wireguard-go` fallback on a kernel without the WireGuard
module. The assistant pod's tunnel and two live tests did not get one.

## Why

`task ci` in a Kata workspace failed three live tests. The workspace's
k3d nodes run on the guest's kernel, which has no WireGuard module.

- `TestLiveK8sAssistantPod`: the assistant pod's `tunnel` container ran
  `ip link add wg0 type wireguard` with no fallback. It crash-looped and
  the pod never became Ready. This is a product bug: any node without the
  module gets the same result.
- `TestLiveK8sWireGuardFallback`: the test's peer container made a kernel
  link under `set -e` and exited. The test then read the address of a
  container that had exited. Docker 29 prints that address as `invalid
  IP`, which passed the test's empty-string check. Its `kernel` subtest
  needs a kernel with the module.
- `TestLiveSandboxLifecycle` (privileged) expected kernel WireGuard unless
  the sandbox runtime was kata. It did not consider the node's kernel. The
  gateway check in the same test already accepted a logged fallback; the
  sandbox check did not.

## What now

- **The assistant tunnel** (`tunnelScript`, `internal/adapters/assistant`)
  tries the kernel's link first, then `wireguard-go` (the gateway image,
  which the tunnel runs, already carries it). Its watchdog restarts a dead
  `wireguard-go` and restores the link, as `apo-wg-up` does. The log names
  the mode.
- **The TUN device comes from the node.** The assistant pod is
  `hostUsers: false`, and in a user namespace `mknod` of a device fails.
  The sandbox and the gateway make the device; this pod cannot. The pod
  mounts the node's `/dev/net/tun` into the tunnel container alone, as a
  `hostPath` of type `CharDevice`. Opening the device and `TUNSETIFF` need
  only `NET_ADMIN` over the pod's network namespace, which the tunnel
  already has. runc's default device rules allow 10:200. The hostPath
  is admitted because assistant pods run in the workspaces namespace, at
  Pod Security `privileged` (the chart's default). The cost: a node with
  no `/dev/net/tun` fails the pod even when the node has the module.
  Linux nodes have the device (built in, or a static node from kmod).
  docs/kubernetes.md names it as a requirement.
- **A writable `/run`.** The tunnel's root is read-only, and
  `wireguard-go` makes its control socket under `/var/run/wireguard`
  (`/var/run` links to `/run` in the image). An in-memory emptyDir at
  `/run` holds the link `/run/wireguard → /etc/wireguard/run`, so the
  socket lives where a host's wg AppArmor profile lets `wg` reach. This is
  the same layout as the sandbox and the gateway.
- **`TestLiveK8sWireGuardFallback`** first probes whether the docker host
  makes WireGuard links. Its peer uses the kernel's WireGuard when it can,
  else `wireguard-go`. The test waits for the peer's wg0 before reading its
  address, and requires that address to parse as an IP. On a kernel without
  the module, the `kernel` subtest skips through `livetest`, which still
  fails under `APOTHECARY_LIVE_STRICT`. CI's runner has the module.
- **`TestLiveSandboxLifecycle`** accepts userspace where it wanted kernel
  only when the `wg` container's log says it fell back.

## Measured

On a throwaway k3d cluster (k3s v1.35.5, kernel 7.3), with a pod shaped
like the tunnel container (`hostUsers: false`, every capability dropped
but `NET_ADMIN`, read-only root, the two mounts above):

- An `ip` that refused the wireguard link type forced the fallback. The
  script fell back, brought wg0 up as `wireguard-go`, set the peer and the
  routes, and wrote its ready file.
- A `kill -9` of `wireguard-go` took wg0 away. The next watchdog pass
  (60 s) restored it, with no container restart.
- Without the hostPath, nothing in the pod can create the device:
  `unshare -Urn` on the host shows that `mknod` is refused in a user
  namespace, while a tun link on a device handed in succeeds.

## Tests that hold it

- `TestPodManifest` (`internal/adapters/assistant`): the script has the
  fallback, and its socket goes under `/etc/wireguard`. The only hostPath is
  `/dev/net/tun`, of type `CharDevice`, and only the tunnel container
  mounts it. The tunnel's `/run` is its own emptyDir.
- `TestLiveK8sWireGuardFallback`, `TestLiveSandboxLifecycle`,
  `TestLiveK8sAssistantPod` (live).
