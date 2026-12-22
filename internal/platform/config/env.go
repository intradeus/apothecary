package config

// Boot configuration (DESIGN2.md §1): the daemon boots from env vars only.

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/platform/secrets"
)

// Boot is the deployment-plane configuration (§1 exact set).
type Boot struct {
	Listen       string // APOTHECARY_LISTEN, default 127.0.0.1:8080
	PostgresDSN  string // APOTHECARY_POSTGRES_DSN, required
	MasterKeyRaw string // APOTHECARY_MASTER_KEY, required for serve
	RunsDir      string // APOTHECARY_RUNS_DIR, default /var/lib/apothecary/runs
	CPUIDir      string // APOTHECARY_CPUI_DIR, default "" (API only)
	// LogFormat is the stderr log encoding (APOTHECARY_LOG_FORMAT, text|json,
	// default text); LogLevel its threshold (APOTHECARY_LOG_LEVEL,
	// debug|info|warn|error, default info). Telemetry export itself is
	// configured by the standard OTEL_* variables, not here.
	LogFormat string
	LogLevel  string
	// DebugAddr serves net/http/pprof when set (APOTHECARY_DEBUG_ADDR,
	// loopback host:port only); default "" = off.
	DebugAddr string
	// GrafanaURL is the admin-facing link to the operator's Grafana
	// (APOTHECARY_GRAFANA_URL); default "" = not configured.
	GrafanaURL string
	// UploadMaxBytes caps each uploaded attachment (documents/images given to
	// a ticket, run goal or ping answer). APOTHECARY_UPLOAD_MAX_BYTES,
	// default 25 MiB. (APOTHECARY_ARTIFACT_MAX_BYTES is read as a legacy
	// alias.)
	UploadMaxBytes int64
	// UploadMimeAllow is the MIME allowlist for uploads (exact types or
	// "text/*" wildcards). APOTHECARY_UPLOAD_MIME_ALLOW (comma-separated),
	// default DefaultUploadMimeAllow. (APOTHECARY_ARTIFACT_MIME_ALLOW is a
	// legacy alias.)
	UploadMimeAllow []string
	// SnapshotMaxBytes is the tail-truncation cap for engine captures (stage
	// outputs, logs, ping files, session histories — which are fitted to it
	// instead). APOTHECARY_SNAPSHOT_MAX_BYTES; defaults to UploadMaxBytes.
	SnapshotMaxBytes int64
	// PortAutoExpose auto-exposes runtime-discovered listening ports instead
	// of only listing them for click-to-expose. APOTHECARY_PORT_AUTOEXPOSE
	// ("on" enables); default off.
	PortAutoExpose bool
	// WorkspaceDocker says whether a workspace may take its run's own docker
	// daemon — the "daemon door": the sandbox's dockerd also listens on
	// /var/run/docker.sock, so a devcontainer using the standard
	// docker-outside-of-docker feature (testcontainers, `docker compose`,
	// `docker run` from the agent) works. APOTHECARY_WORKSPACE_DOCKER:
	//   - "auto" (default, ""): open only when the sandbox is unprivileged (a
	//     runtime class with privileged off), where the sandbox is the
	//     boundary and its daemon adds nothing the run does not already hold;
	//   - "on": open under privileged sandboxes too. A workspace that uses it
	//     is then root on its node — fine for a cluster of your own, not for
	//     a shared one;
	//   - "off": never.
	// A repo asking for the door while it is closed is refused at provision
	// with both ways out named. Any other value refuses to boot.
	WorkspaceDocker string
	// Blobs is where file blobs live (snapshots, attachments, skill files):
	// the runs volume, or an S3-compatible bucket.
	Blobs Blobs

	// BrowserImage overrides the project browser's image
	// (APOTHECARY_BROWSER_IMAGE), e.g. a mirror of it; default "" = the one
	// the engine pins (browser.DefaultImage), which its session command
	// depends on.
	BrowserImage string

	// Kubernetes: the deployment-wide facts a Kubernetes provisioner and the
	// project browsers need. A provisioner integration may override most of
	// them per integration; the browser has no integration, so these are its
	// only source.
	K8s K8s

	// Assistant is the conversation beside the flow, ticket and skill pages
	// (docs/plans/assistant-plan.md): each person's assistant pod on the
	// Kubernetes namespace above.
	Assistant Assistant

	// AppsDomain turns exposed workspace ports into host-routed URLs
	// (<port>-<run>.<domain>) served by the engine itself instead of one
	// loopback listener per port — what makes them reachable when the engine
	// sits behind a Service and an Ingress. APOTHECARY_APPS_DOMAIN, default ""
	// (loopback listeners); APOTHECARY_APPS_SCHEME, default "http".
	AppsDomain string
	AppsScheme string
	// PublicURL is the UI's own origin as browsers reach it
	// (APOTHECARY_PUBLIC_URL), where an app host sends a browser to sign in.
	PublicURL string
	// SSHListen is where the SSH door listens (APOTHECARY_SSH_LISTEN, e.g.
	// 0.0.0.0:2222 or a VPN address); default "" = no door. SSHAdvertise is
	// the host:port people connect to (APOTHECARY_SSH_ADVERTISE), what the
	// run page prints and links to; derived when unset (SSHAdvertiseAddr),
	// down to the host each person opened the UI at.
	SSHListen    string
	SSHAdvertise string
	// CLITokenIdle is how long a token the terminal client's browser
	// sign-in mints stays valid without use, each use sliding it
	// (APOTHECARY_CLI_TOKEN_IDLE, a Go duration); default 168h (7 days).
	CLITokenIdle time.Duration
}

// DefaultCLITokenIdle is APOTHECARY_CLI_TOKEN_IDLE's default.
const DefaultCLITokenIdle = 7 * 24 * time.Hour

// SSHAdvertiseAddr is the address people are told to ssh to: the explicit
// one, else the listen address when it names a host, else the public URL's
// host with the listen port, else the port alone (":2222") — a door on
// every interface with nothing configured is reached at the host each
// person opened the UI at, which the API fills in per request.
func (b *Boot) SSHAdvertiseAddr() (string, error) {
	if b.SSHListen == "" {
		return "", nil
	}
	if b.SSHAdvertise != "" {
		if _, _, err := net.SplitHostPort(b.SSHAdvertise); err != nil {
			return "", fmt.Errorf("config: APOTHECARY_SSH_ADVERTISE must be host:port, got %q", b.SSHAdvertise)
		}
		return b.SSHAdvertise, nil
	}
	host, port, err := net.SplitHostPort(b.SSHListen)
	if err != nil {
		return "", fmt.Errorf("config: APOTHECARY_SSH_LISTEN must be host:port, got %q", b.SSHListen)
	}
	if host != "" && host != "0.0.0.0" && host != "::" && host != "[::]" {
		return net.JoinHostPort(host, port), nil
	}
	if b.PublicURL != "" {
		u, err := url.Parse(b.PublicURL)
		if err != nil || u.Hostname() == "" {
			return "", fmt.Errorf("config: APOTHECARY_PUBLIC_URL %q names no host to advertise the SSH door at — set APOTHECARY_SSH_ADVERTISE to the host:port people connect to", b.PublicURL)
		}
		return net.JoinHostPort(u.Hostname(), port), nil
	}
	return net.JoinHostPort("", port), nil
}

// Assistant is the assistant's part of the boot configuration.
type Assistant struct {
	// Enabled: APOTHECARY_ASSISTANT (on|off; default on with a Kubernetes
	// namespace, off without, where it cannot run).
	Enabled bool
	// Image is the assistant image (APOTHECARY_ASSISTANT_IMAGE; default the
	// engine's own release).
	Image string
	// IdleAfter stops a pod nobody used for that long
	// (APOTHECARY_ASSISTANT_IDLE, default 30m); VolumeAfter deletes a volume
	// unused for that long (APOTHECARY_ASSISTANT_VOLUME_DAYS, default 30).
	IdleAfter, VolumeAfter time.Duration
	// VolumeSize and StorageClass make each person's volume
	// (APOTHECARY_ASSISTANT_VOLUME_SIZE, default 10Gi;
	// APOTHECARY_ASSISTANT_STORAGE_CLASS, default the cluster's).
	VolumeSize, StorageClass string
	// Tunnel is how a pod's tunnel gets its WireGuard link
	// (APOTHECARY_ASSISTANT_TUNNEL: auto, the default, probes the cluster;
	// kernel; userspace). TunResource is the extended resource that hands
	// the tunnel a TUN device in userspace mode
	// (APOTHECARY_ASSISTANT_TUN_RESOURCE; "" mounts the node's
	// /dev/net/tun).
	Tunnel, TunResource string
}

// K8s is the Kubernetes part of the boot configuration.
type K8s struct {
	// Namespace is where sandboxes, gateways and browsers are created.
	// APOTHECARY_K8S_NAMESPACE; set ⇒ the project browsers run on
	// Kubernetes too.
	Namespace string
	// EngineNamespace is the engine's own namespace (the network policies
	// that let workspaces reach it select its pods there).
	// APOTHECARY_K8S_ENGINE_NAMESPACE, usually from the downward API.
	EngineNamespace string
	// EngineURL is how a workspace pod reaches the engine (its Service).
	// APOTHECARY_K8S_ENGINE_URL, e.g. http://apothecaryd.apothecary.svc.cluster.local:8080.
	EngineURL string
	// Kubeconfig is a kubeconfig path ("" = in-cluster, or kubectl's
	// default). APOTHECARY_K8S_KUBECONFIG.
	Kubeconfig string
	// ProtectCIDRs are destinations no workspace may reach through its
	// gateway: the cluster's pod and service ranges and link-local metadata.
	// APOTHECARY_K8S_PROTECT_CIDRS, default the k3s ranges + 169.254.0.0/16.
	ProtectCIDRs []string
	// Transport is how the engine dials a sandbox pod's sockets: "direct"
	// (TCP to the pod, in-cluster) or "portforward" (kubectl port-forward,
	// an engine outside the cluster). APOTHECARY_K8S_TRANSPORT; default:
	// direct when running in a pod, portforward otherwise.
	Transport string
	// Images apothecary runs on the cluster (it cannot build there).
	// APOTHECARY_SANDBOX_IMAGE, _SHIM_IMAGE, _TOOLS_IMAGE, _GATEWAY_IMAGE;
	// defaults are the engine's own release (see DefaultImage).
	SandboxImage, ShimImage, ToolsImage, GatewayImage string
	// PullPolicy for those images (APOTHECARY_K8S_IMAGE_PULL_POLICY): ""
	// = the cluster default; Always for a reused tag like :local.
	PullPolicy string
	// BrowserProxyListen is where the engine serves browser sessions' routing
	// proxy (APOTHECARY_K8S_BROWSER_PROXY_LISTEN, default :7071) and
	// BrowserProxyAddr how a browser pod reaches it
	// (APOTHECARY_K8S_BROWSER_PROXY_ADDR, default the engine URL's host:7071).
	BrowserProxyListen, BrowserProxyAddr string
	// Runtime is the sandbox runtime a Kubernetes provisioner integration
	// gets when it leaves its own empty (APOTHECARY_K8S_RUNTIME, one of
	// SandboxRuntimes; default privileged). RuntimeClass
	// (APOTHECARY_K8S_RUNTIME_CLASS) names a RuntimeClass other than the
	// runtime's own. The older APOTHECARY_K8S_PRIVILEGED (on|off) still
	// works when APOTHECARY_K8S_RUNTIME is unset: on is privileged, off (with
	// a runtime class) is sysbox.
	Runtime, RuntimeClass string
	// Runtimes are the runtimes projects may choose among
	// (APOTHECARY_K8S_RUNTIMES, comma-separated, each one of SandboxRuntimes):
	// the ones this cluster's nodes can run. Unset (nil): each integration
	// approves its own default alone; set, it must include Runtime.
	Runtimes []string
}

// SandboxRuntimes are the runtime names APOTHECARY_K8S_RUNTIME accepts: the
// port's (envport.Runtimes), which a test in cmd/apothecaryd holds equal.
var SandboxRuntimes = []string{"kata", "privileged", "sysbox", "userns"}

// legacyRuntime is the runtime the older pair names: privileged on (or
// unset) is privileged; off needs a runtime class and is sysbox.
func legacyRuntime(privileged, class string) (string, error) {
	switch privileged {
	case "", "on":
		return "privileged", nil
	case "off":
		if class == "" {
			return "", fmt.Errorf("config: APOTHECARY_K8S_PRIVILEGED=off needs APOTHECARY_K8S_RUNTIME_CLASS, a runtime class that nests dockerd unprivileged (e.g. sysbox-runc); or set APOTHECARY_K8S_RUNTIME=sysbox")
		}
		return "sysbox", nil
	}
	return "", fmt.Errorf("config: APOTHECARY_K8S_PRIVILEGED must be on or off, got %q", privileged)
}

// DefaultProtectCIDRs are k3s's default pod and service ranges plus
// link-local (cloud metadata). Set APOTHECARY_K8S_PROTECT_CIDRS on clusters
// with other ranges.
var DefaultProtectCIDRs = []string{"10.42.0.0/16", "10.43.0.0/16", "169.254.0.0/16"}

// ImageRepo is where release images are published.
const ImageRepo = "ghcr.io/intradeus/apothecary"

// DefaultImage is the published image <name> of an engine release: the
// version's own tag, or :local for a development build ("dev").
func DefaultImage(name, version string) string {
	tag := version
	if tag == "" || tag == "dev" {
		tag = "local"
	}
	return ImageRepo + "/" + name + ":" + tag
}

// InCluster reports whether this process runs in a Kubernetes pod.
func InCluster() bool {
	_, err := os.Stat("/var/run/secrets/kubernetes.io/serviceaccount/token")
	return err == nil
}

// DefaultUploadMaxBytes caps an uploaded attachment when unset (25 MiB).
const DefaultUploadMaxBytes = 25 << 20

// DefaultUploadMimeAllow is the upload MIME allowlist: text (covers
// markdown/csv/plain via the wildcard), common images, PDF, JSON, MS Office.
var DefaultUploadMimeAllow = []string{
	"text/*",
	"image/png", "image/jpeg", "image/gif", "image/webp",
	"application/pdf", "application/json",
	"application/msword",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

// FromEnv reads the §1 variables. Only the DSN is unconditionally required;
// the master key is validated by Key() where the caller needs it (serve),
// so key-less commands like rebuild-projections still work.
func FromEnv() (*Boot, error) {
	b := &Boot{
		Listen:       getenvDefault("APOTHECARY_LISTEN", "127.0.0.1:8080"),
		PostgresDSN:  os.Getenv("APOTHECARY_POSTGRES_DSN"),
		MasterKeyRaw: os.Getenv("APOTHECARY_MASTER_KEY"),
		RunsDir:      getenvDefault("APOTHECARY_RUNS_DIR", "/var/lib/apothecary/runs"),
		CPUIDir:      os.Getenv("APOTHECARY_CPUI_DIR"),
	}
	b.UploadMaxBytes = DefaultUploadMaxBytes
	for _, key := range []string{"APOTHECARY_ARTIFACT_MAX_BYTES", "APOTHECARY_UPLOAD_MAX_BYTES"} {
		if raw := os.Getenv(key); raw != "" {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
				b.UploadMaxBytes = n
			}
		}
	}
	b.UploadMimeAllow = DefaultUploadMimeAllow
	for _, key := range []string{"APOTHECARY_ARTIFACT_MIME_ALLOW", "APOTHECARY_UPLOAD_MIME_ALLOW"} {
		if raw := os.Getenv(key); raw != "" {
			if list := splitComma(raw); len(list) > 0 {
				b.UploadMimeAllow = list
			}
		}
	}
	b.SnapshotMaxBytes = b.UploadMaxBytes
	if raw := os.Getenv("APOTHECARY_SNAPSHOT_MAX_BYTES"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			b.SnapshotMaxBytes = n
		}
	}
	if err := b.blobsFromEnv(); err != nil {
		return nil, err
	}
	b.PortAutoExpose = os.Getenv("APOTHECARY_PORT_AUTOEXPOSE") == "on"
	switch b.WorkspaceDocker = strings.TrimSpace(os.Getenv("APOTHECARY_WORKSPACE_DOCKER")); b.WorkspaceDocker {
	case "":
		b.WorkspaceDocker = "auto"
	case "auto", "on", "off":
	default:
		return nil, fmt.Errorf("config: APOTHECARY_WORKSPACE_DOCKER must be auto, on or off, got %q", b.WorkspaceDocker)
	}
	b.BrowserImage = strings.TrimSpace(os.Getenv("APOTHECARY_BROWSER_IMAGE"))
	b.K8s = K8s{
		Namespace:          strings.TrimSpace(os.Getenv("APOTHECARY_K8S_NAMESPACE")),
		EngineNamespace:    strings.TrimSpace(os.Getenv("APOTHECARY_K8S_ENGINE_NAMESPACE")),
		EngineURL:          strings.TrimSpace(os.Getenv("APOTHECARY_K8S_ENGINE_URL")),
		Kubeconfig:         strings.TrimSpace(os.Getenv("APOTHECARY_K8S_KUBECONFIG")),
		ProtectCIDRs:       DefaultProtectCIDRs,
		Transport:          strings.TrimSpace(os.Getenv("APOTHECARY_K8S_TRANSPORT")),
		SandboxImage:       strings.TrimSpace(os.Getenv("APOTHECARY_SANDBOX_IMAGE")),
		ShimImage:          strings.TrimSpace(os.Getenv("APOTHECARY_SHIM_IMAGE")),
		ToolsImage:         strings.TrimSpace(os.Getenv("APOTHECARY_TOOLS_IMAGE")),
		GatewayImage:       strings.TrimSpace(os.Getenv("APOTHECARY_GATEWAY_IMAGE")),
		PullPolicy:         strings.TrimSpace(os.Getenv("APOTHECARY_K8S_IMAGE_PULL_POLICY")),
		BrowserProxyListen: getenvDefault("APOTHECARY_K8S_BROWSER_PROXY_LISTEN", ":7071"),
		BrowserProxyAddr:   strings.TrimSpace(os.Getenv("APOTHECARY_K8S_BROWSER_PROXY_ADDR")),
		RuntimeClass:       strings.TrimSpace(os.Getenv("APOTHECARY_K8S_RUNTIME_CLASS")),
		Runtime:            strings.ToLower(strings.TrimSpace(os.Getenv("APOTHECARY_K8S_RUNTIME"))),
	}
	if privileged := strings.TrimSpace(os.Getenv("APOTHECARY_K8S_PRIVILEGED")); b.K8s.Runtime == "" {
		rt, err := legacyRuntime(privileged, b.K8s.RuntimeClass)
		if err != nil {
			return nil, err
		}
		b.K8s.Runtime = rt
	} else if !slices.Contains(SandboxRuntimes, b.K8s.Runtime) {
		return nil, fmt.Errorf("config: APOTHECARY_K8S_RUNTIME must be one of %s, got %q", strings.Join(SandboxRuntimes, ", "), b.K8s.Runtime)
	} else if privileged != "" && (privileged == "on") != (b.K8s.Runtime == "privileged") {
		// The runtime wins only where the older setting agrees with it.
		return nil, fmt.Errorf("config: APOTHECARY_K8S_PRIVILEGED=%s contradicts APOTHECARY_K8S_RUNTIME=%s: drop APOTHECARY_K8S_PRIVILEGED", privileged, b.K8s.Runtime)
	}
	// Unset stays unset: an integration that picks another default runtime
	// then approves that one alone, never this one behind its back.
	if listed := splitComma(strings.ToLower(os.Getenv("APOTHECARY_K8S_RUNTIMES"))); len(listed) > 0 {
		for _, r := range listed {
			if !slices.Contains(SandboxRuntimes, r) {
				return nil, fmt.Errorf("config: APOTHECARY_K8S_RUNTIMES must list runtimes among %s, got %q", strings.Join(SandboxRuntimes, ", "), r)
			}
			if !slices.Contains(b.K8s.Runtimes, r) {
				b.K8s.Runtimes = append(b.K8s.Runtimes, r)
			}
		}
		if !slices.Contains(b.K8s.Runtimes, b.K8s.Runtime) {
			return nil, fmt.Errorf("config: APOTHECARY_K8S_RUNTIMES (%s) must include the default runtime APOTHECARY_K8S_RUNTIME=%s", strings.Join(b.K8s.Runtimes, ","), b.K8s.Runtime)
		}
	}
	if raw := os.Getenv("APOTHECARY_K8S_PROTECT_CIDRS"); raw != "" {
		b.K8s.ProtectCIDRs = splitComma(raw)
	}
	switch b.K8s.Transport {
	case "":
		b.K8s.Transport = "portforward"
		if InCluster() {
			b.K8s.Transport = "direct"
		}
	case "direct", "portforward":
	default:
		return nil, fmt.Errorf("config: APOTHECARY_K8S_TRANSPORT must be direct or portforward, got %q", b.K8s.Transport)
	}
	if err := b.assistantFromEnv(); err != nil {
		return nil, err
	}
	b.AppsDomain = strings.Trim(strings.TrimSpace(os.Getenv("APOTHECARY_APPS_DOMAIN")), ".")
	b.AppsScheme = getenvDefault("APOTHECARY_APPS_SCHEME", "http")
	b.PublicURL = strings.TrimSuffix(strings.TrimSpace(os.Getenv("APOTHECARY_PUBLIC_URL")), "/")
	b.SSHListen = strings.TrimSpace(os.Getenv("APOTHECARY_SSH_LISTEN"))
	b.SSHAdvertise = strings.TrimSpace(os.Getenv("APOTHECARY_SSH_ADVERTISE"))
	if _, err := b.SSHAdvertiseAddr(); err != nil {
		return nil, err
	}
	b.CLITokenIdle = DefaultCLITokenIdle
	if raw := strings.TrimSpace(os.Getenv("APOTHECARY_CLI_TOKEN_IDLE")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("config: APOTHECARY_CLI_TOKEN_IDLE must be a positive duration (e.g. 168h), got %q", raw)
		}
		b.CLITokenIdle = d
	}
	b.LogFormat = getenvDefault("APOTHECARY_LOG_FORMAT", "text")
	if b.LogFormat != "text" && b.LogFormat != "json" {
		return nil, fmt.Errorf("config: APOTHECARY_LOG_FORMAT must be text or json, got %q", b.LogFormat)
	}
	b.LogLevel = getenvDefault("APOTHECARY_LOG_LEVEL", "info")
	switch b.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return nil, fmt.Errorf("config: APOTHECARY_LOG_LEVEL must be debug, info, warn or error, got %q", b.LogLevel)
	}
	b.DebugAddr = strings.TrimSpace(os.Getenv("APOTHECARY_DEBUG_ADDR"))
	if b.DebugAddr != "" && !loopbackHostPort(b.DebugAddr) {
		return nil, fmt.Errorf("config: APOTHECARY_DEBUG_ADDR must be a loopback host:port, got %q", b.DebugAddr)
	}
	b.GrafanaURL = strings.TrimSpace(os.Getenv("APOTHECARY_GRAFANA_URL"))
	if b.AppsDomain != "" && b.PublicURL == "" {
		return nil, fmt.Errorf("config: APOTHECARY_APPS_DOMAIN needs APOTHECARY_PUBLIC_URL (the UI's address, where app hosts send browsers to sign in)")
	}
	if b.PostgresDSN == "" {
		return nil, fmt.Errorf("config: APOTHECARY_POSTGRES_DSN is required")
	}
	return b, nil
}

// loopbackHostPort reports whether addr is host:port on a loopback host: the
// profiling endpoints serve heap contents and must never face a network.
func loopbackHostPort(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func splitComma(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Key parses APOTHECARY_MASTER_KEY, refusing boot with a precise message.
func (b *Boot) Key() (secrets.Key, error) {
	if b.MasterKeyRaw == "" {
		return secrets.Key{}, fmt.Errorf("config: APOTHECARY_MASTER_KEY is required (generate one with `apothecaryd keygen`)")
	}
	return secrets.ParseKey(b.MasterKeyRaw)
}

func getenvDefault(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// assistantFromEnv reads the assistant's settings.
func (b *Boot) assistantFromEnv() error {
	a := Assistant{
		Enabled:      b.K8s.Namespace != "",
		Image:        strings.TrimSpace(os.Getenv("APOTHECARY_ASSISTANT_IMAGE")),
		IdleAfter:    30 * time.Minute,
		VolumeAfter:  30 * 24 * time.Hour,
		VolumeSize:   getenvDefault("APOTHECARY_ASSISTANT_VOLUME_SIZE", "10Gi"),
		StorageClass: strings.TrimSpace(os.Getenv("APOTHECARY_ASSISTANT_STORAGE_CLASS")),
		Tunnel:       getenvDefault("APOTHECARY_ASSISTANT_TUNNEL", "auto"),
		TunResource:  strings.TrimSpace(os.Getenv("APOTHECARY_ASSISTANT_TUN_RESOURCE")),
	}
	switch a.Tunnel {
	case "auto", "kernel", "userspace":
	default:
		return fmt.Errorf("config: APOTHECARY_ASSISTANT_TUNNEL must be auto, kernel or userspace, got %q", a.Tunnel)
	}
	if a.TunResource != "" && !strings.Contains(a.TunResource, "/") {
		return fmt.Errorf("config: APOTHECARY_ASSISTANT_TUN_RESOURCE must be an extended resource's domain-qualified name (e.g. squat.ai/tun), got %q", a.TunResource)
	}
	switch v := strings.TrimSpace(os.Getenv("APOTHECARY_ASSISTANT")); v {
	case "":
	case "on":
		if b.K8s.Namespace == "" {
			return fmt.Errorf("config: APOTHECARY_ASSISTANT=on needs APOTHECARY_K8S_NAMESPACE: the assistant runs on Kubernetes")
		}
		a.Enabled = true
	case "off":
		a.Enabled = false
	default:
		return fmt.Errorf("config: APOTHECARY_ASSISTANT must be on or off, got %q", v)
	}
	if raw := strings.TrimSpace(os.Getenv("APOTHECARY_ASSISTANT_IDLE")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return fmt.Errorf("config: APOTHECARY_ASSISTANT_IDLE must be a positive duration (e.g. 30m), got %q", raw)
		}
		a.IdleAfter = d
	}
	if raw := strings.TrimSpace(os.Getenv("APOTHECARY_ASSISTANT_VOLUME_DAYS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return fmt.Errorf("config: APOTHECARY_ASSISTANT_VOLUME_DAYS must be a whole number of days (0: never delete), got %q", raw)
		}
		a.VolumeAfter = time.Duration(n) * 24 * time.Hour
	}
	b.Assistant = a
	return nil
}
