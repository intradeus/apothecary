# A custom workspace is its sandbox container

Phase 3 of `docs/plans/custom-definition-plan.md`: the `custom` workspace
definition in the adapter (`internal/adapters/workspace/def_custom.go`).
Nothing sets it yet; phase 4 does, from the workshop.

## Why

The owner's design: a workshop that needs no devcontainer writes two
scripts, and the workspace runs raw in Apothecary's sandbox image, with
no container of its own and no image to name.

## What now

- **The spec carries it**: `EnvSpec.Definition` and `EnvSpec.Custom`
  (`envport.CustomWorkspace`: `OnSandboxStart`, `OnWorkspaceCreate`).
  `envport.DefinitionNeeds` says what each asks of a runtime: a
  devcontainer nested containers, a custom workspace a contained
  sandbox.
- **The pod** (`podManifest`; goldens `custom-*`): the sandbox container
  runs `tini -- apo-sandbox`. With the workshop's Docker off it has no
  daemon, no docker volume, `SYSBOX_HONOR_CAPS=TRUE` (sysbox otherwise
  hands root every capability and ignores a drop) and a readiness probe
  on apo-sandbox's ready marker. With Docker on, apo-sandbox starts
  `apo-dockerd` beside the workspace, under tini, and adds `dev` to the
  docker group. A runtime that does not contain the sandbox is refused
  before any pod. The pod carries `apothecary.io/definition`, part of its
  shape, so a rebuild that switches definition or Docker replaces it; a
  devcontainer's pod is byte-identical to before.
- **No mounts beyond the run folder.** `apo-sandbox` links the paths a
  workspace knows into it: `/home/dev` (seeded once from the image's
  home), `/apothecary`, and `/opt/apothecary` (the shim dir, with
  `tools` linked under it as a devcontainer's is mounted). Links, not
  mounts: they need no privilege and work the same under sysbox, under
  Kata (which takes no subPath) and on a VM's raw-block disk, which
  `apo-data-disk` (pulled out of `apo-dockerd`, idempotent) mounts first.
- **Who runs what.** The engine enters as root. The user (`dev`) is
  reached through `setpriv --reuid --regid --init-groups --reset-env`
  from the image: the shim does not change. With Docker off every
  process the engine starts first drops NET_ADMIN from its bounding set
  (`--bounding-set -net_admin`), so even a Kata sandbox that is
  privileged to mount its disk gives nothing in the workspace the
  network. Detached processes (the port scanner, a port's relay) are
  `setsid -f` with no stdio left on the exec.
- **The scripts** (`RunUserCommands`): the root one from `/` with
  `HOME=/root`, once per container (its marker in the container's own
  filesystem); then the user one in the checkout, once per run (its
  marker in `/apothecary`, on the claim). Both get the workspace's
  environment. A failing script fails the provision and stays unmarked.
- **State**: running once the root script has run in this container; a
  container that restarted in place reads stopped, so the engine
  provisions it again and the script runs.
- **A run keeps its definition until a rebuild**: the definition, and a
  custom one's document and Docker switch (`custom.json` beside the run),
  are what a wake, a recovery and an engine restart use (`keepDefinition`,
  `defFor`). A rebuild takes the spec's, replaces the pod on a claim (on
  emptyDir it keeps it and says so), and starts the home and the run's
  state afresh; the checkout stays.
- **The port scanner** leaves out the relay's port, which a workspace in
  the pod's network namespace sees (`SharesPodNetwork`).
- **The image check** is `Up`'s: no ready marker, or no `dev` user, names
  the image as not Apothecary's sandbox image.

Not done: `ConfigDirty` for a custom workspace (the workshop's document
changed since the run's) needs the workshop's settings, which phase 4
wires.

## Tests

- `TestCustomDefinitionBasics`, `TestCustomEnterArgs`, `TestCustomUp`,
  `TestCustomScripts`, `TestCustomState`, `TestCustomIsKept`,
  `TestCustomProvision` (end to end on the test host: no devcontainer
  CLI, no docker), `TestCustomPod`, `TestCustomRebuildReplacesThePod`;
  the golden pods `custom-sysbox-pvc-gateway`, `custom-docker-sysbox-pvc`,
  `sized-custom-kata-block-claim-gateway`, `sized-custom-kata-emptydir`.
- Live: `TestLiveSandboxLifecycle` with `APOTHECARY_LIVE_DEFINITION=custom`
  in the sysbox and kata suites: the scripts, the user, the tools and the
  editor, the sidecar, ports, SSH, egress; nothing in the workspace changes
  the network (`liveCustomCannotTouchTheNetwork`: as the user, as root, and
  root in a user namespace of its own); a sleep keeps the checkout, the home
  and the run's state, loses what was outside them, and runs the root
  script again but not the user one (`liveCustomSleepWake`).
- Run on this branch, strict (`APOTHECARY_LIVE_STRICT=1`), on the sysbox
  rig and the kata rig with its raw-block storage class: both definitions
  pass, the kata suite's nested cluster and disk limit too. Under kata on
  its claim the sandbox is privileged (it mounts its disk), and the
  bounding-set drop alone keeps the network from the user and the root
  script, also through a new user namespace. The plan's Kata items
  ("Kata with Docker off", "Kata's paths": links, not subPath mounts) are
  settled by that run.
