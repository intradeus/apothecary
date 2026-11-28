package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"

	"apothecary/internal/adapters/kube"
)

// The egress firewall and the isolation between runs rest on the cluster's
// network enforcing NetworkPolicy: a sandbox's policy is what keeps it from
// sending anything but WireGuard to its gateway, and anyone but the engine
// from dialing its relay. The tunnel inside the pod is only the way there; a
// root process that tears it down is held by the policy, from outside the
// pod. A cluster whose network ignores policies (some plugins do, and say
// nothing) leaves all of that to the pod itself, so the integration's Test
// checks it: two throwaway pods dial the engine, one under the egress rule a
// sandbox gets, one under a policy that allows no egress at all. The first
// must get through (else no sandbox reaches the engine either), the second
// must not.

// k8sLabelPolicyProbe marks the policy probe's pods and policies, its value
// the probe's id, so each policy selects its own pod alone. No run label:
// nothing mistakes one for a sandbox.
const k8sLabelPolicyProbe = "apothecary.io/policy-probe"

// policyProbe* are the probe scripts' exit codes, read off the terminated
// container: a pod that fails for another reason (an image it cannot pull,
// a script that cannot start) must not read as an answer.
const (
	policyProbeReached = 10 // the engine answered
	policyProbeRefused = 11 // it never did
)

// policyProbeSettle is how long the denied pod waits before it dials: a
// network plugin may apply a policy to a new pod a moment after it starts,
// and a dial in that moment would read as an unenforced policy.
var policyProbeSettle = 5

// policyProbeScript dials addr (ip:port) with bash's /dev/tcp, tries times
// with a pause between, and exits with policyProbeReached or
// policyProbeRefused. The address is an IP: under a policy that allows no
// egress, a name would fail to resolve and read as refused for the wrong
// reason.
func policyProbeScript(ip string, port, settle, tries int) string {
	return fmt.Sprintf(`sleep %d
i=0
while [ "$i" -lt %d ]; do
  if timeout 3 bash -c 'exec 3<>/dev/tcp/%s/%d' 2>/dev/null; then exit %d; fi
  i=$((i + 1))
  sleep 1
done
exit %d`, settle, tries, ip, port, policyProbeReached, policyProbeRefused)
}

// policyProbePod is the probe's pod: the sandbox image (it has bash and
// timeout, and every node pulls it for sandboxes anyway) running script once,
// unprivileged, on the cluster's default runtime.
func (h *k8sHost) policyProbePod(name, id, role, script string) kube.Pod {
	return kube.Pod{TypeMeta: kube.PodType(),
		Metadata: kube.ObjectMeta{Name: name, Labels: map[string]string{k8sLabelPolicyProbe: id + "-" + role}},
		Spec: kube.PodSpec{
			RestartPolicy:                 "Never",
			TerminationGracePeriodSeconds: kube.Ptr(int64(0)),
			AutomountServiceAccountToken:  kube.Ptr(false),
			EnableServiceLinks:            kube.Ptr(false),
			Containers: []kube.Container{{Name: "probe", Image: h.cfg.SandboxImage, ImagePullPolicy: h.cfg.PullPolicy,
				Command: []string{"bash", "-c", script}}},
		}}
}

// policyProbePolicy selects the probe's pod (id, role) and allows it egress
// only to the given rules: none is a pod that may send nothing.
func policyProbePolicy(name, id, role string, egress []kube.NetworkPolicyRule) kube.NetworkPolicy {
	sel := map[string]string{k8sLabelPolicyProbe: id + "-" + role}
	return kube.NetworkPolicy{TypeMeta: kube.NetworkPolicyType(),
		Metadata: kube.ObjectMeta{Name: name, Labels: sel},
		Spec: kube.NetworkPolicySpec{
			PodSelector: kube.LabelSelector{MatchLabels: sel},
			PolicyTypes: []string{"Egress"},
			Egress:      egress,
		}}
}

// probePolicies runs the two probes, allowed first (it also pulls the
// image), and deletes what each made whatever happens.
func (h *k8sHost) probePolicies(ctx context.Context) error {
	ip, err := h.engineIP(ctx)
	if err != nil {
		return err
	}
	_, port, err := h.engineAddr()
	if err != nil {
		return err
	}
	// The egress rule a sandbox gets to the engine, whatever the firewall.
	toEngine := []kube.NetworkPolicyRule{{To: []kube.NetworkPolicyPeer{h.enginePeer()},
		Ports: []kube.NetworkPolicyPort{{Protocol: "TCP", Port: port}}}}
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	addr := ip + ":" + strconv.Itoa(port)

	// Allowed: tries for about a minute (the image may still be pulling when
	// the pod is scheduled; it is not, once the script runs, but a new pod's
	// network may take a moment).
	st, err := h.runPolicyProbe(ctx, id, "allow", toEngine, policyProbeScript(ip, port, 0, 30))
	if err != nil {
		return err
	}
	if code := probeExit(st); code != policyProbeReached {
		return fmt.Errorf("network policy check: a pod under a sandbox's egress rule cannot reach the engine at %s (exit %d): sandboxes could not reach it either. Check that the engine's Service answers there, and that the network plugin lets that rule through", addr, code)
	}
	st, err = h.runPolicyProbe(ctx, id, "deny", nil, policyProbeScript(ip, port, policyProbeSettle, 3))
	if err != nil {
		return err
	}
	switch probeExit(st) {
	case policyProbeRefused:
		return nil
	case policyProbeReached:
		return fmt.Errorf("network policy check: a pod under a policy that allows it no egress reached the engine at %s, so this cluster's network does not enforce NetworkPolicy. The egress firewall and the isolation between runs rest on it: a sandbox that reroutes around its tunnel would reach the internet, and any pod could dial a sandbox. Use a network plugin that enforces policies (k3s does by default; on EKS, turn on the VPC CNI's network policy support or install one that does)", addr)
	default:
		return fmt.Errorf("network policy check: the denied probe pod ended without an answer (exit %d)", probeExit(st))
	}
}

// runPolicyProbe makes the role's policy, then its pod, waits for the pod to
// end and hands back its status. The policy comes first, so the pod starts
// under it.
func (h *k8sHost) runPolicyProbe(ctx context.Context, id, role string, egress []kube.NetworkPolicyRule, script string) (kube.PodStatus, error) {
	k := h.cfg.Kube
	name := "apo-np-probe-" + role + "-" + id
	where := "network policy check (" + role + ")"
	defer func() {
		_ = k.Delete(context.WithoutCancel(ctx), "pod", name, false)
		_ = k.Delete(context.WithoutCancel(ctx), "networkpolicy", name, false)
	}()
	if err := k.Apply(ctx, policyProbePolicy(name, id, role, egress)); err != nil {
		return kube.PodStatus{}, fmt.Errorf("%s: the cluster refused its policy: %w", where, err)
	}
	if err := k.Create(ctx, h.policyProbePod(name, id, role, script)); err != nil {
		return kube.PodStatus{}, fmt.Errorf("%s: the cluster refused its pod: %w", where, err)
	}
	st, err := h.awaitProbe(ctx, name, where)
	if err != nil {
		return st, err
	}
	if probeExit(st) < 0 {
		return st, fmt.Errorf("%s: its probe pod ended without running%s", where, h.why(ctx, name))
	}
	return st, nil
}

// probeExit is the probe container's exit code, -1 when it never ran.
func probeExit(st kube.PodStatus) int {
	for _, c := range st.ContainerStatuses {
		if c.Name == "probe" && c.State.Terminated != nil {
			return c.State.Terminated.ExitCode
		}
	}
	return -1
}
