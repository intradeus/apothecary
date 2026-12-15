//go:build live

package workspace

// Live tests of the Kubernetes host against a real cluster. Two suites:
// TestLiveK8s* is the provisioner as a cluster integration, any runtime
// (task sandbox:test:k8s); TestLiveSandbox* is a workspace sandbox's whole
// life under one runtime (task sandbox:test:privileged on k3d,
// sandbox:test:sysbox and sandbox:test:kata on their rigs). task sandbox:k3d:up then
// k8s:test-live keeps the k3d cluster between runs. It needs:
//
//   - APOTHECARY_LIVE_KUBECONFIG: a kubeconfig for a THROWAWAY cluster. The
//     test creates and deletes its own namespace; it never uses kubectl's
//     default config.
//   - APOTHECARY_LIVE_IMAGE_PREFIX: where the sandbox, shim, tools and
//     egress-gw images of this tree were pushed (tag :local).
//   - APOTHECARY_LIVE_K8S_NAMESPACE (default apothecary-live).
//   - APOTHECARY_LIVE_GATEWAY=0 to skip the egress gateway (default on).
//   - APOTHECARY_LIVE_KEEP=1 to leave the namespace for inspection.
//   - APOTHECARY_LIVE_PULL_POLICY (default Always): IfNotPresent when the
//     images were imported into the cluster's nodes instead of pushed.
//   - APOTHECARY_LIVE_WG_USERSPACE=1 to run each sandbox's tunnel as
//     wireguard-go (the Kata guest's path) on a kernel with the module.
//   - APOTHECARY_LIVE_RUNTIME (default privileged): the sandboxes' runtime.
//     sysbox needs a cluster with sysbox (task sandbox:test:sysbox,
//     deploy/sysbox), userns one with the runc-userns handler (task
//     sandbox:test:userns, deploy/userns). kata needs a cluster with Kata (task sandbox:test:kata, deploy/kata);
//     its sandboxes are sized, on emptyDir disks, and tunnel through
//     wireguard-go (the stock guest kernel has no WireGuard).
//   - APOTHECARY_LIVE_VM_STORAGE_CLASS: a class of raw block volumes for a
//     kata sandbox's claim (the rig's apo-block); then its lifecycle sleeps
//     and wakes like the others'. Unset, a kata sandbox is on disks of its
//     own and the test checks that it refuses to sleep.
//   - APOTHECARY_LIVE_NESTED_K8S=<k3s image>: also start a Kubernetes node
//     inside the sandbox (deploy/userns/nested-node.Dockerfile over it), an
//     ordinary and a privileged pod on it, and a user-namespaced pod where
//     the runtime gives user namespaces inside (liveNestedKubernetes): what
//     this repository's own sandbox suites need. task sandbox:test:kata and
//     sandbox:test:userns set it, and a kata run without it skips through
//     livetest.
//   - APOTHECARY_LIVE_NESTED_USERNS=1: the cluster's kubelets give a pod
//     more than 65536 ids (KubeConfig.NestedUserNamespaces), so a userns
//     sandbox's nested cluster runs the user-namespaced pod too (the userns
//     rig's kubelet does).
//
// The test runs OUTSIDE the cluster, like an engine on a laptop: it reaches
// pods through kubectl port-forward. Pods cannot reach a docker host's own
// addresses on hardened hosts, so the "engine" a workspace calls is a stub in
// the cluster (busybox httpd answering live-pong, labelled as the engine), and
// the repo is served by an in-cluster git daemon.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"apothecary/internal/adapters/egressgw"
	"apothecary/internal/adapters/kube"
	"apothecary/internal/flow/builtin"
	"apothecary/internal/platform/livetest"
	"apothecary/internal/platform/shell"
	"apothecary/internal/platform/wstunnel"
	"apothecary/internal/ports/egressport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/workspace/portrelay"
)

// livePullPolicy is how the cluster gets this tree's images: pulled from
// the registry they were pushed to, or already on the nodes (imported).
func livePullPolicy() string {
	if p := os.Getenv("APOTHECARY_LIVE_PULL_POLICY"); p != "" {
		return p
	}
	return "Always"
}

func liveKube(t *testing.T) (*kube.Client, string) {
	t.Helper()
	kc := os.Getenv("APOTHECARY_LIVE_KUBECONFIG")
	if kc == "" {
		livetest.Skip(t, "APOTHECARY_LIVE_KUBECONFIG unset: needs a throwaway cluster — see the header comment")
	}
	ns := os.Getenv("APOTHECARY_LIVE_K8S_NAMESPACE")
	if ns == "" {
		ns = "apothecary-live"
	}
	return &kube.Client{Kubeconfig: kc, Namespace: ns}, ns
}

func kubectl(t *testing.T, c *kube.Client, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("kubectl", append(c.Global(), args...)...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// liveFixtures are the in-cluster stand-ins: the engine stub and the repo.
const liveFixtures = `
apiVersion: v1
kind: Pod
metadata:
  name: engine-stub
  labels: {app.kubernetes.io/name: apothecaryd}
spec:
  containers:
    - name: httpd
      image: busybox:1.37
      command: [sh, -c, "mkdir -p /www && echo live-pong > /www/index.html && exec httpd -f -p 8080 -h /www"]
      ports: [{containerPort: 8080}]
---
apiVersion: v1
kind: Service
metadata: {name: engine-stub}
spec:
  selector: {app.kubernetes.io/name: apothecaryd}
  ports: [{port: 8080, targetPort: 8080}]
---
apiVersion: v1
kind: Pod
metadata:
  name: git
  labels: {app: live-git}
spec:
  containers:
    - name: git
      image: SANDBOX_IMAGE
      command: [bash, -c]
      args:
        - |
          set -e
          mkdir -p /srv/repo/.devcontainer && cd /srv/repo
          cat > .devcontainer/devcontainer.json <<'J'
          {"image": "debian:bookworm-slim", "containerEnv": {"SMOKE": "live-42"},
           "forwardPorts": [3000], "postCreateCommand": "touch /tmp/pc-ran && echo live > $HOME/.live-cache/f"}
          J
          echo from-the-repo > file.txt
          git init -q -b main && git add -A && git -c user.email=l@t -c user.name=l commit -qm live
          git config daemon.uploadpack true
          exec git daemon --reuseaddr --export-all --base-path=/srv --listen=0.0.0.0 /srv
      ports: [{containerPort: 9418}]
      # Ready once the daemon listens, not when the container starts.
      readinessProbe: {tcpSocket: {port: 9418}, periodSeconds: 2}
---
apiVersion: v1
kind: Service
metadata: {name: git}
spec:
  selector: {app: live-git}
  ports: [{port: 9418, targetPort: 9418}]
`

func TestLiveSandboxLifecycle(t *testing.T) {
	c, ns := liveKube(t)
	prefix := os.Getenv("APOTHECARY_LIVE_IMAGE_PREFIX")
	if prefix == "" {
		livetest.Skip(t, "APOTHECARY_LIVE_IMAGE_PREFIX unset: where this tree's images were pushed")
	}
	img := func(name string) string { return prefix + "/" + name + ":local" }
	gateway := os.Getenv("APOTHECARY_LIVE_GATEWAY") != "0"
	runtime := envport.RuntimePrivileged
	if v := os.Getenv("APOTHECARY_LIVE_RUNTIME"); v != "" {
		var err error
		if runtime, err = envport.ParseRuntime(v); err != nil {
			t.Fatal(err)
		}
	}
	vm := runtime == envport.RuntimeKata
	nestedUserns := os.Getenv("APOTHECARY_LIVE_NESTED_USERNS") == "1"
	// APOTHECARY_LIVE_DEFINITION=custom: the workshop's own definition, the
	// workspace the sandbox container itself (a contained runtime only).
	custom := os.Getenv("APOTHECARY_LIVE_DEFINITION") == envport.DefinitionCustom
	if custom && !runtime.Capabilities().Contained {
		livetest.Skip(t, "APOTHECARY_LIVE_DEFINITION=custom under %s: a custom workspace needs a contained runtime", runtime)
	}
	if _, err := os.Stat("/dev/kvm"); vm && err != nil {
		livetest.Skip(t, "APOTHECARY_LIVE_RUNTIME=kata without /dev/kvm here: the Kata rig runs on this host's KVM")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	_ = exec.Command("kubectl", "--kubeconfig", c.Kubeconfig, "delete", "namespace", ns, "--wait=true").Run()
	kubectl(t, &kube.Client{Kubeconfig: c.Kubeconfig}, "", "create", "namespace", ns)
	kubectl(t, &kube.Client{Kubeconfig: c.Kubeconfig}, "", "label", "namespace", ns, "pod-security.kubernetes.io/enforce=privileged")
	if os.Getenv("APOTHECARY_LIVE_KEEP") != "1" {
		defer exec.Command("kubectl", "--kubeconfig", c.Kubeconfig, "delete", "namespace", ns, "--wait=false").Run()
	}
	kubectl(t, c, strings.ReplaceAll(liveFixtures, "SANDBOX_IMAGE", img("sandbox")), "apply", "-f", "-")
	kubectl(t, c, "", "wait", "--for=condition=Ready", "pod/engine-stub", "pod/git", "--timeout=180s")
	engineIP := kubectl(t, c, "", "get", "svc", "engine-stub", "-o", "jsonpath={.spec.clusterIP}")

	// The run folder's path is the same string on the engine's disk (logs,
	// markers) and in the pod (the volume's mount point), and must not be
	// under /tmp, which the pod's dind masks.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	runsDir := cache + "/apothecary-live-k8s"
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := New(Config{
		RunsDir: runsDir, ProvisionTimeout: 20 * time.Minute,
		Kube: &KubeConfig{
			Kube:         c,
			SandboxImage: img("sandbox"), ShimImage: img("shim"), ToolsImage: img("tools"), GatewayImage: img("egress-gw"),
			PullPolicy:      livePullPolicy(),
			EngineURL:       "http://" + engineIP + ":8080",
			EngineNamespace: ns,
			Forward:         true,
			Storage:         "pvc",
			VMStorageClass:  os.Getenv("APOTHECARY_LIVE_VM_STORAGE_CLASS"),
			Runtime:         runtime,
			// The rig's kubelet gives a pod more than 65536 ids.
			NestedUserNamespaces: nestedUserns,
			Firewall:             gateway,
			// The tunnel either way: kernel WireGuard by default, userspace
			// when asked.
			WireGuardUserspace: os.Getenv("APOTHECARY_LIVE_WG_USERSPACE") == "1",
		},
	})
	defer a.Close()

	name := "apo-live-" + fmt.Sprint(time.Now().Unix()%100000)
	spec := envport.EnvSpec{
		RunID: "01LIVE" + name, Name: name, Project: "LIVEPROJ", ProjectName: "live",
		RepoURL: "git://git." + ns + ".svc.cluster.local/repo",
		// The clone lands on main: a clean run, which may save the build
		// cache and the cached folders while it provisions
		// (liveBuildCacheWrites); setup writes into ~/.live-cache, which
		// the next run restores (liveNoCrossRun).
		DefaultBranch: "main",
		Caches:        []envport.CacheFolder{{Name: "live", Path: "~/.live-cache", MaxBytes: 1 << 20}},
		// Docker Hub (the image; the harnesses and code-server ride in as the
		// tools bundle, nothing else is fetched into the image) — plus the raw
		// git port, the escape hatch's job.
		EgressDomains:      builtin.EgressDefaults(),
		EgressAllowedPorts: []int{9418},
	}
	switch {
	case vm:
		// The pod's limits size the VM. Shared: a strict 4-CPU request
		// plus the class's overhead would not fit a 4-vCPU CI node, and
		// only the limits matter here.
		spec.Size = envport.SandboxSize{MilliCPU: 4000, MemoryMiB: 8192}
		spec.CPUReservation = envport.CPUReservationShared
	case runtime == envport.RuntimeUserns:
		// A CPU limit for apo-runc to hand the inner containers
		// (liveUsernsNesting).
		spec.Size = envport.SandboxSize{MilliCPU: 2000}
	}
	if custom {
		// What the devcontainer fixture's containerEnv and postCreate prove,
		// by the two scripts: the root one leaves a file only root can
		// write and counts its runs on the claim, the user one leaves the
		// hook's marker.
		spec.Definition = envport.DefinitionCustom
		spec.Custom = envport.CustomWorkspace{
			OnSandboxStart:    "echo live-42 > /etc/apo-smoke; echo run >> /apothecary/root-runs",
			OnWorkspaceCreate: `touch /tmp/pc-ran; echo created > "$HOME/created"; echo live > "$HOME/.live-cache/f"`,
		}
	}
	start := time.Now()
	env, err := a.Provision(ctx, spec)
	if err != nil {
		if c, _ := a.ReadExecLog(ctx, envport.EnvID(name), -1, 8<<10); len(c.Data) > 0 {
			t.Logf("exec.log tail:\n%s", c.Data)
		}
		t.Fatalf("provision: %v", err)
	}
	t.Logf("provisioned %s in %s", env, time.Since(start).Truncate(time.Second))
	defer func() {
		if os.Getenv("APOTHECARY_LIVE_KEEP") == "1" {
			return
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer dcancel()
		if err := a.Destroy(dctx, env); err != nil {
			t.Errorf("destroy: %v", err)
		}
		var pod kube.Pod
		if found, _ := c.Get(dctx, "pod", name, &pod); found {
			t.Error("pod survived Destroy")
		}
	}()

	if st, err := a.Status(ctx, env); err != nil || st != envport.EnvRunning {
		t.Fatalf("status = %s %v", st, err)
	}
	if gateway {
		// The tunnel is the WireGuard asked for: the wg container records it
		// on the pod's shared /run/apo. Kernel, unless asked for userspace
		// or in a VM; or userspace after a logged fallback, on a node without
		// the module (this suite inside a Kata workspace), as the gateway's.
		want := "kernel"
		if os.Getenv("APOTHECARY_LIVE_WG_USERSPACE") == "1" || vm {
			want = "userspace"
		}
		mode := kubectl(t, c, "", "exec", name, "-c", "sandbox", "--", "cat", "/run/apo/wg-mode")
		switch {
		case mode == want:
		case want == "kernel" && mode == "userspace" &&
			strings.Contains(kubectl(t, c, "", "logs", name, "-c", "wg"), "falling back to wireguard-go"):
			t.Logf("tunnel: userspace WireGuard, fallen back to (no WireGuard module on the node)")
		default:
			t.Errorf("tunnel = %q WireGuard, want %q", mode, want)
		}
		// The gateway's end: wireguard-go when asked for; else the kernel's,
		// or wireguard-go on a node without the module (this suite inside a
		// Kata workspace, whose k3d nodes run on the guest's kernel), which
		// the gateway says it fell back to.
		gwLogs := kubectl(t, c, "", "logs", "deploy/apo-gw-"+envport.ProjectHostKey(spec.Project), "-c", "gateway")
		gwMode := ""
		for _, m := range []string{"kernel", "userspace"} {
			if strings.Contains(gwLogs, `"msg":"gateway: wg0 listening"`) && strings.Contains(gwLogs, `"mode":"`+m+`"`) {
				gwMode = m
			}
		}
		switch {
		case gwMode == "":
			t.Errorf("the gateway's log does not say which WireGuard its wg0 is:\n%s", firstLines(gwLogs, 20))
		case os.Getenv("APOTHECARY_LIVE_WG_USERSPACE") == "1" && gwMode != "userspace":
			t.Errorf("gateway = %q WireGuard, want userspace (APOTHECARY_LIVE_WG_USERSPACE=1)", gwMode)
		case gwMode == "userspace" && os.Getenv("APOTHECARY_LIVE_WG_USERSPACE") != "1" &&
			!strings.Contains(gwLogs, "falling back to wireguard-go"):
			t.Errorf("gateway on wireguard-go, neither asked for nor fallen back to:\n%s", firstLines(gwLogs, 20))
		default:
			t.Logf("gateway: %s WireGuard", gwMode)
		}
	}
	smoke := `echo "$SMOKE"`
	if custom {
		smoke = `cat /etc/apo-smoke; id -un`
	}
	res, err := a.Exec(ctx, env, envport.Command{Script: smoke + `; cat "$HOME/repo/file.txt"; test -f /tmp/pc-ran && echo hooks-ran`})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "live-42") ||
		!strings.Contains(res.Output, "from-the-repo") || !strings.Contains(res.Output, "hooks-ran") ||
		(custom && !strings.Contains(res.Output, "dev")) {
		t.Fatalf("exec = %+v %v", res, err)
	}
	if custom {
		liveCustomCannotTouchTheNetwork(ctx, t, a, env)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: "exit 7"}); err != nil || res.ExitCode != 7 {
		t.Fatalf("exit code = %+v %v", res, err)
	}
	blob := []byte("round-trip \x00\x01\xfe binary\n")
	if err := a.WriteFile(ctx, env, "/apothecary/rt.bin", blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := a.ReadFile(ctx, env, "/apothecary/rt.bin"); err != nil || string(got) != string(blob) {
		t.Fatalf("read back %q %v", got, err)
	}
	liveLongOutput(ctx, t, a, env, name)
	liveRunDir(ctx, t, a, env, spec)
	if got := a.AppPorts(ctx, env); custom && len(got) != 0 {
		t.Errorf("AppPorts = %v: a custom workspace declares none", got)
	} else if !custom && (len(got) != 1 || got[0] != 3000) {
		t.Errorf("AppPorts = %v", got)
	}
	// The tools bundle, seeded onto the run volume and linked into
	// /opt/apothecary; the browser editor, started through Exec with the
	// project's extension installed through the gateway's gallery.
	if res, err := a.Exec(ctx, env, envport.Command{Script: `command -v opencode codex-acp omp claude-agent-acp claude code-server && opencode --version && codex --version`}); err != nil || res.ExitCode != 0 ||
		!strings.Contains(res.Output, "/opt/apothecary/opencode") || !strings.Contains(res.Output, "/opt/apothecary/claude-agent-acp") ||
		!strings.Contains(res.Output, "/opt/apothecary/code-server") {
		t.Fatalf("tools bundle: %+v %v", res, err)
	} else {
		t.Logf("tools: %s", strings.TrimSpace(res.Output))
	}
	if err := a.StartEditor(ctx, env, envport.CodeServerPort, envport.EditorSettings{Extensions: []string{"golang.go"}}); err != nil {
		t.Fatalf("editor: %v", err)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: `cat /apothecary/code-server/extensions.installed; ls /apothecary/code-server/extensions`}); err != nil || !strings.Contains(res.Output, "golang.go") {
		t.Errorf("editor extensions: %+v %v", res, err)
	}
	// The workspace reaches the engine at its Service.
	if res, err := a.Exec(ctx, env, envport.Command{Script: fmt.Sprintf(`exec 3<>/dev/tcp/%s/8080; printf 'GET / HTTP/1.0\r\n\r\n' >&3; cat <&3`, engineIP)}); err != nil || !strings.Contains(res.Output, "live-pong") {
		t.Fatalf("engine from the workspace: %+v %v", res, err)
	}

	// The sidecar, dialed in through the pod's mux (port-forwarded).
	sc, err := a.Sidecar(ctx, env)
	if err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return sc.Dial(ctx) }}}
	if r, err := hc.Get("http://sidecar/health"); err != nil || r.StatusCode != 200 {
		t.Fatalf("sidecar health: %v %v", r, err)
	} else {
		r.Body.Close()
	}

	// An exposed port: the "app" on 3000 is a relay to the sidecar's socket.
	if res, err := a.Exec(ctx, env, envport.Command{Script: "(setsid /opt/apothecary/shim relay 3000:/opt/apothecary/sidecar.sock >/dev/null 2>&1 &) ; sleep 1"}); err != nil || res.ExitCode != 0 {
		t.Fatalf("start app: %+v %v", res, err)
	}
	pc, err := a.ExposePort(ctx, env, 3000)
	if err != nil {
		t.Fatalf("expose: %v", err)
	}
	relay := portrelay.New("127.0.0.1")
	defer relay.CloseAll()
	url, err := relay.Expose(string(env), 3000, pc)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := http.Get(url + "health"); err != nil || r.StatusCode != 200 {
		t.Fatalf("exposed port: %v %v", r, err)
	} else {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		t.Logf("exposed %s → %s", url, strings.TrimSpace(string(b)))
	}

	// The CLI's tunnels: a workspace port, and the workspace's SSH server, each
	// carried inside one WebSocket exactly as the engine serves them
	// (httpapi servePortTunnel / serveSSHTunnel), from a client outside.
	tunnel := func(target envport.PortConn) net.Conn {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			up, err := target.Dial(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			ws, err := wstunnel.Accept(w, r)
			if err != nil {
				up.Close()
				return
			}
			wstunnel.Pipe(ws, up)
		}))
		t.Cleanup(srv.Close)
		conn, err := wstunnel.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("tunnel: %v", err)
		}
		return conn
	}
	tc := tunnel(pc)
	_ = tc.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := tc.Write([]byte("GET /health HTTP/1.0\r\nHost: app\r\n\r\n")); err != nil {
		t.Fatalf("through the tunnel: %v", err)
	}
	if b, _ := io.ReadAll(tc); !strings.Contains(string(b), " 200 ") {
		t.Fatalf("port through the tunnel answered %q", b)
	}
	tc.Close()
	sshc, err := a.SSH(ctx, env)
	if err != nil {
		t.Fatalf("ssh: %v", err)
	}
	sc2 := tunnel(sshc)
	_ = sc2.SetDeadline(time.Now().Add(30 * time.Second))
	banner := make([]byte, 8)
	if _, err := io.ReadFull(sc2, banner); err != nil || string(banner) != "SSH-2.0-" {
		t.Fatalf("ssh through the tunnel: %q %v", banner, err)
	}
	sc2.Close()
	t.Log("tunnels: a workspace port and its SSH server answer through a WebSocket")

	if s1, err := a.SampleResources(ctx, env); err == nil {
		t.Logf("first sample unexpectedly complete: %+v", s1)
	}
	time.Sleep(2 * time.Second)
	if s, err := a.SampleResources(ctx, env); err != nil || s.MemUsed == 0 {
		t.Errorf("sample = %+v %v", s, err)
	} else {
		t.Logf("sample: cpu %.1f%% of %d, mem %d, pids %d", s.CPUPerc, s.CPUs, s.MemUsed, s.PIDs)
	}

	if gateway {
		h := a.host.(*k8sHost)
		curl := func(target string) (int, string) {
			_, stderr, code, err := h.runInner(ctx, name, "curl", []string{"-sS", "-m", "10", "-o", "/dev/null", "-w", "%{http_code}", target}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			return code, string(stderr)
		}
		// Not allowed: refused at the gateway, and the denial names the run.
		if code, _ := curl("https://www.wikipedia.org/"); code == 0 {
			t.Fatal("www.wikipedia.org reachable before it was allowed")
		}
		deadline := time.Now().Add(15 * time.Second)
		var denied bool
		for !denied && time.Now().Before(deadline) {
			for _, d := range a.EgressDenials(ctx, env) {
				denied = denied || d.Host == "www.wikipedia.org"
			}
			time.Sleep(time.Second)
		}
		if !denied {
			t.Fatalf("no denial recorded for www.wikipedia.org: %+v", a.EgressDenials(ctx, env))
		}
		if err := a.AllowEgress(ctx, env, "www.wikipedia.org"); err != nil {
			t.Fatal(err)
		}
		if code, stderr := curl("https://www.wikipedia.org/"); code != 0 {
			t.Fatalf("allowed host still refused: %d %s", code, stderr)
		}
		// A route around the tunnel is closed by the network policy.
		if _, _, code, _ := h.runInner(ctx, name, "sh", []string{"-c", "ip route replace 1.1.1.1/32 via $(cat /run/apo/orig-gw) dev eth0 && curl -sS -m 5 -o /dev/null https://1.1.1.1/"}, nil, nil); code == 0 {
			t.Error("bypassing the tunnel reached the internet: the network policy is not enforced")
		}
		liveBuildCacheWrites(ctx, t, a, h, name, custom)
		liveNoCrossRun(ctx, t, a, h, name, spec)
		var audit []egressport.EgressAuditRecord
		for i := 0; i < 10 && len(audit) == 0; i++ {
			time.Sleep(time.Second)
			audit = a.EgressAudit(ctx, env)
		}
		b, _ := json.Marshal(audit)
		t.Logf("audit: %s", b)
	}

	// An engine restart: a fresh adapter reattaches the running workspace.
	a.Close()
	if err := a.Reattach(ctx, env); err != nil {
		t.Fatalf("reattach: %v", err)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: "echo still-here"}); err != nil || !strings.Contains(res.Output, "still-here") {
		t.Fatalf("exec after reattach: %+v %v", res, err)
	}
	// What userns is chosen for, then nested Kubernetes, before a sleep
	// replaces the pod. The user-namespaced pod is asked of a runtime whose
	// capabilities on this cluster (the integration's flag included) say so.
	if runtime == envport.RuntimeUserns && !custom {
		liveUsernsNesting(ctx, t, a.host.(*k8sHost), name)
	}
	nestedImage := os.Getenv("APOTHECARY_LIVE_NESTED_K8S")
	caps := envport.RuntimeChoice{Adds: NestedUserNamespaceAdds(nestedUserns)}.Capabilities(runtime)
	if nestedImage != "" && caps.NestedKubernetes && !custom {
		liveNestedKubernetes(ctx, t, a.host.(*k8sHost), name, nestedImage, caps.UserNamespaces)
	}
	// Stop-on-idle: a sandbox on a claim (a VM's raw-block one included)
	// sleeps and wakes; a VM's on disks of its own is refused, by design, and
	// that refusal is what is checked — never a quiet pass over the part
	// that did not run.
	if err := a.CanSleep(runtime); vm && os.Getenv("APOTHECARY_LIVE_VM_STORAGE_CLASS") == "" {
		if err == nil {
			t.Error("a sandbox on emptyDir storage says it can sleep: its checkout would go with the pod")
		} else {
			t.Logf("sleep and wake: not part of a %s sandbox's lifecycle without a VM storage class (%v)", runtime, err)
		}
	} else if err != nil {
		t.Errorf("a sandbox on a claim cannot sleep: %v", err)
	} else if custom {
		liveCustomSleepWake(ctx, t, a, c, env, spec)
	} else {
		liveSleepWake(ctx, t, a, c, env, spec)
	}
	// Last, so a skip cuts nothing else short: under kata the nested check
	// is the point of the suite (what the runtime is chosen for).
	if vm && nestedImage == "" && !custom {
		livetest.Skip(t, "APOTHECARY_LIVE_NESTED_K8S unset: a kata sandbox's nested Kubernetes went unchecked (task sandbox:test:kata sets it)")
	}
}

// nestedNodeDockerfile is the nested Kubernetes node's one definition
// (deploy/userns/nested-node.Dockerfile), sent to the sandbox's docker on
// stdin: the sandbox has no checkout of this repository.
const nestedNodeDockerfile = "../../../deploy/userns/nested-node.Dockerfile"

// liveNestedKubernetes is what this repository's own sandbox suites ask of
// a sandbox (task sandbox:test:k3d inside it): a Kubernetes node on the
// sandbox's docker daemon, built from the node definition over image, and on
// it an ordinary pod that resolves a Service by name and a privileged pod
// (a project gateway's sysctl init container is one). With userns, also a
// pod with a user namespace of its own (hostUsers: false, the assistant
// pod's shape), mapped wherever the nested kubelet picks: under sysbox it
// cannot start (the sandbox owns 65536 ids); a runtime whose capabilities
// on this cluster include UserNamespaces must run it. The node's images come
// through the run's gateway (Docker Hub is among the egress defaults).
func liveNestedKubernetes(ctx context.Context, t *testing.T, h *k8sHost, name, image string, userns bool) {
	t.Helper()
	dockerfile, err := os.ReadFile(nestedNodeDockerfile)
	if err != nil {
		t.Fatal(err)
	}
	const script = `set -eu
docker build -q -t apo-nested-node --build-arg K3S_IMAGE="$1" - >/dev/null
docker rm -f apo-nested >/dev/null 2>&1 || true
# Ranges of its own: the sandbox's resolver may sit in k3s's default ones.
docker run -d --name apo-nested --privileged --tmpfs /run --tmpfs /var/run \
  -v /usr/local/bin/apo-runc:/bin/apo-runc:ro apo-nested-node \
  server --disable=traefik,metrics-server,servicelb,local-storage \
  --cluster-cidr 10.142.0.0/16 --service-cidr 10.143.0.0/16 >/dev/null
k() { docker exec -i apo-nested kubectl "$@"; }
i=0
until k get nodes 2>/dev/null | grep -q ' Ready'; do
  i=$((i + 1)); [ "$i" -lt 150 ] || { echo "the nested node is not Ready"; docker logs --tail 40 apo-nested; exit 1; }
  sleep 2
done
echo "nested node Ready after $((i * 2))s"
pods='apiVersion: v1
kind: Pod
metadata: {name: plain, namespace: default}
spec:
  restartPolicy: Never
  containers:
    - {name: c, image: busybox:1.37, command: [sh, -c, "until nslookup kubernetes.default.svc.cluster.local; do sleep 2; done"]}
---
apiVersion: v1
kind: Pod
metadata: {name: privileged, namespace: default}
spec:
  restartPolicy: Never
  containers:
    - {name: c, image: busybox:1.37, command: [sysctl, -w, net.ipv4.ip_forward=1], securityContext: {privileged: true}}'
if [ "$2" = userns ]; then
  pods="$pods
---
apiVersion: v1
kind: Pod
metadata: {name: userns, namespace: default}
spec:
  hostUsers: false
  restartPolicy: Never
  containers:
    - {name: c, image: busybox:1.37, command: [cat, /proc/self/uid_map]}"
fi
i=0
until echo "$pods" | k apply -f - >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -lt 60 ] || { echo "the pods were never accepted"; exit 1; }
  sleep 2
done
for p in plain privileged $([ "$2" = userns ] && echo userns); do
  k wait --for=jsonpath='{.status.phase}'=Succeeded "pod/$p" --timeout=300s >/dev/null ||
    { k describe pod "$p" | tail -n 25; exit 1; }
  echo "pod $p ran"
done
[ "$2" != userns ] || echo "uid_map: $(k logs userns)"
docker rm -f apo-nested >/dev/null
`
	mode := "plain"
	if userns {
		mode = "userns"
	}
	start := time.Now()
	out, stderr, code, err := h.runInner(ctx, name, "sh", []string{"-c", script, "sh", image, mode}, dockerfile, nil)
	if err != nil || code != 0 {
		t.Fatalf("nested Kubernetes in the sandbox (exit %d, %v):\n%s%s", code, err, out, stderr)
	}
	t.Logf("nested Kubernetes: %s, %s in all", strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0], time.Since(start).Truncate(time.Second))
	if !userns {
		return
	}
	// The pod's first mapping: inside id 0 at an outside id the nested
	// kubelet chose, never the sandbox's own 0.
	var inside, outside, count uint64
	line := strings.TrimSpace(string(out)[strings.LastIndex(string(out), "uid_map:")+len("uid_map:"):])
	if _, err := fmt.Sscan(line, &inside, &outside, &count); err != nil || inside != 0 || outside == 0 {
		t.Fatalf("the nested pod is not user-namespaced: %q (%v)", line, err)
	}
	t.Logf("nested user-namespaced pod: mapped 0 at %d (%d ids)", outside, count)
}

// liveUsernsNesting is what the userns runtime is chosen for, on the
// sandbox's own docker daemon: a privileged container (apo-runc's case), a
// container over its memory limit killed alone (the sandbox's cgroup is its
// own), and a compose project.
func liveUsernsNesting(ctx context.Context, t *testing.T, h *k8sHost, name string) {
	t.Helper()
	const script = `set -eu
[ "$(docker info --format '{{.DefaultRuntime}}')" = apo-runc ] || { echo "docker's runtime is not apo-runc"; exit 1; }
docker run --rm --privileged busybox:1.37 sh -c 'ip link add d0 type dummy && grep " /sys " /proc/self/mounts' | grep -q ' ro,'
echo "privileged container ran"
want=$(cat /sys/fs/cgroup/cpu.max)
[ "$want" = "200000 100000" ] || { echo "the sandbox's cpu.max is $want, want its 2 CPUs"; exit 1; }
got=$(docker run --rm busybox:1.37 cat /sys/fs/cgroup/cpu.max)
[ "$got" = "$want" ] || { echo "an inner container's cpu.max is $got, the sandbox's $want"; exit 1; }
own=$(docker run --rm --cpus 1 busybox:1.37 cat /sys/fs/cgroup/cpu.max)
[ "$own" = "100000 100000" ] || { echo "a container's own quota became $own"; exit 1; }
echo "an inner container has the sandbox's CPU limit ($got), one with its own keeps it"
code=0
docker run --rm -m 32m busybox:1.37 sh -c 'head -c 128m /dev/zero | tail' >/dev/null 2>&1 || code=$?
[ "$code" = 137 ] || { echo "over its limit: exit $code, want 137"; exit 1; }
echo "a container over its limit was killed"
mkdir -p /tmp/apo-compose && cd /tmp/apo-compose
printf 'services:
  web:
    image: busybox:1.37
    command: [httpd, -f, -p, "8080"]
  client:
    image: busybox:1.37
    depends_on: [web]
    command: [sh, -c, "until wget -q -O /dev/null http://web:8080/ 2>&1 | grep -q 404; do sleep 1; done"]
' >compose.yaml
timeout 120 docker compose up --abort-on-container-exit --exit-code-from client >/dev/null 2>&1
docker compose down -t 0 >/dev/null 2>&1
echo "a compose project came up"
`
	out, stderr, code, err := h.runInner(ctx, name, "sh", []string{"-c", script}, nil, nil)
	if err != nil || code != 0 {
		t.Fatalf("nesting under userns (exit %d, %v):\n%s%s", code, err, out, stderr)
	}
	t.Logf("userns nesting: %s", strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", "; "))
}

// liveLongOutput: a long output leaves the workspace whole, whatever the
// pace of its reader. The devcontainer CLI's exec exits with the command and
// dropped what its stdout had not taken yet; the image's `devcontainer`
// makes that stdout blocking (blocking-stdio.js). The reader is slow on
// purpose, and in the pod: a kubectl on the same machine drains the pipe
// fast enough for the CLI's own entry point to lose nothing.
func liveLongOutput(ctx context.Context, t *testing.T, a *Adapter, env envport.EnvID, name string) {
	t.Helper()
	big := make([]byte, 3<<20)
	for i := range big {
		big[i] = byte(i*131 + i>>9)
	}
	if err := a.WriteFile(ctx, env, "/apothecary/big.bin", big, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := a.ReadFile(ctx, env, "/apothecary/big.bin"); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("read back %d of %d bytes: %v", len(got), len(big), err)
	}
	// The definition's own exec, as the engine runs it, into a reader that
	// takes a page at a time.
	bin, args := a.defFor(name).ExecArgs(name)
	enter := shell.Quote(bin)
	for _, arg := range args {
		enter += " " + shell.Quote(arg)
	}
	script := `echo 'base64 < /apothecary/big.bin' | ` + enter + ` bash -s 2>/dev/null | ` +
		`{ n=0; while b=$(dd bs=4096 count=1 status=none | wc -c) && [ "$b" -gt 0 ]; do n=$((n+b)); done; echo "$n"; }`
	out, stderr, code, err := a.runInner(ctx, name, "sh", []string{"-c", script}, nil, nil)
	enc := base64.StdEncoding.EncodedLen(len(big))
	want := strconv.Itoa(enc + (enc+75)/76) // base64's 76 columns, a newline each
	if got := strings.TrimSpace(string(out)); err != nil || code != 0 || got != want {
		t.Fatalf("a slow reader got %s of %s bytes (exit %d, %v): %s", got, want, code, err, stderr)
	}
}

// liveRunDir: the run directory (the run-directory plan's C2 and C3) is
// there, at /apothecary/run, the remote user's; every process the engine
// starts is told it (APOTHECARY_RUN_DIR); a run file written there is held
// inside it and kept by a rebuild — a devcontainer's mount of the run
// volume's folder, a custom workspace's link made again after the
// rebuild's sweep of the run's state — and the checkout shows none of it.
func liveRunDir(ctx context.Context, t *testing.T, a *Adapter, env envport.EnvID, spec envport.EnvSpec) {
	t.Helper()
	check := `test -d /apothecary/run && test -w /apothecary/run && test "$APOTHECARY_RUN_DIR" = /apothecary/run && ` +
		`test -O /apothecary/run/. && echo run-dir-ok`
	if res, err := a.Exec(ctx, env, envport.Command{Script: check}); err != nil || !strings.Contains(res.Output, "run-dir-ok") {
		t.Fatalf("the run directory: %+v %v", res, err)
	}
	plan := []byte("# the plan\n")
	if err := a.WriteFile(ctx, env, "/apothecary/run/artifacts/plan.md", plan, 0o644); err != nil {
		t.Fatalf("write a run file: %v", err)
	}
	// An additional checkout (bootstrap clones them into ~/repos) with work
	// not pushed anywhere — a file stands in for a commit, which is a file
	// in .git (the live image has no git): a rebuild must keep it (Phase 2).
	extra := `mkdir -p ~/repos/extra/.git && echo kept-by-rebuild > ~/repos/extra/.git/unpushed && cat ~/repos/extra/.git/unpushed`
	if res, err := a.Exec(ctx, env, envport.Command{Script: extra}); err != nil || !strings.Contains(res.Output, "kept-by-rebuild") {
		t.Fatalf("work in an additional checkout: %+v %v", res, err)
	}
	// A link out of the run directory is refused, like one out of the checkout.
	if res, err := a.Exec(ctx, env, envport.Command{Script: "ln -sfn /apothecary/run.env /apothecary/run/artifacts/leak.md"}); err != nil || res.ExitCode != 0 {
		t.Fatalf("plant a link: %+v %v", res, err)
	}
	if _, err := a.ReadFile(ctx, env, "/apothecary/run/artifacts/leak.md"); !errors.Is(err, envport.ErrOutsideCheckout) {
		t.Errorf("a link out of the run directory was read: %v", err)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: `test -z "$(git status --porcelain --ignored)" && echo clean`, Dir: "repo"}); err != nil || !strings.Contains(res.Output, "clean") {
		t.Errorf("the checkout shows the run's files: %+v %v", res, err)
	}
	if err := a.Rebuild(ctx, spec); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if got, err := a.ReadFile(ctx, env, "/apothecary/run/artifacts/plan.md"); err != nil || string(got) != string(plan) {
		t.Fatalf("after a rebuild the run file is %q, %v", got, err)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: `test -L ~/repos && cat ~/repos/extra/.git/unpushed`}); err != nil || !strings.Contains(res.Output, "kept-by-rebuild") {
		t.Fatalf("after a rebuild the additional checkout's work is gone: %+v %v", res, err)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: check}); err != nil || !strings.Contains(res.Output, "run-dir-ok") {
		t.Fatalf("the run directory after a rebuild: %+v %v", res, err)
	}
}

// liveSleepWake: the run sleeps (its pod deleted, its claim kept) and wakes
// by provisioning its spec again, with the same workspace container (no
// rebuild), the checkout as it was, and the project's own containers — one
// started beside the workspace on the sandbox's docker, with a restart
// policy, as a project's services are — running again.
func liveSleepWake(ctx context.Context, t *testing.T, a *Adapter, c *kube.Client, env envport.EnvID, spec envport.EnvSpec) {
	t.Helper()
	name := string(env)
	h := a.host.(*k8sHost)
	inner := func(script string) string {
		t.Helper()
		out, stderr, code, err := h.runInner(ctx, name, "sh", []string{"-c", script}, nil, nil)
		if err != nil || code != 0 {
			t.Fatalf("%s: exit %d %v %s", script, code, err, stderr)
		}
		return strings.TrimSpace(string(out))
	}
	if _, err := a.Exec(ctx, env, envport.Command{Script: "echo kept > .apo-live-sleep"}); err != nil {
		t.Fatal(err)
	}
	before, err := a.defFor(name).ID(ctx, envOf(a, name))
	if err != nil {
		t.Fatal(err)
	}
	// The workspace's own image is on the sandbox's docker already: nothing
	// is pulled for the project container.
	image := inner("docker inspect -f '{{.Config.Image}}' " + before)
	service := inner("docker run -d --restart unless-stopped --name apo-live-service " + image + " sleep 2147483647")
	if err := a.Sleep(ctx, env); err != nil {
		t.Fatalf("sleep: %v", err)
	}
	var pod kube.Pod
	if found, _ := c.Get(ctx, "pod", name, &pod); found {
		t.Fatal("the pod survived Sleep")
	}
	if st, err := a.Status(ctx, env); err != nil || st != envport.EnvAsleep {
		t.Fatalf("asleep: status = %s %v", st, err)
	}
	start := time.Now()
	if _, err := a.Provision(ctx, spec); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Logf("woke in %s", time.Since(start).Truncate(time.Second))
	if st, err := a.Status(ctx, env); err != nil || st != envport.EnvRunning {
		t.Fatalf("awake: status = %s %v", st, err)
	}
	if after, err := a.defFor(name).ID(ctx, envOf(a, name)); err != nil || after != before {
		t.Errorf("workspace container %s before sleep, %s after (%v): rebuilt", before, after, err)
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: "cat .apo-live-sleep"}); err != nil || !strings.Contains(res.Output, "kept") {
		t.Errorf("checkout after waking: %+v %v", res, err)
	}
	var state string
	for i := 0; i < 30; i++ {
		if state = inner("docker inspect -f '{{.Id}} {{.State.Running}}' apo-live-service"); state == service+" true" {
			break
		}
		time.Sleep(time.Second)
	}
	if state != service+" true" {
		t.Errorf("the project's container after waking: %q, want %s running", state, service)
	}
}

// liveBuildCacheWrites: the run is clean (a fresh clone of main), so a
// devcontainer's provisioning saved the build cache through the gateway's
// front door; once the workspace is ready its window is shut, and the
// gateway refuses the run's writes while it still serves reads.
func liveBuildCacheWrites(ctx context.Context, t *testing.T, a *Adapter, h *k8sHost, name string, custom bool) {
	t.Helper()
	c, _ := a.ReadExecLog(ctx, envport.EnvID(name), -1, 256<<10)
	log := string(c.Data)
	// The first run of the project: its cached folder misses, setup fills
	// it, and the clean run saves it.
	for _, want := range []string{"caches: this run may save the project's caches while it provisions",
		"→ cache live: a miss (none saved yet)", "→ cache live: saved"} {
		if !strings.Contains(log, want) {
			t.Errorf("the provisioning log lacks %q", want)
		}
	}
	if !custom {
		for _, want := range []string{"saving the build cache for this project's next run"} {
			if !strings.Contains(log, want) {
				t.Errorf("the provisioning log lacks %q", want)
			}
		}
		if strings.Contains(log, "build cache: push failed") {
			t.Errorf("a clean run's push was refused:\n%s", firstLines(log[strings.Index(log, "build cache: push failed"):], 5))
		}
		// The build says what it reused, and the container runs the built
		// image, not the CLI's UID image (whose cache never matches).
		if !strings.Contains(log, "build steps reused") && !strings.Contains(log, "no build step reused") {
			t.Error("the provisioning log does not say what the build cache saved")
		}
		if strings.Contains(log, "sets updateRemoteUserUID") {
			t.Error("the container runs the CLI's UID image")
		}
	}
	base := "http://" + a.gatewayIPFor(name) + ":5001/v2/"
	status := func(method, url string) string {
		out, stderr, _, err := h.runInner(ctx, name, "curl", []string{"-sS", "-m", "10", "-o", "/dev/null", "-w", "%{http_code}", "-X", method, url}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out)) + strings.TrimSpace(string(stderr))
	}
	if got := status("GET", base); got != "200" {
		t.Errorf("reading the build cache after provisioning: %s, want 200", got)
	}
	if got := status("POST", base+envport.ProjectHostKey("LIVEPROJ")+"/devcontainer/blobs/uploads/"); got != "403" {
		t.Errorf("a push after provisioning: %s, want 403", got)
	}
	t.Log("build cache: saved while the clean run provisioned, refused once it was ready")
}

// liveNoCrossRun: a second run of the same project is a peer on the same
// gateway's wg0, listening on :443 and on the project's raw-port hatch
// (9418). The first run reaches neither — not through the forward chain on
// the allowed port, not by naming an allowlisted host to the filter — while
// the second answers on its own tunnel address.
func liveNoCrossRun(ctx context.Context, t *testing.T, a *Adapter, h *k8sHost, name string, spec envport.EnvSpec) {
	t.Helper()
	peer := name + "-b"
	spec.RunID, spec.Name = "01LIVE"+peer, peer
	if !spec.Size.IsZero() {
		// The peer only listens and answers: a VM of the first run's size
		// beside it would not fit the runner (two 8 GiB Kata VMs and their
		// overhead are more than a 16 GB CI runner's node holds).
		spec.Size = envport.SandboxSize{MilliCPU: 1000, MemoryMiB: 2048}
	}
	env, err := a.Provision(ctx, spec)
	if err != nil {
		t.Fatalf("provision the second run: %v", err)
	}
	defer func() {
		if os.Getenv("APOTHECARY_LIVE_KEEP") == "1" {
			return
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer dcancel()
		if err := a.Destroy(dctx, env); err != nil {
			t.Errorf("destroy the second run: %v", err)
		}
	}()
	sh := func(run, script string) (string, int) {
		out, stderr, code, err := h.runInner(ctx, run, "sh", []string{"-c", script}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out) + string(stderr)), code
	}
	// The second run restored what the first saved, through the link
	// rootInit made, and found nothing new to save.
	if c, _ := a.ReadExecLog(ctx, env, -1, 256<<10); !strings.Contains(string(c.Data), "→ cache live: restored") ||
		!strings.Contains(string(c.Data), "→ cache live: not saved (saved from this commit and setup already)") {
		t.Errorf("the second run's log does not show its cache restored:\n%s", firstLines(string(c.Data), 60))
	}
	if res, err := a.Exec(ctx, env, envport.Command{Script: `cat "$HOME/.live-cache/f"; readlink "$HOME/.live-cache"`, NoLog: true}); err != nil ||
		!strings.Contains(res.Output, "live") || !strings.Contains(res.Output, "/apothecary/caches/live") {
		t.Errorf("the restored folder in the second run: %+v %v", res, err)
	}
	ip, code := sh(peer, `ip -4 -o addr show dev wg0 | awk '{split($4, a, "/"); print a[1]}'`)
	if code != 0 || !strings.HasPrefix(ip, "10.90.") {
		t.Fatalf("the second run's tunnel address = %q (exit %d)", ip, code)
	}
	// Each accepted connection appends to the peer's hit log.
	for _, port := range []string{"443", "9418"} {
		if out, code := sh(peer, `(setsid sh -c 'while :; do nc -l -p `+port+` </dev/null >/dev/null && echo `+port+` >> /var/tmp/peer-hits; done' >/dev/null 2>&1 &); sleep 1`); code != 0 {
			t.Fatalf("listen on %s: %s", port, out)
		}
	}
	if out, code := sh(peer, `nc -w 3 `+ip+` 9418 </dev/null; sleep 1; cat /var/tmp/peer-hits && rm /var/tmp/peer-hits`); code != 0 || !strings.Contains(out, "9418") {
		t.Fatalf("the second run's listener does not answer on its own address: %q (exit %d)", out, code)
	}

	// github.com is on the project's allowlist and 9418 is its raw-port hatch.
	sh(name, `curl -sS -m 5 -k --resolve github.com:443:`+ip+` -o /dev/null https://github.com/; nc -w 3 `+ip+` 9418 </dev/null`)
	if out, _ := sh(peer, `sleep 2; cat /var/tmp/peer-hits 2>/dev/null`); out != "" {
		t.Fatalf("the first run reached the second through the gateway (ports hit: %q)", out)
	}
	t.Log("cross-run: a second run of the project is unreachable from the first through their gateway")
}

// liveCustomCannotTouchTheNetwork: with the workshop's Docker off, nothing
// in a custom workspace changes the pod's network: not the user, not root
// as the engine runs the workshop's root script, not root in a user
// namespace of its own.
func liveCustomCannotTouchTheNetwork(ctx context.Context, t *testing.T, a *Adapter, env envport.EnvID) {
	t.Helper()
	name := string(env)
	h := a.host.(*k8sHost)
	if res, err := a.Exec(ctx, env, envport.Command{Script: "ip route del default", NoLog: true}); err != nil || res.ExitCode == 0 {
		t.Errorf("the user deleted the default route: %+v %v", res, err)
	}
	root := a.defFor(name).EnterArgs(name, true, false)
	for _, script := range []string{"ip route del default", "ip link add apo-d0 type dummy", "unshare -U -r ip link add apo-d1 type dummy"} {
		argv := append(append([]string(nil), root...), "sh", "-c", script)
		out, stderr, code, err := h.runInner(ctx, name, argv[0], argv[1:], nil, nil)
		if err != nil || code == 0 {
			t.Errorf("root ran %q: exit %d %v %s%s", script, code, err, out, stderr)
		}
	}
	if out, _, code, _ := h.runInner(ctx, name, "ip", []string{"-4", "route", "show", "default"}, nil, nil); code != 0 || !strings.Contains(string(out), "default") {
		t.Errorf("the default route is gone: %s", out)
	}
	t.Log("custom: neither the user nor the root script can change the pod's network")
}

// liveCustomSleepWake: a custom workspace stops and wakes on its claim. The
// checkout, the home and the run's state are kept; what the root script
// installed outside them is not, and the root script runs again; the user
// script does not.
func liveCustomSleepWake(ctx context.Context, t *testing.T, a *Adapter, c *kube.Client, env envport.EnvID, spec envport.EnvSpec) {
	t.Helper()
	if res, err := a.Exec(ctx, env, envport.Command{Script: `echo kept > .apo-live-sleep; echo home > "$HOME/.apo-live-home"; cat "$HOME/created"`}); err != nil || !strings.Contains(res.Output, "created") {
		t.Fatalf("before sleep: %+v %v", res, err)
	}
	// Outside the claim, as an install would be: gone with the container.
	h := a.host.(*k8sHost)
	if _, _, code, err := h.runInner(ctx, string(env), "touch", []string{"/usr/local/apo-not-kept"}, nil, nil); err != nil || code != 0 {
		t.Fatalf("write outside the claim: exit %d %v", code, err)
	}
	if err := a.Sleep(ctx, env); err != nil {
		t.Fatalf("sleep: %v", err)
	}
	var pod kube.Pod
	if found, _ := c.Get(ctx, "pod", string(env), &pod); found {
		t.Fatal("the pod survived Sleep")
	}
	start := time.Now()
	if _, err := a.Provision(ctx, spec); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Logf("woke in %s", time.Since(start).Truncate(time.Second))
	if st, err := a.Status(ctx, env); err != nil || st != envport.EnvRunning {
		t.Fatalf("awake: status = %s %v", st, err)
	}
	res, err := a.Exec(ctx, env, envport.Command{Script: `cat .apo-live-sleep "$HOME/.apo-live-home" /etc/apo-smoke; wc -l < /apothecary/root-runs; test -e /tmp/pc-ran && echo user-script-again; test -e /usr/local/apo-not-kept && echo leftover; true`})
	if err != nil {
		t.Fatal(err)
	}
	out := res.Output
	if !strings.Contains(out, "kept") || !strings.Contains(out, "home") || !strings.Contains(out, "live-42") || strings.Contains(out, "leftover") {
		t.Errorf("after waking: %q", out)
	}
	if !strings.Contains(out, "\n2\n") {
		t.Errorf("the root script ran %q times across a sleep, want 2", out)
	}
	if strings.Contains(out, "user-script-again") {
		t.Errorf("the user script ran again on a wake: %q", out)
	}
}

// A sandbox no node has room for, on a real scheduler (the header says what
// it needs; no image is pulled, no pod runs). One bigger than the largest
// node fails before any pod is made, naming that node; one that fits the
// largest node only while it is empty — another pod already holds some of
// its CPU — comes back as no room within seconds, not after the 5-minute
// wait, its Pending pod deleted.
func TestLiveSandboxNoRoom(t *testing.T) {
	c, ns := liveKube(t)
	prefix := os.Getenv("APOTHECARY_LIVE_IMAGE_PREFIX")
	if prefix == "" {
		livetest.Skip(t, "APOTHECARY_LIVE_IMAGE_PREFIX unset: where this tree's images were pushed")
	}
	img := func(name string) string { return prefix + "/" + name + ":local" }
	runtime := envport.RuntimePrivileged
	if v := os.Getenv("APOTHECARY_LIVE_RUNTIME"); v != "" {
		var err error
		if runtime, err = envport.ParseRuntime(v); err != nil {
			t.Fatal(err)
		}
	}
	ns += "-room"
	c = &kube.Client{Kubeconfig: c.Kubeconfig, Namespace: ns}
	admin := &kube.Client{Kubeconfig: c.Kubeconfig}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = exec.Command("kubectl", "--kubeconfig", c.Kubeconfig, "delete", "namespace", ns, "--wait=true").Run()
	kubectl(t, admin, "", "create", "namespace", ns)
	kubectl(t, admin, "", "label", "namespace", ns, "pod-security.kubernetes.io/enforce=privileged")
	defer exec.Command("kubectl", "--kubeconfig", c.Kubeconfig, "delete", "namespace", ns, "--wait=false").Run()

	a := New(Config{RunsDir: t.TempDir(), Kube: &KubeConfig{
		Kube: c, SandboxImage: img("sandbox"), ShimImage: img("shim"), ToolsImage: img("tools"), GatewayImage: img("egress-gw"),
		PullPolicy: livePullPolicy(), EngineURL: "http://127.0.0.1:8080", EngineNamespace: ns,
		Storage: "emptydir", Runtime: runtime,
	}})
	defer a.Close()
	a.noSandboxGuard = true // no pod of it ever runs: /tmp is never masked
	h := a.host.(*k8sHost)

	// The largest schedulable node, as the fit check reads it.
	var nodes kube.NodeList
	if err := admin.List(ctx, "nodes", "", &nodes); err != nil {
		t.Fatal(err)
	}
	var largest kube.Node
	for _, n := range nodes.Items {
		if !n.Spec.Unschedulable && parseMilliCPU(n.Status.Allocatable["cpu"]) > parseMilliCPU(largest.Status.Allocatable["cpu"]) {
			largest = n
		}
	}
	nodeCPU := parseMilliCPU(largest.Status.Allocatable["cpu"])
	if nodeCPU == 0 {
		t.Fatalf("no schedulable node with CPU: %+v", nodes.Items)
	}
	// What the scheduler charges beyond the sandbox's own size: the
	// sidecars and the runtime class's overhead.
	probe, err := h.podManifest(ctx, "apo-room-probe", envport.EnvSpec{Size: envport.SandboxSize{MilliCPU: 1000, MemoryMiB: 512}}, egressgw.Attachment{})
	if err != nil {
		t.Fatal(err)
	}
	extra, _ := podRequests(probe)
	extra -= 1000
	if class := probe.Spec.RuntimeClassName; class != "" {
		var rc kube.RuntimeClass
		if found, err := admin.Get(ctx, "runtimeclass", class, &rc); err == nil && found && rc.Overhead != nil {
			extra += parseMilliCPU(rc.Overhead.PodFixed["cpu"])
		}
	}

	provision := func(name string, milliCPU int) (time.Duration, error) {
		start := time.Now()
		_, err := a.Provision(ctx, envport.EnvSpec{Name: name, RunID: "01ROOM" + name, Project: "ROOM",
			RepoURL: "git://git.invalid/repo", DefaultBranch: "main",
			Size: envport.SandboxSize{MilliCPU: milliCPU, MemoryMiB: 512}, CPUReservation: envport.CPUReservationStrict})
		return time.Since(start), err
	}

	// (a) More CPU than the largest node has at all: refused before a pod.
	took, err := provision("apo-room-huge", nodeCPU+1000)
	var full *envport.ErrNoCapacity
	if !errors.As(err, &full) || !full.Never || !strings.Contains(full.Message, "the largest holds "+quantities(nodeCPU, parseMemoryBytes(largest.Status.Allocatable["memory"]))) {
		t.Fatalf("too big: %v", err)
	}
	if took > time.Minute {
		t.Errorf("too big took %s", took)
	}
	if got := kubectl(t, c, "", "get", "pod", "apo-room-huge", "--ignore-not-found", "-o", "name"); got != "" {
		t.Errorf("a pod that never fits was made: %s", got)
	}
	t.Logf("too big: %v", err)

	// (b) Exactly the largest node's allocatable, with another pod already
	// holding some of its CPU there: the scheduler says Insufficient cpu.
	filler := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata: {name: apo-room-filler}
spec:
  nodeName: %s
  containers:
    - {name: sleep, image: busybox:1.37, command: [sleep, "3600"], resources: {requests: {cpu: 100m, memory: 16Mi}}}
`, largest.Metadata.Name)
	kubectl(t, c, filler, "apply", "-f", "-")
	took, err = provision("apo-room-full", nodeCPU-extra)
	if !errors.As(err, &full) || full.Never || !strings.Contains(full.Message, "Insufficient cpu") {
		t.Fatalf("full: %v", err)
	}
	if took > 90*time.Second {
		t.Errorf("no room took %s: the wait ran towards its timeout", took)
	}
	t.Logf("full, after %s: %v", took.Round(time.Second), err)
	deadline := time.Now().Add(time.Minute)
	for kubectl(t, c, "", "get", "pod", "apo-room-full", "--ignore-not-found", "-o", "name") != "" && time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
	}
	if left := kubectl(t, c, "", "get", "pod", "apo-room-full", "--ignore-not-found", "-o", "name"); left != "" {
		t.Errorf("the waiting pod was left: %s", left)
	}
}
