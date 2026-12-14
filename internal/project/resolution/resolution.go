// Package resolution is what a run needs from its project's configuration,
// flattened to ports: the Resolution a Resolver produces per run start, and
// the checks run creation makes against it (is this action, signal, service,
// MCP server or harness available to this project?). It sits below the engine
// so that every service extracted from the engine — and the resolver that
// builds Resolutions from the config plane — can share the type without
// importing the engine.
package resolution

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"apothecary/internal/flow"
	"apothecary/internal/flow/actionspec"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/flow/signalspec"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
)

// Resolution is everything a run needs from its project's configuration
// (DESIGN2 §6.1), produced per run start by the Resolver. Fields are
// port-typed on purpose: the engine never sees kinds — the resolver
// (internal/project/integrations) flattens harness capabilities into plain funcs, so the
// scenario tests keep running on bare fakes.
type Resolution struct {
	ProjectID   string
	ProjectName string
	// UserID is the project's owner: what a run created on this resolution
	// is owned by, and whose channels its notifications reach.
	UserID       string
	RepoRef      repoport.RepoRef
	AgentsMDPath string
	// Commands is project.commands: named scripts, run only by a flow's
	// run_ref — none is special to the engine.
	Commands map[string]string
	// Services are the project's services (its app, a database): what a
	// flow's service stages start and run.service.<name> addresses.
	Services []Service
	// GitUser/GitPass form the §11 step 3 credential-store entry; both
	// empty = public repo, no credential helper.
	GitUser string
	GitPass string
	// GitName/GitEmail are the commit author identity stamped in the
	// workspace's `git config user.*` (§11 step 3), configured per repository
	// host integration; either empty ⇒ bootstrap keeps its built-in default.
	GitName  string
	GitEmail string
	// ProviderEnv is the merged env-var map of the project's provider
	// integrations, written to /apothecary/provider.env at bootstrap step 2.
	ProviderEnv map[string]string
	// HarnessSecrets are credential values the harnesses seed into the
	// workspace outside provider.env (their native auth.json blobs). Collected
	// for ONE purpose — feeding the redactor, which can only scrub what the
	// engine knows it injected — never written anywhere from here.
	HarnessSecrets []string
	// EgressDomains is the derived egress allowlist (allow mode): repo host ∪
	// harness/repository host contributions ∪ registry defaults ∪ project
	// extras.
	EgressDomains []string
	// EgressMode ("allow"|"deny", default allow) and EgressDenylist drive the
	// per-project gateway posture; the escape-hatch CIDRs/ports permit specific
	// raw external egress in allow mode.
	EgressMode         string
	EgressDenylist     []string
	EgressBlocked      []string
	EgressAllowedCIDRs []string
	EgressAllowedPorts []int
	// EgressAllowedEndpoints are the harnesses' raw `ipv4:port` pairs (a
	// custom model provider on a LAN address).
	EgressAllowedEndpoints []string
	// CodeServerExtensions are the project-declared VS Code extension ids
	// (also carried by EditorSettings.Extensions, which is what reaches the
	// adapter): installed into the browser editor when it first opens in a
	// run, together with the definition's own list.
	CodeServerExtensions []string
	// EditorSettings are the project's code-server UI defaults (theme + common
	// prefs) and extensions (its own ∪ its harnesses'), applied to the browser editor at OpenEditor time
	// (no rebuild).
	EditorSettings envport.EditorSettings
	// Secrets are the project's secrets, opened: what a flow's MCP servers
	// read where they say ${secrets.<name>}. Checked at run creation, fed to
	// the redactor, and re-read when an agent stage starts (the engine's
	// Deps.ProjectSecrets), so a rotated value needs no new run.
	Secrets map[string]string
	// Browser is the project's browser toggle: a flow whose agents use the
	// builtin browser MCP server is refused while it is off.
	Browser bool
	// WorkspaceDocker is the project's "Docker in workspaces" toggle
	// (confstore.WorkspaceConfig.Docker): the provisioner injects the
	// docker-outside-of-docker feature into the workspace build.
	WorkspaceDocker bool
	// WorkspaceSize is the size the run's sandbox gets: the project's own
	// under the instance's default and ceiling (envport.SandboxPolicy).
	WorkspaceSize envport.SandboxSize
	// WorkspaceSizeCap is the ceiling where WorkspaceSize sets nothing
	// (envport.SandboxPolicy.Cap).
	WorkspaceSizeCap envport.SandboxSize
	// WorkspaceCPUReservation is how a host reserves the sandbox's sized
	// CPU (envport.SandboxPolicy.CPUReservation).
	WorkspaceCPUReservation envport.CPUReservation
	// WorkspaceIdleAfter is how long the run's sandbox may sit unused before
	// it is stopped and kept (0: never): the project's setting under the
	// instance's default (envport.SandboxPolicy.IdleAfter).
	WorkspaceIdleAfter time.Duration
	// WorkspaceRuntime is the runtime the run's sandbox runs under, chosen
	// against the provisioner's offer ("" its default); WorkspaceRuntimeErr
	// is why the project's choice cannot be honoured (unapproved since it was
	// saved, or unable to give what it needs). Only a sandbox about to be
	// created reads them (SandboxRuntime): everything else a resolution
	// serves goes on working.
	WorkspaceRuntime    envport.Runtime
	WorkspaceRuntimeErr error
	// WorkspaceDefinition is how the run's workspace is set up
	// (envport.DefinitionDevcontainer or envport.DefinitionCustom), and
	// WorkspaceCustom a custom one's document, read. WorkspaceDefinitionErr
	// is why a stored document does not read (it was checked when saved):
	// like the runtime's, only a sandbox about to be created is refused
	// for it (SandboxRuntime).
	WorkspaceDefinition    string
	WorkspaceCustom        envport.CustomWorkspace
	WorkspaceDefinitionErr error
	// WorkspaceCaches are the workshop's cached folders, checked
	// (confstore.WorkspaceConfig.CacheFolders): the provisioner restores
	// each before setup and saves it after a clean run's.
	WorkspaceCaches []envport.CacheFolder
	// HarnessKind is a deterministic FALLBACK harness kind (the first
	// available in the project's set) — NOT a project-chosen default. The
	// real default is the flow's defaults.harness, applied per stage; this
	// is reached only by a stage with no harness kind, which the required
	// flow default prevents. Kept so single-harness callers (fakes, envcheck)
	// have one concrete kind.
	HarnessKind string
	// HarnessKinds are every harness kind in the project's available set
	// (per-step harness). A stage/flow may only name one of these; preflight
	// refuses others. Empty ⇒ just HarnessKind.
	HarnessKinds []string
	// Models lists the model ids (provider/model, as flows spell them) a
	// harness kind in the project's set can reach with its credentials —
	// the provider's live list where it has one. A nil list with no error
	// means the harness takes any model. A nil func: this resolution cannot
	// tell (older wiring), and model checks are skipped.
	Models func(ctx context.Context, harnessKind string) ([]string, error)
	// CheckAuth probes, without spending tokens, whether the providers behind
	// the given models (provider/model) accept the harness kind's
	// credentials. rejected: a run would fail on them; unverified: no probe,
	// or it said nothing either way. A nil func: auth checks are skipped.
	CheckAuth func(ctx context.Context, harnessKind string, models []string) (rejected, unverified []string)
	// HarnessBinary is the fallback harness executable (envcheck probes it
	// with `command -v`, §9); the tools bundle mounted into every workspace
	// provides it.
	HarnessBinary string
	// HarnessBinaries is every harness's executable — envcheck probes them all,
	// since any set member may run. Empty ⇒ just HarnessBinary.
	HarnessBinaries []string

	// ExtraRepos are the project's additional repositories (multi-repo tasks):
	// cloned beside the primary, branched like it, each published as its own
	// merge request when a run changes it. RepoHosts holds a RepoHost port per
	// extra repo that has a locator, keyed by name.
	ExtraRepos []ExtraRepo
	RepoHosts  map[string]repoport.RepoHost

	Envp   envport.EnvProvisioner
	Runner agentport.AgentRunner
	// Runners maps harness KIND → runner for the full set (per-step harness).
	// A stage pinning `harness: <kind>` runs on Runners[kind]; unpinned stages
	// use Runner (the default). nil in single-harness setups (fakes) — the
	// engine falls back to Runner.
	Runners  map[string]agentport.AgentRunner
	RepoHost repoport.RepoHost
	// TicketTracker resolves the tracker a ticket's tracker actions write to,
	// from the CURRENT ticket row (not the run's snapshot, so a ticket
	// unlinked mid-run writes to the internal tracker next): its remote
	// issue's adapter when it has a source, the owner's internal tracker
	// otherwise. key is the ticket's key on that tracker — the issue's key,
	// or the ticket's id on the internal tracker — what every call takes. A
	// deleted ticket is *trackerport.ErrNotApplicable (the stage skips); a
	// source whose integration is gone or cannot write errors, naming it.
	// nil = this build cannot write to a tracker (fakes that don't wire it).
	TicketTracker func(ctx context.Context, ticketID string) (w trackerport.TicketWriter, key string, err error)

	// CredentialIDs are the provider credentials the project's harness
	// integrations reference: a refresh of one of them is pushed into this
	// resolution's live workspaces (authsink.Sink.Push), and only them.
	CredentialIDs []string
	// AuthBroker serves the harness logins over omp's auth-broker protocol
	// for one run (register: the run's redactor); nil when no harness reads
	// its logins from the broker.
	AuthBroker func(register func(secret string)) http.Handler

	// AuthFiles lists where the harnesses' auth material lives in a workspace,
	// so the engine can delete it when the run ends (kinds.AuthLocator). nil
	// when no configured harness reports any.
	AuthFiles func(ctx context.Context, env envport.EnvID) []string
	// SeedAuth writes harness-native auth material at bootstrap step 2, and
	// again when a login it uses is refreshed; register is told each secret
	// before it is written. nil = nothing to seed.
	SeedAuth func(ctx context.Context, env envport.EnvID, register func(secret string)) error
	// Prepare generates harness-native config at bootstrap step 4 from the
	// agents the RUN's flow declares (FLOWLANG §1, v3) — the caller passes
	// them, because agents are a property of the flow and not of the project.
	// nil = nothing to generate (fakes).
	Prepare func(ctx context.Context, env envport.EnvID, specs []*agentspec.Spec) error
	// InstallSkills makes the run's skills (already at acpagent.SkillsDir)
	// visible to every harness in the project's set, each in its own
	// directory (bootstrap step 4, after Prepare). nil = nothing to install
	// (fakes).
	InstallSkills func(ctx context.Context, env envport.EnvID, names []string) error
	// Release decrements the resolver's provisioner refcount (§6.1 adapter
	// cache); nil is fine.
	Release func()
}

// ExtraRepo is an additional repository of a multi-repo project, as the
// engine needs it (mirrors the config plane's ExtraRepo without the import).
type ExtraRepo struct {
	Name          string
	URL           string
	Locator       string
	DefaultBranch string
}

// RepoHostFor returns the repository host port bound to a checkout: the
// project's for the primary, the per-repo one for an extra that has a locator,
// nil for an extra that is context only.
func (r *Resolution) RepoHostFor(repo string) repoport.RepoHost {
	if repo == "" || repo == event.PrimaryCheckoutName {
		return r.RepoHost
	}
	return r.RepoHosts[repo]
}

// Close releases what the resolver holds for this resolution (the
// provisioner refcount). Nil-safe.
func (r *Resolution) Close() {
	if r != nil && r.Release != nil {
		r.Release()
	}
}

// ActionAvailable reports whether this project can run the stage's action:
// the registry says which integration port the action needs, and the
// resolution says whether the project configured one. Checked at run creation
// (like agent names and run_refs) rather than at parse time, because flows are
// portable data and integrations are per-project.
func (r *Resolution) ActionAvailable(st *flow.Stage) error {
	act := actionspec.Get(st.Action)
	if act == nil {
		return fmt.Errorf("action %q is not registered in this build", st.Action)
	}
	switch act.Requires {
	case "":
		return nil
	case actionspec.RequiresRepository:
		if r.RepoHost == nil {
			return fmt.Errorf("action %q needs a repository integration (GitLab, GitHub), which this project has not configured", act.Slug)
		}
	case actionspec.RequiresTracker:
		// Per ticket, not per project: whether THIS ticket's tracker can be
		// written is the engine's per-ticket preflight question. Here only
		// "can this build write back at all".
		if r.TicketTracker == nil {
			return fmt.Errorf("action %q writes to the ticket's tracker, which this build cannot", act.Slug)
		}
	default:
		return fmt.Errorf("action %q requires %q, which this build cannot verify", act.Slug, act.Requires)
	}
	return nil
}

// PhaseAvailable checks what opening a phase needs from the project: a
// watcher or an outcome on an observed signal needs whoever raises it, like
// a wait stage does — the run would otherwise sit armed on an event nothing
// can observe — and a main chain started on a merge request needs the
// repository that holds it. A main chain started on a ticket, and a watcher
// a person starts by hand, need nothing.
func (r *Resolution) PhaseAvailable(ph *flow.Phase) error {
	switch {
	case ph.Observed():
		return r.SignalAvailable(ph.On.Signal)
	case ph.OnMR() && r.RepoHost == nil:
		return fmt.Errorf("its runs are started on a merge request (operates_on: %s), which needs a repository integration (GitLab, GitHub) this project has not configured", flow.OperatesOnMR)
	}
	return nil
}

// SignalAvailable reports whether this project can observe the signal a stage
// waits for (or a gate auto-answers on): the registry says which integration
// port it needs, the resolution says whether the project configured one.
func (r *Resolution) SignalAvailable(slug string) error {
	sig := signalspec.Get(slug)
	if sig == nil {
		return fmt.Errorf("signal %q is not registered in this build", slug)
	}
	switch sig.Requires {
	case "":
		return nil
	case signalspec.RequiresRepository:
		if r.RepoHost == nil {
			return fmt.Errorf("signal %q needs a repository integration (GitLab, GitHub), which this project has not configured", sig.Slug)
		}
	default:
		return fmt.Errorf("signal %q requires %q, which this build cannot verify", sig.Slug, sig.Requires)
	}
	return nil
}

// RunnerFor returns the runner for a stage's pinned harness kind, falling
// back to the default Runner when the stage pins nothing or the set isn't
// populated (single-harness setups). Preflight guarantees a pinned kind is
// in the set, so a miss here can only be the fallback.
func (r *Resolution) RunnerFor(harnessKind string) agentport.AgentRunner {
	if harnessKind != "" && r.Runners != nil {
		if run, ok := r.Runners[harnessKind]; ok {
			return run
		}
	}
	return r.Runner
}

// HarnessSet is the list of pinnable harness kinds, for error messages.
func (r *Resolution) HarnessSet() []string {
	if len(r.HarnessKinds) > 0 {
		return r.HarnessKinds
	}
	return []string{r.HarnessKind}
}

// HarnessInSet reports whether a stage may pin the given harness kind: it
// must be the default or a member of the resolved set.
func (r *Resolution) HarnessInSet(harnessKind string) bool {
	if harnessKind == r.HarnessKind {
		return true
	}
	for _, k := range r.HarnessKinds {
		if k == harnessKind {
			return true
		}
	}
	return false
}

// Resolver turns a project id into a Resolution. Implementations cache
// adapter instances per integration; config edits apply to new resolutions
// only (§6.1).
type Resolver interface {
	Resolve(ctx context.Context, projectID string) (*Resolution, error)
}

// ErrUnresolvable marks a resolution failure that will never heal
// (project/integration deleted, pre-v2 run with no project): the run is
// failed terminally. Any other resolver error is treated as transient —
// the run stays non-terminal and recovery retries next boot.
var ErrUnresolvable = errors.New("run configuration unresolvable")

// StaticResolver serves one fixed Resolution (tests, envcheck).
type StaticResolver struct{ R *Resolution }

func (s StaticResolver) Resolve(context.Context, string) (*Resolution, error) {
	if s.R == nil {
		return nil, ErrUnresolvable
	}
	return s.R, nil
}

// ForRun resolves a run's project, mapping the pre-v2 no-project case to
// ErrUnresolvable (terminal, honest — the run can never proceed).
func ForRun(ctx context.Context, r Resolver, v run.View) (*Resolution, error) {
	if v.ProjectID == "" {
		return nil, fmt.Errorf("%w: run %s has no project (created pre-v2)", ErrUnresolvable, v.RunID)
	}
	return r.Resolve(ctx, v.ProjectID)
}

// SandboxRuntime is the runtime a sandbox created now runs under, or why
// none may be created: its runtime refused, or its workspace definition
// unreadable.
func (r *Resolution) SandboxRuntime() (envport.Runtime, error) {
	if r.WorkspaceRuntimeErr != nil {
		return "", fmt.Errorf("sandbox runtime: %w", r.WorkspaceRuntimeErr)
	}
	if r.WorkspaceDefinitionErr != nil {
		return "", fmt.Errorf("workspace definition: %w", r.WorkspaceDefinitionErr)
	}
	return r.WorkspaceRuntime, nil
}
