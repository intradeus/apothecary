package confstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"apothecary/internal/flow"
	"apothecary/internal/flow/builtin"
	"apothecary/internal/platform/secrets"
	"apothecary/internal/project/branchname"
)

// Service seals/opens secrets, stamps ids/timestamps and validates writes.
// It is the only path to the DB for the API, the resolver, import-config
// and dev seeding.
type Service struct {
	db  DB
	key secrets.Key

	// KindValid reports whether (port, kind) is registered; nil accepts any
	// (unit tests). Wired to the kinds registry at serve time.
	KindValid func(port, kind string) bool
	// Skillsets says whose a skillset is and its name, for a
	// configuration's check; nil leaves skillsets unchecked (unit tests).
	// Wired to the skill store at serve time.
	Skillsets SkillsetOwner
	// Notices hears statuses and types a tracker added; nil = silent.
	Notices TrackerListNotices

	now   func() time.Time
	newID func() string
}

func New(db DB, key secrets.Key) *Service {
	return &Service{
		db:    db,
		key:   key,
		now:   time.Now,
		newID: func() string { return ulid.Make().String() },
	}
}

// DB exposes the raw store (resolver needs reads without re-validation).
func (s *Service) DB() DB { return s.db }

// invalidError is-matches ErrInvalid without polluting the message.
type invalidError struct{ msg string }

func (e invalidError) Error() string         { return e.msg }
func (invalidError) Is(target error) bool    { return target == ErrInvalid }
func invalidf(format string, a ...any) error { return invalidError{fmt.Sprintf(format, a...)} }

// maskPrefix matches secrets.Mask output. Masked placeholders round-tripped
// from a GET must never be accepted as secret values — they would silently
// replace the real credential.
const maskPrefix = "••••"

// --- integrations -----------------------------------------------------------

func (s *Service) CreateIntegration(ctx context.Context, in Integration) (Integration, error) {
	if in.Kind == KindInternal {
		return Integration{}, invalidf("integration: the internal tracker is built in — every user has exactly one, made for them")
	}
	if err := s.validateIntegration(ctx, &in); err != nil {
		return Integration{}, err
	}
	in.ID = s.newID()
	in.CreatedAt = s.now().UTC()
	in.UpdatedAt = in.CreatedAt
	sealed, err := secrets.Seal(s.key, in.Secrets)
	if err != nil {
		return Integration{}, err
	}
	if err := s.db.UpsertIntegration(ctx, StoredIntegration{
		ID: in.ID, UserID: in.UserID, Port: in.Port, Kind: in.Kind, Name: in.Name,
		Config: in.Config, Sealed: sealed,
		CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt,
	}); err != nil {
		return Integration{}, err
	}
	return in, nil
}

// InstanceOwner owns what belongs to the instance rather than to a person:
// its provisioner. No account has this id, so no one reaches the row through
// the per-person integration routes; an admin edits it through the
// instance's own (System → Provisioner).
const InstanceOwner = ""

// EnsureProvisioner gives the instance a provisioner of kind kind, every
// field empty, when it has none — what a deployment that knows its own
// sandbox host (Kubernetes, from its APOTHECARY_K8S_* settings) runs at boot,
// so a fresh install can run a workspace without a form. The integration
// made is returned, or the zero value when there was one already.
func (s *Service) EnsureProvisioner(ctx context.Context, kind, name string) (Integration, error) {
	if _, err := s.InstanceProvisioner(ctx); !errors.Is(err, ErrNotFound) {
		return Integration{}, err
	}
	return s.CreateIntegration(ctx, Integration{UserID: InstanceOwner, Port: PortProvisioner, Kind: kind, Name: name,
		Config: map[string]any{}, Secrets: map[string]string{}})
}

// InstanceProvisioner is the instance's provisioner: where every workshop's
// workspaces are built unless it names another. ErrNotFound when the
// instance has none yet.
func (s *Service) InstanceProvisioner(ctx context.Context) (Integration, error) {
	rows, err := s.db.ListIntegrations(ctx, InstanceOwner)
	if err != nil {
		return Integration{}, err
	}
	for _, r := range rows {
		if r.Port == PortProvisioner && r.UserID == InstanceOwner {
			return s.open(r)
		}
	}
	return Integration{}, fmt.Errorf("the instance's provisioner: %w", ErrNotFound)
}

// UpdateIntegration applies the §3 write semantics: config replaces whole;
// secretPatch merges — keys present replace, "" deletes, absent keep. Port
// and kind are immutable.
func (s *Service) UpdateIntegration(ctx context.Context, id, name string, config map[string]any, secretPatch map[string]string) (Integration, error) {
	cur, err := s.GetIntegration(ctx, id)
	if err != nil {
		return Integration{}, err
	}
	if name != "" {
		cur.Name = name
	}
	if config != nil {
		cur.Config = config
	}
	for k, v := range secretPatch {
		if v == "" {
			delete(cur.Secrets, k)
		} else {
			cur.Secrets[k] = v
		}
	}
	if err := s.validateIntegration(ctx, &cur); err != nil {
		return Integration{}, err
	}
	cur.UpdatedAt = s.now().UTC()
	sealed, err := secrets.Seal(s.key, cur.Secrets)
	if err != nil {
		return Integration{}, err
	}
	if err := s.db.UpsertIntegration(ctx, StoredIntegration{
		ID: cur.ID, UserID: cur.UserID, Port: cur.Port, Kind: cur.Kind, Name: cur.Name,
		Config: cur.Config, Sealed: sealed,
		CreatedAt: cur.CreatedAt, UpdatedAt: cur.UpdatedAt,
	}); err != nil {
		return Integration{}, err
	}
	return cur, nil
}

// IntegrationConfig is an integration's stored config alone — its secrets
// are not opened.
func (s *Service) IntegrationConfig(ctx context.Context, id string) (map[string]any, error) {
	r, err := s.db.GetIntegration(ctx, id)
	if err != nil {
		return nil, err
	}
	return r.Config, nil
}

func (s *Service) GetIntegration(ctx context.Context, id string) (Integration, error) {
	r, err := s.db.GetIntegration(ctx, id)
	if err != nil {
		return Integration{}, err
	}
	return s.open(r)
}

// GetIntegrationSealed is an integration with its secrets left unopened
// (nil): its kind, name and config, for what is shown of it beyond its
// owner — a key that no longer opens them does not hide it.
func (s *Service) GetIntegrationSealed(ctx context.Context, id string) (Integration, error) {
	r, err := s.db.GetIntegration(ctx, id)
	if err != nil {
		return Integration{}, err
	}
	return Integration{ID: r.ID, UserID: r.UserID, Port: r.Port, Kind: r.Kind, Name: r.Name, Config: r.Config,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}, nil
}

// ListIntegrations is one user's integrations ("" = everyone's, for the
// daemon's own passes).
func (s *Service) ListIntegrations(ctx context.Context, userID string) ([]Integration, error) {
	rows, err := s.db.ListIntegrations(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Integration, 0, len(rows))
	for _, r := range rows {
		in, err := s.open(r)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

// DeleteIntegration removes an integration nothing references (the DB
// refuses one a workshop uses, as its ticket source too). The internal
// tracker is never deleted: every internal ticket lives on it.
func (s *Service) DeleteIntegration(ctx context.Context, id string) error {
	r, err := s.db.GetIntegration(ctx, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err == nil && r.Kind == KindInternal {
		return invalidf("integration %s: the internal tracker is built in and cannot be deleted", r.Name)
	}
	return s.db.DeleteIntegration(ctx, id)
}

func (s *Service) open(r StoredIntegration) (Integration, error) {
	sec, err := secrets.Open(s.key, r.Sealed)
	if err != nil {
		return Integration{}, fmt.Errorf("integration %s (%s/%s): %w", r.ID, r.Port, r.Kind, err)
	}
	cfg := r.Config
	if cfg == nil {
		cfg = map[string]any{}
	}
	return Integration{
		ID: r.ID, UserID: r.UserID, Port: r.Port, Kind: r.Kind, Name: r.Name,
		Config: cfg, Secrets: sec,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}, nil
}

func (s *Service) validateIntegration(ctx context.Context, in *Integration) error {
	if strings.TrimSpace(in.Name) == "" {
		return invalidf("integration: name is required")
	}
	ok := false
	for _, p := range ValidPorts {
		if in.Port == p {
			ok = true
		}
	}
	if !ok {
		return invalidf("integration: port must be one of %v, got %q", ValidPorts, in.Port)
	}
	if in.Kind == "" {
		return invalidf("integration: kind is required")
	}
	// The internal tracker is no registered kind: nothing builds an adapter
	// for it, and it holds no credential.
	if in.Kind == KindInternal && len(in.Secrets) > 0 {
		return invalidf("integration: the internal tracker holds no secrets")
	}
	if in.Kind != KindInternal && s.KindValid != nil && !s.KindValid(in.Port, in.Kind) {
		return invalidf("integration: unknown kind %q for port %s", in.Kind, in.Port)
	}
	if in.Config == nil {
		in.Config = map[string]any{}
	}
	if in.Secrets == nil {
		in.Secrets = map[string]string{}
	}
	for k, v := range in.Secrets {
		if strings.HasPrefix(v, maskPrefix) {
			return invalidf("integration: secret %q is a masked placeholder — send the real value, or omit the key to keep the stored one", k)
		}
	}
	if in.Port == PortHarness {
		// A harness holds no credential of its own: it references the
		// owner's provider credentials (docs/plans/model-providers-plan.md).
		if len(in.Secrets) > 0 {
			return invalidf("integration: a harness holds no secrets — reference provider credentials (credential_ids) instead")
		}
		return s.validateCredentialRefs(ctx, in)
	}
	return nil
}

// --- projects ---------------------------------------------------------------

// CreateProject saves a new workshop. Its ticket source defaults to the
// owner's internal tracker.
func (s *Service) CreateProject(ctx context.Context, p Project) (Project, error) {
	if p.ProvisionerID == "" {
		in, err := s.InstanceProvisioner(ctx)
		if errors.Is(err, ErrNotFound) {
			return Project{}, invalidf("project: the instance has no provisioner yet — an admin sets it in System → Provisioner")
		}
		if err != nil {
			return Project{}, err
		}
		p.ProvisionerID = in.ID
	}
	if p.TicketSourceID == "" {
		in, err := s.InternalTracker(ctx, p.UserID)
		if err != nil {
			return Project{}, err
		}
		p.TicketSourceID = in.ID
	}
	if err := s.validateProject(ctx, &p); err != nil {
		return Project{}, err
	}
	p.ID = s.newID()
	p.CreatedAt = s.now().UTC()
	p.UpdatedAt = p.CreatedAt
	if err := s.db.UpsertProject(ctx, p); err != nil {
		return Project{}, err
	}
	return p, nil
}

func (s *Service) UpdateProject(ctx context.Context, id string, upd Project) (Project, error) {
	cur, err := s.db.GetProject(ctx, id)
	if err != nil {
		return Project{}, err
	}
	upd.ID = cur.ID
	upd.UserID = cur.UserID // ownership never changes through an edit
	upd.CreatedAt = cur.CreatedAt
	if upd.TicketSourceID == "" {
		upd.TicketSourceID = cur.TicketSourceID
	}
	if upd.ProvisionerID == "" {
		upd.ProvisionerID = cur.ProvisionerID
	}
	if err := s.validateProject(ctx, &upd); err != nil {
		return Project{}, err
	}
	upd.UpdatedAt = s.now().UTC()
	if err := s.db.UpsertProject(ctx, upd); err != nil {
		return Project{}, err
	}
	return upd, nil
}

func (s *Service) GetProject(ctx context.Context, id string) (Project, error) {
	return s.db.GetProject(ctx, id)
}

// GetProjectByName finds a user's project by name; userID "" matches any
// owner (the CLI, dev seeding).
func (s *Service) GetProjectByName(ctx context.Context, userID, name string) (Project, error) {
	return s.db.GetProjectByName(ctx, userID, name)
}

// ListProjects is one user's projects ("" = everyone's, for the daemon's
// own passes).
func (s *Service) ListProjects(ctx context.Context, userID string) ([]Project, error) {
	return s.db.ListProjects(ctx, userID)
}

func (s *Service) DeleteProject(ctx context.Context, id string) error {
	return s.db.DeleteProject(ctx, id)
}

// sameOwner reports whether a referenced row belongs to the referrer's
// owner (an ownerless pair — dev seeding, tests — counts as one person's).
func sameOwner(have, want string) bool { return have == want }

// repoNameRe is the shape of an extra repo's name: it is a directory name
// under ~/repos and a token in flows and prompts.
var repoNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// RepoNameFromURL derives a checkout name from a repo URL: the last path
// segment, without .git, lowercased, with anything unusual folded to '-'.
func RepoNameFromURL(u string) string {
	u = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(u), "/"), ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(u) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// RepoURLHasPassword reports whether a repository URL embeds a password
// (https://user:token@host/…). An ssh-style git@host:path has a user, no
// password, and is fine.
func RepoURLHasPassword(raw string) bool {
	if u, err := url.Parse(raw); err == nil {
		if u.User == nil {
			return false
		}
		_, ok := u.User.Password()
		return ok
	}
	_, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return false
	}
	authority, _, _ := strings.Cut(rest, "/")
	at := strings.LastIndexByte(authority, '@')
	return at >= 0 && strings.Contains(authority[:at], ":")
}

func (s *Service) validateProject(ctx context.Context, p *Project) error {
	if strings.TrimSpace(p.Name) == "" {
		return invalidf("project: name is required")
	}
	if p.Repo.URL == "" {
		return invalidf("project: repo.url is required")
	}
	if RepoURLHasPassword(p.Repo.URL) {
		return invalidf("project: repo.url must not embed credentials — the repository integration supplies the login")
	}
	if p.Repo.DefaultBranch == "" {
		p.Repo.DefaultBranch = "main"
	}
	// The agent guide is optional: empty means none, never an implicit AGENTS.md.
	p.Repo.AgentsMDPath = strings.TrimSpace(p.Repo.AgentsMDPath)
	p.Repo.BranchFormat = strings.TrimSpace(p.Repo.BranchFormat)
	if p.Repo.BranchFormat == "" {
		p.Repo.BranchFormat = branchname.Default
	}
	if err := branchname.Validate(p.Repo.BranchFormat); err != nil {
		return invalidf("project: repo.branch_format: %v", err)
	}
	seen := map[string]bool{"repo": true} // the primary's own checkout dir
	for i := range p.Repos {
		r := &p.Repos[i]
		r.URL = strings.TrimSpace(r.URL)
		if r.URL == "" {
			return invalidf("project: repos[%d]: url is required", i)
		}
		if RepoURLHasPassword(r.URL) {
			return invalidf("project: repos[%d]: url must not embed credentials — the repository integration supplies the login", i)
		}
		if r.Name == "" {
			r.Name = RepoNameFromURL(r.URL)
		}
		if !repoNameRe.MatchString(r.Name) {
			return invalidf("project: repos[%d]: name %q must be a slug (lowercase letters, digits, - and _)", i, r.Name)
		}
		if seen[r.Name] {
			return invalidf("project: repos[%d]: name %q is already used by another repository", i, r.Name)
		}
		seen[r.Name] = true
		if r.DefaultBranch == "" {
			r.DefaultBranch = "main"
		}
		r.Locator = strings.TrimSpace(r.Locator)
	}
	if p.Commands == nil {
		p.Commands = map[string]string{}
	}
	if err := validateServices(p.Workspace.Services); err != nil {
		return err
	}
	if err := validateEnv(&p.Workspace); err != nil {
		return err
	}
	if err := validateDefinition(&p.Workspace); err != nil {
		return err
	}
	if err := validateCaches(&p.Workspace); err != nil {
		return err
	}
	refs := []struct{ id, port, field string }{
		{p.RepoAccountID, PortRepository, "repo_account_id"},
		{p.ProvisionerID, PortProvisioner, "provisioner_id"},
		{p.TicketSourceID, PortTicketSource, "ticket_source_id"},
	}
	for _, r := range refs {
		if r.id == "" {
			return invalidf("project: %s is required", r.field)
		}
		in, err := s.db.GetIntegration(ctx, r.id)
		// The instance's provisioner is everyone's to build on.
		mine := err == nil && (sameOwner(in.UserID, p.UserID) || (r.port == PortProvisioner && in.UserID == InstanceOwner))
		if errors.Is(err, ErrNotFound) || (err == nil && !mine) {
			// A dangling reference on a write is a validation failure (400),
			// not a 404 on the project route. Someone else's integration is
			// dangling too: a person's credentials are theirs alone.
			return invalidf("project: %s: integration %s: %v", r.field, r.id, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("project: %s: %w", r.field, err)
		}
		if in.Port != r.port {
			return invalidf("project: %s references %s integration %q, need port %s", r.field, in.Port, in.Name, r.port)
		}
	}
	// The project owns a SET of available harness integrations, no default:
	// the flow names the harness kind. At least one is required (a project
	// with no harness can run no agent stage); at most one per kind, so a
	// flow's `harness: <kind>` maps to exactly one integration.
	seenID := map[string]bool{}
	seenKind := map[string]string{} // kind -> integration name, for the error
	norm := make([]string, 0, len(p.HarnessIDs))
	for _, id := range p.HarnessIDs {
		if id == "" || seenID[id] {
			continue
		}
		seenID[id] = true
		in, err := s.db.GetIntegration(ctx, id)
		if errors.Is(err, ErrNotFound) || (err == nil && !sameOwner(in.UserID, p.UserID)) {
			return invalidf("project: harness_ids: integration %s: %v", id, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("project: harness_ids: %w", err)
		}
		if in.Port != PortHarness {
			return invalidf("project: harness_ids references %s integration %q, need port %s", in.Port, in.Name, PortHarness)
		}
		if other, dup := seenKind[in.Kind]; dup {
			return invalidf("project: harness_ids has two %q harnesses (%q and %q); the set allows one per kind", in.Kind, other, in.Name)
		}
		seenKind[in.Kind] = in.Name
		norm = append(norm, id)
	}
	if len(norm) == 0 {
		return invalidf("project: harness_ids is required (at least one harness integration)")
	}
	p.HarnessIDs = norm
	return nil
}

// --- flows ------------------------------------------------------------------

// ReservedFlowNames are names no saved flow may take: the library's routes
// put them beside /api/flows/{name}.
var ReservedFlowNames = []string{"schema", "validate"}

// SaveFlow validates the YAML through the flow parser (line-precise errors
// travel to the API verbatim, §7) and upserts current + immutable version in
// userID's library. The document's name must match the addressed name —
// names are ids. layout is the graph editor's display metadata (DESIGN3
// §2.2): nil keeps the stored one (a YAML-tab edit must not wipe node
// positions), non-nil replaces it; it never influences the hash or versions.
// A built-in's name is allowed: the saved flow shadows the built-in in every
// workshop of userID.
func (s *Service) SaveFlow(ctx context.Context, userID, name, yamlSrc string, layout json.RawMessage) (FlowRow, error) {
	if slices.Contains(ReservedFlowNames, name) {
		return FlowRow{}, invalidf("flow name %q is reserved", name)
	}
	f, err := flow.Parse(name, []byte(yamlSrc))
	if err != nil {
		return FlowRow{}, invalidf("%v", err)
	}
	if f.Name != name {
		return FlowRow{}, invalidf("flow document is named %q but addressed as %q — names are immutable ids (create a new flow to rename)", f.Name, name)
	}
	if len(layout) > 0 && !json.Valid(layout) {
		return FlowRow{}, invalidf("flow %s: layout is not valid JSON", name)
	}
	row := FlowRow{UserID: userID, Name: name, YAML: yamlSrc, Hash: f.Hash,
		Layout: layout, UpdatedAt: s.now().UTC()}
	if err := s.db.UpsertFlow(ctx, row); err != nil {
		return FlowRow{}, err
	}
	if len(layout) == 0 {
		// Reflect the kept layout back to the caller.
		if cur, err := s.db.GetFlow(ctx, userID, name); err == nil {
			row.Layout = cur.Layout
		}
	}
	return row, nil
}

// CopyFlow copies a flow of userID's library — or a built-in, which is how
// one is adopted for editing — to a new name in the library. The copy is a
// new document with its own history: editing it never reaches back.
// Copying onto a name the library already has is refused rather than
// replacing that flow.
func (s *Service) CopyFlow(ctx context.Context, userID, fromName, toName string) (FlowRow, error) {
	if toName == "" {
		toName = fromName
	}
	yamlSrc, err := s.flowText(ctx, userID, fromName)
	if err != nil {
		return FlowRow{}, err
	}
	if _, err := s.db.GetFlow(ctx, userID, toName); err == nil {
		return FlowRow{}, fmt.Errorf("flow %q already exists in your library: %w", toName, ErrConflict)
	} else if !errors.Is(err, ErrNotFound) {
		return FlowRow{}, err
	}
	if toName != fromName {
		if yamlSrc, err = flow.Rename(yamlSrc, toName); err != nil {
			return FlowRow{}, invalidf("%v", err)
		}
	}
	return s.SaveFlow(ctx, userID, toName, yamlSrc, nil)
}

// flowText reads a flow's YAML from userID's library, falling back to the
// built-in of that name — the same layering the engine resolves through.
func (s *Service) flowText(ctx context.Context, userID, name string) (string, error) {
	row, err := s.db.GetFlow(ctx, userID, name)
	if err == nil {
		return row.YAML, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return "", err
	}
	if src, ok := builtin.FlowYAML(name); ok {
		return src, nil
	}
	return "", err
}

// ProjectFlowText is the YAML of the flow name as the project runs it: its
// owner's, else the built-in.
func (s *Service) ProjectFlowText(ctx context.Context, projectID, name string) (string, error) {
	p, err := s.db.GetProject(ctx, projectID)
	if err != nil {
		return "", err
	}
	return s.flowText(ctx, p.UserID, name)
}

// ParsedFlow is the project's flow name as a run would start it — its
// owner's document, else the built-in of that name — parsed. A document that
// does not parse is an invalid request, not a missing flow.
func (s *Service) ParsedFlow(ctx context.Context, projectID, name string) (*flow.Flow, error) {
	src, err := s.ProjectFlowText(ctx, projectID, name)
	if err != nil {
		return nil, err
	}
	f, err := flow.Parse(name, []byte(src))
	if err != nil {
		return nil, invalidf("flow %q does not parse: %v", name, err)
	}
	return f, nil
}

// GetFlow is a saved flow of userID's library (ErrNotFound for a built-in
// nobody saved).
func (s *Service) GetFlow(ctx context.Context, userID, name string) (FlowRow, error) {
	return s.db.GetFlow(ctx, userID, name)
}

// ListFlows returns userID's library, or every person's when userID is empty
// (the daemon's usage count).
func (s *Service) ListFlows(ctx context.Context, userID string) ([]FlowRow, error) {
	return s.db.ListFlows(ctx, userID)
}

// DeleteFlow removes userID's document (DB.DeleteFlow says when it may):
// with a built-in of the name underneath, it is the reset to the built-in,
// and the configurations that named it run on that.
func (s *Service) DeleteFlow(ctx context.Context, userID, name string) error {
	return s.db.DeleteFlow(ctx, userID, name)
}

func (s *Service) FlowVersions(ctx context.Context, userID, name string) ([]FlowVersion, error) {
	return s.db.ListFlowVersions(ctx, userID, name)
}

// FlowVersion is one version of userID's flow by content hash: a saved one,
// else the built-in of that hash. A run started on a built-in nobody saved
// is pinned to its hash, which was never written to the database (the
// engine's source resolves it the same way: builtin.FlowSource).
func (s *Service) FlowVersion(ctx context.Context, userID, hash string) (FlowVersion, error) {
	v, err := s.db.GetFlowVersion(ctx, userID, hash)
	if !errors.Is(err, ErrNotFound) {
		return v, err
	}
	if bv, ok := BuiltinVersion(hash); ok {
		bv.UserID = userID
		return bv, nil
	}
	return v, err
}

// BuiltinVersion is the built-in flow of that content hash, if one is.
func BuiltinVersion(hash string) (FlowVersion, bool) {
	for _, name := range builtin.FlowNames() {
		if f := builtin.Flow(name); f != nil && f.Hash == hash {
			src, _ := builtin.FlowYAML(name)
			return FlowVersion{Hash: hash, Name: name, YAML: src}, true
		}
	}
	return FlowVersion{}, false
}
