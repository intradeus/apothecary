package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"apothecary/internal/adapters/kube"
)

// kubeScript answers kubectl by its words (flags dropped) and records what
// it was asked and sent.
type kubeScript struct {
	mu      sync.Mutex
	calls   []string
	stdins  [][]byte
	answers map[string]string
	// fails answers by prefix with a kubectl failure (exit 1, this stderr).
	fails map[string]string
	// made are the pods created, by name, until deleted: `get pod <name>`
	// answers podAs(name) for one (after answers; nil: Ready at once).
	made  map[string]bool
	podAs func(name string) string
	// created counts the pods ever created, by name prefix's first word.
	created []string
}

const readyPod = `{"spec":{"containers":[{"name":"agent","image":"apo/assistant:v1"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}`

func (k *kubeScript) Run(_ context.Context, _ string, args []string, stdin []byte, _ io.Writer, _ ...string) ([]byte, []byte, int, error) {
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--namespace" || a == "-o" || a == "-l" || a == "-f" {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	key := strings.Join(words, " ")
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, key)
	k.stdins = append(k.stdins, stdin)
	for prefix, errb := range k.fails {
		if strings.HasPrefix(key, prefix) {
			return nil, []byte(errb), 1, nil
		}
	}
	for prefix, out := range k.answers {
		if strings.HasPrefix(key, prefix) {
			return []byte(out), nil, 0, nil
		}
	}
	var obj struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	switch w := strings.Fields(key); {
	case key == "create" && json.Unmarshal(stdin, &obj) == nil && obj.Kind == "Pod":
		if k.made == nil {
			k.made = map[string]bool{}
		}
		k.made[obj.Metadata.Name] = true
		k.created = append(k.created, obj.Metadata.Name)
	case len(w) == 3 && w[0] == "delete" && w[1] == "pod":
		delete(k.made, w[2])
	case len(w) == 3 && w[0] == "get" && w[1] == "pod" && k.made[w[2]]:
		if k.podAs != nil {
			return []byte(k.podAs(w[2])), nil, 0, nil
		}
		return []byte(readyPod), nil, 0, nil
	}
	return nil, nil, 0, nil
}

func (k *kubeScript) sent(kind string) []map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []map[string]any
	for _, b := range k.stdins {
		var m map[string]any
		if json.Unmarshal(b, &m) == nil && m["kind"] == kind {
			out = append(out, m)
		}
	}
	return out
}

func (k *kubeScript) did(prefix string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func newHost(t *testing.T, answers map[string]string) (*K8sHost, *kubeScript) {
	k := &kubeScript{answers: answers}
	cfg := testCfg
	cfg.Kube = &kube.Client{Bin: filepath.Join(t.TempDir(), "absent"), Namespace: "apo", R: k}
	h := NewK8sHost(cfg)
	h.pollEvery, h.readyTimeout, h.stuckFor, h.probeTimeout = time.Millisecond, 5*time.Second, 50*time.Millisecond, 5*time.Second
	return h, k
}

func TestK8sEnsureMakesEverything(t *testing.T) {
	h, k := newHost(t, nil)
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err != nil {
		t.Fatal(err)
	}
	if s := k.sent("Secret"); len(s) != 1 || s[0]["metadata"].(map[string]any)["name"] != "apo-assistant-usr1-relay" {
		t.Errorf("secrets = %v", s)
	}
	if len(k.sent("NetworkPolicy")) != 1 || len(k.sent("PersistentVolumeClaim")) != 1 || len(k.sent("Pod")) != 1 {
		t.Errorf("calls = %v", k.calls)
	}
	if !k.did("get pod apo-assistant-usr1") {
		t.Errorf("never waited for the pod: %v", k.calls)
	}
}

func TestK8sEnsureReusesOrReplaces(t *testing.T) {
	running := `{"metadata":{"name":"apo-assistant-usr1"},"spec":{"containers":[{"name":"agent","image":"apo/assistant:v1"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}`
	answers := map[string]string{
		"get secret apo-assistant-usr1-relay": `{"data":{"relay-token":"` + b64("tok") + `"}}`,
		"get pvc apo-assistant-usr1":          `{"metadata":{"name":"apo-assistant-usr1"}}`,
		"get pod apo-assistant-usr1":          running,
	}
	h, k := newHost(t, answers)
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err != nil {
		t.Fatal(err)
	}
	if len(k.sent("Pod")) != 0 || len(k.sent("PersistentVolumeClaim")) != 0 || len(k.sent("Secret")) != 0 {
		t.Errorf("a running pod was remade: %v", k.calls)
	}
	if err := h.Ensure(context.Background(), "usr1", testTunnel, true); err != nil {
		t.Fatal(err)
	}
	if !k.did("delete pod apo-assistant-usr1") || len(k.sent("Pod")) != 1 {
		t.Errorf("replace did not delete and recreate: %v", k.calls)
	}
	info, err := h.Inspect(context.Background(), "usr1")
	if err != nil || info != (podInfo{Found: true, Running: true, Image: "apo/assistant:v1"}) {
		t.Errorf("inspect = %+v %v", info, err)
	}
}

func TestK8sEnsureSaysWhyThePodIsNotReady(t *testing.T) {
	h, k := newHost(t, map[string]string{"get events": `{"items":[{"reason":"FailedCreatePodSandBox",
		"message":"failed to start noop process for unshare: fork/exec /proc/self/exe: operation not permitted",
		"lastTimestamp":"2026-11-20T10:00:00Z"}]}`})
	h.readyTimeout = 30 * time.Millisecond
	k.podAs = func(string) string { return `{"status":{"phase":"Pending"}}` }
	err := h.Ensure(context.Background(), "usr1", testTunnel, false)
	if err == nil || !strings.Contains(err.Error(), "did not come up within") ||
		!strings.Contains(err.Error(), "the pod's last warning: FailedCreatePodSandBox: failed to start noop process for unshare") {
		t.Errorf("ensure = %v", err)
	}
	// No warning to give: the wait's own error, as it was.
	k.answers["get events"] = `{"items":[]}`
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err == nil || strings.Contains(err.Error(), "warning") {
		t.Errorf("ensure without events = %v", err)
	}
	// Nor when the events cannot be read.
	k.fails = map[string]string{"get events": "forbidden"}
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err == nil || strings.Contains(err.Error(), "warning") {
		t.Errorf("ensure with unreadable events = %v", err)
	}
}

func b64(s string) string {
	b, _ := json.Marshal([]byte(s))
	return strings.Trim(string(b), `"`)
}

func TestK8sListsAndVolumes(t *testing.T) {
	used := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	h, k := newHost(t, map[string]string{
		"get pods": `{"items":[{"metadata":{"annotations":{"apothecary.io/person":"usr1"}},"status":{"phase":"Running"}},
			{"metadata":{"annotations":{"apothecary.io/person":"usr2"}},"status":{"phase":"Pending"}},
			{"metadata":{},"status":{"phase":"Running"}}]}`,
		"get pvc apo-assistant-usr1": `{"metadata":{"name":"apo-assistant-usr1"}}`,
		"get pvc": `{"items":[{"metadata":{"annotations":{"apothecary.io/person":"usr1","apothecary.io/last-used":"` + used.Format(time.RFC3339) + `"}}},
			{"metadata":{}}]}`,
	})
	ctx := context.Background()
	if run, err := h.Running(ctx); err != nil || len(run) != 1 || run[0] != "usr1" {
		t.Errorf("running = %v, %v", run, err)
	}
	if vols, err := h.Volumes(ctx); err != nil || len(vols) != 1 || !vols["usr1"].Equal(used) {
		t.Errorf("volumes = %v, %v", vols, err)
	}
	if err := h.Touch(ctx, "usr1", used.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p := k.sent("PersistentVolumeClaim"); len(p) != 1 || !strings.Contains(fmt.Sprint(p[0]["metadata"]), "2026-11-01T01:00:00Z") {
		t.Errorf("touch = %v", p)
	}
	if err := h.Touch(ctx, "nobody", used); err != nil {
		t.Errorf("touch of an absent volume = %v", err)
	}
	h.tokens["usr1"] = "cached"
	if err := h.DeleteVolume(ctx, "usr1"); err != nil || !k.did("delete pvc apo-assistant-usr1") || !k.did("delete secret apo-assistant-usr1-relay") {
		t.Errorf("delete volume = %v, %v", err, k.calls)
	}
	// The cached token went with the Secret: the next Ensure makes both.
	if _, ok := h.tokens["usr1"]; ok {
		t.Error("the relay token outlived its Secret")
	}
	if _, err := h.Token(ctx, "usr1"); err == nil {
		t.Error("a token with no Secret")
	}
	if err := h.Stop(ctx, "usr1"); err != nil || !k.did("delete pod apo-assistant-usr1") {
		t.Errorf("stop = %v", err)
	}
	if info, err := h.Inspect(ctx, "nobody"); info.Found || err != nil {
		t.Errorf("inspect of nobody = %+v %v", info, err)
	}
}

// fakeKubectl is a kubectl binary: `exec` echoes its stdin and argv and
// exits with EXEC_CODE; `port-forward` reports port and sleeps.
func fakeKubectl(t *testing.T, port string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "kubectl")
	script := `#!/bin/sh
for a in "$@"; do
  case "$a" in
    exec) cat; echo "argv: $*"; echo "to stderr" >&2; exit 7 ;;
    port-forward) echo "Forwarding from 127.0.0.1:` + port + ` -> 7071"; exec sleep 60 ;;
  esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestK8sExec(t *testing.T) {
	h, _ := newHost(t, nil)
	h.Kube.Bin = fakeKubectl(t, "1")
	out, errb, code, err := h.Exec(context.Background(), "usr1", gitContainer, []string{shimBin, "fetch"}, []byte("the request\n"))
	if err != nil || code != 7 || !strings.HasPrefix(string(out), "the request\n") || !strings.Contains(string(out), "apo-assistant-usr1 -c git -- "+shimBin+" fetch") || string(errb) != "to stderr\n" {
		t.Errorf("exec = %q %q %d %v", out, errb, code, err)
	}
}

// The relay's handshake, through a port-forward.
func TestK8sDialThroughTheRelay(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hello string
	var hmu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				line, _ := br.ReadString('\n')
				hmu.Lock()
				hello = line
				hmu.Unlock()
				if strings.Contains(line, "sidecar.sock") {
					io.WriteString(c, "OK\nhello from the agent host")
				} else {
					io.WriteString(c, "NO\n")
				}
			}(c)
		}
	}()
	port := ln.Addr().String()[strings.LastIndex(ln.Addr().String(), ":")+1:]
	h, _ := newHost(t, map[string]string{"get secret apo-assistant-usr1-relay": `{"data":{"relay-token":"` + b64("tok") + `"}}`})
	h.Kube.Bin = fakeKubectl(t, port)
	h.Forward = true
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := h.Dial(ctx, "usr1", agentSock)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(c)
	c.Close()
	hmu.Lock()
	if hello != "APO1 tok sidecar.sock\n" || string(data) != "hello from the agent host" {
		t.Errorf("hello %q, data %q", hello, data)
	}
	hmu.Unlock()
	if _, err := h.Dial(ctx, "usr1", "other.sock"); err == nil {
		t.Error("a socket the relay refused was dialed")
	}
	h.Stop(ctx, "usr1")
	// No token: no dial.
	h2, _ := newHost(t, nil)
	if _, err := h2.Dial(ctx, "usr1", agentSock); err == nil {
		t.Error("dialed with no relay token")
	}
	// No forward and no pod address.
	h3, _ := newHost(t, map[string]string{"get secret": `{"data":{"relay-token":"` + b64("tok") + `"}}`})
	if _, err := h3.Dial(ctx, "usr1", agentSock); err == nil {
		t.Error("dialed a pod with no address")
	}
}

// The ticket's pod (2026-11-29): the tunnel's TUN hostPath refused by runc
// in a user-namespaced pod, a crash loop the runtime explains only in the
// container's last state.
const idmapStuckPod = `{"spec":{"containers":[{"name":"agent","image":"apo/assistant:v1"}]},"status":{"phase":"Pending",
	"initContainerStatuses":[
		{"name":"shim-seed","ready":false,"state":{"terminated":{"exitCode":0,"reason":"Completed"}}},
		{"name":"tools-seed","ready":false,"state":{"terminated":{"exitCode":0,"reason":"Completed"}}},
		{"name":"tunnel","ready":false,"restartCount":3,
			"state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off 40s restarting failed container=tunnel"}},
			"lastState":{"terminated":{"exitCode":128,"reason":"StartError","message":"failed to create containerd task: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: failed to fulfil mount request: failed to set MOUNT_ATTR_IDMAP on /dev/net/tun: invalid argument (maybe the filesystem used doesn't support idmap mounts on this kernel?)"}}}]}}`

// A container the runtime will not start fails the wait at once, with the
// runtime's words and what to do, not after five quiet minutes.
func TestK8sEnsureSaysWhyThePodIsStuck(t *testing.T) {
	h, k := newHost(t, nil)
	h.stuckFor = time.Hour // the restarts alone end the wait
	k.podAs = func(string) string { return idmapStuckPod }
	start := time.Now()
	err := h.Ensure(context.Background(), "usr1", testTunnel, false)
	var se *stuckError
	if !errors.As(err, &se) || time.Since(start) > 2*time.Second {
		t.Fatalf("ensure = %v after %s", err, time.Since(start))
	}
	for _, want := range []string{"pod apo-assistant-usr1 cannot start: tunnel: CrashLoopBackOff; its last start: StartError (exit 128)",
		"MOUNT_ATTR_IDMAP on /dev/net/tun", "the wireguard kernel module", "assistant.tunResource", "docs/kubernetes.md"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ensure = %v, want %q", err, want)
		}
	}
	if info, err := h.Inspect(context.Background(), "usr1"); err != nil || !info.Found || info.Running ||
		!strings.HasPrefix(info.Stuck, "tunnel: CrashLoopBackOff") || !strings.Contains(info.Stuck, "assistant.tunResource") {
		t.Errorf("inspect = %+v, %v", info, err)
	}
	// The next start makes the stuck pod again rather than wait on it (the
	// one made again comes up; podAs runs under k.mu).
	k.podAs = func(string) string {
		if len(k.created) > 1 {
			return readyPod
		}
		return idmapStuckPod
	}
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err != nil {
		t.Fatal(err)
	}
	if !k.did("delete pod apo-assistant-usr1") || len(k.created) != 2 {
		t.Errorf("a stuck pod was waited on: %v", k.calls)
	}
}

// A stuck container that does not restart (an image that cannot be had)
// ends the wait after stuckFor; one that recovers within it does not.
func TestK8sEnsureGivesAStuckPodAWhile(t *testing.T) {
	h, k := newHost(t, nil)
	pull := `{"status":{"phase":"Pending","containerStatuses":[{"name":"agent","state":{"waiting":{"reason":"ImagePullBackOff","message":"pull access denied"}}}]}}`
	k.podAs = func(string) string { return pull }
	err := h.Ensure(context.Background(), "usr1", testTunnel, false)
	if err == nil || !strings.Contains(err.Error(), "agent: ImagePullBackOff: pull access denied") {
		t.Errorf("ensure = %v", err)
	}
	var mu sync.Mutex
	polls := 0
	k.podAs = func(string) string {
		mu.Lock()
		defer mu.Unlock()
		if polls++; polls < 5 {
			return pull
		}
		return readyPod
	}
	if err := h.Ensure(context.Background(), "usr2", testTunnel, false); err != nil {
		t.Errorf("a pod that came up was given up on: %v", err)
	}
}

// probePod answers the WireGuard probe's pod as given, every other pod
// Ready.
func probePod(probe string) func(string) string {
	return func(name string) string {
		if strings.HasPrefix(name, "apo-assistant-wg-probe-") {
			return probe
		}
		return readyPod
	}
}

func tunMounted(t *testing.T, k *kubeScript) bool {
	t.Helper()
	pods := k.sent("Pod")
	last := pods[len(pods)-1]
	// The volumes alone: the tunnel's script names the device too.
	return strings.Contains(fmt.Sprint(last["spec"].(map[string]any)["volumes"]), "/dev/net/tun")
}

// Auto mode: one probe, its answer kept, decides whether the pod gets a TUN
// device; the probe pod goes whatever happens.
func TestK8sTunnelModeAuto(t *testing.T) {
	h, k := newHost(t, nil)
	h.Tunnel = TunnelAuto
	var logs bytes.Buffer
	h.Log = slog.New(slog.NewTextHandler(&logs, nil))
	k.podAs = probePod(`{"status":{"phase":"Succeeded","containerStatuses":[{"name":"probe","state":{"terminated":{"exitCode":0}}}]}}`)
	ctx := context.Background()
	if err := h.Ensure(ctx, "usr1", testTunnel, false); err != nil {
		t.Fatal(err)
	}
	if tunMounted(t, k) {
		t.Error("kernel WireGuard, and the pod still mounts the TUN device")
	}
	if err := h.Ensure(ctx, "usr1", testTunnel, true); err != nil {
		t.Fatal(err)
	}
	probes := 0
	for _, n := range k.created {
		if strings.HasPrefix(n, "apo-assistant-wg-probe-") {
			probes++
			if !k.did("delete pod " + n) {
				t.Errorf("probe pod %s left behind", n)
			}
		}
	}
	if probes != 1 || !strings.Contains(logs.String(), "kernel's WireGuard (probed)") {
		t.Errorf("%d probes; log %s", probes, logs.String())
	}

	// No module: the probe's own exit code, and the pod gets the device.
	h2, k2 := newHost(t, nil)
	h2.Tunnel = TunnelAuto
	h2.Log = slog.New(slog.NewTextHandler(&logs, nil))
	k2.podAs = probePod(`{"status":{"phase":"Failed","containerStatuses":[{"name":"probe","state":{"terminated":{"exitCode":3,"message":"Error: Unknown device type."}}}]}}`)
	if err := h2.Ensure(ctx, "usr1", testTunnel, false); err != nil {
		t.Fatal(err)
	}
	if !tunMounted(t, k2) || !strings.Contains(logs.String(), "Unknown device type") {
		t.Errorf("no kernel WireGuard, and no TUN device; log %s", logs.String())
	}
	// A tunnel that fails sends the next start back to the probe.
	k2.podAs = func(name string) string {
		if strings.HasPrefix(name, "apo-assistant-wg-probe-") {
			return `{"status":{"phase":"Succeeded"}}`
		}
		return strings.Replace(idmapStuckPod, "MOUNT_ATTR_IDMAP on /dev/net/tun", "something", 1)
	}
	if err := h2.Ensure(ctx, "usr1", testTunnel, true); err == nil {
		t.Fatal("a stuck pod started")
	}
	h2.probeMu.Lock()
	forgot := h2.kernelWG == nil
	h2.probeMu.Unlock()
	if !forgot {
		t.Error("a failed tunnel kept the probe's answer")
	}
}

// A probe that cannot run at all fails the start, says why, and is asked
// again next time; kernel and userspace modes never probe.
func TestK8sTunnelProbeFails(t *testing.T) {
	h, k := newHost(t, nil)
	h.Tunnel = TunnelAuto
	k.podAs = probePod(`{"status":{"phase":"Failed","containerStatuses":[{"name":"probe","state":{"terminated":{"exitCode":127,"reason":"Error","message":"sh: ip: not found"}}}]}}`)
	err := h.Ensure(context.Background(), "usr1", testTunnel, false)
	if err == nil || !strings.Contains(err.Error(), "WireGuard probe: its pod failed: exit 127 Error sh: ip: not found") {
		t.Errorf("ensure = %v", err)
	}
	if h.kernelWG != nil || len(k.sent("Pod")) != 1 {
		t.Errorf("a failed probe was kept, or the pod made anyway: %v", k.created)
	}
	k.podAs = probePod(`{"status":{"phase":"Pending","containerStatuses":[{"name":"probe","state":{"waiting":{"reason":"ErrImagePull","message":"not found"}}}]}}`)
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err == nil || !strings.Contains(err.Error(), "probe: pod apo-assistant-wg-probe-") ||
		!strings.Contains(err.Error(), "probe: ErrImagePull: not found") {
		t.Errorf("ensure = %v", err)
	}
	k.answers = map[string]string{"get pvc apo-assistant-usr1": `{"metadata":{}}`}
	k.fails = map[string]string{"create": "forbidden: violates PodSecurity"}
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err == nil || !strings.Contains(err.Error(), "the cluster refused its pod") {
		t.Errorf("ensure = %v", err)
	}
	k.fails = nil
	h.probeTimeout = 20 * time.Millisecond
	k.podAs = probePod(`{"status":{"phase":"Pending"}}`)
	k.answers = map[string]string{"get events": `{"items":[{"reason":"FailedScheduling","message":"0/1 nodes are available"}]}`}
	if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err == nil || !strings.Contains(err.Error(), "did not come up") ||
		!strings.Contains(err.Error(), "last warning: FailedScheduling") {
		t.Errorf("ensure = %v", err)
	}
	for mode, want := range map[TunnelMode]bool{TunnelKernel: false, TunnelUserspace: true} {
		h, k := newHost(t, nil)
		h.Tunnel = mode
		if err := h.Ensure(context.Background(), "usr1", testTunnel, false); err != nil {
			t.Fatal(err)
		}
		if len(k.created) != 1 || tunMounted(t, k) != want {
			t.Errorf("%s: pods %v, TUN device %v", mode, k.created, !want)
		}
	}
}

// The wait's other ends: a pod that ends, one that vanishes, one that cannot
// be read, a probe that ends with no container status.
func TestK8sWaitEnds(t *testing.T) {
	h, k := newHost(t, nil)
	ctx := context.Background()
	k.podAs = func(string) string { return `{"status":{"phase":"Failed"}}` }
	k.made = map[string]bool{"p": true}
	if err := h.waitReady(ctx, "p"); err == nil || !strings.Contains(err.Error(), "pod p ended (Failed)") {
		t.Errorf("ended = %v", err)
	}
	if err := h.waitReady(ctx, "gone"); err == nil || !strings.Contains(err.Error(), "pod gone is gone") {
		t.Errorf("gone = %v", err)
	}
	k.fails = map[string]string{"get pod p": "forbidden"}
	if err := h.waitReady(ctx, "p"); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("unreadable = %v", err)
	}
	if got := probeEnd(kube.PodStatus{}); got != "no container status" {
		t.Errorf("probeEnd = %q", got)
	}
	if (&K8sHost{}).every() != defaultPollEvery {
		t.Error("no default poll")
	}
}
