# helm-docs is a pinned binary, not go run

## Why

`task chart:lint` (so `task repo:lint` and CI's repo-lint) checked the
chart's README with `go run github.com/norwoodj/helm-docs/cmd/helm-docs@v1.14.2`.
`go run pkg@version` does more than fetch that version: it also looks up the
module's newest release to report a deprecation. On 2026-12-01 helm-docs had
just tagged v1.15.1 and sum.golang.org answered 404 for it (its own fetch
from GitHub had failed, and it caches that answer). `go run` then exited
before helm-docs ran, the check diffed the README against nothing, and
reported it stale, on a tree where nothing had changed. The pinned v1.14.2
was never in question; a release we do not use broke the check, on every
laptop and in CI alike.

## What now

helm-docs is pinned like shellcheck and k3d:

- `.devcontainer/Dockerfile` `ARG HELM_DOCS_VERSION`, the release tarball
  checked against the sums of the release's `checksums.txt` (amd64 and
  arm64);
- CI's repo-lint job installs the same release and the same amd64 checksum;
- `task pin:helm-docs` refuses another version, and `chart:lint` and
  `chart:docs` depend on it and run `helm-docs` from the PATH. A laptop
  installs that release (README, "Development"; AGENTS.md).

actionlint is still `go run …@v1.7.12`, and has the same exposure. It
stayed as it is, to keep this change to the check that broke.

## Tests

`internal/devtools/devcontainer` `TestToolPinsMatchCI`: CI's helm-docs
version and checksum are the devcontainer's, the Taskfile reads the ARG,
never `go run`s helm-docs, and `chart:lint` and `chart:docs` depend on
`pin:helm-docs`.
