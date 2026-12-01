package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/cachefolder"
	"apothecary/internal/workspace/rundir"
)

// customDef is the workshop's own definition (envport.DefinitionCustom):
// no container of its own, the workspace is the sandbox container itself,
// set up by the image's apo-sandbox and the workshop's two scripts. It is
// never detected from a checkout: the workshop names it, and the adapter
// records the document it built from beside the run (customFile), so a
// wake and an engine restart run that one.
//
// Who runs what:
//   - the engine enters the sandbox container as root (kubectl exec);
//   - the root script runs as root, once per container (a new pod: a new
//     run, a wake, a rebuild);
//   - everything else (the agent, terminals, the editor, the user script)
//     runs as customUser through setpriv, with no way back to root;
//   - with the workshop's Docker off, every process the engine starts drops
//     NET_ADMIN from its bounding set first: whatever the runtime hands the
//     container (a Kata sandbox on its raw-block claim is privileged, to
//     mount it), nothing in the workspace changes the pod's network. Its
//     egress stays the tunnel's, and its lock the network policy's.
type customDef struct {
	doc envport.CustomWorkspace
	// docker: the workshop's Docker is on, a daemon beside the workspace.
	docker bool
	// src is the checkout, where the user's commands start (as a
	// devcontainer's do, in its workspace folder).
	src string
}

// customUser is the workspace's user, the sandbox image's uid 1000.
const customUser = "dev"

// The markers that make the scripts run once: the root script's in the
// container's own filesystem (gone with the container, so a new pod runs it
// again), the user script's in the run's state on the claim (kept across a
// stop, cleared by a rebuild).
const (
	customReady     = "/var/lib/apo-sandbox/ready" // apo-sandbox set up the links
	customSetupDone = "/var/lib/apo-sandbox/setup-done"
	customCreated   = "/apothecary/.workspace-created"
)

// customFile holds, beside the run, the document and switches the
// workspace was built from.
const customFile = "custom.json"

type customRecord struct {
	Custom envport.CustomWorkspace `json:"custom"`
	Docker bool                    `json:"docker,omitempty"`
}

func (customDef) Name() string { return envport.DefinitionCustom }

// Needs: the root script runs in the sandbox itself.
func (customDef) Needs() envport.RuntimeCapabilities {
	return envport.DefinitionNeeds(envport.DefinitionCustom)
}

// Detect: never from a checkout.
func (customDef) Detect(context.Context, sandboxFS, string) bool { return false }

// Up: the sandbox container is the workspace, already up with the pod. A
// rebuild (removeExisting) starts the home and the run's state afresh (the
// pod is new already, ensurePod): the checkout, the run directory and the
// additional checkouts are kept. Those two are reached through the run's
// state (/apothecary -> state/, run -> rundir/, repos -> repos/), so their
// links are made on every up: the rebuild's sweep of the state removes them,
// never what they point at.
func (d customDef) Up(ctx context.Context, e defEnv, _ envport.EnvSpec, o upOptions) (Workspace, error) {
	run := filepath.Dir(e.src)
	script := fmt.Sprintf(`set -e
test -e %[1]s || { echo "the sandbox image did not set the workspace up (no %[1]s): is it apothecary's sandbox image?" >&2; exit 3; }
id -u %[2]s >/dev/null || { echo "the sandbox image has no %[2]s user" >&2; exit 3; }
`, customReady, customUser)
	if o.removeExisting {
		// The image's skeleton, as useradd made the home: what the
		// workspace's user starts with.
		script += fmt.Sprintf(`find %[1]s -mindepth 1 -delete
cp -a /etc/skel/. %[1]s/
touch %[1]s/.apo-seeded
chown -R %[3]s:%[3]s %[1]s
find %[2]s -mindepth 1 -delete
`, shell.Quote(filepath.Join(run, "home")), shell.Quote(filepath.Join(run, "state")), customUser)
		if o.plog != nil {
			o.plog("→ rebuilding the workspace: a fresh home and run state; the checkouts and the run directory are kept\n")
		}
	}
	// ln -sfn over a real directory would make the link inside it, and the
	// files would keep landing in the state a rebuild sweeps: whatever such
	// a directory holds is merged into the kept folder first, then it gives
	// way to the link.
	for _, l := range [][2]string{{runDirFolder, rundir.Dir}, {reposFolder, reposDir}, {cachesFolder, cachefolder.Dir}} {
		script += keptLink(filepath.Join(run, l[0]), filepath.Join(run, "state", path.Base(l[1])))
	}
	argv := append(d.EnterArgs(e.name, true, false), "sh", "-c", script)
	_, stderr, code, err := e.run(ctx, argv[0], argv[1:], nil, nil)
	if err != nil {
		return Workspace{}, err
	}
	if code != 0 {
		return Workspace{}, fmt.Errorf("workspace %s: exit %d: %s", e.name, code, shell.Tail(string(stderr), 1024))
	}
	return Workspace{ContainerID: e.name, RemoteUser: customUser, WorkspaceFolder: e.src}, nil
}

// keptLink makes link a link onto folder, a kept folder of the run's
// volume. ln -sfn over a real directory would make the link inside it, and
// what is written there would land in what a rebuild sweeps: such a
// directory's files are merged into folder first, then it gives way.
func keptLink(folder, link string) string {
	return fmt.Sprintf("mkdir -p %[1]s\nif [ -d %[2]s ] && [ ! -L %[2]s ]; then cp -a %[2]s/. %[1]s/ && rm -rf %[2]s; fi\nln -sfn %[1]s %[2]s\n",
		shell.Quote(folder), shell.Quote(link))
}

// RunUserCommands runs the workshop's scripts: the root one once per
// container, from /, then the user one once per run, in the checkout. Both
// get the workspace's environment (the workshop's variables, the size
// hints); the root one nothing of the user's beyond it. A failing script
// fails the provision and leaves its marker unset, so the next provision
// runs it again.
func (d customDef) RunUserCommands(ctx context.Context, e defEnv, o upOptions) error {
	steps := []struct {
		what, marker, script, dir string
		root                      bool
	}{
		{"the root script (on_sandbox_start)", customSetupDone, d.doc.OnSandboxStart, "/", true},
		{"the user script (on_workspace_create)", customCreated, d.doc.OnWorkspaceCreate, e.src, false},
	}
	for _, s := range steps {
		if code := d.runQuiet(ctx, e, "test", "-e", s.marker); code == 0 {
			continue
		}
		if strings.TrimSpace(s.script) != "" {
			if o.plog != nil {
				o.plog("→ running %s\n", s.what)
			}
			body := fmt.Sprintf("cd %s\n%s", shell.Quote(s.dir), s.script)
			argv := append(d.EnterArgs(e.name, true, false), "env")
			if !s.root {
				bin, args := d.ExecArgs(e.name)
				argv = append([]string{bin}, args...)
			}
			argv = append(argv, o.env...)
			if s.root {
				argv = append(argv, "HOME=/root")
			}
			argv = append(argv, "bash", "-eo", "pipefail", "-c", body)
			_, stderr, code, err := e.run(ctx, argv[0], argv[1:], nil, o.log)
			if err != nil {
				return err
			}
			if code != 0 {
				return fmt.Errorf("workspace %s: %s failed: exit %d%s", e.name, s.what, code, shell.Tail("\n"+string(stderr), 2048))
			}
		}
		if code := d.runQuiet(ctx, e, "sh", "-c", "mkdir -p \"$(dirname "+s.marker+")\" && touch "+s.marker); code != 0 {
			return fmt.Errorf("workspace %s: could not mark %s as run", e.name, s.what)
		}
	}
	return nil
}

// runQuiet runs a command as root in the sandbox, for its exit code alone
// (-1 when it could not run).
func (d customDef) runQuiet(ctx context.Context, e defEnv, cmd ...string) int {
	_, _, code, err := e.run(ctx, cmd[0], cmd[1:], nil, nil)
	if err != nil {
		return -1
	}
	return code
}

// netDrop is the bounding-set drop every process starts with when the
// workspace has no docker daemon (the type comment).
func (d customDef) netDrop() []string {
	if d.docker {
		return nil
	}
	return []string{"--bounding-set", "-net_admin"}
}

// ExecArgs: setpriv as the workspace's user, its environment reset to the
// user's own (HOME, USER, SHELL, LOGNAME, a default PATH), then remoteEnv,
// in the checkout.
func (d customDef) ExecArgs(name string, remoteEnv ...string) (string, []string) {
	args := append(d.netDrop(), "--reuid="+customUser, "--regid="+customUser, "--init-groups", "--reset-env", "--", "env")
	if d.src != "" {
		args = append(args, "--chdir="+d.src)
	}
	return "setpriv", append(args, remoteEnv...)
}

// ID: the workspace is the sandbox pod's container.
func (customDef) ID(_ context.Context, e defEnv) (string, error) { return e.name, nil }

// EnterArgs: root is the engine's own exec (with the network drop), the
// user setpriv's; detached, setsid forks it off with no stdio left on the
// exec, which returns at once.
func (d customDef) EnterArgs(_ string, root, detach bool) []string {
	var argv []string
	if root {
		if drop := d.netDrop(); drop != nil {
			argv = append(append([]string{"setpriv"}, drop...), "--")
		}
	} else {
		bin, args := d.ExecArgs("")
		argv = append([]string{bin}, args...)
	}
	if detach {
		argv = append([]string{"sh", "-c", `exec setsid -f "$@" </dev/null >/dev/null 2>&1`, "sh"}, argv...)
	}
	return argv
}

// State: running once the root script has run in this container. A
// container that started again in place (its filesystem new) reads
// stopped, so the engine provisions it again, which runs the script.
func (d customDef) State(ctx context.Context, e defEnv) (envport.EnvStatus, error) {
	_, _, code, err := e.run(ctx, "test", []string{"-e", customSetupDone}, nil, nil)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return envport.EnvStopped, nil
	}
	return envport.EnvRunning, nil
}

// RelayTarget: the workspace serves on its own loopback; there are no
// siblings.
func (customDef) RelayTarget(context.Context, defEnv, string, int) string { return loopback }

func (customDef) SiblingPorts(context.Context, defEnv, string, map[int]bool) ([]envport.ObservedPort, map[int]string) {
	return nil, nil
}

// Reset: never compose, so never asked.
func (customDef) Reset(context.Context, defEnv) error { return nil }

func (customDef) Finish(context.Context, defEnv, Workspace, upOptions) {}

// SandboxDaemonUse: the workshop's Docker switch is the only ask, which the
// adapter reads from the spec.
func (customDef) SandboxDaemonUse(context.Context, sandboxFS, string) string { return "" }

// DeclaredPorts: none; the workshop's Services and port discovery cover them.
func (customDef) DeclaredPorts(context.Context, defEnv) []int { return nil }

func (customDef) IsCompose(context.Context, defEnv) bool { return false }

// ConfigFiles: nothing of the checkout decides what is built.
func (customDef) ConfigFiles(context.Context, sandboxFS, string) ([]string, error) { return nil, nil }

func (customDef) EditorExtensions(context.Context, defEnv) []string { return nil }

// SharesPodNetwork: the workspace is in the pod's own network namespace,
// beside the relay.
func (customDef) SharesPodNetwork() bool { return true }

// recordCustom writes the document and switches the env was built from.
func (a *Adapter) recordCustom(name string, d customDef) error {
	b, _ := json.Marshal(customRecord{Custom: d.doc, Docker: d.docker}) // strings and a bool
	return os.WriteFile(filepath.Join(a.folderFor(name), customFile), b, 0o644)
}

// recordedCustom is the custom definition env name was built from, if it
// was built from one.
func (a *Adapter) recordedCustom(name string) (customDef, bool) {
	b, err := os.ReadFile(filepath.Join(a.folderFor(name), customFile))
	if err != nil {
		return customDef{}, false
	}
	var r customRecord
	if json.Unmarshal(b, &r) != nil {
		return customDef{}, false
	}
	return customDef{doc: r.Custom, docker: r.Docker, src: a.srcDir(name)}, true
}

var _ Definition = customDef{}
