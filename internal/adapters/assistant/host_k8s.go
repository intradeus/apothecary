package assistant

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"apothecary/internal/adapters/kube"
)

// Host is where persons' pods run: the manager keeps the policy (when to
// start, recreate, stop, reap), the host does it. The interface is the seam
// the manager's tests fake.
type Host interface {
	// Ensure brings the person's pod up on image with tn as its tunnel:
	// created when absent, recreated when replace. It returns once the pod
	// is ready.
	Ensure(ctx context.Context, person string, tn tunnel, replace bool) error
	// Inspect reports the pod: its image, whether it runs, why it is stuck.
	Inspect(ctx context.Context, person string) (podInfo, error)
	// Stop removes the pod; its volume stays.
	Stop(ctx context.Context, person string) error
	// Running lists the persons whose pod runs.
	Running(ctx context.Context) ([]string, error)
	// Volumes lists the persons with a volume, and when each was last used.
	Volumes(ctx context.Context) (map[string]time.Time, error)
	// Touch records the volume used now.
	Touch(ctx context.Context, person string, now time.Time) error
	// DeleteVolume removes the person's volume (the pod must be gone).
	DeleteVolume(ctx context.Context, person string) error
	// Exec runs argv in one of the pod's containers, stdin fed in.
	Exec(ctx context.Context, person, container string, argv []string, stdin []byte) (stdout, stderr []byte, code int, err error)
	// Dial reaches a socket in the pod's socket folder through its relay.
	Dial(ctx context.Context, person, sock string) (net.Conn, error)
	// Token is the pod's relay token, which its agent host also takes.
	Token(ctx context.Context, person string) (string, error)
}

// podInfo is a person's pod as Inspect reads it.
type podInfo struct {
	Found, Running bool
	// Image is the agent container's.
	Image string
	// Stuck is why the pod will not come up by waiting, "" when it may
	// (kube.PodStatus.Stuck), with what to do about it when that is known.
	Stuck string
}

// Waits' defaults (K8sHost's fields set them in tests).
const (
	// defaultReadyTimeout bounds a wait for a pod to come Ready.
	defaultReadyTimeout = 5 * time.Minute
	// defaultStuckFor is how long a pod stays stuck before a wait gives up
	// on it; stuckRestarts restarts of a stuck container end it sooner (a
	// start the runtime refuses repeats in seconds, then backs off).
	defaultStuckFor = 30 * time.Second
	stuckRestarts   = 2
	// defaultProbeTimeout bounds the WireGuard probe (its image may be
	// pulled first).
	defaultProbeTimeout = 2 * time.Minute
	defaultPollEvery    = 2 * time.Second
)

// K8sHost runs pods with kubectl, as the rest of the Kubernetes adapters do.
type K8sHost struct {
	Config
	// Log says which tunnel mode the probe chose (nil: slog's default).
	Log    *slog.Logger
	mu     sync.Mutex
	tokens map[string]string
	fwds   map[string]*kube.Forward

	// probeMu holds the WireGuard probe's answer (TunnelAuto) until a
	// tunnel fails: nil, not probed.
	probeMu  sync.Mutex
	kernelWG *bool

	readyTimeout, stuckFor, probeTimeout, pollEvery time.Duration
}

// NewK8sHost makes a host from its configuration.
func NewK8sHost(cfg Config) *K8sHost {
	return &K8sHost{Config: cfg, tokens: map[string]string{}, fwds: map[string]*kube.Forward{}}
}

func (h *K8sHost) Ensure(ctx context.Context, person string, tn tunnel, replace bool) error {
	name := podName(person)
	tok, err := h.token(ctx, person, true)
	if err != nil {
		return err
	}
	_ = tok
	if err := h.Kube.Apply(ctx, h.networkPolicy(person)); err != nil {
		return err
	}
	if found, err := h.Kube.Get(ctx, "pvc", volumeName(person), &kube.PersistentVolumeClaim{}); err != nil {
		return err
	} else if !found {
		if err := h.Kube.Create(ctx, h.volumeManifest(person, time.Now())); err != nil {
			return err
		}
	}
	var pod kube.Pod
	found, err := h.Kube.Get(ctx, "pod", name, &pod)
	if err != nil {
		return err
	}
	if found {
		ended := pod.Status.Phase == "Failed" || pod.Status.Phase == "Succeeded"
		// A stuck pod is made again: waiting on it would only time out, and
		// one made by an older engine (another tunnel shape) may start now.
		stuck := pod.Status.Stuck() != ""
		if !ended && !replace && !stuck {
			return h.waitReady(ctx, name)
		}
		if err := h.Kube.Delete(ctx, "pod", name, true); err != nil {
			return err
		}
		h.forget(person)
	}
	userspace, err := h.userspace(ctx)
	if err != nil {
		return err
	}
	if err := h.Kube.Create(ctx, h.podManifest(person, tn, userspace)); err != nil {
		return err
	}
	err = h.waitReady(ctx, name)
	var se *stuckError
	if errors.As(err, &se) && strings.Contains(se.why, tunnelContainer+":") {
		// The tunnel failed: the probe's answer may not hold for this node.
		h.forgetProbe()
	}
	return err
}

// stuckError is a pod that will not come up by waiting.
type stuckError struct{ pod, why string }

func (e *stuckError) Error() string {
	return fmt.Sprintf("pod %s cannot start: %s", e.pod, withHint(e.why))
}

// withHint adds what to do to a stuck pod's reason, when the reason is one
// the assistant knows: a node that will not mount its TUN device into a
// user-namespaced pod (devtmpfs takes no ID-mapped mount).
func withHint(why string) string {
	if strings.Contains(why, tunDevice) && strings.Contains(strings.ToLower(why), "idmap") {
		why += " — this node will not mount its TUN device into a user-namespaced pod: give it the wireguard kernel module " +
			"(the tunnel then needs no device; tunnel mode auto or kernel), or hand the device in through a device plugin " +
			"(assistant.tunResource); see docs/kubernetes.md, \"The assistant's tunnel\""
	}
	return why
}

func (h *K8sHost) every() time.Duration {
	if h.pollEvery > 0 {
		return h.pollEvery
	}
	return defaultPollEvery
}

// await reads the pod every poll until over says it is done (with its
// error), within limit. A pod stuck (kube.PodStatus.Stuck) for stuckFor, or
// through stuckRestarts restarts, ends the wait at once with why: a
// container the runtime refuses to make crash-loops quietly forever.
func (h *K8sHost) await(ctx context.Context, name string, limit time.Duration, over func(kube.Pod) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	stuckFor := h.stuckFor
	if stuckFor <= 0 {
		stuckFor = defaultStuckFor
	}
	var since time.Time
	for {
		var pod kube.Pod
		found, err := h.Kube.Get(ctx, "pod", name, &pod)
		switch {
		case err != nil && ctx.Err() == nil:
			return err
		case err == nil && !found:
			return fmt.Errorf("pod %s is gone", name)
		case err == nil:
			if done, err := over(pod); done {
				return err
			}
			why := pod.Status.Stuck()
			switch {
			case why == "":
				since = time.Time{}
			case since.IsZero():
				since = time.Now()
			}
			if why != "" && (pod.Status.StuckRestarts() >= stuckRestarts || time.Since(since) >= stuckFor) {
				return &stuckError{pod: name, why: why}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pod %s did not come up within %s: %w", name, limit, ctx.Err())
		case <-time.After(h.every()):
		}
	}
}

// waitReady waits for the pod to come Ready. One stuck says why at once
// (await); one that only never comes Ready says why with its newest warning
// (a node that cannot make the pod's user namespace leaves it at Init with
// only an event to say so).
func (h *K8sHost) waitReady(ctx context.Context, name string) error {
	limit := h.readyTimeout
	if limit <= 0 {
		limit = defaultReadyTimeout
	}
	err := h.await(ctx, name, limit, func(p kube.Pod) (bool, error) {
		switch {
		case p.Status.Ready():
			return true, nil
		case p.Status.Phase == "Failed" || p.Status.Phase == "Succeeded":
			return true, fmt.Errorf("pod %s ended (%s)", name, p.Status.Phase)
		}
		return false, nil
	})
	var se *stuckError
	if err == nil || errors.As(err, &se) {
		return err
	}
	// The wait may have used up ctx: the question gets a moment of its own.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if w, werr := h.Kube.LastWarning(wctx, name); werr == nil && w != "" {
		return fmt.Errorf("%w; the pod's last warning: %s", err, w)
	}
	return err
}

// userspace is whether a new pod's tunnel gets a TUN device: the mode's
// answer, or in TunnelAuto the WireGuard probe's, asked once and kept until
// a tunnel fails.
func (h *K8sHost) userspace(ctx context.Context) (bool, error) {
	switch h.Tunnel {
	case TunnelKernel:
		return false, nil
	case TunnelUserspace:
		return true, nil
	}
	h.probeMu.Lock()
	defer h.probeMu.Unlock()
	if h.kernelWG != nil {
		return !*h.kernelWG, nil
	}
	kernel, why, err := h.probeKernelWG(ctx)
	if err != nil {
		return false, fmt.Errorf("the assistant's WireGuard probe: %w", err)
	}
	h.kernelWG = &kernel
	log := h.Log
	if log == nil {
		log = slog.Default()
	}
	if kernel {
		log.Info("assistant: tunnels use the kernel's WireGuard (probed): no TUN device in the pod")
	} else {
		log.Warn("assistant: the kernel makes no WireGuard link in a user-namespaced pod (probed); tunnels run wireguard-go on a TUN device",
			"probe", why, "device", map[bool]string{true: h.TunResource, false: "hostPath " + tunDevice}[h.TunResource != ""])
	}
	return !kernel, nil
}

func (h *K8sHost) forgetProbe() {
	h.probeMu.Lock()
	h.kernelWG = nil
	h.probeMu.Unlock()
}

// probeKernelWG runs the WireGuard probe pod to its end: kernel true when
// the kernel made the link; false with the probe's words when it made none.
// A probe that could not run at all is an error: the tunnel, of the same
// shape, would not run either. The pod is deleted whatever happens.
func (h *K8sHost) probeKernelWG(ctx context.Context) (kernel bool, why string, err error) {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	name := "apo-assistant-wg-probe-" + hex.EncodeToString(b)
	if err := h.Kube.Create(ctx, h.wgProbePod(name)); err != nil {
		return false, "", fmt.Errorf("the cluster refused its pod: %w", err)
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = h.Kube.Delete(dctx, "pod", name, false)
	}()
	limit := h.probeTimeout
	if limit <= 0 {
		limit = defaultProbeTimeout
	}
	var end kube.PodStatus
	err = h.await(ctx, name, limit, func(p kube.Pod) (bool, error) {
		end = p.Status
		return p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed", nil
	})
	if err != nil {
		var se *stuckError
		if !errors.As(err, &se) {
			wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if w, werr := h.Kube.LastWarning(wctx, name); werr == nil && w != "" {
				err = fmt.Errorf("%w; the pod's last warning: %s", err, w)
			}
		}
		return false, "", err
	}
	if end.Phase == "Succeeded" {
		return true, "", nil
	}
	for _, c := range end.ContainerStatuses {
		if t := c.State.Terminated; t != nil && t.ExitCode == wgProbeNoKernel {
			return false, strings.TrimSpace(t.Message), nil
		}
	}
	return false, "", fmt.Errorf("its pod failed: %s", probeEnd(end))
}

// probeEnd is how the probe's container ended, for an error.
func probeEnd(s kube.PodStatus) string {
	for _, c := range s.ContainerStatuses {
		if t := c.State.Terminated; t != nil {
			return strings.TrimSpace(fmt.Sprintf("exit %d %s %s", t.ExitCode, t.Reason, t.Message))
		}
	}
	return "no container status"
}

func (h *K8sHost) Inspect(ctx context.Context, person string) (podInfo, error) {
	var pod kube.Pod
	found, err := h.Kube.Get(ctx, "pod", podName(person), &pod)
	if err != nil || !found {
		return podInfo{}, err
	}
	info := podInfo{Found: true, Running: pod.Status.Phase == "Running"}
	for _, c := range pod.Spec.Containers {
		if c.Name == agentContainer {
			info.Image = c.Image
		}
	}
	if why := pod.Status.Stuck(); why != "" {
		info.Stuck = withHint(why)
	}
	return info, nil
}

func (h *K8sHost) Stop(ctx context.Context, person string) error {
	h.forget(person)
	return h.Kube.Delete(ctx, "pod", podName(person), false)
}

func (h *K8sHost) Running(ctx context.Context) ([]string, error) {
	var list struct {
		Items []kube.Pod `json:"items"`
	}
	if err := h.Kube.List(ctx, "pods", labelAssistant, &list); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range list.Items {
		if p.Status.Phase == "Running" && p.Metadata.Annotations[annoPerson] != "" {
			out = append(out, p.Metadata.Annotations[annoPerson])
		}
	}
	return out, nil
}

func (h *K8sHost) Volumes(ctx context.Context) (map[string]time.Time, error) {
	var list struct {
		Items []kube.PersistentVolumeClaim `json:"items"`
	}
	if err := h.Kube.List(ctx, "pvc", labelAssistant, &list); err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, v := range list.Items {
		person := v.Metadata.Annotations[annoPerson]
		if person == "" {
			continue
		}
		t, _ := time.Parse(time.RFC3339, v.Metadata.Annotations[annoLastUsed])
		out[person] = t
	}
	return out, nil
}

func (h *K8sHost) Touch(ctx context.Context, person string, now time.Time) error {
	var pvc kube.PersistentVolumeClaim
	found, err := h.Kube.Get(ctx, "pvc", volumeName(person), &pvc)
	if err != nil || !found {
		return err
	}
	if pvc.Metadata.Annotations == nil {
		pvc.Metadata.Annotations = map[string]string{}
	}
	pvc.Metadata.Annotations[annoLastUsed] = now.UTC().Format(time.RFC3339)
	pvc.TypeMeta = kube.PVCType()
	return h.Kube.Apply(ctx, pvc)
}

func (h *K8sHost) DeleteVolume(ctx context.Context, person string) error {
	if err := h.Kube.Delete(ctx, "pvc", volumeName(person), false); err != nil {
		return err
	}
	// The relay Secret goes with the volume: the cached token goes too, or
	// the next Ensure would trust it and never make the Secret again.
	h.mu.Lock()
	delete(h.tokens, person)
	h.mu.Unlock()
	_ = h.Kube.Delete(ctx, "secret", secretName(person), false)
	return h.Kube.Delete(ctx, "networkpolicy", podName(person), false)
}

func (h *K8sHost) Exec(ctx context.Context, person, container string, argv []string, stdin []byte) ([]byte, []byte, int, error) {
	args := append(h.Kube.Global(), kube.PodRunner{Pod: podName(person), Container: container}.ExecArgs(stdin != nil, nil, argv)...)
	bin := h.Kube.Bin
	if bin == "" {
		bin = "kubectl"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code, err = ee.ExitCode(), nil
	}
	return out.Bytes(), errb.Bytes(), code, err
}

// Dial speaks the relay's handshake: "APO1 <token> <socket>", then "OK".
func (h *K8sHost) Dial(ctx context.Context, person, sock string) (net.Conn, error) {
	tok, err := h.token(ctx, person, false)
	if err != nil {
		return nil, err
	}
	addr, err := h.addr(ctx, person)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		h.forget(person)
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintf(c, "APO1 %s %s\n", tok, sock); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(c, 64)
	ack, err := br.ReadString('\n')
	if err != nil || ack != "OK\n" {
		c.Close()
		return nil, fmt.Errorf("assistant pod: %s is not being served", sock)
	}
	_ = c.SetDeadline(time.Time{})
	return &readerConn{Conn: c, r: br}, nil
}

type readerConn struct {
	net.Conn
	r *bufio.Reader
}

func (r *readerConn) Read(p []byte) (int, error) { return r.r.Read(p) }

// addr is the relay's address: the pod's IP, or a port-forward to it.
func (h *K8sHost) addr(ctx context.Context, person string) (string, error) {
	name := podName(person)
	if h.Forward {
		h.mu.Lock()
		f := h.fwds[person]
		h.mu.Unlock()
		if f == nil {
			var err error
			if f, err = h.Kube.Forward(ctx, "pod/"+name, relayPort); err != nil {
				return "", err
			}
			h.mu.Lock()
			if old := h.fwds[person]; old != nil {
				f.Close()
				f = old
			} else {
				h.fwds[person] = f
			}
			h.mu.Unlock()
		}
		return f.Addr(), nil
	}
	var pod kube.Pod
	found, err := h.Kube.Get(ctx, "pod", name, &pod)
	if err != nil {
		return "", err
	}
	if !found || pod.Status.PodIP == "" {
		return "", fmt.Errorf("assistant pod %s has no address", name)
	}
	return net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(relayPort)), nil
}

func (h *K8sHost) forget(person string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if f := h.fwds[person]; f != nil {
		f.Close()
		delete(h.fwds, person)
	}
}

// Token is the pod's relay token, which its agent host takes too.
func (h *K8sHost) Token(ctx context.Context, person string) (string, error) {
	return h.token(ctx, person, false)
}

// token is the pod's relay token, made once and kept in its Secret.
func (h *K8sHost) token(ctx context.Context, person string, create bool) (string, error) {
	h.mu.Lock()
	if t := h.tokens[person]; t != "" {
		h.mu.Unlock()
		return t, nil
	}
	h.mu.Unlock()
	var sec kube.Secret
	found, err := h.Kube.Get(ctx, "secret", secretName(person), &sec)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(sec.Data["relay-token"]))
	if !found || tok == "" {
		if !create {
			return "", fmt.Errorf("assistant pod for %s has no relay token", person)
		}
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		tok = hex.EncodeToString(b)
		if err := h.Kube.Apply(ctx, h.relaySecret(person, tok)); err != nil {
			return "", err
		}
	}
	h.mu.Lock()
	h.tokens[person] = tok
	h.mu.Unlock()
	return tok, nil
}

var (
	_ Host      = (*K8sHost)(nil)
	_ io.Reader = (*readerConn)(nil)
)
