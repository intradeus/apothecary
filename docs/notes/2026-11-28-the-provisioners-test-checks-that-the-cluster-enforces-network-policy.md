# The provisioner's Test checks that the cluster enforces network policy

Phase 0 of `docs/plans/custom-definition-plan.md`.

## Why

A sandbox's egress firewall and its isolation from other runs rest on its
NetworkPolicy: it may send only WireGuard to its project's gateway and
HTTP to the engine, and only the engine may dial its relay. The tunnel in
the pod is the way to the gateway, not the lock; a root process that tears
it down is held by the policy, which the node enforces from outside the
pod. A cluster whose network plugin ignores policies says nothing about
it, and the docs' "NetworkPolicy enforcement" requirement was checked by
nobody. The `custom` definition runs its root script in the sandbox
itself, so the policy carries more of the weight there.

## What now

- `k8sHost.test`, after the runtime probes, runs `probePolicies`
  (`internal/adapters/workspace/policy_probe.go`): two throwaway pods,
  each under a policy of its own made first, dialing the engine's
  address.
  - **allowed**: the egress rule a sandbox gets to the engine
    (`enginePeer`, now shared with `networkPolicy`). It must reach the
    engine, else no sandbox could either, and the Test says so.
  - **denied**: a policy that allows no egress. It waits five seconds
    (a plugin may apply a policy a moment after a pod starts), tries
    three times, and must never get through. If it does, the Test fails
    and says what rests on the policy and how a cluster gets one.
- The pods dial an IP, resolved by the engine as for a sandbox's route:
  under a policy with no egress, a name would fail to resolve and read as
  refused for the wrong reason.
- They run the sandbox image (bash and `timeout`; every node pulls it for
  sandboxes anyway), unprivileged, on the default runtime, with no
  service-account token. The answer is the container's exit code (10
  reached, 11 refused), so a pod that fails for another reason (an image
  it cannot pull) is reported as that, never as an answer.
- Pods and policies carry `apothecary.io/policy-probe=<id>-<role>`, no
  run label, and are deleted whatever happens.
- The runtime probe's wait loop is now `awaitProbe`, shared by both.

Not done: checking the ingress side (another pod dialing a sandbox's
relay). An enforcing plugin enforces both directions; the egress probe is
the one a single namespace can run without a sandbox.

## Tests

- `TestPolicyProbeEnforced` (the policies, the pods, each policy
  selecting its own pod, the deletions, firewall on and off),
  `TestPolicyProbeFailures` (not enforced, the engine unreachable, no
  answer, a pod that never ran, refusals, a vanished pod),
  `TestPolicyProbeOutsideEngine`, `TestPolicyProbeScript`,
  `TestTestChecksPolicies`; `TestK8sProbe` and `TestRuntimeProbe`
  unchanged in what they assert.
- Live: `TestLiveK8sPolicyProbe` on k3d (k3s enforces policies), in the
  k3d suite's `TestLiveK8s` run.
