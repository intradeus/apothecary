# A custom workspace also runs under userns

## Why

The plan put `custom` on sysbox and kata only. Those were then the only
runtimes that contain the sandbox from its node. Main has since added
`userns`: plain runc in a user namespace that belongs to the pod
(`2026-11-27-the-userns-runtime-is-plain-runc-in-the-pods-own-user-namespace.md`),
which is `Contained` in the runtime table too. What the plan wanted was a
root script that is never root on the node, and `userns` gives that: the
pod's root is an unprivileged uid there.

## What now

A custom workspace runs under any runtime whose capabilities say
`Contained`, the same trait the save, the form and the pod already check
(`DefinitionNeeds`). Under `userns`:

- with the workshop's Docker off, the sandbox container gets no security
  context of its own: no added capabilities, and the cluster's default
  seccomp and AppArmor. Every process the engine starts there also drops
  NET_ADMIN from its bounding set, as under sysbox;
- with Docker on, it gets what `userns` gives a docker daemon
  (`usernsSecurity`: SYS_ADMIN, NET_ADMIN, seccomp and AppArmor
  unconfined), and `apo-sandbox` starts that daemon through `apo-dockerd`,
  which checks the user namespace and the writable cgroup first. That is
  the runtime's own trade-off: for the operator's own projects.

The refusal names every contained runtime from the table
(`containedRuntimes`) instead of a fixed list, and the form's message and
the docs name `userns` as well.

## Tests

- The golden pods `custom-userns-pvc-gateway` and
  `custom-docker-userns-pvc`; `TestCustomPod` reads the refusal's list.
- `task sandbox:test:userns` now runs `TestLiveSandboxLifecycle` again
  with `APOTHECARY_LIVE_DEFINITION=custom`. On 2026-11-28 the rig ran it
  strict, with both definitions passing, and
  `liveCustomCannotTouchTheNetwork` held.
