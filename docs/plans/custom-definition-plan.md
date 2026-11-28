# Plan: `custom`, a workspace definition set on the workshop

Status: built (2026-11-28), phases 0 to 6, with the deviations recorded in
the 2026-11-28 notes in `docs/notes/`. Every decision below is the
owner's, taken on 2026-11-27 and 28. Of "To verify", sysbox in a
Kubernetes pod is settled (the sysbox suite, strict); the Kata items are
for the kata suite.

`custom` is a second workspace definition a workshop can use in place of a
devcontainer. The person who owns the workshop decides how the workspace
is set up, in a short YAML document. The model is a hosted CI runner: our
machine, their setup steps. The `plain` runtime is parked; its plan is
`docs/plans/plain-runtime-and-startup-plan.md`.

Owner: the agent implementing it. Read `AGENTS.md` first; every rule there
applies (conventional commits, no model ids, `task fmt`, `task check`, a
note in `docs/notes/` with each decision and deviation). Each phase is one
pull request, in order, and leaves the tree green and the product working.

## Decisions

1. **The name is `custom`.** A workshop picks `devcontainer` (the
   repository's file, as today, still the default) or `custom`.
2. **It is set on the workshop**, as a YAML document, not read from the
   repository. With `custom` the repository needs no `.devcontainer`.
3. **No image of the user's.** The workspace runs raw in the sandbox
   container: no inner container, nothing for the workshop to name or
   pull.
4. **The only image is Apothecary's sandbox image**, the same one under
   sysbox and kata. It moves from Alpine to the current Ubuntu LTS.
5. **Sysbox and kata only.** Under `privileged`, root in the sandbox is
   root on its node, so a `custom` workshop is refused there when saved.
6. **The agent is never root.** The agent and terminals run as a
   non-root user, `dev`, with no way to become root. The only thing that
   runs as root is the workshop's own script at sandbox start.
7. **Docker is the workshop's existing switch**, not something to
   install by hand. On: the sandbox comes with a working docker. Off: no
   daemon at all.
8. **WireGuard and the gateway stay.** The network policy is the lock,
   and the provisioner's Test checks that the cluster enforces it.

## The document

```yaml
version: 1

on_sandbox_start:
  as_root: |
    apt-get update
    apt-get install -y --no-install-recommends postgresql-client

on_workspace_create:
  as_user: |
    curl -fsSL https://fnm.vercel.app/install | bash
    fnm install 22
    corepack enable pnpm
    pnpm install --frozen-lockfile
```

| Key | Runs as | When | What for |
|---|---|---|---|
| `on_sandbox_start.as_root` | root | each time the run's sandbox starts: a new run, a wake, a rebuild | system packages, which are lost when the sandbox stops |
| `on_workspace_create.as_user` | `dev` | when the run's workspace is made: a new run, a rebuild | toolchains and dependencies, which live in the home and the checkout and are kept |

- `version` is required and is `1`. Both scripts are optional.
- A key says when and who, so nothing rests on a comment. Each moment
  takes only the key above: `as_root` at workspace creation is refused,
  as is any unknown key. An error names the key and its line.
- Each script runs under `bash -eo pipefail`, as a command stage's does.
  A failing one fails the provision.
- The root script runs before any process of the agent's, outside the
  checkout, with nothing from the user's environment. It must not run
  files from the checkout or the home: the agent can write there.
- The user script runs in the checkout.
- Both get the workshop's variables and the size hints, like every
  process the engine starts.
- The document holds nothing the workshop already has: variables,
  Services (what must be running, and its ports), port discovery, the
  editor's extensions.

## What a sandbox keeps

The sandbox container's filesystem goes with its pod. The run's claim
keeps three things: the checkout, the user's home, and `/apothecary`.

| Moment | Kept | Runs |
|---|---|---|
| a new run | nothing | the root script, then the user script |
| a wake after a stop | the three above | the root script |
| a rebuild | the checkout | the root script, then the user script |

- Toolchains installed under the home (nvm, rustup, mise) survive a
  stop, so a wake pays for the root script alone.
- A run keeps the document it started with: a wake runs that one. A
  rebuild takes the workshop's current document. The run's page hints at
  a rebuild when the two differ, as it does for a changed devcontainer.
- There is no cache across runs in this version.

## Our sandbox image

Sysbox and kata are not images. They are two ways a node isolates a pod.
The image is the filesystem the pod's container starts from, and
Apothecary ships one, `apothecary/sandbox`, used under both runtimes and
by both definitions.

- **It moves from Alpine to the current Ubuntu LTS.** The editor has no
  Alpine build, people expect `apt`, and setup scripts written for
  GitHub's runners carry over unchanged.
- **It is lean.** Every node pulls it, and the workshop's scripts add
  the rest. It carries:
  - what the engine calls: bash, git, coreutils, util-linux;
  - what almost every setup script assumes: curl, certificates, unzip,
    a compiler toolchain;
  - the `dev` user;
  - docker, which only the workshop's switch starts;
  - the devcontainer CLI and the tunnel's tools, as today.
- **A workshop does not choose it.** An arbitrary image would have to
  carry all of the above, the node would pull whatever a workshop names
  (outside the egress policy, with the node's credentials), and the
  docker switch could not rely on a daemon being there.
- **An admin can already replace it**: the provisioner's `sandbox_image`
  field and the chart's `images.sandbox`. A replacement is built `FROM`
  ours with more preinstalled, so everything above still holds. That is
  the way to a faster start for a heavy toolchain.

## The sandbox pod under `custom`

The pod keeps its sidecars (`shim-seed`, `tools-seed`, `wg`, `relay`),
its claim, its size and its runtime's shape. Only the sandbox container
differs:

| | Docker off | Docker on |
|---|---|---|
| its command | a small init that stays up and reaps | `apo-dockerd`, as today |
| a docker daemon | none | beside the workspace; the user is in its group |
| docker's data on the claim | no | yes, as today |
| capabilities | the ordinary container set | the runtime's, as today |

- The engine enters with `kubectl exec`, as root. A user's process is
  started through `setpriv` from the image, so the shim does not change.
- The paths a workspace relies on (`/opt/apothecary`, the tools under
  it, `/apothecary`, the home) come from the run folder on the claim.
- If the sandbox container restarts in place, its filesystem is new: the
  next provision sees the root script has not run in it and runs it
  again.

## Network

### What does not change

- **The path out.** A sandbox reaches the internet only through its
  project's gateway, over the WireGuard tunnel the `wg` sidecar sets up.
  The gateway filters by host name. The sidecars, the pod's DNS (the
  gateway) and the engine route stay as they are.
- **The lock.** The pod's NetworkPolicy, enforced by the node from
  outside the pod:
  - in: only the engine, only the relay's port;
  - out, with the firewall on: only WireGuard to the project's gateway
    and HTTP to the engine.

  Breaking the tunnel from inside does not get around the filter. It
  cuts the sandbox off.

### What changes

1. **The Test checks the lock** (phase 0, for every workshop, not only
   `custom`). Nothing verifies today that the cluster enforces
   NetworkPolicy. The provisioner's Test starts two probe pods that dial
   the engine: one free, one under a deny-all policy.
   - The free one must connect; otherwise sandboxes cannot reach the
     engine at all.
   - The denied one must stay refused for a few seconds (policies apply
     with a delay); otherwise Test fails and says that the egress
     firewall and the isolation between runs rest on a network that
     enforces policies, and how to get one.
2. **With Docker off, nothing in the sandbox can change the network.**
   - The sandbox container has the ordinary capability set: no
     `NET_ADMIN`.
   - Under sysbox that takes the environment variable
     `SYSBOX_HONOR_CAPS=TRUE`; without it sysbox gives root every
     capability and ignores a drop.
   - The root script is held to it too, also through a new user
     namespace.
3. **With Docker on, the policy is the lock, as today.** The daemon
   needs `NET_ADMIN`, and the docker group is root in the sandbox. The
   daemon gets the tunnel's MTU, the gateway's DNS and the image mirror,
   as it does now.
4. **The workspace shares the pod's network namespace.**
   - A server it binds on every interface listens on the pod's own
     address. The policy's inbound rule keeps it unreachable from the
     cluster, which is one more reason for item 1.
   - The port scanner now sees the relay's port (7070) and leaves it
     out, as it leaves out the editor's.
   - An exposed port is dialled on loopback, with no sibling lookup.
5. **The tunnel script runs on the new image** (`apo-wg-up`: `wg`, `ip`,
   `sysctl`, `wireguard-go`), which the three runtime suites cover.

### What a process can do, by case

| | Change routes or links | Reach a host the gateway refuses |
|---|---|---|
| devcontainer, ordinary (today) | no | no |
| devcontainer with Docker on (today) | yes | no: the policy |
| `custom`, Docker off, as the user | no | no |
| `custom`, Docker off, in the root script | no | no |
| `custom`, Docker on | yes | no: the policy |

## Phases

### Phase 0: the Test checks NetworkPolicy

Independent of `custom`, and it protects today's workshops.

- `k8sHost.test` gains the two probes of "Network", item 1, after its
  runtime probes. Each is the shim image running its `probe` subcommand
  against the engine's address, labelled so nothing takes it for a
  sandbox, and deleted afterwards with its policy.
- The failure text says what rests on the policy and how a cluster gets
  enforcement (k3s has it; on EKS it is a setting of the network plugin).

Tests: the probes over a fake cluster (enforced, not enforced, the
engine unreachable, a leftover from an earlier Test); live, on k3d,
where policies are enforced.

Done when: Test passes on k3d and on the sysbox and kata rigs, and fails
with the message on a fake cluster that ignores policies.

### Phase 1: the sandbox image on Ubuntu

No behaviour change.

- `deploy/images/sandbox/Dockerfile` on the Ubuntu LTS, with docker from
  its own packages, and what "Our sandbox image" lists.
- `apo-dockerd` stops wrapping the `docker:dind` entrypoint, which today
  does the cgroup and iptables set-up a nested daemon needs. The new
  entrypoint has to do the same. This is the phase's risk.
- `apo-wg-up` on the new image.
- The pins this image names (the devcontainer CLI, `wireguard-go`,
  docker) are held as the others are.

Done when: all four `sandbox-test` entries (harness, k3d, sysbox, kata)
pass on the new image, and the note records its size and a cold pull's
time against today's.

### Phase 2: the adapter stops naming docker

No behaviour change. Today the adapter finds the workspace as a docker
container everywhere: `containerID`, `relayTarget`, `ScanSiblingPorts`,
`startPortScan`, `ExposePort` (`bridge.go`), `rootInit`,
`workspaceState`, `ownsContainer`, `renameContainer`, `pushBuildCache`
(`devcontainer.go`) and `resetSandbox` (`host_k8s.go`). They move behind
the definition:

- run a script as root; run a command as the user; start a detached
  process as either;
- the workspace's state;
- where a port is served, and what siblings listen on (compose's, so the
  devcontainer's);
- rebuild from scratch.

`ownsContainer`, `renameContainer` and `pushBuildCache` become steps of
the devcontainer's own `Up`. `host.go`'s and `definition.go`'s comments
say what is now true: a docker daemon is the devcontainer's detail.

Done when: the golden pods are byte-identical, `task check` and
`task sandbox:test:privileged` pass, and `DockerBin` is read only in
`def_devcontainer.go`.

### Phase 3: `custom` in the adapter

Nothing sets the new fields yet, so no run changes.

- `envport.EnvSpec` gains `Definition` (`""` is `devcontainer`) and the
  parsed `custom` document.
- The adapter takes the definition from the spec; `detect` stays for
  `devcontainer`. It records the document beside the `definition` file
  in the engine's run folder, so a wake and an engine restart have it.
- `podManifest` builds the pod of "The sandbox pod under `custom`",
  capabilities and `SYSBOX_HONOR_CAPS` included. The pod's shape digest
  gains the definition and the Docker switch, so a rebuild that changes
  either replaces the pod.
- `def_custom.go`, on phase 2's seam:
  - `Up`: put the home, the state directory and the tools in place;
  - the two scripts, with the root script's mark in the container's own
    filesystem and the user script's on the claim;
  - user commands and detached starts through `setpriv`;
  - the workspace's state is the pod's; a port is on loopback; a rebuild
    from scratch replaces the pod and clears the home.
- The port scanner leaves out the relay's port.
- `ConfigDirty` compares the recorded document with the workshop's
  current one, read through a hook like `Config.ProjectEnv`.
- `custom` asks its runtime for `Contained`; the adapter refuses it on a
  runtime that is not, before any pod.

Tests:
- golden pods: `custom` with Docker off and on, under sysbox and kata;
- unit: the scripts' order and marks for a new run, a wake and a
  rebuild; a failing script; exec as the user; the user has no way to
  root; the refusal on
  `privileged`; a restarted sandbox container; `ConfigDirty`;
- live: `TestLiveSandboxLifecycle` takes its definition from
  `APOTHECARY_LIVE_DEFINITION` and runs under `custom` in the sysbox and
  kata suites, with the assertions of "To verify" and:
  - what a stop keeps: a file in the home and in `/apothecary` survive a
    sleep and a wake, a file under `/usr/local` does not, and the root
    script ran again;
  - the network tests of the table above, a host denied then allowed,
    no route to another run, and a server bound on every interface not
    reachable from another pod.

Done when: both suites pass under both definitions.

### Phase 4: the workshop's setting

After this phase `custom` works through the API.

- A leaf package parses the document with the YAML library already in
  `go.mod`, strictly, into the type phase 3 added. Its errors carry the
  key and the line.
- `confstore.WorkspaceConfig` gains `definition` and the document, kept
  as written, comments included. Saving a workshop parses it and
  refuses a bad one with the parser's message. A document kept under
  `devcontainer` is ignored, so switching back loses nothing. No
  migration: `projects.workspace` is one JSON column.
- **The runtime check.** `RuntimeChoice.Needs`, one static value for
  every definition, goes. `chooseRuntime` adds the workshop's
  definition's needs to its own: `devcontainer` nested containers,
  `custom` a contained runtime. So saving a `custom` workshop on
  `privileged` is refused, naming sysbox and kata, by the code that
  already refuses Docker there.
- The resolution carries both, and the three `EnvSpec` builders pass
  them (`ensureEnv`, `runEnvSpec`, `envcheck.go`).
- Preflight stops asking a `custom` workshop for a devcontainer
  (`engine.preflight`, `PreflightProject`'s step, renamed `definition`).
- The `ConfigDirty` hook, wired beside `ProjectEnv`.
- `task api`.

Tests: the parser's table (each bad document and the key and line it
names); the conformance fixture; the save's refusals; `TestCheckRuntime`
for each definition; preflight for each; a rebuild from one definition
to the other; envcheck on a `custom` workshop.

### Phase 5: the workshop form

- `WorkspaceSection.svelte`: the pick between the two definitions, and
  an editor for the document that starts from a commented example and
  shows the save's error at its line.
- The domain type and both mappers.
- The texts in `i18n/locales/en/misc.ts`: what each moment is for, what
  a stop keeps, that `custom` needs sysbox or kata.
- `docs/frontend-standards.md` applies: role tokens, a test beside each
  component, `task ui:lint`, the coverage floors.

Done when: a workshop on a repository with no `.devcontainer` is made in
the UI and its first run reaches a ready workspace.

### Phase 6: documentation

- A reference for the document: the two scripts, what a stop keeps,
  docker, what our image carries and how an admin replaces it.
- `docs/kubernetes.md`: the network (what the lock is, what the
  cluster's network must do, what Docker on means), and the image.
- `README.md`: the security section, and where it says a workspace is
  the repository's own devcontainer.
- A note in `docs/notes/` per decision above and per item below.

## To verify

Each is an assertion in phase 3's live suite unless it says otherwise.

- **Capabilities under sysbox in a Kubernetes pod.** Verified on
  2026-11-28 with sysbox 0.7.2 under docker only: with
  `SYSBOX_HONOR_CAPS=TRUE`, root is refused a new link and a route
  change, also from a new user namespace, and installing a package,
  adding a user, `chown` and `su` still work. The same must hold in a
  pod with `hostUsers: false`: deleting the default route is refused as
  the user and in the root script.
- **Kata with Docker off.** Its sandbox is privileged inside its VM
  today, for the daemon and to mount a raw-device claim. It should run
  unprivileged where it has nothing to mount. Where it must mount its
  disk, every process the engine starts loses `NET_ADMIN` from its
  bounding set instead. The VM is the boundary there and the policy
  still the lock, so this is depth.
- **Kata's paths.** Kata takes no `subPath`, so the home, `/apothecary`
  and `/opt/apothecary` cannot be mounted from the claim as under
  sysbox. Find what puts them in place there.
- **The nested daemon on the new image** (phase 1): the cgroup set-up
  the `docker:dind` entrypoint does, under each runtime.
- **The probes and the engine's own policy** (phase 0): the free probe
  must be allowed to reach the engine the way a sandbox is.

## Not in this plan

- The `plain` runtime. A `custom` workshop with Docker off is the shape
  it needs, and will run on it with no change to its document.
- A definition file in the repository; an inner container; an image
  chosen per workshop. If that is ever wanted, a workshop picks among
  images an admin approved, as it picks a runtime.
- A cache of the root script's result across runs.
- In the document: `sudo` for the agent, a user script at every sandbox
  start, declared ports, environment variables. The workshop's Services,
  port discovery and variables already cover the last three.
- Replacing WireGuard or the gateway. A proxy by environment variables
  breaks tools that ignore them and nested containers; a sidecar that
  redirects inside the pod is as changeable as the tunnel; host-name
  policies in the cluster's own network need one specific network
  plugin on every cluster.
- A seccomp profile on the sandbox container: worth trying under sysbox
  later, to narrow what a new user namespace can reach.
