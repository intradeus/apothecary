package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path/filepath"

	"apothecary/internal/ports/envport"
)

// Definition is how a workspace is described, and how to build and enter it
// inside a run's sandbox. Everything the adapter does in a workspace once it
// exists goes through it: what the workspace is (a devcontainer is a
// container on the sandbox's own docker daemon) is the definition's detail,
// never the adapter's or the host's. A repo's devcontainer is picked by
// Detect (first match wins), a property of the checkout, never of the
// provisioner or of the sandbox's runtime.
type Definition interface {
	// Name is stable and recorded per run, so an env keeps its definition
	// across engine restarts without re-detecting.
	Name() string
	// Needs is what the definition asks of the sandbox's runtime; a runtime
	// that cannot give it is refused before anything is built.
	Needs() envport.RuntimeCapabilities
	Detect(ctx context.Context, fsys sandboxFS, src string) bool
	// Up builds (or reuses) and starts the workspace container, WITHOUT the
	// repo's lifecycle hooks: RunUserCommands runs them once the adapter has
	// handed the checkout to the remote user (rootInit).
	Up(ctx context.Context, e defEnv, spec envport.EnvSpec, o upOptions) (Workspace, error)
	RunUserCommands(ctx context.Context, e defEnv, o upOptions) error
	// SandboxDaemonUse says what in the definition asks for the sandbox's own
	// docker daemon (devcontainer: the docker-outside-of-docker feature, or a
	// /var/run/docker.sock bind), "" when nothing does — the input to the
	// daemon-door refusal. Best-effort: unreadable or unparseable asks for
	// nothing.
	SandboxDaemonUse(ctx context.Context, fsys sandboxFS, src string) string
	// ExecArgs is the command prefix that runs a program inside the workspace
	// container as its remote user, with remoteEnv set; the caller appends the
	// program and its arguments.
	ExecArgs(name string, remoteEnv ...string) (bin string, args []string)
	// DeclaredPorts are the ports the definition asks to forward.
	DeclaredPorts(ctx context.Context, e defEnv) []int
	// IsCompose reports a multi-container workspace (rebuild = full recreate).
	IsCompose(ctx context.Context, e defEnv) bool
	// ConfigFiles are the files (relative to src, sorted) whose contents
	// decide what Up builds — the "config changed, rebuild?" digest inputs.
	ConfigFiles(ctx context.Context, fsys sandboxFS, src string) ([]string, error)
	// EditorExtensions are the VS Code extension ids the definition itself
	// declares (devcontainer: customizations.vscode.extensions). Best-effort,
	// nil on any miss; the adapter unions them with the project's list when
	// the browser editor starts.
	EditorExtensions(ctx context.Context, e defEnv) []string

	// ID is the running workspace's id on its host (a devcontainer: its
	// container's), for EnterArgs and the log; an error when none runs.
	ID(ctx context.Context, e defEnv) (string, error)
	// EnterArgs is the command prefix that runs a program in workspace id,
	// as root or as its user, detached or waited for, with nothing of the
	// workspace's environment (ExecArgs is the remote user's exec, with it).
	// The caller appends the program and its arguments.
	EnterArgs(id string, root, detach bool) []string
	// State is the workspace's own state, its sandbox up: absent when Up
	// has not made it yet.
	State(ctx context.Context, e defEnv) (envport.EnvStatus, error)
	// RelayTarget is the host a reverse relay in workspace id dials for
	// port: 127.0.0.1, or a sibling that serves it (a compose service).
	RelayTarget(ctx context.Context, e defEnv, id string, port int) string
	// SiblingPorts are the ports the workspace's siblings listen on (a
	// compose devcontainer's other services), and which sibling serves
	// each; none for a workspace that has none. exclude are never reported.
	SiblingPorts(ctx context.Context, e defEnv, id string, exclude map[int]bool) ([]envport.ObservedPort, map[int]string)
	// Reset empties the sandbox for a from-scratch rebuild: every container
	// the definition made, and what they hold. The checkout stays.
	Reset(ctx context.Context, e defEnv) error
	// Finish runs once the workspace answers, last in a provision: what
	// the definition does that nothing after it depends on (a
	// devcontainer: its build cache saved, its container named).
	Finish(ctx context.Context, e defEnv, ws Workspace, o upOptions)
	// SharesPodNetwork: the workspace is in the sandbox pod's own network
	// namespace (beside the relay sidecar), not in one of its own.
	SharesPodNetwork() bool
}

// defEnv is what a definition gets from the adapter: the env, its checkout,
// the run folder's filesystem and a runner bound to the sandbox.
type defEnv struct {
	name, src string
	fs        sandboxFS
	run       func(ctx context.Context, bin string, args []string, stdin []byte, tee io.Writer, extraEnv ...string) ([]byte, []byte, int, error)
}

// upOptions are the adapter's demands on a build: mount the shim and the
// tools bundle, use the project's build cache behind the gateway, recreate,
// skip the cache.
type upOptions struct {
	shimDir   string
	toolsDir  string // mounted at /opt/apothecary/tools
	runDir    string // mounted at /apothecary/run (rundir.Dir)
	reposDir  string // mounted at /apothecary/repos (reposDir)
	cachesDir string // mounted at cachefolder.Dir; "" none
	// cachesOff: the run's flow says `cache: false` (EnvSpec.CachesOff):
	// the build reads no build cache either.
	cachesOff     bool
	gwIP, project string
	// cacheWrite: the run may save the build cache (a clean run, its write
	// window open on the gateway). Any other run imports it and exports
	// nothing.
	cacheWrite     bool
	removeExisting bool
	noCache        bool
	// docker injects the docker-outside-of-docker feature into the build —
	// the project's "Docker in workspaces" toggle for a repo that does not
	// declare the feature itself (never both: the CLI would install it twice).
	docker bool
	// env is the workspace's environment (the workshop's variables, the
	// size hints), for scripts the definition runs itself.
	env  []string
	log  io.Writer
	plog func(string, ...any)
}

// Workspace is the started workspace container.
type Workspace struct {
	ContainerID     string
	RemoteUser      string
	WorkspaceFolder string
}

// definitionDigest hashes a definition's build inputs: each file's path and
// contents, in ConfigFiles order, so a rename counts as a change too.
func definitionDigest(ctx context.Context, def Definition, fsys sandboxFS, src string) (string, error) {
	files, err := def.ConfigFiles(ctx, fsys, src)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, rel := range files {
		data, err := fsys.ReadFile(ctx, filepath.Join(src, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
