package confstore

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"apothecary/internal/flow/builtin"
	"apothecary/internal/ports/trackerport"
)

// Mem is the in-memory DB used by unit tests and httpapi tests, held to
// pgstore's behaviour by the conftest contract. Delete rules that depend on
// runs are injectable hooks (the SQL implementation queries the runs
// projection instead).
type Mem struct {
	mu           sync.Mutex
	integrations map[string]StoredIntegration
	projects     map[string]Project
	tickets      map[string]Ticket
	flows        map[string]FlowRow
	statuses     map[string]TrackerStatus
	types        map[string]TrackerType
	comments     map[string]TicketComment
	links        map[string]TicketLink      // ticketID \x00 url
	tktVersions  map[string][]TicketVersion // by ticket, oldest first
	versions     map[string]FlowVersion
	configs      map[string]Configuration
	defaults     map[string]ConfigurationDefault // project \x00 kind \x00 type
	automations  map[string]Automation
	secrets      map[string]StoredProjectSecret // flowKey(project, name)
	settings     map[string]string
	credentials  map[string]ProviderCredential
	members      map[string]Member // flowKey(project, user)
	views        map[string]View

	// BlockingRuns lists non-archived runs of a project (blocks project
	// deletion); nil = none.
	BlockingRuns func(projectID string) []string
	// FlowPinnedBy lists non-terminal runs of an owner's workshops pinning
	// a flow name; nil = none.
	FlowPinnedBy func(userID, flowName string) []string
}

func NewMem() *Mem {
	return &Mem{
		members:      map[string]Member{},
		integrations: map[string]StoredIntegration{},
		projects:     map[string]Project{},
		tickets:      map[string]Ticket{},
		flows:        map[string]FlowRow{},
		statuses:     map[string]TrackerStatus{},
		types:        map[string]TrackerType{},
		comments:     map[string]TicketComment{},
		links:        map[string]TicketLink{},
		tktVersions:  map[string][]TicketVersion{},
		versions:     map[string]FlowVersion{},
		configs:      map[string]Configuration{},
		defaults:     map[string]ConfigurationDefault{},
		automations:  map[string]Automation{},
		secrets:      map[string]StoredProjectSecret{},
		settings:     map[string]string{},
		views:        map[string]View{},
		credentials:  map[string]ProviderCredential{},
	}
}

// A row as its table holds it and hands it back. stored* runs on the way in
// and on the way out, so a caller sees what Postgres would show it and shares
// no memory with the store.

// viaJSON is v as a jsonb column reads back: numbers are float64, a []string
// is a []any, an empty omitempty slice is gone.
func viaJSON[T any](v T) (T, error) {
	var out T
	raw, err := json.Marshal(v)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// pgTime is t as a timestamptz keeps it: pgx truncates to the microsecond.
func pgTime(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

func pgTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := pgTime(*t)
	return &v
}

func storedIntegration(r StoredIntegration) (StoredIntegration, error) {
	cfg, err := viaJSON(r.Config)
	if err != nil {
		return r, err
	}
	r.Config = cfg
	r.Sealed = append([]byte{}, r.Sealed...)
	r.CreatedAt, r.UpdatedAt = pgTime(r.CreatedAt), pgTime(r.UpdatedAt)
	return r, nil
}

// readIntegration can't fail: the row went through storedIntegration to get in.
func readIntegration(r StoredIntegration) StoredIntegration {
	r, _ = storedIntegration(r)
	return r
}

func storedProject(p Project) Project {
	p.HarnessIDs = append([]string{}, p.HarnessIDs...)
	p.Repos = append([]ExtraRepo{}, p.Repos...)
	p.Commands = maps.Clone(p.Commands)
	p.Workspace, _ = viaJSON(p.Workspace) // plain data: can't fail
	p.CreatedAt, p.UpdatedAt = pgTime(p.CreatedAt), pgTime(p.UpdatedAt)
	return p
}

func storedTicket(t Ticket) Ticket {
	// Parity with the labels text[] column: empty reads back as none.
	if len(t.Labels) == 0 {
		t.Labels = nil
	}
	t.Labels = slices.Clone(t.Labels)
	t.StatusChangedAt = pgTimePtr(t.StatusChangedAt)
	t.CreatedAt, t.UpdatedAt = pgTime(t.CreatedAt), pgTime(t.UpdatedAt)
	return t
}

func storedFlow(r FlowRow) FlowRow {
	if len(r.Layout) == 0 {
		r.Layout = nil
	}
	r.Layout = slices.Clone(r.Layout)
	r.UpdatedAt = pgTime(r.UpdatedAt)
	return r
}

// storedConfiguration: params as the jsonb column reads back (never nil),
// the skillset rows in position order (none reads back as none).
func storedConfiguration(c Configuration) Configuration {
	c.Params = maps.Clone(c.Params)
	if c.Params == nil {
		c.Params = map[string]string{}
	}
	c.Skillsets = slices.Clone(c.Skillsets)
	if len(c.Skillsets) == 0 {
		c.Skillsets = nil
	}
	c.CreatedAt, c.UpdatedAt = pgTime(c.CreatedAt), pgTime(c.UpdatedAt)
	return c
}

func storedSecret(sec StoredProjectSecret) StoredProjectSecret {
	sec.Sealed = slices.Clone(sec.Sealed)
	sec.UpdatedAt = pgTime(sec.UpdatedAt)
	return sec
}

func storedAutomation(a Automation) Automation {
	a.LastPolledAt, a.LastFiredAt = pgTimePtr(a.LastPolledAt), pgTimePtr(a.LastFiredAt)
	a.CreatedAt, a.UpdatedAt = pgTime(a.CreatedAt), pgTime(a.UpdatedAt)
	return a
}

func storedCredential(c ProviderCredential) ProviderCredential {
	c.Sealed = append([]byte{}, c.Sealed...)
	c.CreatedAt, c.UpdatedAt = pgTime(c.CreatedAt), pgTime(c.UpdatedAt)
	return c
}

func (m *Mem) UpsertIntegration(_ context.Context, r StoredIntegration) error {
	r, err := storedIntegration(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with the pg upsert: owner, port, kind and created_at are set at
	// insert, so the stored ones are what a rename conflicts on.
	if old, ok := m.integrations[r.ID]; ok {
		r.UserID, r.Port, r.Kind, r.CreatedAt = old.UserID, old.Port, old.Kind, old.CreatedAt
	}
	for _, x := range m.integrations {
		if x.UserID == r.UserID && x.Port == r.Port && x.Name == r.Name && x.ID != r.ID {
			return fmt.Errorf("integration %s/%s: %w", r.Port, r.Name, ErrConflict)
		}
	}
	m.integrations[r.ID] = r
	return nil
}

func (m *Mem) GetIntegration(_ context.Context, id string) (StoredIntegration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.integrations[id]
	if !ok {
		return StoredIntegration{}, notFound("integration", id)
	}
	return readIntegration(r), nil
}

func (m *Mem) ListIntegrations(_ context.Context, userID string) ([]StoredIntegration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []StoredIntegration
	for _, r := range m.integrations {
		if userID == "" || r.UserID == userID {
			out = append(out, readIntegration(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Mem) DeleteIntegration(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteIntegration(id)
}

// deleteIntegration is DeleteIntegration under m.mu.
func (m *Mem) deleteIntegration(id string) error {
	// Parity with pg: references first, so a harness id nothing stands behind
	// still reads as referenced.
	var refs []string
	for _, p := range m.projects {
		if p.RepoAccountID == id || p.ProvisionerID == id || p.TicketSourceID == id || slices.Contains(p.HarnessIDs, id) {
			refs = append(refs, p.Name)
		}
	}
	if len(refs) > 0 {
		sort.Strings(refs)
		return fmt.Errorf("integration %s is used by project(s) %s: %w", id, strings.Join(refs, ", "), ErrReferenced)
	}
	if _, ok := m.integrations[id]; !ok {
		return notFound("integration", id)
	}
	// Parity with the lists' cascade meeting the tickets' FKs: a ticket in
	// one of its statuses holds it; a ticket of one of its types loses the
	// type (tickets.source_id has no FK: the records stay).
	for _, t := range m.tickets {
		if m.statuses[t.StatusID].IntegrationID == id {
			return fmt.Errorf("integration %s: %w", id, ErrReferenced)
		}
	}
	for tid, t := range m.tickets {
		if t.TypeID != "" && m.types[t.TypeID].IntegrationID == id {
			t.TypeID = ""
			m.tickets[tid] = t
		}
	}
	delete(m.integrations, id)
	maps.DeleteFunc(m.statuses, func(_ string, s TrackerStatus) bool { return s.IntegrationID == id })
	maps.DeleteFunc(m.types, func(_ string, t TrackerType) bool { return t.IntegrationID == id })
	return nil
}

func (m *Mem) UpsertProject(_ context.Context, p Project) error {
	p = storedProject(p)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with pg, in its order: the unique index fires on the write, the
	// FKs after it.
	// The owner and created_at are set at insert, so the stored owner is what
	// a rename conflicts on.
	if old, ok := m.projects[p.ID]; ok {
		p.UserID, p.CreatedAt = old.UserID, old.CreatedAt
	}
	for _, x := range m.projects {
		if x.UserID == p.UserID && x.Name == p.Name && x.ID != p.ID {
			return fmt.Errorf("project %s: %w", p.Name, ErrConflict)
		}
	}
	for _, id := range []string{p.RepoAccountID, p.ProvisionerID, p.TicketSourceID} {
		if _, ok := m.integrations[id]; !ok {
			return fmt.Errorf("project %s references a missing flow or integration: %w", p.Name, ErrInvalid)
		}
	}
	m.projects[p.ID] = p
	return nil
}

func (m *Mem) GetProject(_ context.Context, id string) (Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[id]
	if !ok {
		return Project{}, notFound("project", id)
	}
	return storedProject(p), nil
}

func (m *Mem) GetProjectByName(_ context.Context, userID, name string) (Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with pg's ORDER BY created_at LIMIT 1: "" can match several owners.
	var found *Project
	for _, p := range m.projects {
		if p.Name != name || (userID != "" && p.UserID != userID) {
			continue
		}
		if found == nil || p.CreatedAt.Before(found.CreatedAt) ||
			(p.CreatedAt.Equal(found.CreatedAt) && p.ID < found.ID) {
			found = &p
		}
	}
	if found == nil {
		return Project{}, notFound("project", name)
	}
	return storedProject(*found), nil
}

func (m *Mem) ListProjects(_ context.Context, userID string) ([]Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Project
	for _, p := range m.projects {
		if userID == "" || p.UserID == userID {
			out = append(out, storedProject(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Mem) DeleteProject(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.BlockingRuns != nil {
		if runs := m.BlockingRuns(id); len(runs) > 0 {
			return fmt.Errorf("project %s has non-archived run(s) %s: %w", id, strings.Join(runs, ", "), ErrReferenced)
		}
	}
	if _, ok := m.projects[id]; !ok {
		return notFound("project", id)
	}
	delete(m.projects, id)
	// Everything under the project goes with it (pg: ON DELETE CASCADE).
	// Its owner's flows stay: they are the owner's library.
	maps.DeleteFunc(m.configs, func(_ string, c Configuration) bool { return c.ProjectID == id })
	maps.DeleteFunc(m.defaults, func(_ string, d ConfigurationDefault) bool { return d.ProjectID == id })
	maps.DeleteFunc(m.automations, func(_ string, a Automation) bool { return a.ProjectID == id })
	maps.DeleteFunc(m.secrets, func(key string, _ StoredProjectSecret) bool { return strings.HasPrefix(key, id+"\x00") })
	maps.DeleteFunc(m.members, func(_ string, x Member) bool { return x.ProjectID == id })
	maps.DeleteFunc(m.tickets, func(_ string, t Ticket) bool { return t.ProjectID == id })
	m.dropOrphans()
	return nil
}

func (m *Mem) ListVisibleProjects(_ context.Context, userID string, projectIDs []string) ([]Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Project
	for _, p := range m.projects {
		if (userID != "" && p.UserID == userID) || slices.Contains(projectIDs, p.ID) {
			out = append(out, storedProject(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Mem) PutMember(_ context.Context, x Member, from string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.Contains(MemberRoles, x.Role) {
		return fmt.Errorf("member role %q: %w", x.Role, ErrInvalid)
	}
	if _, ok := m.projects[x.ProjectID]; !ok {
		return notFound("project", x.ProjectID)
	}
	k := flowKey(x.ProjectID, x.UserID)
	old, ok := m.members[k]
	if old.Role != from {
		return memberChanged(x.UserID, from)
	}
	x.CreatedAt = pgTime(x.CreatedAt)
	if ok {
		x.CreatedAt = old.CreatedAt // parity with pg: a change is the role only
	}
	m.members[k] = x
	return nil
}

// memberChanged is a compare-and-swap that lost: the role is no longer from.
func memberChanged(userID, from string) error {
	if from == "" {
		from = "none"
	}
	return fmt.Errorf("member %s: the role is no longer %s; reload and try again: %w", userID, from, ErrConflict)
}

func (m *Mem) GetMember(_ context.Context, projectID, userID string) (Member, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.members[flowKey(projectID, userID)]
	if !ok {
		return Member{}, notFound("member", userID)
	}
	return x, nil
}

func (m *Mem) ListMembers(_ context.Context, projectID string) ([]Member, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Member
	for _, x := range m.members {
		if x.ProjectID == projectID {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].UserID < out[j].UserID
	})
	return out, nil
}

func (m *Mem) DeleteMember(_ context.Context, projectID, userID, from string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := flowKey(projectID, userID)
	old, ok := m.members[k]
	if !ok {
		return notFound("member", userID)
	}
	if old.Role != from {
		return memberChanged(userID, from)
	}
	delete(m.members, k)
	return nil
}

func (m *Mem) ProjectAccess(_ context.Context, projectID, userID string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[projectID]
	if !ok {
		return "", "", notFound("project", projectID)
	}
	if p.UserID == userID {
		return p.UserID, RoleOwner, nil
	}
	return p.UserID, m.members[flowKey(projectID, userID)].Role, nil
}

func (m *Mem) ProjectsOf(_ context.Context, userID string) ([]Reach, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Reach
	for _, p := range m.projects {
		if p.UserID == userID {
			out = append(out, Reach{ProjectID: p.ID, OwnerID: p.UserID, Role: RoleOwner})
		} else if x, ok := m.members[flowKey(p.ID, userID)]; ok {
			out = append(out, Reach{ProjectID: p.ID, OwnerID: p.UserID, Role: x.Role})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProjectID < out[j].ProjectID })
	return out, nil
}

func (m *Mem) PutProjectSecret(_ context.Context, projectID string, sec StoredProjectSecret) error {
	// Parity with the value column's NOT NULL: nil is no value, empty is one.
	if sec.Sealed == nil {
		return fmt.Errorf("secret %s: value is required", sec.Name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.projects[projectID]; !ok {
		return fmt.Errorf("secret %s references a missing project: %w", sec.Name, ErrInvalid)
	}
	m.secrets[flowKey(projectID, sec.Name)] = storedSecret(sec)
	return nil
}

func (m *Mem) ListProjectSecrets(_ context.Context, projectID string) ([]StoredProjectSecret, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []StoredProjectSecret
	for key, sec := range m.secrets {
		if strings.HasPrefix(key, projectID+"\x00") {
			out = append(out, storedSecret(sec))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *Mem) DeleteProjectSecret(_ context.Context, projectID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.secrets[flowKey(projectID, name)]; !ok {
		return notFound("secret", name)
	}
	delete(m.secrets, flowKey(projectID, name))
	return nil
}

func (m *Mem) UpsertTicket(_ context.Context, t Ticket, c Change) error {
	t = storedTicket(t)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.statuses[t.StatusID]; t.StatusID != "" && !ok {
		return fmt.Errorf("ticket %s references a missing status or type: %w", t.ID, ErrInvalid)
	}
	if _, ok := m.types[t.TypeID]; t.TypeID != "" && !ok {
		return fmt.Errorf("ticket %s references a missing status or type: %w", t.ID, ErrInvalid)
	}
	// Parity with tickets_source_remote_key.
	for _, x := range m.tickets {
		if x.ID != t.ID && x.SourceID == t.SourceID && x.RemoteID == t.RemoteID {
			return fmt.Errorf("ticket %s: issue %s of %s is already ticket %s: %w", t.ID, t.RemoteID, t.SourceID, x.ID, ErrConflict)
		}
	}
	// Parity with the pg upsert: only created_at and project_id survive an
	// update.
	if old, ok := m.tickets[t.ID]; ok {
		t.CreatedAt, t.ProjectID = old.CreatedAt, old.ProjectID
	} else if _, ok := m.projects[t.ProjectID]; t.ProjectID != "" && !ok {
		return fmt.Errorf("ticket %s references a missing workshop, status or type: %w", t.ID, ErrInvalid)
	}
	m.tickets[t.ID] = t
	m.appendTicketVersion(t, c, t.UpdatedAt)
	return nil
}

func (m *Mem) GetTicket(_ context.Context, id string) (Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[id]
	if !ok {
		return Ticket{}, notFound("ticket", id)
	}
	return storedTicket(t), nil
}

func (m *Mem) GetTicketByRemote(_ context.Context, sourceID, remoteID string) (Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tickets {
		if t.SourceID == sourceID && t.RemoteID == remoteID {
			return storedTicket(t), nil
		}
	}
	return Ticket{}, notFound("ticket of "+sourceID, remoteID)
}

func (m *Mem) GetTicketBySourceKey(_ context.Context, sourceID, key string) (Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Ticket
	for _, t := range m.tickets {
		if t.SourceID != sourceID || t.SourceKey != key || key == "" {
			continue
		}
		if best == nil || keyRecordBefore(t, *best) {
			best = &t
		}
	}
	if best == nil {
		return Ticket{}, notFound("ticket of "+sourceID, key)
	}
	return storedTicket(*best), nil
}

// keyRecordBefore orders the records sharing a key as pg does: a real
// issue's before a placeholder's, then newest first.
func keyRecordBefore(a, b Ticket) bool {
	if pa, pb := placeholderRemote(a.RemoteID), placeholderRemote(b.RemoteID); pa != pb {
		return pb
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

// placeholderRemote reports a remote id the live-tickets migration made up
// for a record no issue matches.
func placeholderRemote(id string) bool {
	return strings.HasPrefix(id, "dup:") || strings.HasPrefix(id, "legacy:")
}

func (m *Mem) ListTicketsByRemote(_ context.Context, sourceID string, remoteIDs []string) ([]Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Ticket
	for _, t := range m.tickets {
		if t.SourceID == sourceID && slices.Contains(remoteIDs, t.RemoteID) {
			out = append(out, storedTicket(t))
		}
	}
	return out, nil
}

func (m *Mem) ListInternalTickets(_ context.Context, sourceID, projectID string, q InternalTicketQuery) ([]Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	text := strings.ToLower(q.Text)
	var out []Ticket
	for _, t := range m.tickets {
		// Parity with project_id = $n: an orphan (NULL) is no workshop's.
		if t.SourceID != sourceID || t.ProjectID != projectID || projectID == "" {
			continue
		}
		done := t.StatusID != "" && m.statuses[t.StatusID].IsDone
		if (q.Done == trackerport.DoneOpen && done) || (q.Done == trackerport.DoneOnly && !done) {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(t.Title), text) &&
			!strings.Contains(strings.ToLower(t.Goal), text) && !strings.Contains(strings.ToLower(t.ID), text) {
			continue
		}
		if len(q.Statuses) > 0 && (t.StatusID == "" || !slices.Contains(q.Statuses, m.statuses[t.StatusID].Name)) {
			continue
		}
		if len(q.Types) > 0 && (t.TypeID == "" || !slices.Contains(q.Types, m.types[t.TypeID].Name)) {
			continue
		}
		if !containsAll(t.Labels, q.Labels) {
			continue
		}
		if a := q.After; a != nil {
			at := pgTime(a.CreatedAt)
			if !(t.CreatedAt.Before(at) || (t.CreatedAt.Equal(at) && t.ID < a.ID)) {
				continue
			}
		}
		out = append(out, storedTicket(t))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Mem) InternalTicketLabels(_ context.Context, sourceID, projectID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, t := range m.tickets {
		if t.SourceID == sourceID && t.ProjectID == projectID && projectID != "" {
			out = append(out, t.Labels...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func containsAll(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}

func (m *Mem) SetTicketSeen(_ context.Context, id string, seen TicketSeen, typeID string, changeType trackerport.ChangeType, at time.Time, c Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[id]
	if !ok {
		return notFound("ticket", id)
	}
	if _, ok := m.types[typeID]; typeID != "" && !ok {
		return fmt.Errorf("ticket %s references a missing type: %w", id, ErrInvalid)
	}
	t.Title, t.Goal = seen.Title, seen.Goal
	t.SourceKey, t.SourceURL, t.SourceType = seen.Key, seen.URL, seen.Type
	t.TypeID, t.ChangeType, t.Labels = typeID, changeType, seen.Labels
	t.UpdatedAt = pgTime(at)
	m.tickets[id] = storedTicket(t)
	m.appendTicketVersion(m.tickets[id], c, at)
	return nil
}

func (m *Mem) DeleteTicket(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tickets[id]; !ok {
		return notFound("ticket", id)
	}
	delete(m.tickets, id)
	m.dropOrphans()
	return nil
}

func (m *Mem) UpsertFlow(_ context.Context, row FlowRow) error {
	row = storedFlow(row)
	// Parity with the layout column's jsonb.
	if row.Layout != nil && !json.Valid(row.Layout) {
		return fmt.Errorf("flow %s: layout is not JSON", row.Name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := flowKey(row.UserID, row.Name)
	// nil layout keeps the stored one (DESIGN3 §2.2; parity with pg's
	// COALESCE) — a YAML-only save must not wipe node positions.
	if row.Layout == nil {
		if old, ok := m.flows[key]; ok {
			row.Layout = old.Layout
		}
	}
	m.flows[key] = row
	vkey := flowKey(row.UserID, row.Hash)
	if _, ok := m.versions[vkey]; !ok {
		m.versions[vkey] = FlowVersion{UserID: row.UserID, Hash: row.Hash,
			Name: row.Name, YAML: row.YAML, CreatedAt: row.UpdatedAt}
	}
	return nil
}

func (m *Mem) GetFlow(_ context.Context, userID, name string) (FlowRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.flows[flowKey(userID, name)]
	if !ok {
		return FlowRow{}, notFound("flow", name)
	}
	return storedFlow(r), nil
}

// ListFlows returns one person's library, or every person's when userID is
// empty.
func (m *Mem) ListFlows(_ context.Context, userID string) ([]FlowRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []FlowRow
	for _, r := range m.flows {
		if userID == "" || r.UserID == userID {
			out = append(out, storedFlow(r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UserID != out[j].UserID {
			return out[i].UserID < out[j].UserID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *Mem) DeleteFlow(_ context.Context, userID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with pg: the references come first, then the row.
	var refs []string
	if !slices.Contains(builtin.FlowNames(), name) {
		for _, c := range m.configs {
			if p, ok := m.projects[c.ProjectID]; ok && p.UserID == userID && c.FlowName == name {
				refs = append(refs, "configuration "+c.Name+" of workshop "+p.Name)
			}
		}
	}
	if m.FlowPinnedBy != nil {
		for _, r := range m.FlowPinnedBy(userID, name) {
			refs = append(refs, "run "+r)
		}
	}
	if len(refs) > 0 {
		sort.Strings(refs)
		return fmt.Errorf("flow %s is referenced by %s: %w", name, strings.Join(refs, ", "), ErrReferenced)
	}
	if _, ok := m.flows[flowKey(userID, name)]; !ok {
		return notFound("flow", name)
	}
	delete(m.flows, flowKey(userID, name)) // versions stay: immutable forever (§7)
	return nil
}

func (m *Mem) GetFlowVersion(_ context.Context, userID, hash string) (FlowVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.versions[flowKey(userID, hash)]
	if !ok {
		return FlowVersion{}, notFound("flow version", hash)
	}
	return v, nil
}

func (m *Mem) ListFlowVersions(_ context.Context, userID, name string) ([]FlowVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []FlowVersion
	for _, v := range m.versions {
		if v.UserID == userID && v.Name == name {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Mem) UpsertConfiguration(_ context.Context, c Configuration) error {
	c = storedConfiguration(c)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with the pg upsert: the project and created_at are set at
	// insert, the unique name fires on the write.
	if old, ok := m.configs[c.ID]; ok {
		c.ProjectID, c.CreatedAt = old.ProjectID, old.CreatedAt
	} else if _, ok := m.projects[c.ProjectID]; !ok {
		return fmt.Errorf("configuration %s references a missing project: %w", c.Name, ErrInvalid)
	}
	for _, x := range m.configs {
		if x.ProjectID == c.ProjectID && x.Name == c.Name && x.ID != c.ID {
			return fmt.Errorf("configuration %s: %w", c.Name, ErrConflict)
		}
	}
	m.configs[c.ID] = c
	return nil
}

func (m *Mem) GetConfiguration(_ context.Context, id string) (Configuration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.configs[id]
	if !ok {
		return Configuration{}, notFound("configuration", id)
	}
	return storedConfiguration(c), nil
}

func (m *Mem) ListConfigurations(_ context.Context, projectID string) ([]Configuration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Configuration
	for _, c := range m.configs {
		if projectID == "" || c.ProjectID == projectID {
			out = append(out, storedConfiguration(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectID != out[j].ProjectID {
			return out[i].ProjectID < out[j].ProjectID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *Mem) DeleteConfiguration(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.configs[id]; !ok {
		return notFound("configuration", id)
	}
	var refs []string
	for _, a := range m.automations {
		if a.ConfigurationID == id {
			refs = append(refs, "automation "+a.Name)
		}
	}
	if len(refs) > 0 {
		sort.Strings(refs)
		return fmt.Errorf("configuration %s is named by %s: %w", m.configs[id].Name, strings.Join(refs, ", "), ErrReferenced)
	}
	delete(m.configs, id)
	maps.DeleteFunc(m.defaults, func(_ string, d ConfigurationDefault) bool { return d.ConfigurationID == id })
	return nil
}

func defaultKey(projectID, kind, typ string) string { return projectID + "\x00" + kind + "\x00" + typ }

func (m *Mem) PutConfigurationDefault(_ context.Context, d ConfigurationDefault) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.projects[d.ProjectID]; !ok {
		return fmt.Errorf("default for %s references a missing project: %w", d.Kind, ErrInvalid)
	}
	if c, ok := m.configs[d.ConfigurationID]; !ok || c.ProjectID != d.ProjectID {
		return fmt.Errorf("default for %s names configuration %s, which is not the project's: %w", d.Kind, d.ConfigurationID, ErrInvalid)
	}
	m.defaults[defaultKey(d.ProjectID, d.Kind, d.Type)] = d
	return nil
}

func (m *Mem) DeleteConfigurationDefault(_ context.Context, projectID, kind, typ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := defaultKey(projectID, kind, typ)
	if _, ok := m.defaults[key]; !ok {
		return notFound("default", kind+"/"+typ)
	}
	delete(m.defaults, key)
	return nil
}

func (m *Mem) ListConfigurationDefaults(_ context.Context, projectID string) ([]ConfigurationDefault, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ConfigurationDefault
	for _, d := range m.defaults {
		if d.ProjectID == projectID {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Type < out[j].Type
	})
	return out, nil
}

func (m *Mem) UpsertAutomation(_ context.Context, a Automation) error {
	// Parity with automations_kind_check and automations_enabled_configured.
	if !slices.Contains(AutomationKinds, a.Kind) {
		return fmt.Errorf("automation %s: kind %q is not one the table knows", a.ID, a.Kind)
	}
	if a.Enabled && a.ConfigurationID == "" {
		return fmt.Errorf("automation %s is enabled with no configuration: %w", a.ID, ErrInvalid)
	}
	a = storedAutomation(a)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with the pg upsert: the project and created_at are set at insert,
	// so only an insert needs the project to exist.
	if old, ok := m.automations[a.ID]; ok {
		a.ProjectID, a.CreatedAt = old.ProjectID, old.CreatedAt
	} else if _, ok := m.projects[a.ProjectID]; !ok {
		return fmt.Errorf("automation %s references a missing project: %w", a.ID, ErrInvalid)
	}
	if _, ok := m.configs[a.ConfigurationID]; a.ConfigurationID != "" && !ok {
		return fmt.Errorf("automation %s references a missing configuration: %w", a.ID, ErrInvalid)
	}
	m.automations[a.ID] = a
	return nil
}

func (m *Mem) GetAutomation(_ context.Context, id string) (Automation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.automations[id]
	if !ok {
		return Automation{}, notFound("automation", id)
	}
	return storedAutomation(a), nil
}

func (m *Mem) ListAutomations(_ context.Context, projectID string) ([]Automation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Automation
	for _, a := range m.automations {
		if projectID == "" || a.ProjectID == projectID {
			out = append(out, storedAutomation(a))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *Mem) DeleteAutomation(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.automations[id]; !ok {
		return notFound("automation", id)
	}
	delete(m.automations, id)
	return nil
}

// flowKey scopes a row by its owner — a flow or a version to its person, a
// secret or a member to its project.
func flowKey(ownerID, name string) string { return ownerID + "\x00" + name }

func agentKey(projectID, name string) string { return projectID + "\x00" + name }

func (m *Mem) GetSettings(_ context.Context, userID string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for k, v := range m.settings {
		if strings.HasPrefix(k, userID+"\x00") {
			out[strings.TrimPrefix(k, userID+"\x00")] = v
		}
	}
	return out, nil
}

func (m *Mem) PutSetting(_ context.Context, userID, key, value string) error {
	// Parity with the settings table's jsonb column.
	if !json.Valid([]byte(value)) {
		return fmt.Errorf("setting %s: value is not JSON", key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings[userID+"\x00"+key] = value
	return nil
}

func (m *Mem) UpsertCredential(_ context.Context, c ProviderCredential) error {
	c = storedCredential(c)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Parity with the pg upsert: owner, provider and kind never change.
	if old, ok := m.credentials[c.ID]; ok {
		c.UserID, c.Provider, c.Kind, c.CreatedAt = old.UserID, old.Provider, old.Kind, old.CreatedAt
	}
	m.credentials[c.ID] = c
	return nil
}

func (m *Mem) GetCredential(_ context.Context, id string) (ProviderCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.credentials[id]
	if !ok {
		return ProviderCredential{}, notFound("credential", id)
	}
	return storedCredential(c), nil
}

func (m *Mem) ListCredentials(_ context.Context, userID string) ([]ProviderCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ProviderCredential
	for _, c := range m.credentials {
		if userID == "" || c.UserID == userID {
			out = append(out, storedCredential(c))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Mem) DeleteCredential(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.credentials[id]; !ok {
		return notFound("credential", id)
	}
	delete(m.credentials, id)
	return nil
}

var _ DB = (*Mem)(nil)
