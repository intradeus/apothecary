package workspace

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
)

// The devcontainer's container, once built: a container on the sandbox's
// own docker daemon, found by its id-label, entered with docker exec.

// Up builds (or reuses) the container and makes sure the one the CLI hands
// back is one it created for this workspace, with our mounts and labels.
//
// For a compose configuration the CLI does not look its container up by our
// id-labels: it takes whatever container the compose project already has for
// the service, and reuses it as it is. A repository whose initializeCommand
// runs `docker compose up -d` with the devcontainer's own service (so that
// VS Code reuses it) starts that container itself, and it does so on every
// `up`, a recovery's too: the override the CLI adds changes the service's
// config, so compose replaces our container with its own. The container the
// CLI returns then has neither /opt/apothecary nor our labels, and every
// later step fails on it.
//
// Such a container is never ours to keep, so one more `up` with
// --remove-existing-container replaces it: the CLI removes it and creates the
// service's container with our mounts and labels, the sibling services left
// running. If even that leaves a foreign container, the error says so.
func (d devcontainerDef) Up(ctx context.Context, e defEnv, spec envport.EnvSpec, o upOptions) (Workspace, error) {
	ws, err := d.upOnce(ctx, e, spec, o)
	if err != nil {
		return Workspace{}, err
	}
	ours, err := d.ownsContainer(ctx, e, ws.ContainerID)
	if err != nil || ours {
		return ws, err
	}
	if !o.removeExisting {
		if o.plog != nil {
			o.plog("→ the devcontainer CLI reused a container it did not create (the repository's initializeCommand started it?): replacing it\n")
		}
		o.removeExisting = true
		if ws, err = d.upOnce(ctx, e, spec, o); err != nil {
			return Workspace{}, err
		}
		if ours, err = d.ownsContainer(ctx, e, ws.ContainerID); err != nil || ours {
			return ws, err
		}
	}
	return Workspace{}, fmt.Errorf("workspace %s: the devcontainer CLI reused container %s, which it did not create, so it has none of apothecary's mounts and labels; does the repository's initializeCommand start the devcontainer's service?", e.name, shortID(ws.ContainerID))
}

// dockerBin is the docker CLI the definition drives.
func (d devcontainerDef) dockerBin() string {
	if d.docker == "" {
		return "docker"
	}
	return d.docker
}

// ownsContainer reports whether the container carries this workspace's
// id-label, on the run's daemon.
func (d devcontainerDef) ownsContainer(ctx context.Context, e defEnv, containerID string) (bool, error) {
	out, stderr, code, err := e.run(ctx, d.dockerBin(),
		[]string{"ps", "-aq", "--filter", "id=" + containerID, "--filter", "label=" + label(e.name)}, nil, nil)
	if err != nil {
		return false, err
	}
	if code != 0 {
		return false, fmt.Errorf("workspace %s: look up container %s: exit %d: %s", e.name, shortID(containerID), code, shell.Tail(string(stderr), 512))
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// ID resolves the env's running container via the id label (on the run's
// inner daemon).
func (d devcontainerDef) ID(ctx context.Context, e defEnv) (string, error) {
	cidOut, _, code, err := e.run(ctx, d.dockerBin(),
		[]string{"ps", "-q", "--filter", "label=" + label(e.name)}, nil, nil)
	if err != nil {
		return "", err
	}
	cid, _, _ := strings.Cut(strings.TrimSpace(string(cidOut)), "\n")
	if code != 0 || cid == "" {
		return "", fmt.Errorf("workspace %s: no running container", e.name)
	}
	return cid, nil
}

// EnterArgs: docker exec into the container. Detached and not as root, it
// runs as the image's default user (`USER node` in a Dockerfile), which is
// not always the configuration's remote user: ExecArgs is that one.
func (d devcontainerDef) EnterArgs(id string, root, detach bool) []string {
	args := []string{d.dockerBin(), "exec"}
	if detach {
		args = append(args, "-d")
	}
	if root {
		args = append(args, "-u", "root")
	}
	return append(args, id)
}

// State maps the workspace container's `docker ps` state for our id-label,
// on the sandbox's inner daemon. A sandbox that refuses the exec is
// errSandboxBroken, which the adapter reads as a state: the host did answer.
func (d devcontainerDef) State(ctx context.Context, e defEnv) (envport.EnvStatus, error) {
	stdout, stderr, code, err := e.run(ctx, d.dockerBin(),
		[]string{"ps", "-a", "--filter", "label=" + label(e.name), "--format", "{{.State}}"}, nil, nil)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("docker ps: exit %d: %s", code, shell.Tail(string(stderr), 512))
	}
	state, _, _ := strings.Cut(strings.TrimSpace(string(stdout)), "\n")
	switch state {
	case "":
		return envport.EnvAbsent, nil
	case "running":
		return envport.EnvRunning, nil
	case "created", "restarting":
		return envport.EnvStarting, nil
	default: // exited, paused, dead, removing
		return envport.EnvStopped, nil
	}
}

// RelayTarget picks the host the in-container relay should dial for port.
//
// The relay runs inside the WORKSPACE container, so its loopback only reaches
// what the workspace itself serves. In a compose devcontainer the interesting
// ports often belong to SIBLING services (a database, a cache): those have
// their own network namespace and answer at <service>:<port> — the compose
// service name is a DNS alias on the shared network — never on the workspace's
// 127.0.0.1. Relaying to loopback there just gets connection-refused.
//
// Siblings are matched on declared image ports (Config.ExposedPorts), not a
// runtime probe: a service's port is declarative, while an app's dev-server
// port is started at runtime and never declared — so an unmatched port
// correctly falls back to loopback, preserving today's behavior for
// non-compose workspaces and for the workspace's own ports.
func (d devcontainerDef) RelayTarget(ctx context.Context, e defEnv, cid string, port int) string {
	project := d.inspectField(ctx, e, cid, `{{index .Config.Labels "com.docker.compose.project"}}`)
	if project == "" {
		return loopback // not a compose devcontainer: nothing else to reach
	}
	out, _, code, err := e.run(ctx, d.dockerBin(),
		[]string{"ps", "-q", "--filter", "label=com.docker.compose.project=" + project}, nil, nil)
	if err != nil || code != 0 {
		return loopback
	}
	var candidates []string
	for _, sib := range strings.Fields(string(out)) {
		if strings.HasPrefix(cid, sib) || strings.HasPrefix(sib, cid) {
			continue // the workspace container itself
		}
		meta := d.inspectField(ctx, e, sib,
			`{{index .Config.Labels "com.docker.compose.service"}} {{json .Config.ExposedPorts}}`)
		svc, exposed, _ := strings.Cut(meta, " ")
		if svc == "" || !strings.Contains(exposed, fmt.Sprintf("%q", strconv.Itoa(port)+"/tcp")) {
			continue
		}
		candidates = append(candidates, svc)
	}
	if len(candidates) == 0 {
		// No service DECLARES this port. It may still be a runtime listener a
		// sibling scan discovered (an undeclared db, a service that binds a
		// port it never exposed in its image): the adapter routes there if it
		// saw one (scannedSibling).
		return loopback
	}
	// Deterministic on ties, and loud about it — silently guessing between two
	// services would be a confusing way to reach the wrong database.
	sort.Strings(candidates)
	if len(candidates) > 1 {
		slog.Warn("devcontainer: several compose services declare this port; relaying to the first",
			"port", port, "services", candidates, "chosen", candidates[0])
	}
	return candidates[0]
}

// SiblingPorts discovers listeners inside the
// run's compose SIBLING containers — a database or cache the in-workspace
// scanner cannot see. Only wildcard binds (0.0.0.0/::) are reported: a
// loopback-only listener in a sibling is unreachable across containers, so
// listing it would only offer an expose that connection-refuses. The routes
// prime the adapter's expose-routing cache (scannedSibling). Best-effort per
// sibling: no shell, no cat, or no procfs just yields nothing.
func (d devcontainerDef) SiblingPorts(ctx context.Context, e defEnv, cid string, exclude map[int]bool) ([]envport.ObservedPort, map[int]string) {
	project := d.inspectField(ctx, e, cid, `{{index .Config.Labels "com.docker.compose.project"}}`)
	if project == "" {
		return nil, nil // not a compose devcontainer: no siblings
	}
	out, _, code, err := e.run(ctx, d.dockerBin(),
		[]string{"ps", "-q", "--filter", "label=com.docker.compose.project=" + project}, nil, nil)
	if err != nil || code != 0 {
		return nil, nil
	}
	var observed []envport.ObservedPort
	routes := map[int]string{}
	for _, sib := range strings.Fields(string(out)) {
		if strings.HasPrefix(cid, sib) || strings.HasPrefix(sib, cid) {
			continue // the workspace container itself — scanned in-container
		}
		svc := d.inspectField(ctx, e, sib, `{{index .Config.Labels "com.docker.compose.service"}}`)
		if svc == "" {
			continue
		}
		tables, _, code, err := e.run(ctx, d.dockerBin(),
			[]string{"exec", sib, "sh", "-c", "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null"}, nil, nil)
		if err != nil || code != 0 {
			continue // scratch image, no shell, exec disabled — skip silently
		}
		for _, port := range parseWildcardListeners(string(tables)) {
			if port < 9 || exclude[port] {
				continue
			}
			if _, seen := routes[port]; seen {
				continue // first sibling wins the port (deterministic via ps order)
			}
			routes[port] = svc
			observed = append(observed, envport.ObservedPort{Port: port, Service: svc})
		}
	}
	sort.Slice(observed, func(i, j int) bool { return observed[i].Port < observed[j].Port })
	return observed, routes
}

// parseWildcardListeners returns the ports of LISTEN (st=0A) rows whose local
// address is a wildcard bind (0.0.0.0 or ::) in a /proc/net/tcp{,6} table —
// the sibling listeners actually reachable from another container.
func parseWildcardListeners(table string) []int {
	var out []int
	seen := map[int]bool{}
	lines := strings.Split(table, "\n")
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		hexIP, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		// Wildcard only: all-zero v4 (8 chars) or v6 (32 chars).
		if hexIP != strings.Repeat("0", len(hexIP)) || (len(hexIP) != 8 && len(hexIP) != 32) {
			continue
		}
		port, err := strconv.ParseInt(hexPort, 16, 32)
		if err != nil || port < 1 || port > 65535 || seen[int(port)] {
			continue
		}
		seen[int(port)] = true
		out = append(out, int(port))
	}
	return out
}

// inspectField returns one `docker inspect --format` value from the run's
// inner daemon, or "" on any failure (callers treat that as "unknown" and
// fall back).
func (d devcontainerDef) inspectField(ctx context.Context, e defEnv, ref, format string) string {
	out, _, code, err := e.run(ctx, d.dockerBin(),
		[]string{"inspect", ref, "--format", format}, nil, nil)
	if err != nil || code != 0 {
		return ""
	}
	v := strings.TrimSpace(string(out))
	if v == "<no value>" {
		return ""
	}
	return v
}

// Reset empties the sandbox's daemon: every container (workspace and
// compose siblings), their volumes and networks.
func (d devcontainerDef) Reset(ctx context.Context, e defEnv) error {
	docker := func(args ...string) ([]byte, error) {
		out, stderr, code, err := e.run(ctx, d.dockerBin(), args, nil, nil)
		if err != nil {
			return nil, err
		}
		if code != 0 {
			return nil, fmt.Errorf("docker %s: exit %d: %s", args[0], code, shell.Tail(string(stderr), 512))
		}
		return out, nil
	}
	out, err := docker("ps", "-aq")
	if err != nil {
		return err
	}
	if ids := strings.Fields(string(out)); len(ids) > 0 {
		if _, err := docker(append([]string{"rm", "-f", "-v"}, ids...)...); err != nil {
			return err
		}
	}
	if _, err := docker("volume", "prune", "-af"); err != nil {
		return err
	}
	_, err = docker("network", "prune", "-f")
	return err
}

// Finish, once the workspace answers: the other half of the build cache
// (the CLI builds with BUILDKIT_INLINE_CACHE=1, so the image it just built
// carries the metadata --cache-from needs, but only if the image outlives
// this run's daemon, which is what the push is for; it is the ONLY export
// path a compose devcontainer has), then the container's human-friendly
// docker name. Nothing depends on the name (every lookup keys off the
// container ID or the id-label), so it is last.
//
// Only a run that may write the cache (o.cacheWrite) pushes: the gateway
// refuses any other.
func (d devcontainerDef) Finish(ctx context.Context, e defEnv, ws Workspace, o upOptions) {
	if o.cacheWrite {
		d.pushBuildCache(ctx, e, o.gwIP, o.project, ws.ContainerID, o.log)
	}
	d.renameContainer(ctx, e, ws.ContainerID)
}

// renameContainer gives the CLI-built container a human-friendly docker name
// (the run's slug). Cosmetic and best-effort: every lookup keys off the
// apothecary.env id-label, and on reuse the container is already named `name`
// so docker rejects the no-op rename — a non-zero exit is logged, never fatal.
func (d devcontainerDef) renameContainer(ctx context.Context, e defEnv, containerID string) {
	name := e.name
	if containerID == "" {
		return
	}
	if _, stderr, code, err := e.run(ctx, d.dockerBin(),
		[]string{"rename", containerID, name}, nil, nil); err != nil || code != 0 {
		slog.Debug("devcontainer container rename skipped",
			"container", containerID, "name", name, "exit", code, "err", err,
			"stderr", shell.Tail(string(stderr), 256))
	}
}

// pushBuildCache publishes the freshly built devcontainer image into the
// project's build-cache registry, so the project's NEXT run restores it
// instead of rebuilding (measured: 77s of a 90s provision was the build).
//
// Best-effort throughout, and deliberately so: every failure here costs a
// slower next build and nothing else, while failing the provision over it
// would trade a real workspace for a cache. The push is cheap after the first
// one — the registry already has every unchanged layer.
func (d devcontainerDef) pushBuildCache(ctx context.Context, e defEnv, gwIP, project, containerID string, logW io.Writer) {
	if gwIP == "" || project == "" || containerID == "" {
		return
	}
	plog := func(format string, args ...any) {
		if logW != nil {
			fmt.Fprintf(logW, format, args...)
		}
	}
	img, _, code, err := e.run(ctx, d.dockerBin(),
		[]string{"inspect", containerID, "--format", "{{.Config.Image}}"}, nil, nil)
	image := strings.TrimSpace(string(img))
	if err != nil || code != 0 || image == "" {
		plog("→ build cache: could not resolve the built image; next build starts cold\n")
		return
	}
	if uidImage(image) {
		// The spec asked for updateRemoteUserUID itself: the container runs
		// the CLI's UID image, whose cache describes only that step.
		plog("→ build cache: not saved (the devcontainer sets updateRemoteUserUID, so its container runs the CLI's UID image, whose cache never matches the build)\n")
		return
	}
	ref := egressgw.BuildCacheImageRef(gwIP, project)
	if _, _, code, err := e.run(ctx, d.dockerBin(),
		[]string{"tag", image, ref}, nil, nil); err != nil || code != 0 {
		plog("→ build cache: could not tag %s; next build starts cold\n", image)
		return
	}
	plog("→ saving the build cache for this project's next run\n")
	if _, stderr, code, err := e.run(ctx, d.dockerBin(),
		[]string{"push", ref}, nil, logW); err != nil || code != 0 {
		plog("→ build cache: push failed (%s); next build starts cold\n",
			strings.TrimSpace(shell.Tail(string(stderr), 200)))
	}
}

// uidImage reports the devcontainer CLI's UID image (`vsc-…-uid`, built
// from updateUID.Dockerfile over the real one), tag or none.
func uidImage(image string) bool {
	name := image
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	base := name[strings.LastIndex(name, "/")+1:]
	return strings.HasPrefix(base, "vsc-") && strings.HasSuffix(base, "-uid")
}

// SharesPodNetwork: a devcontainer has the network namespace of its own
// container, on the sandbox's docker network.
func (devcontainerDef) SharesPodNetwork() bool { return false }
