package workspace

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/ports/envport"
)

// probeEnded answers a read of the policy probe's role pod as ended with code.
func probeEnded(role string, code int) kubeRule {
	return kubeRule{match: " pod apo-np-probe-" + role + "-", get: true,
		out: fmt.Sprintf(`{"status":{"phase":"Failed","containerStatuses":[{"name":"probe","state":{"terminated":{"exitCode":%d}}}]}}`, code)}
}

// policyEnforced is a cluster whose network enforces policies: the allowed
// probe reaches the engine, the denied one does not.
var policyEnforced = []kubeRule{probeEnded("allow", policyProbeReached), probeEnded("deny", policyProbeRefused)}

func policyHost(t *testing.T, firewall bool, rules ...kubeRule) (*k8sHost, *kubeFake) {
	t.Helper()
	k := &kubeFake{secrets: map[string]string{}}
	_, h := k8sWith(t, k, firewall, rules...)
	h.probeEvery = time.Millisecond
	return h, k
}

// The probe's two pods and policies, in order, each deleted after; the
// denied pod's policy allows no egress at all, the allowed one's exactly a
// sandbox's rule to the engine.
func TestPolicyProbeEnforced(t *testing.T) {
	for _, firewall := range []bool{false, true} {
		h, k := policyHost(t, firewall, policyEnforced...)
		if err := h.probePolicies(context.Background()); err != nil {
			t.Fatalf("firewall %v: %v", firewall, err)
		}
		if len(k.applied) != 2 || len(k.created) != 2 {
			t.Fatalf("applied %d, created %d", len(k.applied), len(k.created))
		}
		allow, deny := k.applied[0]["spec"].(map[string]any), k.applied[1]["spec"].(map[string]any)
		if deny["egress"] != nil || !slices.Equal(anyStrings(deny["policyTypes"]), []string{"Egress"}) {
			t.Errorf("deny policy = %v", deny)
		}
		rule := allow["egress"].([]any)[0].(map[string]any)
		to := rule["to"].([]any)[0].(map[string]any)
		port := rule["ports"].([]any)[0].(map[string]any)
		if to["podSelector"].(map[string]any)["matchLabels"].(map[string]any)["app.kubernetes.io/name"] != "apothecaryd" || port["port"] != float64(8080) {
			t.Errorf("allow rule = %v", rule)
		}
		// Each policy selects its own pod.
		for i, role := range []string{"allow", "deny"} {
			sel := k.applied[i]["spec"].(map[string]any)["podSelector"].(map[string]any)["matchLabels"].(map[string]any)[k8sLabelPolicyProbe].(string)
			labels := k.created[i]["metadata"].(map[string]any)["labels"].(map[string]any)
			if labels[k8sLabelPolicyProbe] != sel || !strings.HasSuffix(sel, "-"+role) || labels[k8sLabelRun] != nil {
				t.Errorf("%s: selector %q, labels %v", role, sel, labels)
			}
			spec := k.created[i]["spec"].(map[string]any)
			c := spec["containers"].([]any)[0].(map[string]any)
			script := c["command"].([]any)[2].(string)
			if c["image"] != "sbx:1" || spec["automountServiceAccountToken"] != false || !strings.Contains(script, "/dev/tcp/10.43.0.20/8080") {
				t.Errorf("%s pod = %v", role, spec)
			}
		}
		want := []string{"pod/apo-np-probe-allow-", "networkpolicy/apo-np-probe-allow-", "pod/apo-np-probe-deny-", "networkpolicy/apo-np-probe-deny-"}
		for i, w := range want {
			if i >= len(k.deleted) || !strings.HasPrefix(k.deleted[i], w) {
				t.Errorf("deleted = %v", k.deleted)
				break
			}
		}
	}
}

func TestPolicyProbeFailures(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		rules []kubeRule
		want  string
	}{
		{"not enforced", []kubeRule{probeEnded("allow", policyProbeReached), probeEnded("deny", policyProbeReached)},
			"does not enforce NetworkPolicy"},
		{"the engine unreachable", []kubeRule{probeEnded("allow", policyProbeRefused)},
			"cannot reach the engine at 10.43.0.20:8080"},
		{"the denied pod answers nothing", []kubeRule{probeEnded("allow", policyProbeReached), probeEnded("deny", 1)},
			"ended without an answer (exit 1)"},
		{"a pod that never ran", []kubeRule{{match: " pod apo-np-probe-allow-", get: true, out: `{"status":{"phase":"Failed"}}`}},
			"its probe pod ended without running"},
		{"a policy refused", []kubeRule{{match: "apply", stderr: "forbidden", code: 1}},
			"the cluster refused its policy"},
		{"a pod refused", []kubeRule{{match: "create", stderr: "forbidden", code: 1}},
			"the cluster refused its pod"},
		{"a pod that vanished", nil, "vanished"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, k := policyHost(t, true, c.rules...)
			err := h.probePolicies(ctx)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v", err)
			}
			// Whatever happened, nothing is left behind.
			for _, d := range k.deleted {
				if !strings.Contains(d, "apo-np-probe-") {
					t.Errorf("deleted %s", d)
				}
			}
			if len(k.deleted)%2 != 0 {
				t.Errorf("deleted = %v", k.deleted)
			}
		})
	}
	t.Run("no engine address", func(t *testing.T) {
		h, _ := policyHost(t, false)
		h.cfg.EngineURL = "not a url"
		if err := h.probePolicies(ctx); err == nil {
			t.Error("probed without an engine")
		}
	})
}

// An engine outside the cluster is named by its address in the rule.
func TestPolicyProbeOutsideEngine(t *testing.T) {
	h, k := policyHost(t, false, policyEnforced...)
	h.cfg.EngineCIDR = "192.0.2.7/32"
	if err := h.probePolicies(context.Background()); err != nil {
		t.Fatal(err)
	}
	to := k.applied[0]["spec"].(map[string]any)["egress"].([]any)[0].(map[string]any)["to"].([]any)[0].(map[string]any)
	if to["ipBlock"].(map[string]any)["cidr"] != "192.0.2.7/32" {
		t.Errorf("to = %v", to)
	}
}

// The script settles, then tries, and says which it was by its exit code.
func TestPolicyProbeScript(t *testing.T) {
	s := policyProbeScript("10.0.0.1", 8080, 5, 3)
	for _, w := range []string{"sleep 5", `-lt 3`, "/dev/tcp/10.0.0.1/8080", "exit 10", "exit 11"} {
		if !strings.Contains(s, w) {
			t.Errorf("script lacks %q:\n%s", w, s)
		}
	}
}

// The Test runs the check last, after the runtimes.
func TestTestChecksPolicies(t *testing.T) {
	version := kubeRule{match: "version", out: `{"serverVersion":{"gitVersion":"v1.31.0"}}`}
	yes := kubeRule{match: "auth can-i", out: "yes\n"}
	a, h := k8sWith(t, &kubeFake{}, false, version, yes, probeEnded("allow", policyProbeReached), probeEnded("deny", policyProbeReached), probeRan)
	h.probeEvery = time.Millisecond
	h.cfg.Runtime = envport.RuntimePrivileged
	if err := a.Test(context.Background()); err == nil || !strings.Contains(err.Error(), "does not enforce NetworkPolicy") {
		t.Errorf("err = %v", err)
	}
}

func anyStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}
