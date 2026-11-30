package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/rundir"
)

// The engine bridge: engine ports are exposed INSIDE the workspace at the
// same 127.0.0.1 addresses (loopback parity), with no container IP dialled:
//
//	workspace 127.0.0.1:<port>          (`docker exec -d shim relay`)
//	  -> /opt/apothecary/<name>.sock    (the shim dir, on the run volume)
//	  -> the sandbox pod's dial-in mux -> the engine (host_k8s.go)

// workspaceID is the env's running workspace's id (its definition's ID).
func (a *Adapter) workspaceID(ctx context.Context, name string) (Definition, defEnv, string, error) {
	def, e := a.defFor(name), a.defEnv(name, a.srcDir(name))
	id, err := def.ID(ctx, e)
	return def, e, id, err
}

// relayTarget picks the host the in-workspace relay dials for port: the
// definition's answer (a compose sibling that declares it), else a sibling a
// prior ScanSiblingPorts saw listening on it, else the workspace's loopback.
func (a *Adapter) relayTarget(ctx context.Context, def Definition, e defEnv, id string, port int) string {
	if t := def.RelayTarget(ctx, e, id, port); t != loopback {
		return t
	}
	if svc := a.scannedSibling(envport.EnvID(e.name), port); svc != "" {
		return svc
	}
	return loopback
}

// loopback is the workspace's own address, where a relay dials what the
// workspace itself serves.
const loopback = "127.0.0.1"

// scannedSibling returns the sibling a prior ScanSiblingPorts saw listening
// on port, or "" — the expose-routing supplement for undeclared sibling
// ports.
func (a *Adapter) scannedSibling(env envport.EnvID, port int) string {
	a.sibPortsMu.Lock()
	defer a.sibPortsMu.Unlock()
	return a.sibPorts[env][port]
}

// ScanSiblingPorts (envport.SiblingPortScanner) discovers listeners in the
// run's SIBLING containers (a compose devcontainer's database or cache),
// which the in-workspace scanner cannot see: the definition's answer. The
// result primes the expose-routing cache (scannedSibling). A workspace with
// no siblings leaves the cache as it was.
func (a *Adapter) ScanSiblingPorts(ctx context.Context, env envport.EnvID) []envport.ObservedPort {
	def, e, id, err := a.workspaceID(ctx, string(env))
	if err != nil {
		return nil
	}
	exclude := map[int]bool{}
	for _, p := range a.host.bridgePorts() {
		exclude[p] = true
	}
	observed, routes := def.SiblingPorts(ctx, e, id, exclude)
	if routes != nil {
		a.sibPortsMu.Lock()
		a.sibPorts[env] = routes
		a.sibPortsMu.Unlock()
	}
	return observed
}

// startRelay launches the mounted static shim's relay detached inside the
// container — no runtime dependency on anything in the workspace image. It
// also starts the port-discovery scanner alongside it (same shim binary,
// same detached-exec model, same reattach-driven respawn).
func (a *Adapter) startRelay(ctx context.Context, name string) error {
	def, _, id, err := a.workspaceID(ctx, name)
	if err != nil {
		return err
	}
	if err := a.host.startBridgeRelay(ctx, name, id); err != nil {
		return err
	}
	a.startPortScan(ctx, name, def, id)
	return nil
}

// startPortScan launches the shim's listening-port discovery loop detached.
// Best-effort and auxiliary: a failure is logged, never fatal to provision.
// The scanner's own singleton guard makes a re-run (reattach after an engine
// restart where the container survived) a quiet no-op. The bridge's own
// forward-relay ports are excluded so they never show up as "discovered".
func (a *Adapter) startPortScan(ctx context.Context, name string, def Definition, id string) {
	var excl []string
	for _, port := range a.host.bridgePorts() {
		excl = append(excl, strconv.Itoa(port))
	}
	// code-server has its own "Open editor" affordance — don't also surface it
	// as a discovered app port. A workspace in the pod's network namespace
	// also sees the relay sidecar's dial-in port, which is no app of its.
	excl = append(excl, strconv.Itoa(envport.CodeServerPort))
	if def.SharesPodNetwork() {
		excl = append(excl, strconv.Itoa(relayPort))
	}
	argv := append(def.EnterArgs(id, false, true), "/opt/apothecary/shim", "portscan", "--exclude", strings.Join(excl, ","))
	_, stderr, code, err := a.runInner(ctx, name, argv[0], argv[1:], nil, nil)
	if err != nil || code != 0 {
		slog.Warn("devcontainer: port discovery scanner did not start",
			"env", name, "exit", code, "err", err, "stderr", shell.Tail(string(stderr), 256))
	}
}

// Where the browser editor lives in a workspace. The binary comes from the
// tools bundle (rootInit links it into /opt/apothecary; glibc images only —
// code-server has no musl build), and its per-run state — the extensions it
// installed, their marker and its log — under /apothecary, the run's writable
// state dir (rootInit creates it, owned by the remote user).
const (
	codeServerBin    = "/opt/apothecary/code-server"
	codeServerState  = "/apothecary/code-server"
	codeServerExtDir = codeServerState + "/extensions"
	// codeServerWorkspace is the editor's multi-root workspace file, in its
	// state: every checkout and the run directory (D7 of the run-directory
	// plan).
	codeServerWorkspace = "run.code-workspace"
	// codeServerMissingExit is what the start script exits with when the
	// image has no code-server link (a musl image).
	codeServerMissingExit = 61
	// editorStartTimeout bounds one StartEditor exec: the extension installs
	// (the first open of a run) plus the 20 s listener wait.
	editorStartTimeout = 5 * time.Minute
)

// StartEditor (envport.EditorStarter) launches code-server in the workspace on
// the given loopback port, ready to be exposed. Lazy + idempotent: the script
// probes the port (image-agnostic, via the static shim) and leaves a listening
// code-server alone; otherwise it starts it detached and waits for the
// listener. It opens a multi-root workspace (codeServerWorkspace): every
// checkout — $HOME/repo, then each of $HOME/repos — and the run directory,
// listed afresh on each call. --ignore-last-opened: code-server prefers the
// folder a browser last opened to its command line, and an editor that once
// opened $HOME/repo alone would never show the run directory.
//
// It runs through Exec — `devcontainer exec` semantics: the remote user, the
// definition's containerEnv/remoteEnv, the probed login PATH plus
// /opt/apothecary — so the editor's integrated terminal is a real shell in
// the workspace: the repo's toolchain and the bundled harness CLIs on PATH,
// in $HOME/repo, as the agent sees it. One exec (they count on Kubernetes)
// does everything: the project's UI settings, re-applied on EVERY call
// (code-server live-watches settings.json, so this also refreshes a running
// editor); the extensions — the definition's own list ∪ the project's,
// installed into the per-run extensions dir the first time this exact list
// is asked for (a marker holds the installed list; a Rebuild starts over),
// through the project gateway's gallery cache when the run has one; then
// the start, then the wait.
func (a *Adapter) StartEditor(ctx context.Context, env envport.EnvID, port int, settings envport.EditorSettings) error {
	name := string(env)
	script := editorScript(port, codeServerSettingsJSON(settings), a.EditorExtensions(ctx, env, settings), a.gatewayIPFor(name))
	res, err := a.Exec(ctx, env, envport.Command{Script: script, Timeout: editorStartTimeout})
	if err != nil {
		return err
	}
	switch res.ExitCode {
	case 0:
		return nil
	case codeServerMissingExit:
		return fmt.Errorf("open editor in %s: the browser editor needs a glibc-based workspace image (the tools bundle has no code-server build for musl)", name)
	default:
		return fmt.Errorf("start code-server in %s: exit %d (its output is in the workspace log)", name, res.ExitCode)
	}
}

// EditorExtensions (envport.EditorStarter) is the list StartEditor installs:
// the definition's own ∪ the project's (settings.Extensions), deduplicated
// and sorted — read from the checkout, no exec.
func (a *Adapter) EditorExtensions(ctx context.Context, env envport.EnvID, settings envport.EditorSettings) []string {
	name := string(env)
	return extensionUnion(a.defFor(name).EditorExtensions(ctx, a.defEnv(name, a.srcDir(name))), settings.Extensions)
}

// editorScript is the one script StartEditor runs (Exec's `bash -e`: every
// unguarded failure is reported). settings is nil when the project sets
// nothing (the user's own settings.json is then left alone); gwIP "" means
// no gateway — code-server then reaches Open VSX itself, as egress is open.
func editorScript(port int, settings []byte, exts []string, gwIP string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `cs=%s
if [ ! -x "$cs" ]; then
  echo "apothecary: no code-server for this image's libc" >&2
  exit %d
fi
state=%s
addr=127.0.0.1:%d
mkdir -p "$state/extensions"
`, codeServerBin, codeServerMissingExit, codeServerState, port)
	if settings != nil {
		fmt.Fprintf(&b, `mkdir -p "$HOME/.local/share/code-server/User"
printf '%%s\n' %s > "$HOME/.local/share/code-server/User/settings.json"
`, shell.Quote(string(settings)))
	}
	if gwIP != "" {
		fmt.Fprintf(&b, "export EXTENSIONS_GALLERY=%s\n", shell.Quote(extensionsGalleryJSON(egressgw.GalleryURL(gwIP))))
	}
	fmt.Fprintf(&b, `want=%s
if [ "$(cat "$state/extensions.installed" 2>/dev/null)" != "$want" ]; then
  printf '%%s\n' "$want" | while IFS= read -r ext; do
    [ -n "$ext" ] || continue
    echo "apothecary: installing extension $ext"
    "$cs" --install-extension "$ext" --extensions-dir "$state/extensions" \
      || echo "apothecary: could not install '$ext' (not on Open VSX?)" >&2
  done
  printf '%%s' "$want" > "$state/extensions.installed"
fi
`, shell.Quote(strings.Join(exts, "\n")))
	fmt.Fprintf(&b, `ws="$state/%s"
set -- "$HOME/repo"
for d in "$HOME"/repos/*/; do [ -d "$d" ] && set -- "$@" "${d%%/}"; done
set -- "$@" %s
apothecary-shim jq -n '{folders: [$ARGS.positional[] | {path: .}]}' --args "$@" > "$ws"
`, codeServerWorkspace, rundir.Dir)
	b.WriteString(`if ! apothecary-shim probe "$addr"; then
  echo "apothecary: starting code-server on $addr"
  ( exec "$cs" --auth none --disable-telemetry --bind-addr "$addr" --extensions-dir "$state/extensions" --ignore-last-opened "$ws" ) </dev/null >>"$state/code-server.log" 2>&1 &
fi
apothecary-shim probe --wait 20s "$addr"
`)
	return b.String()
}

// extensionUnion is the deduplicated, sorted union of extension id lists
// (trimmed, empties dropped): a stable list, so the marker comparison and the
// install order never depend on where an id came from.
func extensionUnion(lists ...[]string) []string {
	set := map[string]bool{}
	for _, l := range lists {
		for _, e := range l {
			if e = strings.TrimSpace(e); e != "" {
				set[e] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for e := range set {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

// extensionsGalleryJSON is code-server's EXTENSIONS_GALLERY value (VS Code's
// product.json extensionsGallery shape) for a gallery served at base — the
// gateway's Open VSX proxy, whose paths mirror open-vsx.org's.
func extensionsGalleryJSON(base string) string {
	b, _ := json.Marshal(struct {
		ServiceURL          string `json:"serviceUrl"`
		ItemURL             string `json:"itemUrl"`
		ResourceURLTemplate string `json:"resourceUrlTemplate"`
	}{
		ServiceURL:          base + "/vscode/gallery",
		ItemURL:             base + "/vscode/item",
		ResourceURLTemplate: base + "/vscode/unpkg/{publisher}/{name}/{version}/{path}",
	})
	return string(b)
}

// codeServerSettingsJSON renders the neutral EditorSettings to a VS Code
// settings.json object, emitting only the keys the project actually set. nil
// when nothing is set (leave the user's own settings.json untouched).
func codeServerSettingsJSON(s envport.EditorSettings) []byte {
	m := map[string]any{}
	if s.Theme != "" {
		m["workbench.colorTheme"] = s.Theme
	}
	if s.FontSize > 0 {
		m["editor.fontSize"] = s.FontSize
	}
	if s.TabSize > 0 {
		m["editor.tabSize"] = s.TabSize
	}
	if s.FormatOnSave {
		m["editor.formatOnSave"] = true
	}
	if s.WordWrap {
		m["editor.wordWrap"] = "on"
	}
	if s.TrustWorkspace {
		// The @tag:workspaceTrust set: disable the feature outright and silence
		// every prompt/banner so the sandbox opens as trusted with no dialogs.
		m["security.workspace.trust.enabled"] = false
		m["security.workspace.trust.startupPrompt"] = "never"
		m["security.workspace.trust.banner"] = "never"
		m["security.workspace.trust.emptyWindow"] = true
		m["security.workspace.trust.untrustedFiles"] = "open"
	}
	if len(m) == 0 {
		return nil
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil
	}
	return b
}

// --- envport.WorkspacePortExposer ---------------------------------------------

// AppPorts: the ports the repo's devcontainer declares (forwardPorts /
// appPort) — auto-exposed by the engine at env_ready.
func (a *Adapter) AppPorts(ctx context.Context, env envport.EnvID) []int {
	name := string(env)
	return a.defFor(name).DeclaredPorts(ctx, a.defEnv(name, a.srcDir(name)))
}

// ExposePort reaches the port through a REVERSE relay: the shim listens on a
// unix socket in the shim dir and pipes each connection to whoever serves
// that port (the workspace itself, or a sibling compose service — see
// relayTarget); the engine dials that socket through the host. The same
// channel as the engine bridge: no container IP is dialled either way.
func (a *Adapter) ExposePort(ctx context.Context, env envport.EnvID, port int) (envport.PortConn, error) {
	name := string(env)
	sock := fmt.Sprintf("app-%d.sock", port)
	def, e, id, err := a.workspaceID(ctx, name)
	if err != nil {
		return nil, err
	}
	spec := fmt.Sprintf("/opt/apothecary/%s:%s:%d", sock, a.relayTarget(ctx, def, e, id, port), port)
	// As root: the relay creates its socket in the shim dir, which only root,
	// the engine and the remote user's group may write (rootInit), and a bare
	// exec runs as the image's default user — `USER node` in a Dockerfile.
	// It only pipes bytes; the socket is opened to every uid below.
	argv := append(def.EnterArgs(id, true, true), "/opt/apothecary/shim", "relay", "--reverse", spec)
	_, stderr, code, err := a.runInner(ctx, name, argv[0], argv[1:], nil, nil)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("expose port %d in %s: exit %d: %s", port, name, code, shell.Tail(string(stderr), 512))
	}
	// The relay creates the socket in-container; bounded wait for the host
	// to see it, then hand out the dialer.
	if err := a.host.waitSock(ctx, name, sock); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("expose port %d in %s: relay socket never appeared", port, name)
	}
	return a.host.dial(name, sock), nil
}

// --- envport.Sidecar ----------------------------------------------------------

// sidecarSock is the sidecar's socket in the shim dir: the workspace sees
// /opt/apothecary/sidecar.sock; the engine dials it through the host.
const sidecarSock = "sidecar.sock"

// Sidecar (envport.Sidecar) returns a dialer for the workspace's sidecar,
// starting it first when nothing is serving. It is started through Exec, so it
// runs as the devcontainer's remote user with its full environment — the same
// user and PATH the harness always ran with — and it detaches itself (no
// setsid/nohup assumed in the repo's image). It lives as long as the
// container; a rebuilt container simply gets a new one on first use.
//
// The workspace's environment is not in its own (wsenv.go): each dial tells
// it the current set, which it lays over every process it starts.
func (a *Adapter) Sidecar(ctx context.Context, env envport.EnvID) (envport.PortConn, error) {
	conn, err := a.sidecar(ctx, env)
	if err != nil {
		return nil, err
	}
	a.syncSidecarEnv(ctx, string(env), conn)
	return conn, nil
}

func (a *Adapter) sidecar(ctx context.Context, env envport.EnvID) (envport.PortConn, error) {
	conn := a.host.dial(string(env), sidecarSock)
	if sidecarUp(ctx, conn) {
		return conn, nil
	}
	a.sidecarMu.Lock()
	defer a.sidecarMu.Unlock()
	if sidecarUp(ctx, conn) {
		return conn, nil
	}
	a.forgetSidecarEnv(string(env))
	res, err := a.exec(ctx, env, envport.Command{
		Script: `exec /opt/apothecary/shim sidecar --daemon --listen /opt/apothecary/` + sidecarSock +
			` --repo "$HOME/repo" --log /apothecary/sidecar.log`,
		Timeout: time.Minute,
	}, false)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("start sidecar in %s: exit %d (its output is in the workspace log)", env, res.ExitCode)
	}
	for range 50 {
		if sidecarUp(ctx, conn) {
			return conn, nil
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("sidecar in %s started but its socket is not reachable from the engine", env)
}

// sshSock is the sidecar's SSH socket beside sidecarSock.
const sshSock = "ssh.sock"

// SSH (envport.WorkspaceSSH) returns a dialer for the sidecar's SSH server,
// starting the sidecar first when nothing serves. A sidecar started by an
// engine from before the SSH server serves none until the workspace is
// rebuilt: it says so rather than hanging.
func (a *Adapter) SSH(ctx context.Context, env envport.EnvID) (envport.PortConn, error) {
	if _, err := a.Sidecar(ctx, env); err != nil {
		return nil, err
	}
	if err := a.host.waitSock(ctx, string(env), sshSock); err != nil {
		return nil, fmt.Errorf("the sidecar in %s serves no ssh (%v) — a workspace started before this engine version needs a rebuild", env, err)
	}
	return a.host.dial(string(env), sshSock), nil
}

var _ envport.WorkspaceSSH = (*Adapter)(nil)

func sidecarUp(ctx context.Context, conn envport.PortConn) bool {
	dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := conn.Dial(dctx)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

var _ envport.Sidecar = (*Adapter)(nil)
