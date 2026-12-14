package workspace

import (
	"context"
	"fmt"
	"strconv"

	"apothecary/internal/adapters/kube"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
)

// podFits refuses a pod no node could ever hold, before it is made: what
// the scheduler charges it (podRequests, plus its runtime class's overhead)
// above every schedulable node's allocatable, among the nodes the class
// runs on. Such a pod would wait for room that never comes; it is an
// *envport.ErrNoCapacity with Never. It errs towards letting a pod through
// (taints and affinity are not read): one that cannot be placed after all
// waits for capacity like any other. Nodes or the class it cannot read (no
// permission, outside a cluster) skip the check, said in the log.
func (h *k8sHost) podFits(ctx context.Context, pod kube.Pod, plog func(string, ...any)) error {
	skip := func(what string, err error) error {
		plog("→ not checking that a node can hold the sandbox: %s: %s\n", what, shell.Tail(err.Error(), 300))
		return nil
	}
	var nodes kube.NodeList
	if err := h.cfg.Kube.List(ctx, "nodes", "", &nodes); err != nil {
		return skip("the nodes", err)
	}
	cpu, mem := podRequests(pod)
	var selector map[string]string
	if class := pod.Spec.RuntimeClassName; class != "" {
		var rc kube.RuntimeClass
		found, err := h.cfg.Kube.Get(ctx, "runtimeclass", class, &rc)
		if err != nil {
			return skip("runtime class "+class, err)
		}
		if found && rc.Overhead != nil {
			cpu += parseMilliCPU(rc.Overhead.PodFixed["cpu"])
			mem += parseMemoryBytes(rc.Overhead.PodFixed["memory"])
		}
		if found && rc.Scheduling != nil {
			selector = rc.Scheduling.NodeSelector
		}
	}
	if cpu == 0 && mem == 0 {
		return nil
	}
	// best is the node that comes closest: the most of the scarcer of the
	// two, relative to what the pod asks.
	var best struct {
		cpu  int
		mem  int64
		fill float64
		any  bool
	}
	for _, n := range nodes.Items {
		if n.Spec.Unschedulable || !labelsMatch(n.Metadata.Labels, selector) {
			continue
		}
		ncpu, nmem := parseMilliCPU(n.Status.Allocatable["cpu"]), parseMemoryBytes(n.Status.Allocatable["memory"])
		if cpu <= ncpu && mem <= nmem {
			return nil
		}
		fill := 1e18
		if cpu > 0 {
			fill = float64(ncpu) / float64(cpu)
		}
		if mem > 0 {
			fill = min(fill, float64(nmem)/float64(mem))
		}
		if !best.any || fill > best.fill {
			best.cpu, best.mem, best.fill, best.any = ncpu, nmem, fill, true
		}
	}
	if !best.any {
		// No node it could go to at all (none listed, all cordoned, none
		// with the class's labels): the scheduler says so in its own
		// words while the run waits.
		return nil
	}
	return &envport.ErrNoCapacity{Never: true, Message: fmt.Sprintf(
		"no node can hold %s (the sandbox's size, its sidecars and its runtime's overhead); the largest holds %s",
		quantities(cpu, mem), quantities(best.cpu, best.mem))}
}

// podRequests is what the scheduler charges a pod for its containers, CPU
// in thousandths of a core and memory in bytes, before its runtime class's
// overhead: the containers' requests and the native sidecars' (init
// containers restarted Always), or, if more, what any init container needs
// beside the sidecars started before it. A limit without a request is
// requested at the limit, as Kubernetes defaults it.
func podRequests(pod kube.Pod) (int, int64) {
	var cpu, sideCPU, initCPU int
	var mem, sideMem, initMem int64
	for _, c := range pod.Spec.InitContainers {
		ccpu, cmem := containerRequests(c)
		if c.RestartPolicy == "Always" {
			sideCPU, sideMem = sideCPU+ccpu, sideMem+cmem
			initCPU, initMem = max(initCPU, sideCPU), max(initMem, sideMem)
			continue
		}
		initCPU, initMem = max(initCPU, sideCPU+ccpu), max(initMem, sideMem+cmem)
	}
	for _, c := range pod.Spec.Containers {
		ccpu, cmem := containerRequests(c)
		cpu, mem = cpu+ccpu, mem+cmem
	}
	return max(cpu+sideCPU, initCPU), max(mem+sideMem, initMem)
}

func containerRequests(c kube.Container) (int, int64) {
	if c.Resources == nil {
		return 0, 0
	}
	get := func(name string) string {
		if q, ok := c.Resources.Requests[name]; ok {
			return q
		}
		return c.Resources.Limits[name]
	}
	return parseMilliCPU(get("cpu")), parseMemoryBytes(get("memory"))
}

// labelsMatch: every key of selector set to its value in labels.
func labelsMatch(labels, selector map[string]string) bool {
	for k, v := range selector {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// quantities reads well in a message: "8 CPU / 14 GiB", "0.35 CPU / 15.5 GiB".
func quantities(milliCPU int, bytes int64) string {
	gib := float64(bytes) / (1 << 30)
	return strconv.FormatFloat(float64(milliCPU)/1000, 'f', -1, 64) + " CPU / " +
		strconv.FormatFloat(float64(int64(gib*10+0.5))/10, 'f', -1, 64) + " GiB"
}
