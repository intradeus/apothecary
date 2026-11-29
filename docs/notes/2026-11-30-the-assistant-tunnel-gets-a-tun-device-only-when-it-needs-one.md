# The assistant tunnel gets a TUN device only when it needs one

Corrects 2026-11-29-the-assistant-tunnel-falls-back-to-wireguard-go-too.
That note mounted the node's `/dev/net/tun` into every assistant pod's
tunnel, for the `wireguard-go` fallback. Its stated cost was "a node with
no `/dev/net/tun` fails the pod". The real cost was larger.

## Why

On a k3s host running chart 5.5.1 (k3s v1.36.4, containerd v2.3.6, runc
1.4.2, kernel 7.0, `/dev` a devtmpfs), no assistant pod started. Its
`tunnel` sidecar never got created, and the pod stayed in
`Init:CrashLoopBackOff` for 16 hours with 196 restarts:

```
StartError: … runc create failed: … failed to fulfil mount request: failed
to set MOUNT_ATTR_IDMAP on /dev/net/tun: invalid argument
```

For a `hostUsers: false` pod, the runtime ID-maps every volume, and
devtmpfs takes no ID-mapped mount. The k3d node the 11-29 change was
measured on has a tmpfs `/dev`, which does take one. So the mount meant for
the fallback kept the primary path from ever running. That host's kernel
has the module, and a pod of the tunnel's shape without the mount made a
WireGuard link there.

The panel showed "starting your assistant" the whole time. The 5-minute
`kubectl wait` was followed by the pod's newest Warning event, and for a
crash loop that event is `BackOff: Back-off restarting failed container`.
The runtime's message is only in the container's `lastState`. Each start
also waited on the existing pod again, because it was neither ended nor on
a stale image.

## What now

- **Tunnel mode** (`assistant.tunnel`, `APOTHECARY_ASSISTANT_TUNNEL`):
  `auto` (the default), `kernel` or `userspace`. `kernel` builds the pod
  with no device and nothing of the node's mounted. `userspace` builds it
  as 11-29 did. `auto` decides once per engine with a probe pod: the
  tunnel's image, user namespace and security context, no device, running
  `ip link add wg0 type wireguard`. Exit 0 means kernel. The probe's own
  exit code 3 means userspace. Anything else is a failed start that says
  why, and is not kept. This follows `internal/adapters/workspace`'s
  runtime probe. The answer is kept per engine, not per node, and is
  dropped when a stuck pod's reason names the tunnel. A cluster whose nodes
  differ should choose the mode itself (docs/kubernetes.md, "The
  assistant's tunnel").
- **A device plugin's device** (`assistant.tunResource`): in userspace
  mode, the tunnel asks for one unit of that extended resource instead of
  the hostPath. Devices come in through the OCI spec, not as volumes, so
  there is no ID-mapped mount. **Not verified** on runc 1.4 with containerd
  2.3: documented as the way to get the fallback on such a node, not made
  the default.
- **The script falls back only with a device**: it runs `wireguard-go`
  only when `/dev/net/tun` is a character device. Otherwise it exits and
  says the node needs the module or the userspace mode.
- **A stuck pod says so within about a minute.** `kube.PodStatus.Stuck`
  names each container whose waiting reason more waiting will not change:
  `CrashLoopBackOff` (with its last start's reason and message, where a
  StartError keeps the runtime's words), `CreateContainerError`,
  `RunContainerError`, and the image errors. The host's `waitReady` now
  polls the pod instead of running `kubectl wait`. It gives up when the
  pod has been stuck for 30 s or through 2 restarts. A wait that only
  times out still quotes the newest Warning event. Every container uses
  `FallbackToLogsOnError`, so a script's own last words reach its status.
  An existing pod that is stuck is deleted and made again rather than
  waited on, which is also how a pod made by an older engine gets the new
  shape. `Status` reports a stuck pod even with no failed start on record.
  For the ID-map failure, the message says what to do and names the doc
  section.

## Tests that hold it

- `TestPodManifest`: kernel mode has no hostPath and no container is handed
  a device. Every container falls back to its logs. The script falls back
  only on a TUN device. `TestPodManifestTunDevice`: userspace mode mounts
  the hostPath on the tunnel alone, or asks for the plugin's resource with
  no hostPath. `TestWGProbePod`: the probe is the tunnel's shape.
- `TestK8sEnsureSaysWhyThePodIsStuck` (the 11-29 host's status, verbatim):
  the start fails at once with the runtime's message and the hint, and the
  next start makes the pod again. `TestK8sEnsureGivesAStuckPodAWhile`,
  `TestK8sTunnelModeAuto`, `TestK8sTunnelProbeFails`,
  `TestStatusSaysWhyThePodIsStuck`, `TestPodStatusStuck` (`kube`).
- `TestLiveK8sAssistantPod` (live): the pod built in auto mode mounts the
  device exactly when the probe found no kernel WireGuard, and its tunnel
  logs the matching mode.
