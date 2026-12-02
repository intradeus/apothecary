// Package policyfile is the on-disk wire schema shared (by value, via JSON on a
// bind mount) between the engine-side egressgw.Manager and the in-container
// gateway daemon (workspace/gateway). This package is the CANONICAL definition;
// the gateway keeps a self-contained copy (it must build standalone, pure
// stdlib, like the shim) — the two are kept in lockstep by identical json tags
// and TestWireCompat in this package. Do not add non-stdlib deps here.
package policyfile

import (
	"encoding/json"
	"os"
	"time"
)

// Mode selects the firewall posture.
type Mode string

const (
	// ModeAllow is deny-all + allowlist (the secure default; == the pre-gateway
	// behaviour). Only hosts matching Domains egress.
	ModeAllow Mode = "allow"
	// ModeDeny is allow-all + denylist. Everything egresses except hosts
	// matching Domains (and IPs matching DeniedCIDRs for non-HTTP/TLS).
	ModeDeny Mode = "deny"
)

// File is the per-PROJECT policy at <RunsDir>/gw/<project>/egress-policy.json.
// The gateway watches it (mtime) and hot-swaps its in-memory policy on change.
type File struct {
	Mode Mode `json:"mode"`
	// Domains is the allow-list (ModeAllow) or deny-list (ModeDeny): exact hosts
	// or "*.suffix" wildcards, matched against TLS SNI / HTTP Host.
	Domains []string `json:"domains"`
	// BlockedDomains is a force-DENY override that wins in BOTH modes — it lets a
	// user block a host that a base default would otherwise allow (the live
	// "block this domain" toggle). Exact or "*.suffix".
	BlockedDomains []string `json:"blocked_domains,omitempty"`
	// DeniedCIDRs (ModeDeny) blocks non-HTTP/TLS egress to these IP ranges.
	DeniedCIDRs []string `json:"denied_cidrs,omitempty"`
	// AllowedCIDRs/AllowedPorts (ModeAllow) are the escape hatch for legitimate
	// raw external egress (e.g. an external managed database) that would
	// otherwise be dropped by the non-80/443 backstop.
	AllowedCIDRs []string `json:"allowed_cidrs,omitempty"`
	AllowedPorts []int    `json:"allowed_ports,omitempty"`
	// AllowedEndpoints (ModeAllow) are exact "ipv4:port" pairs let through —
	// a model endpoint on a LAN address, opened as that one port of that one
	// host rather than as a CIDR or a port everywhere.
	AllowedEndpoints []string `json:"allowed_endpoints,omitempty"`
}

// Normalize returns the effective mode, defaulting empty to ModeAllow.
func (f File) NormMode() Mode {
	if f.Mode == ModeDeny {
		return ModeDeny
	}
	return ModeAllow
}

// Denial is one blocked host, attributed to the run whose sandbox originated it.
type Denial struct {
	Run   string    `json:"run"`
	Host  string    `json:"host"`
	Count int       `json:"count"`
	Last  time.Time `json:"last"`
}

// DenialsFile is <RunsDir>/gw/<project>/egress-denials.json — the gateway writes
// it, the engine reads it (filtered per run) for GET /runs/{id}/egress-denials.
type DenialsFile struct {
	Denials []Denial `json:"denials"`
}

// Routes is <RunsDir>/gw/<project>/routes.json — the Manager maintains it as the
// gateway connects/disconnects run networks, so the gateway can attribute a
// denial (by source subnet) to the right run.
type Routes struct {
	RunSubnets map[string]string `json:"run_subnets"` // run id -> source CIDR the run's traffic arrives from
	// Peers are the runs that reach the gateway over a WireGuard link (the
	// Kubernetes host): the gateway keeps exactly these peers on wg0, each
	// allowed its one tunnel address — which is also its RunSubnets entry, so
	// attribution is the same lookup and cannot be forged by a sandbox.
	Peers map[string]Peer `json:"peers,omitempty"`
	// Open are the runs whose egress is open, each until when: a run being
	// provisioned (its image build, its devcontainer's lifecycle hooks) may
	// reach anything but the project's blocked domains — and in deny mode its
	// denylist. The engine closes the window when provisioning ends; the
	// deadline is what closes it when nothing does (an engine killed
	// mid-build).
	Open map[string]time.Time `json:"open,omitempty"`
	// Write are the runs that may write the project's caches, each until
	// when: a clean run (its first provision, a fresh checkout whose tree is
	// the default branch's) while it provisions, before any agent runs in it.
	// Every other run only reads them. The engine closes the window when
	// provisioning ends; the deadline closes it when nothing does.
	Write map[string]time.Time `json:"write,omitempty"`
}

// Peer is one run's WireGuard identity on the gateway's wg0.
type Peer struct {
	PublicKey string `json:"public_key"` // base64 X25519, as `wg` prints it
	IP        string `json:"ip"`         // the run's tunnel address (no prefix)
}

// RunRoute is the body of the control API's PUT /runs/{run}: attach a run.
type RunRoute struct {
	Subnet string `json:"subnet"`
	Peer   *Peer  `json:"peer,omitempty"`
}

// RunOpen is the body of the control API's PUT /runs/{run}/open (open the
// run's egress until then, Routes.Open) and PUT /runs/{run}/write (let it
// write the project's caches until then, Routes.Write).
type RunOpen struct {
	Until time.Time `json:"until"`
}

// BuildCacheInfo is the control API's GET /buildcache answer.
type BuildCacheInfo struct {
	Bytes int64 `json:"bytes"`
}

// CacheHead is one folder cache's current version on the gateway: one per
// (name, architecture). Version is its archive's SHA-256; Bytes its size,
// Unpacked and Files the folder's; Commit and Run what saved it, Key what
// the workspace was set up from besides the commit (the provisioner's
// cacheSetupKey); UsedAt the last read (a cache unread for 14 days is
// deleted); Hits the reads it served.
type CacheHead struct {
	Name     string    `json:"name"`
	Arch     string    `json:"arch"`
	Version  string    `json:"version"`
	Bytes    int64     `json:"bytes"`
	Unpacked int64     `json:"unpacked"`
	Files    int64     `json:"files"`
	Commit   string    `json:"commit,omitempty"`
	Key      string    `json:"key,omitempty"`
	Run      string    `json:"run,omitempty"`
	SavedAt  time.Time `json:"saved_at"`
	UsedAt   time.Time `json:"used_at,omitzero"`
	Hits     int64     `json:"hits,omitempty"`
}

// CacheList is the control API's GET /caches answer: every cache's head,
// the bytes the store holds, and by cache name the reads that found no
// version (misses).
type CacheList struct {
	Caches []CacheHead      `json:"caches"`
	Bytes  int64            `json:"bytes"`
	Misses map[string]int64 `json:"misses,omitempty"`
}

// AuditRecord is one aggregated egress fact for the audit trail: a (run, host,
// port, verdict) tuple the gateway saw, with counts, byte totals and the first/
// last time it occurred. The engine ingests these into Postgres so the audit
// survives the (ephemeral, per-project) gateway.
type AuditRecord struct {
	Run      string    `json:"run"`
	Host     string    `json:"host"` // SNI / HTTP Host / DNS-resolved name / dst IP
	DstIP    string    `json:"dst_ip"`
	Port     int       `json:"port"`
	Proto    string    `json:"proto"`   // tls | http | other
	Verdict  string    `json:"verdict"` // allow | deny
	Count    int64     `json:"count"`
	BytesOut int64     `json:"bytes_out"`
	BytesIn  int64     `json:"bytes_in"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	// Provisioning: some of these connections got through only because the
	// run's egress was open while it provisioned — the policy alone would
	// have refused them. The engine allows those hosts on the project.
	Provisioning bool `json:"provisioning,omitempty"`
}

// AuditFile is <RunsDir>/gw/<project>/egress-audit.json — the gateway writes it
// (aggregated), the engine ingests it.
type AuditFile struct {
	Records []AuditRecord `json:"records"`
}

// WriteAtomic marshals v and replaces path atomically (tmp + rename), so a
// concurrent reader (the gateway's mtime watcher) never sees a partial file.
func WriteAtomic(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Read unmarshals path into v. A missing file is reported via os.IsNotExist.
func Read(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
