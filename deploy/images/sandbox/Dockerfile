# The Kubernetes sandbox: one pod per run runs this image. The engine
# `kubectl exec`s into it: git (the clone), the devcontainer CLI (build,
# exec) and the docker CLI (with its compose and buildx plugins) against the
# pod's own docker daemon (apo-dockerd), when the workspace definition has
# one. WireGuard and iproute2 bring up the run's tunnel to its project's
# egress gateway (apo-wg-up); wireguard-go is that tunnel on a kernel
# without the WireGuard module (a Kata guest's). apo-runc is the runc its
# docker daemon runs containers with under the userns runtime (apo-dockerd,
# APO_USERNS_NESTING). Build context: this dir, and workspace/aporunc as the
# named context aporunc (deploy/images.sh).
#
# Ubuntu LTS, not Alpine: a workspace defined on the workshop (the `custom`
# definition) runs in this container itself, and needs what a workspace
# expects of a machine: glibc (the editor has no musl build), apt, and a
# user of its own (`dev`, uid 1000).
#
# wireguard-go is built from its module at a pinned version: `go install`
# checks the module against the Go checksum database, the pin's checksum.
FROM golang:1.26-alpine AS wireguard-go
ARG WIREGUARD_GO_VERSION=v0.0.0-20261024220952-b3bc704ef0ee
RUN CGO_ENABLED=0 GOBIN=/out go install -trimpath -ldflags="-s -w" golang.zx2c4.com/wireguard@${WIREGUARD_GO_VERSION}

FROM golang:1.26-alpine AS apo-runc
COPY --from=aporunc . /src/
RUN cd /src && go mod init apo-runc >/dev/null \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/apo-runc .

# The devcontainer CLI, installed where npm is and copied without it:
# Ubuntu's npm brings some 160 MB of node modules the sandbox never runs.
FROM ubuntu:26.04 AS devcontainer-cli
ARG DEVCONTAINER_CLI_VERSION=0.86.0
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates nodejs npm \
    && npm install -g --prefix /out @devcontainers/cli@${DEVCONTAINER_CLI_VERSION}

# docker itself: the daemon, containerd, runc, the CLI and its plugins, and
# the dind entrypoint (cgroup and iptables set-up for a nested daemon), all
# static binaries, taken from the same image the sandbox ran on before: one
# docker version, whatever the base.
FROM docker:29-dind AS docker

FROM ubuntu:26.04
# e2fsprogs: a Kata sandbox on a raw-block claim formats it (apo-dockerd).
# iptables, pigz, xz-utils: what dockerd and the dind entrypoint call.
# netcat-openbsd, procps, iputils-ping: the live suites' probes, and what
# anyone at a terminal reaches for. No compiler toolchain: a workspace that
# needs one installs build-essential in its setup, in seconds.
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
       bash ca-certificates coreutils curl e2fsprogs file findutils git grep gawk \
       iproute2 iptables iputils-ping kmod less netcat-openbsd nodejs openssh-client \
       pigz procps sudo tini unzip util-linux wireguard-tools xz-utils zip \
    && rm -rf /var/lib/apt/lists/* \
    # The workspace's own user, uid 1000 like the image's default one.
    && userdel -r ubuntu \
    && useradd -m -u 1000 -s /bin/bash dev \
    # dind's entrypoint falls back to legacy iptables from this directory
    # when the node's netfilter has no nf_tables (docker-library/docker#463).
    && mkdir -p /usr/local/sbin/.iptables-legacy \
    && for b in iptables iptables-save iptables-restore ip6tables ip6tables-save ip6tables-restore; do \
         ln -s "/usr/sbin/$(echo "$b" | sed 's/^\(ip6\?tables\)/\1-legacy/')" "/usr/local/sbin/.iptables-legacy/$b"; \
       done
# Everything dind's /usr/local/bin holds (dockerd, its containerd shim, runc,
# docker-init, docker-proxy, the CLI, the dind entrypoint), as it is.
COPY --from=docker /usr/local/bin/ /usr/local/bin/
COPY --from=docker /usr/local/libexec/docker/cli-plugins /usr/local/libexec/docker/cli-plugins
COPY --from=devcontainer-cli /out/lib/node_modules/@devcontainers/cli /usr/local/lib/node_modules/@devcontainers/cli
# `devcontainer` is a wrapper, not the CLI's own entry point: the CLI's exec
# drops the end of a long output unless its stdout blocks (blocking-stdio.js).
COPY blocking-stdio.js /usr/local/lib/apothecary/
COPY --from=wireguard-go /out/wireguard /usr/local/bin/wireguard-go
COPY --from=apo-runc /out/apo-runc /usr/local/bin/apo-runc
COPY apo-dockerd apo-wg-up apo-sandbox apo-data-disk devcontainer /usr/local/bin/
ENV DOCKER_TLS_CERTDIR=
VOLUME /var/lib/docker
CMD ["apo-dockerd"]
