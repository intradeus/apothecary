// Package workspace adapts the EnvProvisioner port to a run's sandbox: a pod
// on a Kubernetes cluster (host_k8s.go) with its own docker daemon. The
// Adapter (this file) is the one provisioner every port call goes through —
// provision, exec, files, editor, relays — whatever the workspace is.
//
// What the workspace is comes from its definition (definition.go), and a
// definition only says how to build it and how to enter it:
//   - devcontainer (def_devcontainer.go): the repo's own devcontainer, built
//     by @devcontainers/cli in the sandbox — image, Dockerfile or compose,
//     features, lifecycle hooks — and entered with `devcontainer exec`;
//   - custom (def_custom.go): the workshop's own definition, no container of
//     its own: the sandbox container is the workspace, set up by its two
//     scripts and entered as its user through setpriv.
//
// Either way the sandbox holds the checkout FIRST (the credential never
// enters the workspace), and the §11 contract that the repo is at
// $HOME/repo is kept with a link onto it, so bootstrap's clone step no-ops
// and everything downstream (branch, agent-configs, commands, ReadFile
// paths) is the same for every definition.
//
// No container IP is ever dialled. Workspace→engine traffic rides the engine
// bridge (the pod's dial-in mux), re-exposed on the workspace's own 127.0.0.1
// by the shim's relay, so run.env/proxy.env keep loopback addresses. A
// workspace port is reached by an in-container reverse relay (`shim relay
// --reverse`, ExposePort) that the engine dials per connection: for the
// apps domain's browser links and for the CLI's tunnels (runports).
//
// SECURITY POSTURE: egress is filtered OUTSIDE the workspace by the
// per-project egress gateway (internal/adapters/egressgw), which the sandbox
// pod reaches over WireGuard: ALL egress — the workspace container AND every
// compose sibling (a database, etc.) — traverses the gateway, which
// allows/denies by TLS SNI / HTTP Host (no MITM). A privileged sandbox cannot
// bypass it (its network policy admits nothing else). The per-integration
// firewall=off switch is the escape hatch. See egressport.EgressController.
package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/adapters/egressgw/policyfile"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/cachefolder"
	"apothecary/internal/workspace/rundir"
)

// idLabel is the docker label key that ties a container to its apothecary
// environment; the value is the workspace name.
const idLabel = "apothecary.env"

// Metadata labels stamped on every container at `up` (as --id-label, so they
// land on repo-authored containers too, which we can't inject runArgs into):
// a marker to find ALL apothecary containers regardless of provisioner
// (`docker ps --filter label=apothecary`) and the run's project ID. They
// ride the id-label set so they're set at create time, but every lookup keys
// off idLabel alone, so their presence never widens a match.
//
// projectNameLabel carries the project's human name for `docker ps`. It goes
// ONLY on containers created with --label (the sandbox; the gateway and the
// browser do the same): the CLI matches an existing container on EVERY
// id-label, so a renamed project would stop matching its own workspace
// container and `up` would create a second one beside it.
const (
	managedLabel     = "apothecary"
	projectLabel     = "apothecary.project"
	projectNameLabel = "apothecary.project.name"
)

type Config struct {
	// DevcontainerBin is the @devcontainers/cli executable (default
	// "devcontainer"; install with `npm install -g @devcontainers/cli`).
	DevcontainerBin string
	// DockerBin is the docker CLI (default "docker"). The daemon it points
	// at is the sandbox's own.
	DockerBin string
	// RunsDir receives the engine's side of per-env state: the markers
	// (definition, gwproject, gwip, devcontainer.sum) and exec.log. Empty =
	// system temp dir for state and no exec log.
	RunsDir string
	// ProvisionTimeout bounds clone+build+up+ready (default 15m; first
	// builds of heavy devcontainers can be slow).
	ProvisionTimeout time.Duration
	// EnginePort is the engine's loopback port, re-exposed on every
	// workspace's own 127.0.0.1 through the engine bridge (bridge.go).
	// Default 8080.
	EnginePort int
	// Kube is the cluster every sandbox runs on, one pod per run
	// (host_k8s.go). Required: New without it builds an adapter with no host,
	// which only this package's tests do (they install their own).
	Kube *KubeConfig
	// WorkspaceDocker is the daemon door's setting (APOTHECARY_WORKSPACE_DOCKER):
	// whether a workspace may take its run's own docker daemon, which the
	// sandbox serves on /var/run/docker.sock. "auto" (default, "") opens it
	// only for an unprivileged sandbox; "on" opens it under privileged
	// sandboxes too — the operator accepting that such a workspace is root on
	// its node; "off" never. See doorOpen and checkDaemonDoor.
	WorkspaceDocker string
	// ProjectEnv reads a project's workspace variables as stored now
	// (kinds.ProvisionerDeps.ProjectEnv, wsenv.go); nil = none.
	ProjectEnv func(ctx context.Context, projectID string) (map[string]string, error)
	// ProjectDefinition reads a project's workspace definition as stored now
	// (kinds.ProvisionerDeps.ProjectDefinition): what a custom workspace's
	// ConfigDirty compares with what it was built from; nil = never dirty.
	ProjectDefinition func(ctx context.Context, projectID string) (string, envport.CustomWorkspace, bool, error)
}

type Adapter struct {
	cfg        Config
	runner     CmdRunner
	retryDelay time.Duration

	// host is where sandboxes run (Kubernetes; a test host in tests); defs
	// are the workspace definitions a repo may carry, in detection order.
	host Host
	defs []Definition

	// defByEnv remembers each env's definition (see defFor).
	defMu    sync.Mutex
	defByEnv map[string]Definition

	// noSandboxGuard disables the RunsDir-under-/tmp guard (host_k8s.go) so
	// unit tests can run from a t.TempDir(); the guard has a test of its own.
	noSandboxGuard bool

	// gw is the per-project egress gateway manager (nil ⇒ gateway off): the
	// gateway's lifecycle, each run's attachment, the policy and denials;
	// Provision/Destroy drive it.
	gw *egressgw.Manager

	// sibPortsMu guards the last sibling-port scan per env (port -> compose
	// service). Populated by ScanSiblingPorts and consulted by relayTarget so
	// an EXPOSE of an undeclared sibling port routes to the right service.
	sibPortsMu sync.Mutex
	sibPorts   map[envport.EnvID]map[int]string

	// sidecarMu serializes sidecar starts, so two callers racing on a cold
	// workspace start one (the shim's own singleton guard backs this up).
	sidecarMu sync.Mutex

	// The workspace environment (wsenv.go): what each env's is made from,
	// the project variables last read for it, and the set its sidecar was
	// last told.
	envMu      sync.Mutex
	envSrc     map[string]envSource
	lastVars   map[string]map[string]string
	sidecarEnv map[string]string
	// sidecarEnvTimeout bounds telling the sidecar (syncSidecarEnv).
	sidecarEnvTimeout time.Duration
}

// CmdRunner executes one CLI invocation (devcontainer, docker or git);
// swapped in tests. tee, when non-nil, receives stdout+stderr AS THEY
// ARRIVE (live exec log, envport.ExecLogTailer).
type CmdRunner interface {
	Run(ctx context.Context, bin string, args []string, stdin []byte, tee io.Writer, env ...string) (stdout, stderr []byte, exitCode int, err error)
}

// definitions are the workspace definitions an adapter detects, in order.
func definitions(cfg Config) []Definition {
	return []Definition{devcontainerDef{bin: cfg.DevcontainerBin, docker: cfg.DockerBin}}
}

func New(cfg Config) *Adapter {
	if cfg.DevcontainerBin == "" {
		cfg.DevcontainerBin = "devcontainer"
	}
	if cfg.DockerBin == "" {
		cfg.DockerBin = "docker"
	}
	if cfg.ProvisionTimeout == 0 {
		cfg.ProvisionTimeout = 15 * time.Minute
	}
	if cfg.EnginePort == 0 {
		cfg.EnginePort = 8080
	}
	a := &Adapter{
		cfg:        cfg,
		runner:     &cliRunner{},
		retryDelay: time.Second,
		sibPorts:   map[envport.EnvID]map[int]string{},
		defByEnv:   map[string]Definition{},
		envSrc:     map[string]envSource{},
		lastVars:   map[string]map[string]string{},
		sidecarEnv: map[string]string{},

		sidecarEnvTimeout: 5 * time.Second,
	}
	a.defs = definitions(cfg)
	if cfg.Kube != nil {
		kh := newK8sHost(a, cfg.Kube)
		a.host = kh
		a.gw = kh.gatewayManager()
	}
	return a
}

// NewWithRunner is the test constructor.
func NewWithRunner(cfg Config, r CmdRunner) *Adapter {
	a := New(cfg)
	a.runner = r
	return a
}

type cliRunner struct{}

func (c *cliRunner) Run(ctx context.Context, bin string, args []string, stdin []byte, tee io.Writer, env ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	// GIT_TERMINAL_PROMPT=0: the engine-side clone must fail, not hang,
	// on missing/invalid credentials. Inert for docker/devcontainer. env
	// carries per-call additions (see the Provision `up` call).
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Env = append(cmd.Env, env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	if tee != nil {
		safe := &syncWriter{w: tee}
		cmd.Stdout = io.MultiWriter(&out, safe)
		cmd.Stderr = io.MultiWriter(&errb, safe)
	} else {
		cmd.Stdout, cmd.Stderr = &out, &errb
	}
	err := cmd.Run()
	code := 0
	if ee, ok := err.(interface{ ExitCode() int }); ok {
		code = ee.ExitCode()
		err = nil // command ran; nonzero exit is a result, not a failure
	}
	return out.Bytes(), errb.Bytes(), code, err
}

// syncWriter serializes writes to a shared sink.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// run executes one CLI call with 3 attempts on spawn failures (the process
// never ran), unless the binary isn't installed: no wait brings it back.
// Nonzero exits are results, never retried: docker reserves
// 125–127 for its own errors and `devcontainer exec` propagates the remote
// command's code verbatim, so a clean exit is authoritative.
func (a *Adapter) run(ctx context.Context, bin string, args []string, stdin []byte, tee io.Writer, env ...string) ([]byte, []byte, int, error) {
	return a.runWith(ctx, a.runner, bin, args, stdin, tee, env...)
}

// runWith is run through another runner (a pod exec on Kubernetes), with the
// same spawn-failure retries.
func (a *Adapter) runWith(ctx context.Context, r CmdRunner, bin string, args []string, stdin []byte, tee io.Writer, env ...string) ([]byte, []byte, int, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		stdout, stderr, code, err := r.Run(ctx, bin, args, stdin, tee, env...)
		if err == nil {
			return stdout, stderr, code, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, nil, 0, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			break
		}
		select {
		case <-time.After(time.Duration(attempt) * a.retryDelay):
		case <-ctx.Done():
			return nil, nil, 0, ctx.Err()
		}
	}
	return nil, nil, 0, fmt.Errorf("%s %s: %w", bin, strings.Join(args[:min(2, len(args))], " "), lastErr)
}

func label(name string) string { return idLabel + "=" + name }

// WorkspaceName is the FALLBACK env name, used only when EnvSpec.Name is
// empty (direct/test callers); real runs get the engine's slug-of-branch
// name. It derives a name from the run id: "apothecary-" + the ULID's random
// tail.
func WorkspaceName(runID string) string {
	id := strings.ToLower(runID)
	if len(id) > 16 {
		id = id[len(id)-16:]
	}
	return "apothecary-" + id
}

// runDirFolder is the run directory's folder in the run folder, beside the
// checkout (srcDir): mounted at rundir.Dir in a devcontainer, linked there
// in a custom workspace. Workspace names start apo-, so it never collides
// with the checkout's folder.
const runDirFolder = "rundir"

// reposFolder is where the run's additional checkouts live in the run
// folder, beside the primary's: on the run's volume, so a rebuild keeps
// them and their unpushed commits as it keeps the primary. It is mounted
// (devcontainer) or linked (custom) at reposDir, and $HOME/repos — where
// bootstrap clones them and the agent finds them — is a link onto that,
// made on every up (rootInit): a rebuilt workspace's home is new.
const (
	reposFolder = "repos"
	reposDir    = "/apothecary/repos"
)

func (a *Adapter) folderFor(name string) string {
	base := a.cfg.RunsDir
	if base == "" {
		base = filepath.Join(os.TempDir(), "apothecary-devcontainer")
	}
	return filepath.Join(base, name)
}

// srcDir is the run's checkout — and the devcontainer CLI's "workspace
// folder". Its BASENAME is load-bearing: for COMPOSE-based devcontainers the
// CLI derives the docker-compose project name from it (`<basename>_devcontainer`)
// and there is no flag to override it. When every run checked out to a folder
// literally named "src", all runs collapsed onto one compose project — compose
// reused the FIRST run's containers, our per-run `--id-label` never landed on
// anything, and the next run failed with "no running container". Naming the
// checkout after the workspace keeps each run's compose project distinct.
func (a *Adapter) srcDir(name string) string {
	return filepath.Join(a.folderFor(name), name)
}

// --- daemon split (Docker-in-Docker) ----------------------------------------
//
// Each run gets its own nested docker daemon inside its sandbox pod
// (host_k8s.go). The workspace's compose then runs verbatim in an isolated
// daemon: container_name/ports collide with nothing, and Destroy is total.

// runInner runs one CLI invocation against the run's sandbox (its inner
// docker daemon, its checkout, its devcontainer CLI). Every call that acts on
// the WORKSPACE or its inner containers goes through this.
func (a *Adapter) runInner(ctx context.Context, name, bin string, args []string, stdin []byte, tee io.Writer, extraEnv ...string) ([]byte, []byte, int, error) {
	return a.host.runInner(ctx, name, bin, args, stdin, tee, extraEnv...)
}

// --- Provision --------------------------------------------------------------

// Provision is a single idempotent create-or-start: `devcontainer up` with
// our id-label creates the container on first call and restarts/reuses it
// on every later one (crash recovery), re-running the repo's lifecycle
// hooks exactly as the devcontainer spec prescribes.
func (a *Adapter) Provision(ctx context.Context, spec envport.EnvSpec) (envport.EnvID, error) {
	return a.provision(ctx, spec, false, nil)
}

// provision is the shared create-or-recreate core behind Provision and
// Rebuild. rebuild recreates from scratch once the sandbox is up: a compose
// workspace by emptying the sandbox (the host's resetSandbox) and building
// into it; any other by `--remove-existing-container`, so the CLI `docker rm
// -f`s any container matching the id-labels first. Both are decided after
// prepare: reading the configuration and emptying the daemon exec into the
// sandbox, and prepare is what replaces one that refuses exec. up adds the
// flag on its own when the CLI handed back a container it did not create.
// tee, when non-nil, receives the `up` build output live (Rebuild streams it
// into exec.log so the run page shows it).
func (a *Adapter) provision(ctx context.Context, spec envport.EnvSpec, rebuild bool, tee io.Writer) (_ envport.EnvID, err error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.ProvisionTimeout)
	defer cancel()
	// The engine supplies a human-friendly, slug-of-branch name (unique per
	// run via its run-id tail); fall back to the run-id scheme for direct
	// callers. It is the env identity (id-label, checkout dir) and, after the
	// definition builds the container, the container's docker name.
	name := spec.Name
	if name == "" {
		name = WorkspaceName(spec.RunID)
	}
	// From here on a failure may leave a sandbox, its volume, a checkout:
	// it returns the name with the error, so the caller can destroy what
	// was left (envport.EnvProvisioner.Provision). Destroy tolerates a name
	// with nothing behind it.
	left := envport.EnvID(name)

	// Capture provisioning output (clone + build) into the same exec.log the
	// UI tails, so init/provision streams live instead of only post-ready
	// commands. Rebuild supplies its own tee; Provision opens the log.
	logW := tee
	if logW == nil && a.cfg.RunsDir != "" {
		if lf := a.openProvisionLog(name); lf != nil {
			defer lf.Close()
			logW = lf
		}
	}
	start := time.Now()
	plog := provisionLogger(logW, start)
	plog("\n=== apothecary: provisioning %s @ %s ===\n", name, start.UTC().Format(time.RFC3339))
	// The log ends saying how it ended: a failure's cause is right there,
	// not only on the run's timeline.
	defer func() {
		took := time.Since(start).Round(time.Second)
		if err != nil {
			plog("=== provisioning failed after %s: %s ===\n", took, shell.Tail(err.Error(), 2048))
			return
		}
		plog("=== workspace %s ready in %s ===\n", name, took)
		// Up again: no longer asleep (Sleep).
		_ = os.Remove(a.asleepMarker(name))
	}()
	plog("→ preparing source checkout: %s%s\n", safeURL(spec.RepoURL), branchNote(spec))

	// The host brings up everything the definition builds on: the checkout,
	// the shim, the egress attachment and the sandbox (its own docker daemon).
	// detect runs as soon as the checkout exists: a repo without a definition,
	// or one asking for what this deployment does not hand out (the daemon
	// door), fails before anything expensive comes up.
	// injectDocker: the project asked for docker (spec.Docker) and the repo
	// does not already declare the feature — decided where the config is read.
	injectDocker := false
	// The host opens the run's egress as soon as it is attached to the
	// gateway; whatever way provisioning ends, it closes here.
	defer a.closeProvisionEgress(ctx, spec.Project, name, plog)
	// A run keeps the definition it was built with until a rebuild: a wake
	// or a recovery runs the document it started with, whatever the
	// workshop says now.
	spec = a.keepDefinition(name, spec, rebuild)
	p, err := a.host.prepare(ctx, name, spec, rebuild, plog, func(ctx context.Context, src string) (Definition, error) {
		fsys := a.host.fs(name)
		var def Definition
		if spec.Definition == envport.DefinitionCustom {
			def = customDef{doc: spec.Custom, docker: spec.Docker, src: src}
		} else {
			var err error
			if def, err = a.detect(ctx, fsys, src); err != nil {
				return nil, err
			}
		}
		asks := def.SandboxDaemonUse(ctx, fsys, src)
		if asks == "" && spec.Docker {
			asks = "the project's Docker setting"
			injectDocker = true
		}
		return def, a.checkDaemonDoor(asks, spec.Runtime)
	})
	if err != nil {
		return left, err
	}
	a.recordDefinition(name, p.def)
	plog("→ workspace definition: %s\n", p.def.Name())
	// The sandbox's limits as its pod has them (a reused pod keeps the size
	// it was made with): the size hints until the pod is made again.
	a.recordEnvSource(name, envSource{Project: spec.Project, Limits: p.limits})
	a.logWorkspaceEnv(ctx, name, plog)

	removeExisting := false
	if rebuild {
		if p.def.IsCompose(ctx, a.defEnv(name, p.src)) {
			env := a.defEnv(name, p.src)
			if err := a.host.resetSandbox(ctx, name, func(ctx context.Context) error { return p.def.Reset(ctx, env) }); err != nil {
				return left, fmt.Errorf("rebuild %s: teardown: %w", name, err)
			}
		} else {
			removeExisting = true
		}
	}
	// Only a clean run writes the build cache, and only until it is ready:
	// the window closes before anything of the agent's can run, or the
	// provision fails.
	caches := spec.Caches
	if spec.CachesOff {
		caches = nil
		plog("→ caches: off for this run (its flow says cache: false): nothing restored, nothing saved, the build starts cold\n")
	}
	cacheWrite := !spec.CachesOff && a.openCacheWrite(ctx, spec.Project, name, p, caches, plog)
	if cacheWrite {
		defer func() {
			if cerr := a.closeCacheWrite(ctx, spec.Project, name); cerr != nil && err == nil {
				err = fmt.Errorf("provision %s: the build cache's write window would not close: %w", name, cerr)
			}
		}()
	}
	// The workshop's cached folders, in place before setup starts.
	restored := a.restoreCaches(ctx, name, p, caches, plog)
	opts := upOptions{
		shimDir:        p.shimDir,
		toolsDir:       p.toolsDir,
		runDir:         p.runDir,
		reposDir:       p.reposDir,
		cachesDir:      p.cachesDir,
		cachesOff:      spec.CachesOff,
		gwIP:           p.gwIP,
		project:        spec.Project,
		cacheWrite:     cacheWrite,
		removeExisting: removeExisting,
		noCache:        spec.NoCache,
		docker:         injectDocker,
		env:            a.workspaceEnv(ctx, name),
		log:            logW,
		plog:           plog,
	}
	ws, err := p.def.Up(ctx, a.defEnv(name, p.src), spec, opts)
	if err != nil {
		return left, err
	}
	plog("→ preparing the container (container %s, user %s)\n", shortID(ws.ContainerID), orDefault(ws.RemoteUser, "root"))
	if err := a.rootInit(ctx, name, ws, caches); err != nil {
		return left, err
	}
	// The repo's lifecycle hooks, now that the checkout belongs to the remote
	// user (rootInit): `up` skipped them so a non-root user's postCreateCommand
	// does not meet a root-owned tree (the engine clones as itself).
	if err := p.def.RunUserCommands(ctx, a.defEnv(name, p.src), opts); err != nil {
		return left, err
	}
	if cacheWrite {
		a.saveCaches(ctx, name, spec, p, caches, restored, plog)
	}
	// What this container was built from, for the "config changed" hint.
	a.recordConfigDigest(name, p.src, plog)
	// Engine bridge + in-container relay: the shim must reach the engine
	// before anything runs in the workspace.
	plog("→ connecting the workspace to the engine\n")
	if err := a.host.ensureBridge(envport.EnvID(name)); err != nil {
		return left, err
	}
	if err := a.startRelay(ctx, name); err != nil {
		return left, err
	}
	plog("→ waiting for the workspace to answer\n")
	if err := a.waitReady(ctx, name); err != nil {
		return left, err
	}
	// Last, what nothing above depends on (a devcontainer's build cache and
	// its container's name).
	p.def.Finish(ctx, a.defEnv(name, p.src), ws, opts)
	return envport.EnvID(name), nil
}

// shortID is a container id as docker prints it.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// errNoDefinition is what a repo without any workspace definition gets.
var errNoDefinition = fmt.Errorf("repo has no .devcontainer/devcontainer.json — apothecary requires a devcontainer")

// doorOpen is the daemon door's state for this deployment: whether a
// workspace may take its run's docker daemon (the sandbox then also serves it
// on /var/run/docker.sock). "on" and "off" are the operator's word; "auto"
// (the default) follows the sandbox's runtime — a contained sandbox is the
// boundary already, so its daemon adds nothing the run does not hold.
func (a *Adapter) doorOpen(rt envport.Runtime) bool {
	switch a.cfg.WorkspaceDocker {
	case "on":
		return true
	case "off":
		return false
	}
	return a.host.contained(rt)
}

// checkDaemonDoor refuses, before anything is built, a workspace that asks
// for the sandbox's own docker daemon (what: the repo's declaration per
// SandboxDaemonUse, or the project's Docker setting; "" asks for nothing)
// while the door is closed — under a privileged sandbox that daemon is host
// root, so the deployment has to say so (APOTHECARY_WORKSPACE_DOCKER=on) or
// run sandboxes unprivileged. Narrow by design: only the socket is refused;
// `runArgs --privileged` and compose `privileged: true` run verbatim as
// documented (README, security model). The refusal names what asked and
// both ways out, instead of docker's late "bind source path does not exist"
// when the feature's mount finds no socket.
func (a *Adapter) checkDaemonDoor(what string, rt envport.Runtime) error {
	if what == "" || a.doorOpen(rt) {
		return nil
	}
	drop := fmt.Sprintf("or drop the ask (the docker-outside-of-docker feature / the %s mount in the devcontainer, or the project's Docker setting)", daemonDoorSocket)
	if a.cfg.WorkspaceDocker == "off" {
		return fmt.Errorf("devcontainer asks for the sandbox's docker daemon (%s), which this deployment does not hand to workspaces (APOTHECARY_WORKSPACE_DOCKER=off). Set it to auto or on, %s", what, drop)
	}
	return fmt.Errorf("devcontainer asks for the sandbox's docker daemon (%s), which this deployment does not hand to workspaces: its sandboxes are privileged, so that daemon is root on the host. Either run sandboxes unprivileged (%s — README, \"Unprivileged sandboxes\"), or set APOTHECARY_WORKSPACE_DOCKER=on — accepting that a workspace using it is root on this host (fine on your own laptop, not on a shared server) — %s", what, a.host.containedHint(), drop)
}

// detect picks the repo's definition (first match wins). A repo without one
// is unsupported — the engine preflight already refuses it; this is
// defense-in-depth.
func (a *Adapter) detect(ctx context.Context, fsys sandboxFS, src string) (Definition, error) {
	for _, d := range a.defs {
		if d.Detect(ctx, fsys, src) {
			return d, nil
		}
	}
	return nil, errNoDefinition
}

// definitionFile records which definition built an env, so an engine restart
// keeps using it without re-detecting (which would cost a sandbox round trip
// on remote hosts, and could flip if the agent added a second definition).
const definitionFile = "definition"

func (a *Adapter) recordDefinition(name string, d Definition) {
	a.defMu.Lock()
	a.defByEnv[name] = d
	a.defMu.Unlock()
	if c, ok := d.(customDef); ok {
		_ = a.recordCustom(name, c)
	}
	_ = os.WriteFile(filepath.Join(a.folderFor(name), definitionFile), []byte(d.Name()+"\n"), 0o644)
}

// keepDefinition is spec with the definition env name was built with, when
// it was built and this is not a rebuild: a custom one's document and
// Docker switch too.
func (a *Adapter) keepDefinition(name string, spec envport.EnvSpec, rebuild bool) envport.EnvSpec {
	if rebuild {
		return spec
	}
	b, err := os.ReadFile(filepath.Join(a.folderFor(name), definitionFile))
	if err != nil {
		return spec
	}
	switch strings.TrimSpace(string(b)) {
	case envport.DefinitionCustom:
		if c, ok := a.recordedCustom(name); ok {
			spec.Definition, spec.Custom, spec.Docker = envport.DefinitionCustom, c.doc, c.docker
		}
	case envport.DefinitionDevcontainer:
		spec.Definition = envport.DefinitionDevcontainer
	}
	return spec
}

// defFor is the definition an env was built with: remembered, recorded, or —
// for envs built before definitions were recorded — the first one.
func (a *Adapter) defFor(name string) Definition {
	a.defMu.Lock()
	defer a.defMu.Unlock()
	if d, ok := a.defByEnv[name]; ok {
		return d
	}
	d := a.defs[0]
	if b, err := os.ReadFile(filepath.Join(a.folderFor(name), definitionFile)); err == nil {
		want := strings.TrimSpace(string(b))
		for _, c := range a.defs {
			if c.Name() == want {
				d = c
				break
			}
		}
		if c, ok := a.recordedCustom(name); ok && want == envport.DefinitionCustom {
			d = c
		}
	}
	a.defByEnv[name] = d
	return d
}

// defEnv binds a definition to an env: its checkout, the run folder's
// filesystem and a runner aimed at the env's sandbox.
func (a *Adapter) defEnv(name, src string) defEnv {
	return defEnv{
		name: name,
		src:  src,
		fs:   a.host.fs(name),
		run: func(ctx context.Context, bin string, args []string, stdin []byte, tee io.Writer, extraEnv ...string) ([]byte, []byte, int, error) {
			return a.runInner(ctx, name, bin, args, stdin, tee, extraEnv...)
		},
	}
}

// inWorkspace runs cmd inside the env's workspace container as its remote
// user (the definition's exec), with remoteEnv set and the workspace's
// environment over everything else (wsenv.go).
func (a *Adapter) inWorkspace(ctx context.Context, name string, remoteEnv []string, cmd []string, stdin []byte, tee io.Writer) ([]byte, []byte, int, error) {
	return a.inWorkspaceWith(ctx, name, a.workspaceEnv(ctx, name), remoteEnv, cmd, stdin, tee)
}

// inWorkspaceWith is inWorkspace with vars as the workspace's environment:
// `env NAME=value … cmd`, so they win over the configuration's remoteEnv,
// which the CLI lays over --remote-env.
func (a *Adapter) inWorkspaceWith(ctx context.Context, name string, vars, remoteEnv []string, cmd []string, stdin []byte, tee io.Writer) ([]byte, []byte, int, error) {
	bin, args := a.defFor(name).ExecArgs(name, remoteEnv...)
	args = append(args, envPrefix(vars)...)
	return a.runInner(ctx, name, bin, append(args, cmd...), stdin, tee)
}

// policyFor maps an EnvSpec's egress inputs to the gateway policy file. Allow
// mode (the default) uses the derived allowlist; deny mode uses the denylist.
func policyFor(spec envport.EnvSpec) policyfile.File {
	if spec.EgressMode == string(policyfile.ModeDeny) {
		return policyfile.File{
			Mode:           policyfile.ModeDeny,
			Domains:        spec.EgressDenylist,
			BlockedDomains: spec.EgressBlocked,
		}
	}
	return policyfile.File{
		Mode:             policyfile.ModeAllow,
		Domains:          spec.EgressDomains,
		BlockedDomains:   spec.EgressBlocked,
		AllowedCIDRs:     spec.EgressAllowedCIDRs,
		AllowedPorts:     spec.EgressAllowedPorts,
		AllowedEndpoints: spec.EgressAllowedEndpoints,
	}
}

// provisionLogger writes the provisioning log: every step line ("→ …", and
// a step's progress "  … ") carries the time since provisioning began, so a
// slow step reads as slow and a stuck one shows where it stuck. w nil: no log.
func provisionLogger(w io.Writer, start time.Time) func(string, ...any) {
	return func(format string, args ...any) {
		if w == nil {
			return
		}
		msg := fmt.Sprintf(format, args...)
		if strings.HasPrefix(msg, "→") || strings.HasPrefix(msg, "  … ") {
			d := time.Since(start)
			msg = fmt.Sprintf("[+%02d:%02d] %s", int(d.Minutes()), int(d.Seconds())%60, msg)
		}
		io.WriteString(w, msg)
	}
}

// branchNote says which branch a checkout lands on, for the log.
func branchNote(spec envport.EnvSpec) string {
	switch {
	case spec.Branch == "":
		return ""
	case spec.SourceBranch != "" && spec.SourceBranch != spec.Branch:
		return fmt.Sprintf(" (branch %s, off %s)", spec.Branch, spec.SourceBranch)
	}
	return " (branch " + spec.Branch + ")"
}

// safeURL is a repository URL fit for a log: never its userinfo.
func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// openProvisionEgress opens the run's egress for as long as provisioning may
// take: the image build, the devcontainer's features and lifecycle hooks
// fetch from hosts no allowlist names, and failing a build on them only to
// add them one by one helps nobody. Only what the project blocks stays
// blocked; every new host it reaches lands on the project's allowlist (the
// engine's egress ingest), where the egress view can block it for the next
// run. Best-effort: a gateway that will not open leaves the run on the
// project policy, which is where it would have been anyway.
func (a *Adapter) openProvisionEgress(ctx context.Context, project, name string, plog func(string, ...any)) {
	if a.gw == nil || project == "" {
		return
	}
	until := time.Now().Add(a.cfg.ProvisionTimeout + time.Minute)
	if err := a.gw.OpenRunEgress(ctx, project, name, until); err != nil {
		plog("→ egress stays on the project policy while provisioning: %v\n", err)
		return
	}
	plog("→ egress open while provisioning: a new host is allowed and added to the project's allowlist; its blocked domains stay refused\n")
}

// closeProvisionEgress puts the run back on the project policy once
// provisioning ends — succeeded, failed or cancelled (hence its own context).
func (a *Adapter) closeProvisionEgress(ctx context.Context, project, name string, plog func(string, ...any)) {
	if a.gw == nil || project == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := a.gw.CloseRunEgress(cctx, project, name); err != nil {
		// The window's deadline closes it on the gateway's own.
		slog.Warn("closing the provisioning egress window failed; its deadline will", "env", name, "err", err)
		return
	}
	plog("→ egress back on the project policy\n")
}

// cleanCheckout says whether the run may write the project's build cache
// while it provisions, and when not, why (for the log). A run is clean when
// this provision cloned its checkout (fresh: the run's first, so nothing of
// its agent ever ran in the sandbox; a wake, a retry or a rebuild keeps a
// checkout and a pod the agent may have left something running in) and
// that checkout's tree is the default branch's: its setup is the default
// branch's own code, which every run's setup runs anyway. Judged right after
// the clone, before anything of the repository runs.
func (a *Adapter) cleanCheckout(ctx context.Context, name, src string, spec envport.EnvSpec, rebuild, fresh bool) (clean bool, why, commit string) {
	switch {
	case rebuild:
		return false, "a rebuild keeps the run's checkout", ""
	case !fresh:
		return false, "its checkout was kept from an earlier provision", ""
	case spec.DefaultBranch == "":
		return false, "no default branch is named", ""
	}
	// The default branch is the workshop's word: refs/remotes/ in front keeps
	// it from ever reading as an option.
	def := "refs/remotes/origin/" + spec.DefaultBranch
	out, stderr, code, err := a.host.runInner(ctx, name, "git", []string{"-C", src, "rev-parse", "HEAD", "HEAD^{tree}", def + "^{tree}"}, nil, nil)
	if err != nil || code != 0 {
		return false, "its tree could not be compared with origin/" + spec.DefaultBranch + "'s: " + strings.TrimSpace(shell.Tail(string(stderr)+errText(err), 200)), ""
	}
	revs := strings.Fields(string(out))
	if len(revs) != 3 || revs[1] != revs[2] {
		return false, "its tree is not origin/" + spec.DefaultBranch + "'s", ""
	}
	return true, "", revs[0]
}

// errText is err's message, "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// openCacheWrite opens the run's write window on the project's gateway when
// the run is clean (prep.clean), until provisioning may end, and reports
// whether it did. Any other run reads the build cache and writes nothing:
// the gateway refuses its pushes. No gateway: nothing to say.
func (a *Adapter) openCacheWrite(ctx context.Context, project, name string, p prep, caches []envport.CacheFolder, plog func(string, ...any)) bool {
	if a.gw == nil || project == "" || p.gwIP == "" {
		return false
	}
	// A devcontainer builds an image; a custom workspace saves only the
	// workshop's cached folders, if it has any.
	if _, builds := p.def.(devcontainerDef); !builds && len(caches) == 0 {
		return false
	}
	if !p.clean {
		plog("→ caches: this run reads the project's caches and saves none (%s)\n", p.cleanWhy)
		return false
	}
	until := time.Now().Add(a.cfg.ProvisionTimeout + time.Minute)
	if err := a.gw.OpenRunWrite(ctx, project, name, until); err != nil {
		plog("→ caches: this run reads the project's caches and saves none (the gateway did not open its write window: %v)\n", err)
		return false
	}
	plog("→ caches: this run may save the project's caches while it provisions (a fresh checkout of the default branch)\n")
	return true
}

// closeCacheWrite ends the window openCacheWrite opened, whatever way
// provisioning ends, before any agent runs in the workspace (hence its own
// context). It tries a few times: a window left open would let the agent
// push until its deadline, so the provision fails rather than go on.
func (a *Adapter) closeCacheWrite(ctx context.Context, project, name string) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var err error
	for range closeWriteTries {
		if err = a.gw.CloseRunWrite(cctx, project, name); err == nil {
			return nil
		}
		slog.Warn("closing the build cache's write window failed", "env", name, "err", err)
		select {
		case <-cctx.Done():
			return err
		case <-time.After(closeWriteBackoff):
		}
	}
	return err
}

// closeWriteTries and closeWriteBackoff bound closeCacheWrite's retries.
var (
	closeWriteTries   = 3
	closeWriteBackoff = 2 * time.Second
)

// recordGateway persists which project (by id) owns an env and the address
// its gateway has on the run's link — two tiny markers in the run folder — so
// EgressDenials/AllowEgress can locate the per-project gateway after an
// engine restart without a docker call, and StartEditor can point
// code-server at the gateway's extension gallery. gwIP is "" when the run
// has no gateway (the marker is then absent).
func (a *Adapter) recordGateway(name, project, gwIP string) {
	folder := a.folderFor(name)
	_ = os.MkdirAll(folder, 0o755)
	_ = os.WriteFile(filepath.Join(folder, "gwproject"), []byte(project), 0o644)
	if gwIP == "" {
		_ = os.Remove(filepath.Join(folder, "gwip"))
		return
	}
	_ = os.WriteFile(filepath.Join(folder, "gwip"), []byte(gwIP), 0o644)
}

// gatewayIPFor reads the gateway's address on the env's link (from the
// marker); "" when the env has no gateway.
func (a *Adapter) gatewayIPFor(name string) string {
	b, err := os.ReadFile(filepath.Join(a.folderFor(name), "gwip"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// projectFor reads the env's owning project id (from the marker); "" when
// unknown.
func (a *Adapter) projectFor(name string) string {
	b, err := os.ReadFile(filepath.Join(a.folderFor(name), "gwproject"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// rootInit performs the one-time (idempotent) root-level setup the §11
// contract needs inside an arbitrary user image: the /apothecary state dir
// (and the editor's state under it, and the run directory's and the
// additional checkouts' mounts or links, rundir.Dir and reposDir) owned by
// the remote user, the $HOME/repo and $HOME/repos
// symlink onto the mounted workspace folder, and the tools bundle's entries
// linked into /opt/apothecary — the libc variant the image can run, picked by
// probing for musl's loader; the links are absolute container paths into the
// mount, so they stay valid across engine upgrades (the mount target never
// changes) and Rebuild simply relinks. Each harness entry is a wrapper that
// loads provider.env at launch, so a human running a harness (omp, codex,
// opencode, claude) in a terminal has the run's API keys and omp's broker,
// as the agent does, for as long as the run holds them (the end-of-run
// scrub deletes the file). The
// editor stays a plain link: code-server lives on past that scrub, and keys
// in its environment would too. /opt/apothecary is APPENDED to every
// Exec'd PATH, so an image that ships its own harness still wins. A musl
// image gets no code-server link (there is no musl build). `devcontainer
// exec` has no --user, so this one call goes through docker directly.
//
// A non-root remote user also gets the checkout: it is cloned as root in the
// sandbox and mounted in, and the CLI never remaps a uid when it runs as
// root (nor for compose), so without this the
// user's own hooks and bootstrap's `git switch` meet a root-owned tree. The
// hooks run after this (RunUserCommands), which is why `up` skips them.
//
// A non-root remote user also gets the shim dir's group, writable: the
// sidecar runs as that user and creates its sockets there (sidecar.sock,
// ssh.sock). The dir is root's (the pod's seed init container). The group,
// not the owner: the engine must keep writing there (engine.sock after a
// restart, the shim on upgrade) whatever uid it runs as. Not recursive: the shim and the tools
// bundle keep their owners. The gid is the one the user's processes run
// with — a devcontainer has no way to name another.
func (a *Adapter) rootInit(ctx context.Context, name string, res Workspace, caches []envport.CacheFolder) error {
	user := res.RemoteUser
	if user == "" {
		user = "root"
	}
	own := ""
	if user != "root" {
		own = fmt.Sprintf("chgrp \"$(id -g %[1]s)\" /opt/apothecary\nchmod g+w /opt/apothecary\n", shell.Quote(user))
		if res.WorkspaceFolder != "" {
			own += fmt.Sprintf("chown -R -h %s: %s\n", shell.Quote(user), shell.Quote(res.WorkspaceFolder))
		}
		// What the run's volume kept from an earlier container — its
		// files, the additional checkouts — is this user's too: a rebuild
		// may change the user, or its uid. -h, and the roots named with /.:
		// the trees are walked, a link in them is never followed (this runs
		// as root, and the agent can plant one).
		own += fmt.Sprintf("chown -R -h %s: %s/. %s/.\n", shell.Quote(user), rundir.Dir, reposDir)
	}
	script := fmt.Sprintf(`set -e
mkdir -p /apothecary %[3]s %[5]s %[6]s
chown %[1]s /apothecary %[3]s %[5]s %[6]s
%[4]sH="$(getent passwd %[1]s | cut -d: -f6)"
[ -n "$H" ] || H=/root
ln -sfn %[2]s "$H/repo"
%[7]slibc=gnu
if [ -e /lib/ld-musl-x86_64.so.1 ] || [ -e /lib/ld-musl-aarch64.so.1 ]; then libc=musl; fi
for f in /opt/apothecary/tools/$libc/bin/*; do
  [ -e "$f" ] || continue
  b="/opt/apothecary/$(basename "$f")"
  rm -f "$b"
  if [ "$(basename "$f")" = code-server ]; then
    ln -s "$f" "$b"
    continue
  fi
  printf '#!/bin/sh\nset -a\n[ -r /apothecary/provider.env ] && . /apothecary/provider.env\nset +a\nexec %%s "$@"\n' "$f" > "$b"
  chmod 0755 "$b"
done
%[8]strue`, shell.Quote(user), shell.Quote(res.WorkspaceFolder), codeServerState, own, rundir.Dir, reposDir, homeReposScript(user, reposDir), cacheLinksScript(user, cachefolder.Dir, caches))
	argv := append(a.defFor(name).EnterArgs(res.ContainerID, true, false), "sh", "-c", script)
	_, stderr, code, err := a.runInner(ctx, name, argv[0], argv[1:], nil, nil)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("workspace init: exit %d: %s", code, shell.Tail(string(stderr), 1024))
	}
	return nil
}

// homeReposScript makes $H/repos (H: the user's home, set before) a link
// onto dir, the additional checkouts' folder on the run's volume. A real
// $H/repos — a workspace from before, or the image's — is moved onto the
// volume first, entry by entry, so nothing is left where a rebuild loses
// it; an entry both hold stops the script (exit 4) rather than pick one.
func homeReposScript(user, dir string) string {
	return fmt.Sprintf(`if [ -d "$H/repos" ] && [ ! -L "$H/repos" ]; then
  for e in "$H/repos"/* "$H/repos"/.[!.]* "$H/repos"/..?*; do
    [ -e "$e" ] || [ -L "$e" ] || continue
    t=%[2]s/"$(basename "$e")"
    if [ -e "$t" ] || [ -L "$t" ]; then echo "workspace init: $e and $t both exist: keep one by hand" >&2; exit 4; fi
    mv "$e" "$t"
  done
  rmdir "$H/repos"
fi
ln -sfn %[2]s "$H/repos"
chown -h %[1]s "$H/repos"
`, shell.Quote(user), shell.Quote(dir))
}

// waitReady probes until exec answers AND the engine answers at the URL the
// workspace will be given — ready means the shim can reach the engine (a TCP
// connect suffices; end-to-end reachability is envcheck's tunnel step). On
// docker that is the in-container relay on the workspace's loopback; on
// Kubernetes it is the engine Service through the run's network policy.
func (a *Adapter) waitReady(ctx context.Context, name string) error {
	host, port := engineHostPort(a.host.engineURL())
	script := fmt.Sprintf("timeout 3 bash -c 'exec 3<>/dev/tcp/%s/%s'", host, port)
	for {
		_, _, code, err := a.inWorkspace(ctx, name, nil, []string{"bash", "-c", script}, nil, nil)
		if err == nil && code == 0 {
			return nil
		}
		select {
		case <-time.After(3 * time.Second):
		case <-ctx.Done():
			return fmt.Errorf("workspace %s: exec/relay not ready before deadline", name)
		}
	}
}

// --- Exec / files -----------------------------------------------------------

// shimPathPrelude puts the bind-mounted shim dir on every Exec'd script's
// PATH, so command stages can call `apothecary-shim jq ...` by name (the
// ensureShim alias). APPENDED, never prepended: the image's own PATH — as
// the CLI's userEnvProbe resolved it — still wins every lookup. The sidecar
// is started through Exec, so its children (harness, terminals) inherit it.
const shimPathPrelude = `export PATH="$PATH:/opt/apothecary"` + "\n"

func (a *Adapter) Exec(ctx context.Context, env envport.EnvID, cmd envport.Command) (envport.ExecResult, error) {
	return a.exec(ctx, env, cmd, true)
}

// exec is Exec; withEnv false leaves the workspace's environment out (the
// sidecar's start: it is told the set instead, syncSidecarEnv).
func (a *Adapter) exec(ctx context.Context, env envport.EnvID, cmd envport.Command, withEnv bool) (envport.ExecResult, error) {
	if cmd.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cmd.Timeout)
		defer cancel()
	}
	// The script travels on stdin (bash -s): no CLI quoting pitfalls. Egress is
	// filtered externally by the gateway, so commands need no proxy-env sourcing.
	script := cmd.Script
	if cmd.Dir != "" {
		script = fmt.Sprintf("cd \"$HOME/%s\" || exit 90\n%s", cmd.Dir, cmd.Script)
	}
	script = shimPathPrelude + script
	var tee *os.File
	if !cmd.NoLog {
		tee = a.openExecLog(env, cmd)
	}
	if tee != nil {
		defer tee.Close()
	}
	var teeW io.Writer
	var scrubbed *scrubLines
	if tee != nil {
		teeW = tee
		if cmd.Scrub != nil {
			scrubbed = &scrubLines{w: tee, scrub: cmd.Scrub}
			teeW = scrubbed
		}
	}
	var remoteEnv []string
	if cmd.Marker != "" {
		// The marker rides in the environment (the shell's own included, which
		// an export in the script could never do) and the sweep runs first.
		remoteEnv = append(remoteEnv, markerVar+"="+cmd.Marker)
		script = sweepPrelude(cmd.Marker) + script
	}
	var vars []string
	if withEnv {
		vars = a.workspaceEnv(ctx, string(env))
	}
	stdout, stderr, code, err := a.inWorkspaceWith(ctx, string(env), vars, remoteEnv,
		[]string{"bash", "-eo", "pipefail", "-s"}, []byte(script), teeW)
	if scrubbed != nil {
		scrubbed.flush()
	}
	if err != nil {
		if ctx.Err() != nil {
			return envport.ExecResult{}, ctx.Err()
		}
		return envport.ExecResult{}, err
	}
	output := string(stdout)
	if len(stderr) > 0 {
		output += string(stderr)
	}
	return envport.ExecResult{ExitCode: code, Output: output}, nil
}

// resolvePath applies the port's path convention (envport.EnvProvisioner):
// relative = the primary checkout, absolute = itself. Shell-quoted —
// repo-controlled names must never be interpretable.
func resolvePath(path string) string {
	if strings.HasPrefix(path, "/") {
		return shell.Quote(path)
	}
	return `"$HOME"/repo/` + shell.Quote(path)
}

// escapeExit is the exit code the containment guard uses for a path that
// resolves outside the root it was given in.
const escapeExit = 45

// guardRoot is the root a path is held inside, as a shell word: the
// checkout for a relative path, the run directory for one under it, none
// ("") for any other absolute path — the engine's own (/apothecary/run.env),
// never derived from a flow.
func guardRoot(path string) string {
	switch {
	case !strings.HasPrefix(path, "/"):
		return `"$HOME"/repo`
	case strings.HasPrefix(path, rundir.Dir+"/"):
		return rundir.Dir
	}
	return ""
}

// containmentGuard emits a shell prelude that refuses a path whose RESOLVED
// location escapes its root (PLAN5 M22): the checkout for a relative path,
// the run directory for one under it. The flow parser's path rules are
// lexical — they stop "../" but not a symlink, and an agent writes in both
// places, so `artifacts/plan.md -> /apothecary/run.env` would otherwise
// hand the run token to a prompt or a gate. The root is resolved too: the
// run directory is reached through links in a custom workspace.
//
// Other absolute paths are engine-controlled (/apothecary/...) and pass
// through.
func containmentGuard(path string) string {
	root := guardRoot(path)
	if root == "" {
		return ""
	}
	p := resolvePath(path)
	// readlink -f resolves every symlink in the path, the leaf need not
	// exist, but every folder above it must: a write two folders deep into
	// nothing (artifacts/review/verdict.yaml before review/ is made) would
	// fail it. So the path's deepest existing ancestor is resolved instead —
	// what does not exist yet is no link, and mkdir -p makes it a folder
	// under that ancestor. The ancestor may be the root itself.
	return fmt.Sprintf(
		`__root=$(cd %[3]s 2>/dev/null && pwd -P) || exit %[1]d; `+
			`__p=%[2]s; until __real=$(readlink -f -- "$__p"); do __n=$(dirname -- "$__p"); [ "$__n" != "$__p" ] || exit %[1]d; __p=$__n; done; `+
			`case "$__real" in "$__root"|"$__root"/*) ;; *) exit %[1]d ;; esac; `,
		escapeExit, p, root)
}

// escaped is the error for a path the guard refused: it names the root
// that was escaped.
func escaped(op, path string) error {
	root := "the repository checkout"
	if guardRoot(path) == rundir.Dir {
		root = "the run directory " + rundir.Dir
	}
	return fmt.Errorf("%s %s: resolves outside %s (%w)", op, path, root, envport.ErrOutsideCheckout)
}

// readRetryDelays are the waits before a read's second and third tries,
// when the workspace answered with nothing about the file: kubectl exiting
// without the command's exit code, a stream cut mid-file. A read changes
// nothing, so trying again is safe, and a stage must not fail on "the file
// is not there" for a blip.
var readRetryDelays = []time.Duration{time.Second, 3 * time.Second}

// execFailed is an exec that never ran; runWith has already tried it again.
type execFailed struct{ error }

func (e execFailed) Unwrap() error { return e.error }

// retryRead runs read until it answers about the file (it, fs.ErrNotExist,
// envport.ErrOutsideCheckout), the exec itself fails (retried below), the
// tries run out, or ctx ends.
func retryRead[T any](ctx context.Context, read func() (T, error)) (T, error) {
	v, err := read()
	for _, d := range readRetryDelays {
		var ef execFailed
		if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, envport.ErrOutsideCheckout) ||
			errors.As(err, &ef) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
			return v, err
		case <-time.After(d):
		}
		v, err = read()
	}
	var ef execFailed
	if errors.As(err, &ef) {
		return v, ef.error
	}
	return v, err
}

// readEnd is the last line of a read's answer, printed once everything
// before it was. An answer that does not end with it was cut on its way out
// of the workspace, and says nothing about the file. Without it a cut went
// unseen whenever it fell on a base64 quantum: the head of the file decoded,
// and was the file. No base64 holds the line. A listing could, from a file
// named with a newline and then the mark, and only when the cut falls right
// after that name.
const readEnd = ":end"

// printEnd is the shell that prints readEnd, on a line of its own whatever
// was printed before it.
const printEnd = `printf '\n` + readEnd + `\n'`

// wholeAnswer is a read's stdout without readEnd; false when the answer was
// cut before it.
func wholeAnswer(stdout []byte) (string, bool) {
	return strings.CutSuffix(string(stdout), "\n"+readEnd+"\n")
}

// cut is the error for a read whose answer stopped before readEnd.
func cut(op, path string, stdout []byte) error {
	return fmt.Errorf("%s %s: the workspace's answer was cut short after %d bytes", op, path, len(stdout))
}

func (a *Adapter) ReadFile(ctx context.Context, env envport.EnvID, path string) ([]byte, error) {
	return retryRead(ctx, func() ([]byte, error) { return a.readFile(ctx, env, path) })
}

func (a *Adapter) readFile(ctx context.Context, env envport.EnvID, path string) ([]byte, error) {
	p := resolvePath(path)
	script := containmentGuard(path) + fmt.Sprintf(`if [ ! -f %s ]; then exit 44; fi; base64 < %s && `, p, p) + printEnd
	stdout, stderr, code, err := a.inWorkspace(ctx, string(env), nil, []string{"bash", "-s"}, []byte(script), nil)
	if err != nil {
		return nil, execFailed{err}
	}
	if code == 44 {
		return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	if code == escapeExit {
		return nil, escaped("read", path)
	}
	if code != 0 {
		return nil, fmt.Errorf("read %s: exit %d: %s", path, code, shell.Tail(string(stderr), 512))
	}
	enc, ok := wholeAnswer(stdout)
	if !ok {
		return nil, cut("read", path, stdout)
	}
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(enc, "\n", ""))
	if err != nil {
		return nil, fmt.Errorf("read %s: decode: %w", path, err)
	}
	return data, nil
}

// ListFiles lists the regular files under dir, each as "<size> <path>" from
// a POSIX loop rather than GNU find's -printf, so it works on a busybox
// image too. find never follows a symlink, and the directory itself is
// held inside the checkout like a read; a name with a newline in it cannot
// be told apart and is dropped.
func (a *Adapter) ListFiles(ctx context.Context, env envport.EnvID, dir string) ([]envport.FileEntry, error) {
	return retryRead(ctx, func() ([]envport.FileEntry, error) { return a.listFiles(ctx, env, dir) })
}

func (a *Adapter) listFiles(ctx context.Context, env envport.EnvID, dir string) ([]envport.FileEntry, error) {
	dir = strings.TrimSuffix(dir, "/")
	p := resolvePath(dir)
	script := containmentGuard(dir) + fmt.Sprintf(
		`if [ ! -d %[1]s ]; then exit 44; fi; cd %[1]s && `+
			`find . -type f -exec sh -c 'for f; do printf "%%s %%s\n" "$(wc -c < "$f" | tr -d " ")" "$f"; done' sh {} + | head -n %[2]d && `,
		p, envport.ListFilesLimit) + printEnd
	stdout, stderr, code, err := a.inWorkspace(ctx, string(env), nil, []string{"bash", "-s"}, []byte(script), nil)
	if err != nil {
		return nil, execFailed{err}
	}
	if code == 44 {
		return nil, fmt.Errorf("%s: %w", dir, fs.ErrNotExist)
	}
	if code == escapeExit {
		return nil, escaped("list", dir)
	}
	if code != 0 {
		return nil, fmt.Errorf("list %s: exit %d: %s", dir, code, shell.Tail(string(stderr), 512))
	}
	list, ok := wholeAnswer(stdout)
	if !ok {
		return nil, cut("list", dir, stdout)
	}
	return parseFileList(dir, list), nil
}

// parseFileList reads ListFiles' "<size> ./<name>" lines into entries under
// dir, sorted by path.
func parseFileList(dir, out string) []envport.FileEntry {
	var files []envport.FileEntry
	for line := range strings.SplitSeq(out, "\n") {
		size, name, ok := strings.Cut(line, " ")
		n, err := strconv.ParseInt(size, 10, 64)
		if !ok || err != nil || !strings.HasPrefix(name, "./") {
			continue
		}
		files = append(files, envport.FileEntry{Path: dir + "/" + strings.TrimPrefix(name, "./"), Size: n})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

func (a *Adapter) WriteFile(ctx context.Context, env envport.EnvID, path string, data []byte, mode fs.FileMode) error {
	p := resolvePath(path)
	// One-line script + payload on the same stdin: bash consumes the first
	// line, base64 -d consumes the rest.
	script := containmentGuard(path) +
		fmt.Sprintf(`mkdir -p "$(dirname %s)" && base64 -d > %s && chmod %o %s`, p, p, mode.Perm(), p)
	stdin := script + "\n" + base64.StdEncoding.EncodeToString(data) + "\n"
	_, stderr, code, err := a.inWorkspace(ctx, string(env), nil, []string{"bash", "-eo", "pipefail", "-s"}, []byte(stdin), nil)
	if err != nil {
		return err
	}
	if code == escapeExit {
		return escaped("write", path)
	}
	if code != 0 {
		return fmt.Errorf("write %s: exit %d: %s", path, code, shell.Tail(string(stderr), 512))
	}
	return nil
}

// --- Status / Destroy / Links -----------------------------------------------

func (a *Adapter) Status(ctx context.Context, env envport.EnvID) (envport.EnvStatus, error) {
	return a.status(ctx, string(env))
}

// status reports the env's liveness in two stages: the SANDBOX gates the
// WORKSPACE on the sandbox's inner daemon. A run with no sandbox is absent.
func (a *Adapter) status(ctx context.Context, name string) (envport.EnvStatus, error) {
	sbx, err := a.host.sandboxState(ctx, name)
	if err != nil {
		// Host didn't answer — return the error so the reconciler
		// records EnvUnknown and recovery WAITS, rather than reading "" as
		// absent and re-provisioning a live env from scratch.
		return "", err
	}
	switch sbx {
	case "":
		if a.asleep(name) {
			return envport.EnvAsleep, nil
		}
		return envport.EnvAbsent, nil
	case "running":
		// The sandbox up: the workspace's own state, the definition's.
		st, err := a.defFor(name).State(ctx, a.defEnv(name, a.srcDir(name)))
		if errors.Is(err, errSandboxBroken) {
			return envport.EnvBroken, nil
		}
		return st, err
	case "created", "restarting":
		return envport.EnvStarting, nil
	case "broken":
		return envport.EnvBroken, nil
	default: // exited, paused, dead, removing
		return envport.EnvStopped, nil
	}
}

// --- envport.EnvSleeper ---------------------------------------------------------

// CanSleep (envport.EnvSleeper): the host's answer for a sandbox under rt
// (storage that outlives the sandbox, a runtime whose disks are not the
// pod's own).
func (a *Adapter) CanSleep(rt envport.Runtime) error { return a.host.canStop(rt) }

// Sleep (envport.EnvSleeper) stops the run's sandbox and keeps the rest: its
// storage, its relay secret, its gateway link and its run folder. The
// marker, written first, makes Status say asleep instead of absent, so
// recovery does not take the run for lost; a failed stop leaves it, and a
// retry finishes. Provision with the run's spec wakes it.
func (a *Adapter) Sleep(ctx context.Context, env envport.EnvID) error {
	if err := a.host.checkStop(ctx, string(env)); err != nil {
		return err
	}
	name := string(env)
	if _, err := os.Stat(a.folderFor(name)); err != nil {
		return fmt.Errorf("sleep %s: no such workspace: %w", name, err)
	}
	if err := os.WriteFile(a.asleepMarker(name), nil, 0o644); err != nil {
		return err
	}
	return a.host.stopSandbox(ctx, name)
}

func (a *Adapter) asleepMarker(name string) string {
	return filepath.Join(a.folderFor(name), ".asleep")
}

func (a *Adapter) asleep(name string) bool {
	_, err := os.Stat(a.asleepMarker(name))
	return err == nil
}

var _ envport.EnvSleeper = (*Adapter)(nil)

func (a *Adapter) Destroy(ctx context.Context, env envport.EnvID) error {
	name := string(env)
	if err := a.host.destroySandbox(ctx, name); err != nil {
		return err
	}
	// Tear down this run's egress link (reads the project marker before
	// RemoveAll). The project gateway itself stays up — it keeps the warm image
	// cache for the project's next run. A link the gateway would not let go
	// fails the destroy and keeps the run folder: the run's tunnel address
	// stays reserved, and a retry finds the project marker again.
	if a.gw != nil {
		if err := a.gw.DestroyRunEgress(ctx, a.projectFor(name), name); err != nil {
			return err
		}
	}
	a.host.closeBridge(env)
	return os.RemoveAll(a.folderFor(name))
}

// PruneEgress (egressport.EgressPruner) detaches from the project's gateway
// every run it still routes that live does not name: peers left by a destroy
// that never reached the gateway, or by a link deleted by hand.
func (a *Adapter) PruneEgress(ctx context.Context, project string, live func(context.Context) (map[envport.EnvID]bool, error)) ([]envport.EnvID, error) {
	if a.gw == nil || project == "" {
		return nil, nil
	}
	pruned, err := a.gw.PruneRuns(ctx, project, func(ctx context.Context) (map[string]bool, error) {
		envs, err := live(ctx)
		if err != nil {
			return nil, err
		}
		keep := make(map[string]bool, len(envs))
		for id := range envs {
			keep[string(id)] = true
		}
		return keep, nil
	})
	out := make([]envport.EnvID, 0, len(pruned))
	for _, r := range pruned {
		out = append(out, envport.EnvID(r))
	}
	return out, err
}

// --- optional capabilities --------------------------------------------------

// Reattach (envport.WorkspaceReattacher): the bridge listeners and the
// in-container relay both died with the previous engine process — rebuild
// them for the still-running workspace. Idempotent (ensureBridge is a
// no-op for a live env; the relay exits quietly if one already serves).
func (a *Adapter) Reattach(ctx context.Context, env envport.EnvID) error {
	st, err := a.status(ctx, string(env))
	if err != nil {
		return err
	}
	if st != envport.EnvRunning {
		return fmt.Errorf("workspace %s is %s, not running", env, st)
	}
	// Refresh the mounted shim too: a workspace provisioned by an older
	// engine build must get the current binary before the relay starts.
	if err := a.host.refreshShim(ctx, string(env)); err != nil {
		return err
	}
	if err := a.host.ensureBridge(env); err != nil {
		return err
	}
	if err := a.startRelay(ctx, string(env)); err != nil {
		return err
	}
	// The gateway (a separate host container) kept filtering throughout the
	// engine restart; only re-probe the engine relay we just rebuilt.
	return a.waitReady(ctx, string(env))
}

// EgressDenials (egressport.EgressController) returns this run's blocked hosts, read
// from the per-project gateway's denials file.
func (a *Adapter) EgressDenials(ctx context.Context, env envport.EnvID) []egressport.EgressDenial {
	if a.gw == nil {
		return nil
	}
	project := a.projectFor(string(env))
	out := []egressport.EgressDenial{}
	for _, d := range a.gw.Denials(ctx, project, string(env)) {
		out = append(out, egressport.EgressDenial{Host: d.Host, Count: d.Count, Last: d.Last})
	}
	return out
}

// EgressAudit (egressport.EgressAuditor) returns this run's aggregated egress trail
// from the per-project gateway (filtered to the run).
func (a *Adapter) EgressAudit(ctx context.Context, env envport.EnvID) []egressport.EgressAuditRecord {
	if a.gw == nil {
		return nil
	}
	out := []egressport.EgressAuditRecord{}
	for _, r := range a.gw.Audit(ctx, a.projectFor(string(env))) {
		if r.Run != string(env) {
			continue
		}
		out = append(out, egressport.EgressAuditRecord{
			Host: r.Host, DstIP: r.DstIP, Port: r.Port, Proto: r.Proto, Verdict: r.Verdict,
			Count: r.Count, BytesOut: r.BytesOut, BytesIn: r.BytesIn, First: r.First, Last: r.Last,
			Provisioning: r.Provisioning,
		})
	}
	return out
}

// AllowEgress (egressport.EgressController) adds a host to the run's project policy
// live — the gateway hot-reloads it, so the next request succeeds with no
// restart. Project-wide by design (the policy is per project).
func (a *Adapter) AllowEgress(ctx context.Context, env envport.EnvID, host string) error {
	if a.gw == nil {
		return fmt.Errorf("egress gateway is off for this provisioner")
	}
	return a.gw.Allow(ctx, a.projectFor(string(env)), host)
}

// SetEgressRule (egressport.EgressController) live-toggles a host allow/deny.
func (a *Adapter) SetEgressRule(ctx context.Context, env envport.EnvID, host string, allow bool) error {
	if a.gw == nil {
		return fmt.Errorf("egress gateway is off for this provisioner")
	}
	return a.gw.SetRule(ctx, a.projectFor(string(env)), host, allow)
}

// EgressPolicy (egressport.EgressController) reads back the project policy the
// gateway is enforcing right now — the "current rule" side of the run page's
// firewall UI.
func (a *Adapter) EgressPolicy(ctx context.Context, env envport.EnvID) (egressport.EgressPolicy, error) {
	if a.gw == nil {
		return egressport.EgressPolicy{}, fmt.Errorf("egress gateway is off for this provisioner")
	}
	f, err := a.gw.Policy(ctx, a.projectFor(string(env)))
	if err != nil {
		return egressport.EgressPolicy{}, err
	}
	return egressport.EgressPolicy{
		Mode:           string(f.NormMode()),
		Domains:        f.Domains,
		BlockedDomains: f.BlockedDomains,
	}, nil
}

// Close stops every engine-side bridge listener (engine shutdown;
// workspaces keep running and Reattach rebuilds bridges on the next boot).
func (a *Adapter) Close() { a.host.close() }

// openProvisionLog opens (append) the env's exec.log — the same file the UI
// reads via ReadExecLog — so the clone + devcontainer build stream live during
// provisioning, before the env is ready. nil when RunsDir is unset or open fails.
func (a *Adapter) openProvisionLog(name string) *os.File {
	dir := a.folderFor(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, "exec.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	return f
}

// openExecLog opens the env's live exec log and writes the entry header;
// nil when RunsDir is unset or the open fails.
func (a *Adapter) openExecLog(env envport.EnvID, cmd envport.Command) *os.File {
	if a.cfg.RunsDir == "" {
		return nil
	}
	dir := filepath.Join(a.cfg.RunsDir, string(env))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, "exec.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	fmt.Fprintf(f, "--- %s [dir=%s]\n%s\n", time.Now().UTC().Format(time.RFC3339), cmd.Dir, cmd.Script)
	return f
}

// scrubLines writes whole lines through scrub; a partial last line is held
// until its newline or flush. stdout and stderr may write concurrently.
type scrubLines struct {
	mu    sync.Mutex
	w     io.Writer
	scrub func(string) string
	buf   []byte
}

// scrubHoldMax bounds what is held waiting for a newline; past it the held
// text is scrubbed and written whole, never cut inside.
const scrubHoldMax = 64 << 10

func (s *scrubLines) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	if i := bytes.LastIndexByte(s.buf, '\n'); i >= 0 {
		_, _ = io.WriteString(s.w, s.scrub(string(s.buf[:i+1])))
		s.buf = append(s.buf[:0], s.buf[i+1:]...)
	}
	if len(s.buf) > scrubHoldMax {
		_, _ = io.WriteString(s.w, s.scrub(string(s.buf)))
		s.buf = s.buf[:0]
	}
	return len(p), nil
}

// flush writes what is held, scrubbed.
func (s *scrubLines) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buf) > 0 {
		_, _ = io.WriteString(s.w, s.scrub(string(s.buf)))
		s.buf = s.buf[:0]
	}
}

// ReadExecLog implements the optional envport.ExecLogTailer capability.
func (a *Adapter) ReadExecLog(_ context.Context, env envport.EnvID, from, n int64) (envport.ExecLogChunk, error) {
	if a.cfg.RunsDir == "" {
		return envport.ExecLogChunk{}, fmt.Errorf("live exec log: runs dir is not configured")
	}
	path := filepath.Join(a.cfg.RunsDir, string(env), "exec.log")
	f, err := os.Open(path)
	if err != nil {
		return envport.ExecLogChunk{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return envport.ExecLogChunk{}, err
	}
	// Some filesystems (overlayfs, btrfs) size an empty directory 0: it
	// would read as an empty log.
	if !info.Mode().IsRegular() {
		return envport.ExecLogChunk{}, fmt.Errorf("live exec log %s: not a regular file", path)
	}
	return envport.ReadExecLogRange(f, info.Size(), from, n)
}

// Test is the cheap probe (DESIGN2 §4): the host can run sandboxes.
func (a *Adapter) Test(ctx context.Context) error { return a.host.test(ctx) }

// Rebuild (envport.WorkspaceRebuilder) recreates the workspace container in
// place, keeping the engine-side checkout (agent commits survive). Non-compose:
// `up --remove-existing-container` recreates the single container while keeping
// the inner daemon + image cache warm. Compose: the only total recreate is
// emptying the sandbox (the host's resetSandbox) and provisioning into it (the
// flag's single-container scope can't cleanly recreate a multi-service project);
// never Destroy, which deletes the run folder and the checkout in it. Either
// way provision decides it once the sandbox is up, after the host replaced one
// that refused exec. Build output streams into exec.log so the run page's
// workspace-log poll shows it live.
func (a *Adapter) Rebuild(ctx context.Context, spec envport.EnvSpec) error {
	name := spec.Name
	if name == "" {
		name = WorkspaceName(spec.RunID)
	}
	tee := a.openExecLog(envport.EnvID(name), envport.Command{Script: "# devcontainer rebuild"})
	if tee != nil {
		defer tee.Close()
	}
	_, err := a.provision(ctx, spec, true, tee)
	return err
}

var _ envport.EnvProvisioner = (*Adapter)(nil)
var _ envport.WorkspaceReattacher = (*Adapter)(nil)
var _ envport.ExecLogTailer = (*Adapter)(nil)
var _ egressport.EgressController = (*Adapter)(nil)
var _ egressport.EgressAuditor = (*Adapter)(nil)
var _ egressport.EgressPruner = (*Adapter)(nil)
var _ envport.WorkspacePortExposer = (*Adapter)(nil)
var _ envport.WorkspaceRebuilder = (*Adapter)(nil)
var _ envport.EditorStarter = (*Adapter)(nil)

// --- folder caches (envport.FolderCacheController) -----------------------------

// FolderCaches reports the project's cached folders, as its gateway keeps
// them. A project with no gateway up has none to report (Available false).
func (a *Adapter) FolderCaches(ctx context.Context, project string) (envport.FolderCaches, error) {
	if a.gw == nil || project == "" {
		return envport.FolderCaches{}, nil
	}
	l, err := a.gw.Caches(ctx, project)
	if errors.Is(err, egressgw.ErrNoGateway) {
		return envport.FolderCaches{}, nil
	}
	if err != nil {
		return envport.FolderCaches{}, err
	}
	out := envport.FolderCaches{Available: true, Bytes: l.Bytes, Misses: l.Misses}
	for _, h := range l.Caches {
		out.Caches = append(out.Caches, envport.FolderCache{Name: h.Name, Arch: h.Arch, Version: h.Version, Commit: h.Commit, Run: h.Run,
			Bytes: h.Bytes, Unpacked: h.Unpacked, Files: h.Files, Hits: h.Hits, SavedAt: h.SavedAt, UsedAt: h.UsedAt})
	}
	return out, nil
}

// ClearFolderCache deletes one cached folder from the gateway ("" all of
// them): the next clean run saves it afresh.
func (a *Adapter) ClearFolderCache(ctx context.Context, project, name string) error {
	if a.gw == nil || project == "" {
		return nil
	}
	return a.gw.ClearCache(ctx, project, name)
}

// --- build cache (envport.BuildCacheController) --------------------------------

// BuildCache reports the size of the project's devcontainer build cache, held
// by its gateway's writable registry.
func (a *Adapter) BuildCache(ctx context.Context, project string) (envport.BuildCacheInfo, error) {
	if a.gw == nil || project == "" {
		return envport.BuildCacheInfo{}, nil
	}
	size, err := a.gw.BuildCacheSize(ctx, project)
	if err != nil {
		// No gateway up yet (a project that has never run) is not an error to
		// show: there is simply nothing cached.
		return envport.BuildCacheInfo{}, nil
	}
	return envport.BuildCacheInfo{Available: true, Bytes: size}, nil
}

// ClearBuildCache empties it. The next build repopulates it, so the only cost
// of being wrong is one slow build.
func (a *Adapter) ClearBuildCache(ctx context.Context, project string) error {
	if a.gw == nil || project == "" {
		return fmt.Errorf("build cache: this project has no gateway to hold one")
	}
	return a.gw.ClearBuildCache(ctx, project)
}

// engineHostPort splits the workspace-visible engine URL for a /dev/tcp probe.
func engineHostPort(raw string) (string, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "127.0.0.1", "8080"
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return u.Hostname(), port
}

// EngineURL implements envport.EngineURLProvider: the address this env's
// workspace reaches the engine at.
func (a *Adapter) EngineURL(envport.EnvID) string { return a.host.engineURL() }

var _ envport.EngineURLProvider = (*Adapter)(nil)
