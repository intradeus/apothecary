package main

import (
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
)

// renderNFT builds the full ruleset for the current EXT iface and policy. It is
// re-applied (idempotently) on every policy reload and EXT change. Domain
// allow/deny is enforced in Go (SNI/Host); nft only handles: transparent
// REDIRECT of :80/:443 from every non-EXT (run-net) iface to the filter, an
// L3/L4 backstop for non-HTTP/TLS egress (drop in allow mode, accept-with-denies
// in deny mode), MSS clamping for forwarded traffic, MASQUERADE, and an IPv6
// blanket drop. Interfaces are matched "not EXT" because run-nets appear as
// eth1/eth2/… inside the container (not by docker network name).
//
// open are the sources (subnets, tunnel addresses) of the runs whose egress
// is open while they provision: in allow mode their raw egress is accepted
// too — past the protected destinations, never before them.
func renderNFT(ext string, port int, f File, protect []*net.IPNet, controlPort int, open []string) string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s); b.WriteByte('\n') }

	w("add table ip apo")
	w("flush table ip apo")
	w("add chain ip apo prerouting { type nat hook prerouting priority dstnat ; policy accept ; }")
	w(fmt.Sprintf("add rule ip apo prerouting iifname != %q tcp dport { 80, 443 } redirect to :%d", ext, port))

	// The control API answers the engine only, which reaches it via the
	// uplink (or, through kubectl port-forward, the pod's loopback): a run
	// link — another sandbox's or the run's own — never gets to even try a
	// token.
	if controlPort > 0 {
		w("add chain ip apo input { type filter hook input priority filter ; policy accept ; }")
		w(fmt.Sprintf("add rule ip apo input iifname != { %q, \"lo\" } tcp dport %d drop", ext, controlPort))
	}

	w("add chain ip apo forward { type filter hook forward priority filter ; policy drop ; }")
	w("add rule ip apo forward ct state established,related accept")
	w("add rule ip apo forward tcp flags syn tcp option maxseg size set rt mtu")
	// Protected destinations come before either mode's accepts: no policy can
	// open them (the cluster's own networks, cloud metadata).
	if len(protect) > 0 {
		var cidrs []string
		for _, n := range protect {
			cidrs = append(cidrs, n.String())
		}
		w(fmt.Sprintf("add rule ip apo forward iifname != %q ip daddr { %s } drop", ext, strings.Join(cidrs, ", ")))
	}
	if f.normMode() == ModeDeny {
		// allow-all raw egress except explicitly denied IP ranges: the drop
		// comes first, an accept is final.
		if cidrs := setStr(f.DeniedCIDRs); cidrs != "" {
			w(fmt.Sprintf("add rule ip apo forward iifname != %q ip daddr { %s } drop", ext, cidrs))
		}
		w("add rule ip apo forward iifname != " + q(ext) + " accept")
	} else {
		if srcs := setStr(open); srcs != "" {
			w(fmt.Sprintf("add rule ip apo forward iifname != %q ip saddr { %s } accept", ext, srcs))
		}
		// deny-all raw egress except the escape hatch (allowed CIDRs / ports).
		if cidrs := setStr(f.AllowedCIDRs); cidrs != "" {
			w(fmt.Sprintf("add rule ip apo forward iifname != %q ip daddr { %s } accept", ext, cidrs))
		}
		if ports := portSet(f.AllowedPorts); ports != "" {
			w(fmt.Sprintf("add rule ip apo forward iifname != %q tcp dport { %s } accept", ext, ports))
		}
		// Exact address:port pairs (a model endpoint on a LAN address).
		if eps := endpointSet(f.AllowedEndpoints); eps != "" {
			w(fmt.Sprintf("add rule ip apo forward iifname != %q ip daddr . tcp dport { %s } accept", ext, eps))
		}
	}

	w("add chain ip apo postrouting { type nat hook postrouting priority srcnat ; policy accept ; }")
	w(fmt.Sprintf("add rule ip apo postrouting oifname %q masquerade", ext))

	// IPv6 is disabled (sysctl) but drop-all forward as belt-and-braces.
	w("add table ip6 apo6")
	w("flush table ip6 apo6")
	w("add chain ip6 apo6 forward { type filter hook forward priority filter ; policy drop ; }")
	return b.String()
}

var applyNFT = func(script string) error {
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft apply: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func q(s string) string { return strconv.Quote(s) }

func setStr(items []string) string {
	var out []string
	for _, s := range items {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

func portSet(ports []int) string {
	var out []string
	for _, p := range ports {
		if p > 0 {
			out = append(out, strconv.Itoa(p))
		}
	}
	return strings.Join(out, ", ")
}

// endpointSet renders "ipv4:port" pairs as an nft concatenation set's
// elements ("10.0.0.5 . 11434"). Anything else is skipped: the rule text is
// built from these, so only a parsed address and port reach it.
func endpointSet(eps []string) string {
	var out []string
	for _, e := range eps {
		host, port, err := net.SplitHostPort(strings.TrimSpace(e))
		if err != nil {
			continue
		}
		ip := net.ParseIP(host).To4()
		n, err := strconv.Atoi(port)
		if ip == nil || err != nil || n < 1 || n > 65535 {
			continue
		}
		out = append(out, ip.String()+" . "+strconv.Itoa(n))
	}
	return strings.Join(out, ", ")
}
