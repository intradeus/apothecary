package kube

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPodStatusStuck(t *testing.T) {
	for name, tc := range map[string]struct {
		status   string
		want     string
		restarts int
	}{
		"coming up": {`{"phase":"Pending","initContainerStatuses":[{"name":"seed","state":{"terminated":{"exitCode":0,"reason":"Completed"}}},
			{"name":"tunnel","state":{"waiting":{"reason":"PodInitializing"}}}],"containerStatuses":[{"name":"agent","state":{"waiting":{"reason":"ContainerCreating"}}}]}`, "", 0},
		"running": {`{"phase":"Running","containerStatuses":[{"name":"agent","ready":true,"restartCount":4,"state":{"running":{}},
			"lastState":{"terminated":{"exitCode":1,"reason":"Error"}}}]}`, "", 0},
		// The runtime's words are in the last state alone.
		"refused at create": {`{"phase":"Pending","initContainerStatuses":[{"name":"tunnel","restartCount":196,
			"state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off 5m0s restarting failed container=tunnel"}},
			"lastState":{"terminated":{"exitCode":128,"reason":"StartError","message":"failed to create containerd task:\n failed to set MOUNT_ATTR_IDMAP on /dev/net/tun"}}}]}`,
			"tunnel: CrashLoopBackOff; its last start: StartError (exit 128): failed to create containerd task: failed to set MOUNT_ATTR_IDMAP on /dev/net/tun", 196},
		"between starts": {`{"phase":"Pending","initContainerStatuses":[{"name":"tunnel","restartCount":1,
			"state":{"terminated":{"exitCode":128,"reason":"StartError","message":"no such device"}}}]}`, "tunnel: StartError (exit 128): no such device", 1},
		"its log's tail": {`{"phase":"Pending","initContainerStatuses":[{"name":"tunnel","restartCount":2,
			"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"exitCode":1,"reason":"Error","message":"tunnel: no TUN device"}}}]}`,
			"tunnel: CrashLoopBackOff; its last start: Error (exit 1): tunnel: no TUN device", 2},
		"no image, two containers": {`{"phase":"Pending","containerStatuses":[{"name":"agent","state":{"waiting":{"reason":"ImagePullBackOff","message":"pull access denied"}}},
			{"name":"git","state":{"waiting":{"reason":"ErrImagePull"}}}]}`, "agent: ImagePullBackOff: pull access denied; git: ErrImagePull", 0},
		"a crash loop with no last state": {`{"containerStatuses":[{"name":"agent","state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off"}}}]}`,
			"agent: CrashLoopBackOff: back-off", 0},
		"killed, no reason": {`{"initContainerStatuses":[{"name":"tunnel","restartCount":2,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
			"lastState":{"terminated":{"exitCode":137}}}]}`, "tunnel: CrashLoopBackOff; its last start: exited (exit 137)", 2},
		"no reason": {`{"containerStatuses":[{"name":"agent","state":{"waiting":{"reason":"CreateContainerError"}}}]}`, "agent: CreateContainerError", 0},
	} {
		t.Run(name, func(t *testing.T) {
			var s PodStatus
			if err := json.Unmarshal([]byte(tc.status), &s); err != nil {
				t.Fatal(err)
			}
			if got := s.Stuck(); got != tc.want {
				t.Errorf("Stuck = %q, want %q", got, tc.want)
			}
			if got := s.StuckRestarts(); got != tc.restarts {
				t.Errorf("StuckRestarts = %d, want %d", got, tc.restarts)
			}
		})
	}
}

// A log's tail runs to 2 KiB: Stuck quotes its end, cut on a character.
func TestStuckQuotesTheEnd(t *testing.T) {
	// An odd count of bytes before the end: the cut lands inside an é.
	msg := strings.Repeat("é", stuckMessageMax) + " the end."
	s := PodStatus{ContainerStatuses: []ContainerStatus{{Name: "tunnel", State: ContainerState{
		Terminated: &ContainerStateTerminated{ExitCode: 128, Reason: "StartError", Message: msg}}}}}
	got := s.Stuck()
	if !strings.HasSuffix(got, "é the end.") || !strings.Contains(got, ": …") || len(got) > stuckMessageMax+64 || !strings.HasPrefix(got, "tunnel: StartError (exit 128)") {
		t.Errorf("Stuck = %q (%d bytes)", got, len(got))
	}
	for _, r := range strings.TrimPrefix(got, "tunnel: StartError (exit 128): …") {
		if r == '�' {
			t.Fatal("cut inside a character")
		}
	}
}

// The scheduler's verdict: only PodScheduled False for Unschedulable is "no
// node for it", with the scheduler's words.
func TestPodStatusUnschedulable(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		msg    string
		ok     bool
	}{
		"no room": {`{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable",
			"message":"0/3 nodes are available: 3 Insufficient cpu"}]}`, "0/3 nodes are available: 3 Insufficient cpu", true},
		"scheduled, pulling": {`{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"True"},{"type":"Ready","status":"False"}],
			"containerStatuses":[{"name":"sandbox","state":{"waiting":{"reason":"ImagePullBackOff"}}}]}`, "", false},
		"not yet tried":         {`{"phase":"Pending"}`, "", false},
		"another false reason":  {`{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"SchedulingGated"}]}`, "", false},
		"unschedulable, silent": {`{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable"}]}`, "", true},
	} {
		var s PodStatus
		if err := json.Unmarshal([]byte(tc.status), &s); err != nil {
			t.Fatal(err)
		}
		if msg, ok := s.Unschedulable(); msg != tc.msg || ok != tc.ok {
			t.Errorf("%s: Unschedulable() = %q, %v; want %q, %v", name, msg, ok, tc.msg, tc.ok)
		}
	}
}
