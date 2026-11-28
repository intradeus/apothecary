# The adapter reaches the workspace through its definition

Phase 2 of `docs/plans/custom-definition-plan.md`.

## Why

`host.go` said everything the adapter does once the workspace exists is
definition-blind. It was not: the adapter found the workspace as a docker
container by its id-label everywhere (`containerID`, `relayTarget`,
`ScanSiblingPorts`, `startPortScan`, `ExposePort`, `rootInit`,
`workspaceState`, `ownsContainer`, `renameContainer`, `pushBuildCache`,
and the host's `resetSandbox`). The `custom` definition has no container
of its own, so those had to become the definition's.

## What now

- `Definition` gains `ID`, `EnterArgs` (a command prefix as root or the
  user, detached or not, beside `ExecArgs`), `State`, `RelayTarget`,
  `SiblingPorts`, `Reset` and `Finish`.
- The devcontainer's versions are the old code, moved into
  `def_devcontainer_run.go`, and run the same command lines; the
  package's tests assert them unchanged.
- `devcontainerDef.Up` now checks that the container the CLI handed back
  is its own and retries once (what `Adapter.up` did); the raw `up` is
  `upOnce`.
- The expose-routing cache (siblings a scan saw) stays the adapter's:
  `relayTarget` asks the definition first, then the cache, then loopback.
- The host's `resetSandbox` takes the definition's reset and runs it when
  the sandbox is up.
- `Finish` is the devcontainer's build-cache push and container rename,
  still last in a provision.

Outside the devcontainer's files, docker is now named only by the pod
manifest (its daemon's mounts and readiness probe), which phase 3 makes
per definition.

## Tests

- The package's tests, through the seam (`devDef`, `envOf`,
  `relayTargetOf`, `devReset` in `fixtures_test.go`);
  `TestDevcontainerEnterArgs`.
- `task sandbox:test:privileged`.
