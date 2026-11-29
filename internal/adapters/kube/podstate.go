package kube

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// stuckWaiting are the reasons a container waits that more waiting does not
// end: the runtime cannot make it, its image cannot be had, or it fails each
// time it starts.
var stuckWaiting = map[string]bool{
	"CrashLoopBackOff":           true,
	"CreateContainerError":       true,
	"CreateContainerConfigError": true,
	"RunContainerError":          true,
	"ErrImagePull":               true,
	"ImagePullBackOff":           true,
	"InvalidImageName":           true,
	"ErrImageNeverPull":          true,
}

// stuckMessageMax bounds each message Stuck quotes: a log's tail under
// FallbackToLogsOnError runs to 2 KiB.
const stuckMessageMax = 600

// Stuck says why the pod's containers will not come up by waiting, "" when
// none is stuck: each stuck container by name, with its reason, and for a
// crash loop how its last start ended (a StartError carries the runtime's
// own message, which the Waiting state never does). It looks at the
// containers alone: a pod not scheduled, or whose sandbox the runtime
// refuses, says so only in an event (Client.LastWarning).
func (s PodStatus) Stuck() string {
	var out []string
	for _, c := range append(append([]ContainerStatus(nil), s.InitContainerStatuses...), s.ContainerStatuses...) {
		if why := c.stuck(); why != "" {
			out = append(out, c.Name+": "+why)
		}
	}
	return strings.Join(out, "; ")
}

// StuckRestarts is the most restarts of a container Stuck names: how many
// times the stuck state has repeated.
func (s PodStatus) StuckRestarts() int {
	n := 0
	for _, c := range append(append([]ContainerStatus(nil), s.InitContainerStatuses...), s.ContainerStatuses...) {
		if c.stuck() != "" && c.RestartCount > n {
			n = c.RestartCount
		}
	}
	return n
}

func (c ContainerStatus) stuck() string {
	w, t, last := c.State.Waiting, c.State.Terminated, c.LastState.Terminated
	switch {
	case w != nil && stuckWaiting[w.Reason]:
		if w.Reason == "CrashLoopBackOff" && last != nil {
			return "CrashLoopBackOff; its last start: " + last.describe()
		}
		if m := strings.TrimSpace(w.Message); m != "" {
			return w.Reason + ": " + tail(m)
		}
		return w.Reason
	case t != nil && t.Reason == "StartError":
		// Between a start the runtime refused and the back-off's Waiting.
		return t.describe()
	}
	return ""
}

func (t ContainerStateTerminated) describe() string {
	r := t.Reason
	if r == "" {
		r = "exited"
	}
	s := fmt.Sprintf("%s (exit %d)", r, t.ExitCode)
	if m := strings.TrimSpace(t.Message); m != "" {
		s += ": " + tail(strings.Join(strings.Fields(m), " "))
	}
	return s
}

func tail(s string) string {
	if len(s) <= stuckMessageMax {
		return s
	}
	i := len(s) - stuckMessageMax
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return "…" + s[i:]
}
