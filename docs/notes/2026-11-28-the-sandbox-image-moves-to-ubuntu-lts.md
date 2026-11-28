# The sandbox image moves to Ubuntu LTS

Phase 1 of `docs/plans/custom-definition-plan.md`.

## Why

The sandbox image was `docker:29-dind`, which is Alpine. The `custom`
workspace definition runs the workspace in the sandbox container itself,
and a workspace needs glibc (the editor has no musl build), apt, and a
user of its own. Ubuntu over Debian (the owner's choice): setup scripts
written for GitHub's runners carry over unchanged.

## What now

- `deploy/images/sandbox/Dockerfile` is `ubuntu:26.04` (26.04.1 LTS).
- **docker is the same docker.** Its static binaries (dockerd, the
  containerd shim, runc, docker-init, docker-proxy, the CLI, the buildx
  and compose plugins) and dind's entrypoint and `dind` script are copied
  from `docker:29-dind`, the image the sandbox ran on before: the daemon,
  its cgroup and iptables set-up, and its versions (29.10.0, compose
  5.7.1, buildx 0.39.0 today) do not change with the base. `apo-dockerd`
  still execs `dockerd-entrypoint.sh`.
- dind's entrypoint falls back to legacy iptables from
  `/usr/local/sbin/.iptables-legacy` when the node has no nf_tables; the
  image links Ubuntu's `xtables-legacy-multi` there.
- The devcontainer CLI is installed in a builder stage and copied without
  npm (Ubuntu's npm brings some 160 MB of node modules). `nodejs` stays:
  the CLI runs on it.
- The image's default `ubuntu` user (uid 1000) is replaced by `dev`
  (uid 1000), the `custom` workspace's user.
- No compiler toolchain. The plan listed one; it was 200 MB of the first
  build. A workspace that needs one installs `build-essential` in its
  setup, in seconds.
- Size: 646 MB, against 411 MB on Alpine. docker's binaries are 290 MB of
  either.
- The live fixtures' git daemon no longer runs `apk add git-daemon`:
  Ubuntu's `git` ships `git daemon`.

## Tests

- By hand on this host: the daemon comes up and runs a container under
  `--privileged` and under sysbox-runc 0.7.2.
- `task sandbox:test:k8s` on k3d: `TestLiveK8sRuntimeProbe`,
  `TestLiveK8sPolicyProbe`, `TestLiveK8sWireGuardFallback` (the tunnel
  script on the new image, kernel and userspace).
- `task sandbox:test:privileged`: a devcontainer's whole life on it.
- The sysbox and kata suites, CI's `sandbox-test` matrix.
