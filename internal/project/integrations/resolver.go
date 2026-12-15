// Package integrations turns a project's stored integrations into live
// adapters. Its Resolver implements resolution.Resolver (DESIGN2 §6.1), project
// id → adapter set, flattening harness capabilities into the port-typed
// Resolution; it also tests an integration and asks one what it offers
// (repositories, branches, models, tickets). It is the only place kinds and
// confstore meet the engine.
//
// Provisioner instances are cached per (integration id, updated_at, template)
// and refcounted by active resolutions: a config edit makes new resolutions
// construct a fresh instance while in-flight runs keep theirs; the stale
// instance closes when its last run releases it. The repository host, harness
// and provider adapters are stateless HTTP/exec wrappers and are simply
// constructed per resolution.
package integrations

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"

	"apothecary/internal/account/providers"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/ports/agentport"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/kinds"
	"apothecary/internal/project/resolution"
	"apothecary/internal/project/tickets"
	"apothecary/internal/project/tickets/internaltracker"
)

type Resolver struct {
	conf       *confstore.Service
	reg        *kinds.Registry
	runsDir    string
	enginePort int
	// workspaceDocker is the daemon door's deployment-wide setting
	// (APOTHECARY_WORKSPACE_DOCKER: auto|on|off).
	workspaceDocker string

	mu    sync.Mutex
	cache map[string]*provEntry // provisioner integration id -> entry
	// logins opens provider credentials refreshing them when due (the
	// keeper); nil opens them as stored (tests).
	logins CredentialOpener
	// notices hears k8s image drift; nil = log only.
	notices ProvisionerNotices
	// sizes is the instance's sandbox sizing policy (System → Limits), read
	// on every resolve; nil = no policy (a project's own size as it is).
	sizes SandboxPolicy
	// lastPolicy is the last policy sizes read (r.mu): what a failed read
	// falls back to.
	lastPolicy *envport.SandboxPolicy
	// Live is the read cache of remote trackers: a write through a ticket's
	// tracker drops what it holds of the issue. Set by the daemon after New;
	// nil (tests) leaves writes unwrapped.
	Live *tickets.Live
}

// CredentialOpener opens a provider credential with an access token that
// will outlive the keeper's margin (logins.Keeper).
type CredentialOpener interface {
	Fresh(ctx context.Context, id string) (providers.Credential, error)
}

// SetLogins wires the keeper.
func (r *Resolver) SetLogins(o CredentialOpener) { r.logins = o }

// ProvisionerNotices hears whether a provisioner's workspaces run this
// engine's images (notices.Service).
type ProvisionerNotices interface {
	ImageDrift(ctx context.Context, userID, integrationID, name, part string, err error)
}

// SetNotices wires the notice feed.
func (r *Resolver) SetNotices(n ProvisionerNotices) { r.notices = n }

// SandboxPolicy reads the instance's sandbox sizing policy (engine.StoredLimits).
type SandboxPolicy func(ctx context.Context) (envport.SandboxPolicy, error)

// SetSandboxSizes wires the sizing policy.
func (r *Resolver) SetSandboxSizes(f SandboxPolicy) { r.sizes = f }

// sandboxPolicy is the instance's sandbox policy, read once per resolve. A
// read that fails gets the last one this resolver read (the ceiling still
// holds through a blip of the store), and fails the resolve when there was
// none: a sandbox must not escape its ceiling because the setting was
// unreadable. No policy wired (tests) is none.
func (r *Resolver) sandboxPolicy(ctx context.Context) (envport.SandboxPolicy, error) {
	if r.sizes == nil {
		return envport.SandboxPolicy{}, nil
	}
	p, err := r.sizes(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.lastPolicy = &p
		return p, nil
	}
	if r.lastPolicy != nil {
		slog.Warn("sandbox policy unreadable; the last one read applies", "err", err)
		return *r.lastPolicy, nil
	}
	return envport.SandboxPolicy{}, fmt.Errorf("the instance's sandbox limits could not be read (System → Limits): %w", err)
}

// projectEnv is a project's workspace environment as stored now (the
// provisioner's ProjectEnv): read at each exec, so no cached generation of
// the provisioner holds an old one.
func (r *Resolver) projectEnv(ctx context.Context, projectID string) (map[string]string, error) {
	p, err := r.conf.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return p.Workspace.Env, nil
}

// projectDefinition is a project's workspace definition as stored now (the
// provisioner's ProjectDefinition).
func (r *Resolver) projectDefinition(ctx context.Context, projectID string) (string, envport.CustomWorkspace, bool, error) {
	p, err := r.conf.GetProject(ctx, projectID)
	if err != nil {
		return "", envport.CustomWorkspace{}, false, err
	}
	def, custom, err := workspaceDefinition(p.Workspace)
	return def, custom, p.Workspace.Docker, err
}

// driftFor reports in's image drift to the notices; nil when none are wired.
func (r *Resolver) driftFor(in confstore.Integration) func(ctx context.Context, part string, err error) {
	if r.notices == nil {
		return nil
	}
	n := r.notices
	return func(ctx context.Context, part string, err error) {
		n.ImageDrift(ctx, in.UserID, in.ID, in.Name, part, err)
	}
}

// openCredential is one credential, fresh when the keeper is wired.
func (r *Resolver) openCredential(ctx context.Context, id string) (providers.Credential, error) {
	if r.logins != nil {
		return r.logins.Fresh(ctx, id)
	}
	c, _, err := r.conf.OpenCredential(ctx, id)
	return c, err
}

// credentials opens a harness integration's referenced credentials: the
// snapshot its static parts read, the ones that could not be used (a login
// the keeper disabled, a credential deleted since), and Fresh for seeding —
// which skips an unusable one rather than failing the whole workspace.
func (r *Resolver) credentials(ctx context.Context, in confstore.Integration) kinds.Credentials {
	ids := confstore.CredentialRefIDs(in.Config)
	out := kinds.Credentials{Problems: map[string]string{}}
	for _, id := range ids {
		c, err := r.openCredential(ctx, id)
		if err != nil {
			out.Problems[id] = err.Error()
			continue
		}
		out.Snapshot = append(out.Snapshot, c)
	}
	out.Fresh = func(ctx context.Context) ([]providers.Credential, error) {
		var creds []providers.Credential
		for _, id := range ids {
			c, err := r.openCredential(ctx, id)
			if err != nil {
				slog.Warn("a harness credential is unusable; seeding without it", "integration", in.Name, "credential", id, "err", err)
				continue
			}
			creds = append(creds, c)
		}
		return creds, nil
	}
	return out
}

type provEntry struct {
	key  string // updatedAt|template — instance generation
	prov kinds.Provisioner
	refs int
	// stale marks a superseded generation: closed when refs hits 0.
	stale bool
}

// New builds the resolver. workspaceDocker is APOTHECARY_WORKSPACE_DOCKER
// (auto|on|off; empty ⇒ auto).
func New(conf *confstore.Service, reg *kinds.Registry, runsDir string, enginePort int, workspaceDocker string) *Resolver {
	return &Resolver{
		conf:            conf,
		reg:             reg,
		runsDir:         runsDir,
		enginePort:      enginePort,
		workspaceDocker: workspaceDocker,
		cache:           map[string]*provEntry{},
	}
}

// unresolvable wraps errors that no retry will heal (§6.1): missing
// project/integration rows and unregistered kinds.
func unresolvable(err error) error {
	return fmt.Errorf("%w: %v", resolution.ErrUnresolvable, err)
}

func (r *Resolver) Resolve(ctx context.Context, projectID string) (*resolution.Resolution, error) {
	p, err := r.conf.GetProject(ctx, projectID)
	if err != nil {
		if errors.Is(err, confstore.ErrNotFound) {
			return nil, unresolvable(err)
		}
		return nil, err
	}
	// Stored before validateProject refused them: the URL would reach the
	// clone script, the exec log and errors. The message never quotes it.
	hasPassword := confstore.RepoURLHasPassword(p.Repo.URL)
	for _, x := range p.Repos {
		hasPassword = hasPassword || confstore.RepoURLHasPassword(x.URL)
	}
	if hasPassword {
		return nil, unresolvable(errors.New("the project's repository URL embeds credentials; remove them (the repository integration supplies the login)"))
	}
	policy, err := r.sandboxPolicy(ctx)
	if err != nil {
		return nil, err
	}
	size := policy.Effective(p.Workspace.Size)

	repoRef := repoport.RepoRef{
		URL:           p.Repo.URL,
		DefaultBranch: p.Repo.DefaultBranch,
		Locator:       p.Repo.Locator,
	}

	// RepoHost: account client (credentials + egress) and project-bound port.
	repoHostInt, repoHostKind, err := r.repoHostKind(ctx, p.RepoAccountID)
	if err != nil {
		return nil, err
	}
	account, err := repoHostKind.Account(kindConfig(repoHostInt))
	if err != nil {
		return nil, fmt.Errorf("repository integration %s: %w", repoHostInt.Name, err)
	}
	repoHost, err := repoHostKind.RepoHost(kindConfig(repoHostInt), repoRef)
	if err != nil {
		return nil, unresolvable(fmt.Errorf("repository integration %s: %v", repoHostInt.Name, err))
	}
	// Extra repos ride the same repository host account; each one with a
	// locator gets its own bound port (that is what opens its merge requests).
	// One without is context only: cloned, never published.
	var extras []resolution.ExtraRepo
	repoHosts := map[string]repoport.RepoHost{}
	for _, x := range p.Repos {
		extras = append(extras, resolution.ExtraRepo{Name: x.Name, URL: x.URL, Locator: x.Locator, DefaultBranch: x.DefaultBranch})
		if x.Locator == "" {
			continue
		}
		f, err := repoHostKind.RepoHost(kindConfig(repoHostInt), repoport.RepoRef{URL: x.URL, DefaultBranch: x.DefaultBranch, Locator: x.Locator})
		if err != nil {
			return nil, unresolvable(fmt.Errorf("repository integration %s, repo %s: %v", repoHostInt.Name, x.Name, err))
		}
		repoHosts[x.Name] = f
	}

	// Provisioner: cached + refcounted (see package comment).
	provInt, err := r.integration(ctx, p.ProvisionerID, confstore.PortProvisioner)
	if err != nil {
		return nil, err
	}
	runtime, runtimeErr := r.chooseRuntime(provInt, p.Workspace)
	definition, custom, definitionErr := workspaceDefinition(p.Workspace)
	prov, release, err := r.acquireProvisioner(provInt)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()

	// Harness set (per-step harness): the project holds the AVAILABLE harness
	// integrations, one per kind, with NO default — the flow owns the default
	// harness kind (defaults.harness) and a stage may override it. Each
	// harness wraps the provisioner for exec.
	byKind := map[string]kinds.Harness{}
	var credentialIDs []string
	firstKind := "" // the first-configured kind: the fallback default (below)
	for _, hid := range p.HarnessIDs {
		hi, err := r.integration(ctx, hid, confstore.PortHarness)
		if err != nil {
			return nil, err
		}
		if _, dup := byKind[hi.Kind]; dup {
			return nil, unresolvable(fmt.Errorf("project has two %q harness integrations; the set allows one per kind", hi.Kind))
		}
		hk, err := r.reg.Harness(hi.Kind)
		if err != nil {
			return nil, unresolvable(err)
		}
		cfg := kindConfig(hi)
		cfg.Credentials = r.credentials(ctx, hi)
		credentialIDs = append(credentialIDs, confstore.CredentialRefIDs(hi.Config)...)
		h, err := hk.New(cfg, prov)
		if err != nil {
			return nil, unresolvable(fmt.Errorf("harness %s: %v", hi.Name, err))
		}
		byKind[hi.Kind] = h
		if firstKind == "" {
			firstKind = hi.Kind
		}
	}
	if len(byKind) == 0 {
		return nil, unresolvable(fmt.Errorf("project %s has no harness integrations", p.Name))
	}
	// Deterministic unions by sorted kind: HarnessBinaries and the egress
	// allowlist must not depend on set/map ordering.
	kindList := make([]string, 0, len(byKind))
	for k := range byKind {
		kindList = append(kindList, k)
	}
	sort.Strings(kindList)
	// The project has no default; each agent stage names its harness (a
	// kind, or the parameter the project binds) and drives selection
	// (RunnerFor(stage.Harness)). The Resolution's default fields
	// (Runner/HarnessKind/HarnessBinary) are a FALLBACK — the first-configured
	// harness — reached only by a stage with no harness kind, which run
	// creation prevents (flow.Unbound); envcheck also probes it. Preflight
	// refuses a flow harness kind that is not in this set.
	defaultKind := firstKind
	runners := make(map[string]agentport.AgentRunner, len(byKind))
	providerEnv := map[string]string{}
	var harnessSecrets []string
	var harnessBinaries []string
	// The editor installs the project's extensions plus every harness's own
	// (kinds.EditorExtender), so each harness the project can run is one
	// click away in the browser editor, signed in as its agent is.
	editorExtensions := append([]string(nil), p.Workspace.CodeServerExtensions...)
	egressContribs := [][]string{account.EgressDomains()}
	var egressEndpoints []string
	for _, k := range kindList {
		h := byKind[k]
		runners[k] = h
		egressContribs = append(egressContribs, h.EgressDomains())
		if ee, ok := h.(kinds.EgressEndpointer); ok {
			egressEndpoints = append(egressEndpoints, ee.EgressEndpoints()...)
		}
		for ek, ev := range h.EnvVars() {
			providerEnv[ek] = ev
		}
		// Auth material that never passes through provider.env, so the
		// redactor can scrub it (kinds.SecretHolder).
		if sh, ok := h.(kinds.SecretHolder); ok {
			harnessSecrets = append(harnessSecrets, sh.SecretValues()...)
		}
		harnessBinaries = append(harnessBinaries, h.Binary())
		if ee, ok := h.(kinds.EditorExtender); ok {
			editorExtensions = append(editorExtensions, ee.EditorExtensions()...)
		}
	}
	harness := byKind[defaultKind] // default: Runner, HarnessBinary, provider.env base

	gitUser, gitPass := account.GitCredential()
	gitName, gitEmail := account.GitIdentity()
	projectSecrets, err := r.conf.ProjectSecrets(ctx, p.ID)
	if err != nil {
		return nil, err
	}

	res := &resolution.Resolution{
		ProjectID:              p.ID,
		ProjectName:            p.Name,
		UserID:                 p.UserID,
		RepoRef:                repoRef,
		AgentsMDPath:           p.Repo.AgentsMDPath,
		Commands:               p.Commands,
		Services:               services(p.Workspace.Services),
		GitUser:                gitUser,
		GitPass:                gitPass,
		GitName:                gitName,
		GitEmail:               gitEmail,
		ProviderEnv:            providerEnv, // union of every harness's own auth env
		HarnessSecrets:         harnessSecrets,
		EgressDomains:          egressDomains(p, egressContribs...),
		EgressMode:             p.Workspace.EgressMode,
		EgressDenylist:         p.Workspace.DeniedDomains,
		EgressBlocked:          p.Workspace.BlockedDomains,
		EgressAllowedCIDRs:     p.Workspace.EgressAllowedCIDRs,
		EgressAllowedPorts:     p.Workspace.EgressAllowedPorts,
		EgressAllowedEndpoints: uniqueStrings(egressEndpoints),
		CodeServerExtensions:   p.Workspace.CodeServerExtensions,
		EditorSettings: envport.EditorSettings{
			Extensions:     editorExtensions,
			Theme:          p.Workspace.Editor.Theme,
			FontSize:       p.Workspace.Editor.FontSize,
			TabSize:        p.Workspace.Editor.TabSize,
			FormatOnSave:   p.Workspace.Editor.FormatOnSave,
			WordWrap:       p.Workspace.Editor.WordWrap,
			TrustWorkspace: p.Workspace.Editor.TrustWorkspace,
		},
		Secrets:                 projectSecrets,
		Browser:                 p.Workspace.Browser.Enabled,
		WorkspaceDocker:         p.Workspace.Docker,
		WorkspaceSize:           size,
		WorkspaceSizeCap:        policy.Cap(size),
		WorkspaceCPUReservation: policy.CPUReservation.Normalized(),
		WorkspaceIdleAfter:      policy.IdleAfter(p.Workspace.IdleMinutes),
		WorkspaceRuntime:        runtime,
		WorkspaceRuntimeErr:     runtimeErr,

		WorkspaceDefinition:    definition,
		WorkspaceCustom:        custom,
		WorkspaceDefinitionErr: definitionErr,
		WorkspaceCaches:        p.Workspace.CacheFolders(),
		ExtraRepos:             extras,
		RepoHosts:              repoHosts,
		HarnessKind:            defaultKind,
		HarnessKinds:           kindList,
		Models: func(ctx context.Context, kind string) ([]string, error) {
			h, ok := byKind[kind]
			if !ok {
				return nil, fmt.Errorf("harness %q is not in the project's set", kind)
			}
			if am, ok := h.(kinds.AnyModel); ok && am.AcceptsAnyModel() {
				return nil, nil // no limit to check against
			}
			infos, err := h.Models(ctx)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(infos))
			for _, m := range infos {
				ids = append(ids, m.ID)
			}
			return ids, nil
		},
		CheckAuth: func(ctx context.Context, kind string, models []string) ([]string, []string) {
			ac, ok := byKind[kind].(kinds.AuthChecker)
			if !ok {
				return nil, nil // nothing to probe (a fake), or no probe yet
			}
			r := ac.CheckAuth(ctx, models)
			return r.Rejected, r.Unverified
		},
		HarnessBinary:   harness.Binary(),
		HarnessBinaries: harnessBinaries,
		Envp:            prov,
		Runner:          harness,
		Runners:         runners,
		RepoHost:        repoHost,
		// The tracker a ticket's tracker actions write to, from the ticket's
		// current row (the ticket's, not the project's).
		TicketTracker: r.TicketTracker,
		// Seed and prepare EVERY harness in the set: a stage may run on any of
		// them, so all their auth + native configs must be in the workspace.
		SeedAuth: func(ctx context.Context, env envport.EnvID, register func(string)) error {
			for _, k := range kindList {
				if err := byKind[k].SeedAuth(ctx, env, register); err != nil {
					return fmt.Errorf("seed %s auth: %w", k, err)
				}
			}
			return nil
		},
		CredentialIDs: credentialIDs,
		AuthBroker:    authBroker(byKind),
		// The mirror image of SeedAuth: every harness that can say where its
		// auth lands, so the engine can wipe it when the run ends.
		AuthFiles: func(ctx context.Context, env envport.EnvID) []string {
			var out []string
			for _, k := range kindList {
				if loc, ok := byKind[k].(kinds.AuthLocator); ok {
					out = append(out, loc.AuthFiles(ctx, env)...)
				}
			}
			return out
		},
		// The agents come from the RUN's flow (FLOWLANG §1, v3), so they are
		// an argument here rather than something the project resolves.
		Prepare: func(ctx context.Context, env envport.EnvID, specs []*agentspec.Spec) error {
			for _, k := range kindList {
				if err := byKind[k].Prepare(ctx, env, specs); err != nil {
					return fmt.Errorf("prepare %s config: %w", k, err)
				}
			}
			return nil
		},
		InstallSkills: func(ctx context.Context, env envport.EnvID, names []string) error {
			for _, k := range kindList {
				if err := byKind[k].InstallSkills(ctx, env, names); err != nil {
					return fmt.Errorf("install %s skills: %w", k, err)
				}
			}
			return nil
		},
		Release: release,
	}
	ok = true
	return res, nil
}

func (r *Resolver) repoHostKind(ctx context.Context, id string) (confstore.Integration, kinds.RepoHostKind, error) {
	in, err := r.integration(ctx, id, confstore.PortRepository)
	if err != nil {
		return confstore.Integration{}, nil, err
	}
	fk, err := r.reg.RepoHost(in.Kind)
	if err != nil {
		return confstore.Integration{}, nil, unresolvable(err)
	}
	return in, fk, nil
}

func (r *Resolver) integration(ctx context.Context, id, wantPort string) (confstore.Integration, error) {
	in, err := r.conf.GetIntegration(ctx, id)
	if err != nil {
		if errors.Is(err, confstore.ErrNotFound) {
			return in, unresolvable(err)
		}
		return in, err
	}
	if in.Port != wantPort {
		return in, unresolvable(fmt.Errorf("integration %s is port %s, expected %s", in.Name, in.Port, wantPort))
	}
	return in, nil
}

// authBroker is the run's auth broker: the harness that reads its logins
// from one (omp), or nil.
func authBroker(byKind map[string]kinds.Harness) func(register func(string)) http.Handler {
	for _, h := range byKind {
		if ab, ok := h.(kinds.AuthBrokered); ok && ab.HasLogins() {
			return ab.Broker
		}
	}
	return nil
}

func kindConfig(in confstore.Integration) kinds.Config {
	return kinds.Config{Values: in.Config, Secrets: in.Secrets}
}

// acquireProvisioner returns the cached instance for the integration's
// current generation, constructing (and staling the old one) on change.
func (r *Resolver) acquireProvisioner(in confstore.Integration) (kinds.Provisioner, func(), error) {
	pk, err := r.reg.Provisioner(in.Kind)
	if err != nil {
		return nil, nil, unresolvable(err)
	}
	// One cache entry per provisioner integration; the generation is the
	// integration's updated_at (config edits invalidate).
	cacheKey := in.ID
	gen := in.UpdatedAt.UTC().String()

	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.cache[cacheKey]
	if e != nil && e.key != gen {
		e.stale = true
		if e.refs == 0 {
			e.prov.Close()
		}
		// Remove immediately: leaving a closed entry in the map would make
		// the next acquire close it a second time.
		delete(r.cache, cacheKey)
		e = nil
	}
	if e == nil {
		prov, err := pk.New(kindConfig(in), kinds.ProvisionerDeps{
			RunsDir:           r.runsDir,
			EnginePort:        r.enginePort,
			WorkspaceDocker:   r.workspaceDocker,
			Drift:             r.driftFor(in),
			ProjectEnv:        r.projectEnv,
			ProjectDefinition: r.projectDefinition,
		})
		if err != nil {
			return nil, nil, unresolvable(fmt.Errorf("provisioner %s: %v", in.Name, err))
		}
		e = &provEntry{key: gen, prov: prov}
		r.cache[cacheKey] = e
	}
	e.refs++
	entry := e
	var once sync.Once
	release := func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			entry.refs--
			if entry.stale && entry.refs == 0 {
				entry.prov.Close()
			}
		})
	}
	return entry.prov, release, nil
}

// Close shuts down every cached provisioner (serve shutdown).
func (r *Resolver) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.cache {
		e.prov.Close()
	}
	r.cache = map[string]*provEntry{}
}

// egressDomains derives the allow-mode allowlist WITHOUT any convenience
// defaults: repo host ∪ adapter/harness contributions (functionally required to
// operate) ∪ the project's own ExtraDomains. The broad registry/OS-mirror list
// is no longer force-seeded here — it is offered as opt-in "sensible defaults"
// (builtin.EgressDefaults) that a project copies into ExtraDomains via the form,
// where the operator can see and curate every line.
// uniqueStrings dedupes and sorts; nil for none.
func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func egressDomains(p confstore.Project, contributions ...[]string) []string {
	set := map[string]bool{}
	if u, err := url.Parse(p.Repo.URL); err == nil && u.Hostname() != "" {
		set[u.Hostname()] = true
	}
	for _, x := range p.Repos {
		if u, err := url.Parse(x.URL); err == nil && u.Hostname() != "" {
			set[u.Hostname()] = true
		}
	}
	for _, list := range contributions {
		for _, d := range list {
			if d != "" {
				set[d] = true
			}
		}
	}
	for _, d := range p.Workspace.ExtraDomains {
		if d != "" {
			set[d] = true
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// --- integration-level operations for the API (§10) -------------------------

// TestIntegration constructs the integration's adapter and runs its Test
// probe (the UI "Test connection" button). A harness's credentials are then
// probed against their providers: a rejected one fails the test, one that
// could not be probed comes back as a warning.
func (r *Resolver) TestIntegration(ctx context.Context, id string) (warnings []string, err error) {
	in, err := r.conf.GetIntegration(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Port == confstore.PortHarness {
		return r.testHarness(ctx, in)
	}
	return nil, r.testIntegration(ctx, in)
}

func (r *Resolver) testHarness(ctx context.Context, in confstore.Integration) ([]string, error) {
	hk, err := r.reg.Harness(in.Kind)
	if err != nil {
		return nil, err
	}
	cfg := kindConfig(in)
	cfg.Credentials = r.credentials(ctx, in)
	h, err := hk.New(cfg, nil) // probes run from the engine: the envp is never touched
	if err != nil {
		return nil, err
	}
	if err := h.Test(ctx); err != nil {
		return nil, err
	}
	ac, ok := h.(kinds.AuthChecker)
	if !ok {
		return nil, nil
	}
	res := ac.CheckCredentials(ctx)
	if len(res.Rejected) > 0 {
		return res.Unverified, errors.New(strings.Join(res.Rejected, "; "))
	}
	return res.Unverified, nil
}

func (r *Resolver) testIntegration(ctx context.Context, in confstore.Integration) error {
	id := in.ID
	switch in.Port {
	case confstore.PortRepository:
		fk, err := r.reg.RepoHost(in.Kind)
		if err != nil {
			return err
		}
		acc, err := fk.Account(kindConfig(in))
		if err != nil {
			return err
		}
		return acc.Test(ctx)
	case confstore.PortProvisioner:
		pk, err := r.reg.Provisioner(in.Kind)
		if err != nil {
			return err
		}
		prov, err := pk.New(kindConfig(in), kinds.ProvisionerDeps{
			RunsDir: r.runsDir, EnginePort: r.enginePort,
			WorkspaceDocker: r.workspaceDocker,
		})
		if err != nil {
			return err
		}
		defer prov.Close()
		return prov.Test(ctx)
	case confstore.PortTicketSource:
		if in.Kind == confstore.KindInternal {
			return nil // built in: nothing to reach
		}
		tk, err := r.reg.TicketSource(in.Kind)
		if err != nil {
			return err
		}
		src, err := tk.New(kindConfig(in))
		if err != nil {
			return err
		}
		return src.Test(ctx)
	}
	return fmt.Errorf("integration %s: unknown port %q", id, in.Port)
}

// ListRepos serves the project wizard's repo picker for a repository host
// integration (§10).
func (r *Resolver) ListRepos(ctx context.Context, id string) ([]kinds.RepoInfo, error) {
	in, err := r.conf.GetIntegration(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Port != confstore.PortRepository {
		return nil, fmt.Errorf("integration %s is port %s; repo listing needs a repository integration", in.Name, in.Port)
	}
	fk, err := r.reg.RepoHost(in.Kind)
	if err != nil {
		return nil, err
	}
	acc, err := fk.Account(kindConfig(in))
	if err != nil {
		return nil, err
	}
	return acc.ListRepos(ctx)
}

// ListBranches serves the source-branch picker for a project: the branches of
// the project's own repo, fetched through its repository host integration.
// Project- scoped (not integration-scoped) so the caller needs only the
// project id — the repository host id and repo locator are resolved here.
func (r *Resolver) ListBranches(ctx context.Context, projectID string) ([]kinds.BranchInfo, error) {
	p, err := r.conf.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	in, fk, err := r.repoHostKind(ctx, p.RepoAccountID)
	if err != nil {
		return nil, err
	}
	acc, err := fk.Account(kindConfig(in))
	if err != nil {
		return nil, err
	}
	return acc.ListBranches(ctx, p.Repo.Locator)
}

// TicketSource constructs the ticket-tracker adapter for a remote ticketsource
// integration (what tickets.Live reads). Unlike the ports a project binds,
// this one is addressed directly by integration id: several workshops may
// read one tracker.
func (r *Resolver) TicketSource(ctx context.Context, id string) (trackerport.TicketSource, error) {
	in, tk, err := r.ticketSourceKind(ctx, id)
	if err != nil {
		return nil, err
	}
	return tk.New(kindConfig(in))
}

// TicketWriter constructs the write side of a remote ticketsource integration
// — the same adapter the reads use, asserted for its optional
// trackerport.TicketWriter capability. An adapter without it is refused by
// name, so run creation can say which integration cannot write back.
func (r *Resolver) TicketWriter(ctx context.Context, id string) (trackerport.TicketWriter, error) {
	in, tk, err := r.ticketSourceKind(ctx, id)
	if err != nil {
		return nil, err
	}
	src, err := tk.New(kindConfig(in))
	if err != nil {
		return nil, err
	}
	w, ok := src.(trackerport.TicketWriter)
	if !ok {
		return nil, fmt.Errorf("integration %s (%s) can only read its tracker, not write to it", in.Name, in.Kind)
	}
	return w, nil
}

// TicketTracker is resolution.Resolution.TicketTracker: the tracker of the
// ticket as its row stands NOW. A ticket of the internal tracker is written
// in place under its id; a remote record through its source integration's
// writer under the issue's last-seen key, wrapped so the write drops Live's
// cached copy of the issue. A source whose integration no longer resolves is
// an error naming it. A deleted ticket is *trackerport.ErrNotApplicable.
func (r *Resolver) TicketTracker(ctx context.Context, ticketID string) (trackerport.TicketWriter, string, error) {
	t, err := r.conf.GetTicket(ctx, ticketID)
	if errors.Is(err, confstore.ErrNotFound) {
		return nil, "", &trackerport.ErrNotApplicable{Key: ticketID, Reason: "the ticket was deleted"}
	}
	if err != nil {
		return nil, "", err
	}
	if t.Internal() {
		return internaltracker.New(r.conf), t.TrackerKey(), nil
	}
	w, err := r.TicketWriter(ctx, t.SourceID)
	if errors.Is(err, confstore.ErrNotFound) || errors.Is(err, resolution.ErrUnresolvable) {
		return nil, "", fmt.Errorf("ticket %s is %s of %s integration %s, which no longer resolves (%w)",
			t.ID, t.SourceKey, t.SourceKind, t.SourceID, err)
	}
	if err != nil {
		return nil, "", err
	}
	if r.Live != nil {
		w = r.Live.Writer(t.SourceID, w)
	}
	return w, t.TrackerKey(), nil
}

// TicketSourceKind names an integration's vendor ("jira") for the provenance
// stamped on a ticket record.
func (r *Resolver) TicketSourceKind(ctx context.Context, id string) (string, error) {
	in, _, err := r.ticketSourceKind(ctx, id)
	if err != nil {
		return "", err
	}
	return in.Kind, nil
}

func (r *Resolver) ticketSourceKind(ctx context.Context, id string) (confstore.Integration, kinds.TicketSourceKind, error) {
	in, err := r.integration(ctx, id, confstore.PortTicketSource)
	if err != nil {
		return confstore.Integration{}, nil, err
	}
	if in.Kind == confstore.KindInternal {
		return confstore.Integration{}, nil, fmt.Errorf("integration %s is the internal tracker: its tickets are rows, not an adapter's", in.Name)
	}
	tk, err := r.reg.TicketSource(in.Kind)
	if err != nil {
		return confstore.Integration{}, nil, unresolvable(err)
	}
	return in, tk, nil
}

// ListModels serves the flow editor's model browser for a harness
// integration: the exact `provider/model` strings flows may use, given the
// harness's configured auth. Engine-side; Models must not touch the envp.
func (r *Resolver) ListModels(ctx context.Context, id string) ([]kinds.ModelInfo, error) {
	in, err := r.conf.GetIntegration(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Port != confstore.PortHarness {
		return nil, fmt.Errorf("integration %s is port %s; model listing needs a harness", in.Name, in.Port)
	}
	hk, err := r.reg.Harness(in.Kind)
	if err != nil {
		return nil, err
	}
	cfg := kindConfig(in)
	cfg.Credentials = r.credentials(ctx, in)
	h, err := hk.New(cfg, nil)
	if err != nil {
		return nil, err
	}
	return h.Models(ctx)
}

// PersonHarnesses are person's own harness integrations, by kind: what the
// assistant may run on (docs/plans/assistant-plan.md, decision 1: the caller's
// own, never a workshop owner's).
func (r *Resolver) PersonHarnesses(ctx context.Context, person string) ([]confstore.Integration, error) {
	all, err := r.conf.ListIntegrations(ctx, person)
	if err != nil {
		return nil, err
	}
	var out []confstore.Integration
	for _, in := range all {
		if in.Port == confstore.PortHarness && in.UserID == person {
			out = append(out, in)
		}
	}
	return out, nil
}

// PersonHarness opens one of person's own harness integrations for the
// assistant, its files written through envp (a session's home; nil when
// only its models and domains are wanted). Another person's integration
// is not found.
func (r *Resolver) PersonHarness(ctx context.Context, person, id string, envp envport.EnvProvisioner) (kinds.Harness, error) {
	in, err := r.conf.GetIntegration(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.UserID != person || in.Port != confstore.PortHarness {
		return nil, fmt.Errorf("harness integration %s: %w", id, confstore.ErrNotFound)
	}
	hk, err := r.reg.Harness(in.Kind)
	if err != nil {
		return nil, err
	}
	cfg := kindConfig(in)
	cfg.Credentials = r.credentials(ctx, in)
	return hk.New(cfg, envp)
}

var _ resolution.Resolver = (*Resolver)(nil)

// services is the project's services as the engine runs them, health
// durations defaulted.
func services(in []confstore.ServiceConfig) []resolution.Service {
	out := make([]resolution.Service, 0, len(in))
	for _, s := range in {
		sv := resolution.Service{Name: s.Name, Description: s.Description, Start: s.Start, Stop: s.Stop,
			Health: resolution.ServiceHealth{HTTP: s.Health.HTTP, TCP: s.Health.TCP, Command: s.Health.Command,
				Timeout: s.Health.TimeoutOr(), Interval: s.Health.IntervalOr()}}
		for _, p := range s.Ports {
			sv.Ports = append(sv.Ports, resolution.ServicePort{Port: p.Port, Label: p.Label, Path: p.Path, Protocol: p.Protocol})
		}
		out = append(out, sv)
	}
	return out
}
