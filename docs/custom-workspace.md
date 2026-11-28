# A workspace set up on the workshop (`custom`)

A workshop sets its runs' workspaces up in one of two ways
(*Workshop → Workspace → Workspace definition*):

- **The repository's devcontainer** (the default):
  `.devcontainer/devcontainer.json`, built and run on the sandbox's own
  docker daemon. Each branch brings its own.
- **Set up here** (`custom`): the repository needs no devcontainer. The
  workspace is Apothecary's sandbox itself (Ubuntu LTS), set up by two
  scripts the workshop writes in a short YAML document.

`custom` is the model of a hosted CI runner: Apothecary's machine, the
workshop's setup steps. It needs a sandbox runtime that contains the
sandbox from its node, `sysbox`, `kata` or `userns`: its root script runs in the
sandbox itself, and under `privileged` that is root on the node. A
`custom` workshop on `privileged` is refused when it is saved.

## The document

```yaml
version: 1

on_sandbox_start:
  as_root: |
    apt-get update
    apt-get install -y --no-install-recommends postgresql-client

on_workspace_create:
  as_user: |
    npm ci
```

| Key | Runs as | When | Put there |
|---|---|---|---|
| `on_sandbox_start.as_root` | root | each time the run's sandbox starts: a new run, a wake after a stop, a rebuild | system packages, which go with the sandbox when it stops |
| `on_workspace_create.as_user` | `dev` | when the run's workspace is made: a new run, a rebuild | toolchains and dependencies, in the home and the checkout, which a stop keeps |

- `version` is required and is `1`. Either script may be left out.
- Each script runs under `bash -eo pipefail`. A failing one fails the
  provision, and runs again at the next.
- The root script runs from `/`, with `HOME=/root`, before anything of the
  agent's. The user script runs in the checkout.
- Both get the workshop's variables and the size hints (`APO_CPUS`,
  `APO_MEMORY_MIB`), like every process in the workspace.
- A key says when and who. Each moment takes only its own key:
  `as_root` under `on_workspace_create` is refused, as is any unknown
  key, and the error names the key and its line. The form checks as you
  type, with the engine's own reading
  (`POST /api/workspace/custom/validate`).
- The document holds nothing the workshop already has: variables,
  Services (what must be running, and its ports), port discovery, the
  editor's extensions, Docker.

## Who runs what

- The agent, terminals, SSH sessions, the editor and the user script run
  as `dev` (uid 1000), with no way to become root: no sudo.
- Root exists only in the root script, which the workshop's owner wrote
  and the agent cannot edit. It must not run files from the checkout or
  the home, which the agent can write.

## What a stop keeps

A sandbox stopped when idle keeps three things, on the run's claim: the
checkout, the user's home (`/home/dev`) and the run's state
(`/apothecary`). Everything else is the image's, new at each start.

| Moment | Kept | Runs |
|---|---|---|
| a new run | nothing | the root script, then the user script |
| a wake after a stop | the three above | the root script |
| a rebuild | the checkout | the root script, then the user script |

So put toolchains in the home (nvm, rustup, mise, `pip --user`): a wake
then pays for the root script alone. There is no cache across runs: each
new run pays for both scripts once.

A run keeps the document it was built with until a rebuild: a wake runs
that one, whatever the workshop says now, and the run's page hints at a
rebuild when the two differ. A rebuild replaces the sandbox (on `pvc`
storage) and starts the home and the run's state afresh.

## Docker

The workshop's *Docker in workspaces* switch:

- **Off**: no docker daemon at all, and nothing in the workspace can
  change the pod's network. The sandbox container has the ordinary
  container capabilities, no `NET_ADMIN` (under sysbox,
  `SYSBOX_HONOR_CAPS=TRUE`), and every process the engine starts drops
  `NET_ADMIN` from its bounding set: the user, the root script, and root
  in a user namespace of its own are all refused.
- **On**: the sandbox's docker daemon runs beside the workspace, its
  socket the `dev` user's (the docker group), configured as a
  devcontainer's is (the tunnel's MTU, the gateway's DNS and image
  mirror), its data on the run's claim. The docker group is root in the
  sandbox, so the network policy is the egress lock, as for any
  workspace with Docker on.

Installing docker by hand with the switch off does not work: the daemon
cannot set its network up. Turn the switch on.

## Apothecary's sandbox image

The workspace is the sandbox image, `apothecary/sandbox`: Ubuntu LTS
with bash, git, curl, certificates, unzip, Node (for the devcontainer
CLI), docker, the `dev` user, and the tunnel's tools. No compiler
toolchain: `apt-get install -y build-essential` in the root script.

A workshop does not choose the image. An admin can replace it for the
instance (the provisioner's `sandbox_image`, the chart's
`images.sandbox`) with one built `FROM` it with more preinstalled, which
is the way to a faster start for a heavy toolchain.

## Network

As for every workspace: the sandbox reaches the internet only through
its workshop's egress gateway, over the WireGuard tunnel the pod's `wg`
sidecar sets up, and the pod's NetworkPolicy, enforced by the node, is
the lock (`docs/kubernetes.md`, "Cluster requirements"). A `custom`
workspace is in the pod's own network namespace: a server it binds on
every interface listens on the pod's address, which the policy keeps
unreachable from the rest of the cluster.
