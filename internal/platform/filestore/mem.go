package filestore

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Mem is the in-memory AttachmentDB + SnapshotDB used by unit tests across
// packages (filestore, engine, httpapi, tickets) — one substrate instead of
// the three divergent fakes the old artifacts store accumulated. It mirrors
// pgstore, held to it by filetest: one-shot claims, structural ownership,
// insert-only snapshots, the schema's CHECKs. The one thing it cannot do is
// the ticket foreign key: it has no tickets.
type Mem struct {
	mu          sync.Mutex
	attachments map[string]Attachment
	snapshots   map[string]Snapshot
}

func NewMem() *Mem {
	return &Mem{attachments: map[string]Attachment{}, snapshots: map[string]Snapshot{}}
}

// instant is a time as a timestamptz column hands it back: whole microseconds,
// truncated, in the process's zone.
func instant(t time.Time) time.Time { return t.Truncate(time.Microsecond).Local() }

// storable refuses what a text column cannot hold.
func storable(fields ...string) error {
	for _, f := range fields {
		if !utf8.ValidString(f) || strings.ContainsRune(f, 0) {
			return fmt.Errorf("invalid byte sequence in %q", f)
		}
	}
	return nil
}

// --- AttachmentDB -----------------------------------------------------------

// ownerChecks are the attachments table's CHECKs.
func ownerChecks(ticketID, runID, pingID string) error {
	if ticketID != "" && runID != "" {
		return fmt.Errorf("attachment: a ticket or a run, not both")
	}
	if pingID != "" && runID == "" {
		return fmt.Errorf("attachment: an answer file names its run")
	}
	return nil
}

// chatChecks are the attachments table's CHECKs on chat and chat_name.
func chatChecks(chat, chatName, runID, pingID string) error {
	if (chat == "") != (chatName == "") {
		return fmt.Errorf("attachment: a chat file has a name in its chat, and no other does")
	}
	if chat == "" {
		return nil
	}
	if !ValidChat(chat) {
		return fmt.Errorf("attachment: unknown chat %q", chat)
	}
	if runID == "" || pingID != "" {
		return fmt.Errorf("attachment: a chat file is its run's, and no answer's")
	}
	return nil
}

// chatNames is attachments_chat_name_idx's view of a run's chat: the names
// its files are delivered as. Caller holds mu.
func (m *Mem) chatNames(runID, chat string) map[string]bool {
	taken := map[string]bool{}
	for _, x := range m.attachments {
		if x.RunID == runID && x.Chat == chat {
			taken[x.ChatName] = true
		}
	}
	return taken
}

func (m *Mem) InsertAttachment(_ context.Context, a Attachment) error {
	if err := storable(a.ID, a.UserID, a.TicketID, a.RunID, a.PingID, a.Filename, a.Mime, a.SHA256, a.RemoteID, a.Chat, a.ChatName); err != nil {
		return err
	}
	if err := ownerChecks(a.TicketID, a.RunID, a.PingID); err != nil {
		return err
	}
	if err := chatChecks(a.Chat, a.ChatName, a.RunID, a.PingID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.attachments[a.ID]; dup {
		return fmt.Errorf("attachment %s: duplicate key", a.ID)
	}
	if m.remoteTaken(a.TicketID, a.RemoteID, nil) {
		return fmt.Errorf("attachment %s: ticket %s already holds remote file %s", a.ID, a.TicketID, a.RemoteID)
	}
	if a.Chat != "" && m.chatNames(a.RunID, a.Chat)[a.ChatName] {
		return fmt.Errorf("attachment %s: run %s's %s chat already holds %s", a.ID, a.RunID, a.Chat, a.ChatName)
	}
	a.CreatedAt = instant(a.CreatedAt)
	m.attachments[a.ID] = a
	return nil
}

// remoteTaken is attachments_remote_idx: one row per (ticket, remote id)
// among claimed, remote rows, the ids in except aside. Caller holds mu.
func (m *Mem) remoteTaken(ticketID, remoteID string, except map[string]bool) bool {
	if ticketID == "" || remoteID == "" {
		return false
	}
	for id, x := range m.attachments {
		if !except[id] && x.TicketID == ticketID && x.RemoteID == remoteID {
			return true
		}
	}
	return false
}

func (m *Mem) AdoptRemoteAttachment(_ context.Context, ticketID, id, remoteID string) (bool, error) {
	if err := storable(remoteID); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.attachments[id]
	if !ok || ticketID == "" || a.TicketID != ticketID || a.RemoteID != "" {
		return false, nil
	}
	if m.remoteTaken(ticketID, remoteID, nil) {
		return false, fmt.Errorf("attachment %s: ticket %s already holds remote file %s", id, ticketID, remoteID)
	}
	a.RemoteID = remoteID
	m.attachments[id] = a
	return true, nil
}

func (m *Mem) GetAttachment(_ context.Context, id string) (Attachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.attachments[id]
	if !ok {
		return Attachment{}, fmt.Errorf("attachment %s: %w", id, ErrNotFound)
	}
	return a, nil
}

// ClaimAttachments mirrors the SQL: only the user's still-unclaimed rows are
// touched, so a second claim (or a claim of someone else's attachment) is a
// silent no-op. It is one UPDATE, so a CHECK fails all of it, and only if some
// row matched.
func (m *Mem) ClaimAttachments(_ context.Context, userID string, ids []string, ticketID, runID, pingID string) error {
	if (ticketID == "") == (runID == "") {
		return fmt.Errorf("claim: exactly one of ticket/run must own the attachment")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var matched []string
	for _, id := range ids {
		if a, ok := m.attachments[id]; ok && a.Unclaimed() && a.UserID == userID {
			matched = append(matched, id)
		}
	}
	if len(matched) == 0 {
		return nil
	}
	if err := ownerChecks(ticketID, runID, pingID); err != nil {
		return err
	}
	// The unique index holds after the UPDATE or none of it applies.
	if ticketID != "" {
		moving := make(map[string]bool, len(matched))
		for _, id := range matched {
			moving[id] = true
		}
		seen := map[string]bool{}
		for id := range moving {
			r := m.attachments[id].RemoteID
			if r == "" {
				continue
			}
			if seen[r] || m.remoteTaken(ticketID, r, moving) {
				return fmt.Errorf("claim: ticket %s already holds remote file %s", ticketID, r)
			}
			seen[r] = true
		}
	}
	for _, id := range matched {
		a := m.attachments[id]
		a.TicketID, a.RunID, a.PingID = ticketID, runID, pingID
		m.attachments[id] = a
	}
	return nil
}

// ClaimAttachmentsForChat mirrors the SQL transaction: every distinct id must
// be the user's unclaimed upload, or none is claimed; each is named past the
// chat's names, in the order ids gives them.
func (m *Mem) ClaimAttachmentsForChat(_ context.Context, userID string, ids []string, runID, chat string) error {
	if runID == "" || !ValidChat(chat) {
		return fmt.Errorf("claim: a chat file names its run and one of its chats, not %q", chat)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var distinct []string
	for _, id := range ids {
		a, ok := m.attachments[id]
		if !ok || !a.Unclaimed() || a.UserID != userID {
			return ErrNotClaimable
		}
		if !slices.Contains(distinct, id) {
			distinct = append(distinct, id)
		}
	}
	taken := m.chatNames(runID, chat)
	for _, id := range distinct {
		a := m.attachments[id]
		a.RunID, a.Chat, a.ChatName = runID, chat, ChatFileName(a.Filename, taken)
		m.attachments[id] = a
	}
	return nil
}

func (m *Mem) UnclaimAttachmentsForChat(_ context.Context, userID string, ids []string, runID, chat string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		a, ok := m.attachments[id]
		if ok && a.UserID == userID && a.RunID == runID && a.Chat == chat && chat != "" && a.TicketID == "" && a.PingID == "" {
			a.RunID, a.Chat, a.ChatName = "", "", ""
			m.attachments[id] = a
		}
	}
	return nil
}

func (m *Mem) list(match func(Attachment) bool) []Attachment {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Attachment
	for _, a := range m.attachments {
		if match(a) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *Mem) AttachmentsForTicket(_ context.Context, ticketID string) ([]Attachment, error) {
	return m.list(func(a Attachment) bool { return a.TicketID == ticketID && ticketID != "" }), nil
}

func (m *Mem) AttachmentsForRun(_ context.Context, runID string) ([]Attachment, error) {
	return m.list(func(a Attachment) bool { return a.RunID == runID && runID != "" }), nil
}

func (m *Mem) AttachmentsForPing(_ context.Context, pingID string) ([]Attachment, error) {
	return m.list(func(a Attachment) bool { return a.PingID == pingID && pingID != "" }), nil
}

func (m *Mem) DeleteAttachmentsForRun(_ context.Context, runID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, a := range m.attachments {
		if a.RunID == runID && runID != "" {
			delete(m.attachments, id)
		}
	}
	return nil
}

func (m *Mem) DeleteAttachmentsForTicket(_ context.Context, ticketID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, a := range m.attachments {
		if a.TicketID == ticketID && ticketID != "" {
			delete(m.attachments, id)
		}
	}
	return nil
}

func (m *Mem) UnclaimedAttachmentIDsBefore(_ context.Context, userID string, cutoff time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, a := range m.attachments {
		if a.Unclaimed() && a.CreatedAt.Before(instant(cutoff)) && (userID == "" || a.UserID == userID) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (m *Mem) DeleteAttachments(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		delete(m.attachments, id)
	}
	return nil
}

// --- SnapshotDB -------------------------------------------------------------

// snapshotChecks are the snapshots table's CHECKs, stated as the schema does.
// Not validate: a run_id or stage_id of "" is NOT NULL as far as it can see.
func snapshotChecks(s Snapshot) error {
	switch {
	case s.Kind != KindOutput && s.Kind != KindLog && s.Kind != KindPingFile && s.Kind != KindSession:
		return fmt.Errorf("snapshot: unknown kind %q", s.Kind)
	case (s.Kind == KindPingFile) != (s.PingID != ""):
		return fmt.Errorf("snapshot: a ping_id on a %s", s.Kind)
	case (s.Kind == KindOutput) != (s.Name != ""):
		return fmt.Errorf("snapshot: a role name on a %s", s.Kind)
	case (s.Kind == KindOutput || s.Kind == KindPingFile) != (s.Path != ""):
		return fmt.Errorf("snapshot: a path on a %s", s.Kind)
	case s.Type != "" && s.Kind != KindOutput:
		return fmt.Errorf("snapshot: a type on a %s", s.Kind)
	}
	return nil
}

func (m *Mem) InsertSnapshot(_ context.Context, s Snapshot) error {
	if err := storable(s.ID, s.RunID, string(s.Kind), s.StageID, s.PingID, s.Name, s.Type, s.Path, s.Filename, s.Mime, s.SHA256); err != nil {
		return err
	}
	if err := snapshotChecks(s); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.snapshots[s.ID]; dup {
		return fmt.Errorf("snapshot %s: duplicate key", s.ID)
	}
	s.CreatedAt = instant(s.CreatedAt)
	m.snapshots[s.ID] = s
	return nil
}

func (m *Mem) GetSnapshot(_ context.Context, id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.snapshots[id]
	if !ok {
		return Snapshot{}, fmt.Errorf("snapshot %s: %w", id, ErrNotFound)
	}
	return s, nil
}

func (m *Mem) SnapshotsForRun(_ context.Context, runID string) ([]Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Snapshot
	for _, s := range m.snapshots {
		if s.RunID == runID {
			out = append(out, s)
		}
	}
	// Mirror the SQL ordering: stage, attempt, then capture time. The
	// stage compares as en_US.utf8 does (Postgres's default collation here):
	// punctuation does not weigh, so _provision sorts among the p's.
	unpunctuated := strings.NewReplacer("-", "", "_", "")
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if x, y := unpunctuated.Replace(a.StageID), unpunctuated.Replace(b.StageID); x != y {
			return x < y
		}
		if a.StageID != b.StageID {
			return a.StageID < b.StageID
		}
		if a.Attempt != b.Attempt {
			return a.Attempt < b.Attempt
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out, nil
}

func (m *Mem) SnapshotsForPing(_ context.Context, pingID string) ([]Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Snapshot
	for _, s := range m.snapshots {
		if s.PingID == pingID && pingID != "" {
			out = append(out, s)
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

// ListSnapshots mirrors the SQL: the same filters, the same orders (ids and
// run ids bytewise, as COLLATE "C"), the same keyset.
func (m *Mem) ListSnapshots(_ context.Context, q SnapshotQuery) ([]Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Snapshot
	for _, s := range m.snapshots {
		if listMatch(q, s) && (q.After == nil || compareListed(q, s, *q.After) > 0) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Snapshot) int { return compareListed(q, a, b) })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func listMatch(q SnapshotQuery, s Snapshot) bool {
	lower := strings.ToLower
	switch {
	case !slices.Contains(q.RunIDs, s.RunID),
		!slices.Contains(q.KindsOrDefault(), s.Kind),
		q.StageID != "" && s.StageID != q.StageID,
		len(q.Types) > 0 && !slices.ContainsFunc(q.Types, func(t string) bool {
			return t == s.Type || (t == TypeUnknown && s.Type == "")
		}),
		len(q.Exts) > 0 && !slices.ContainsFunc(q.Exts, func(e string) bool {
			name := lower(s.Filename)
			return len(name) > len(e)+1 && strings.HasSuffix(name, "."+lower(e))
		}),
		!strings.HasPrefix(s.Mime, q.MimePrefix),
		q.Text != "" && !strings.Contains(lower(s.Filename), lower(q.Text)) &&
			!strings.Contains(lower(s.Path), lower(q.Text)) && !strings.Contains(lower(s.Name), lower(q.Text)),
		!q.From.IsZero() && s.CreatedAt.Before(q.From),
		!q.To.IsZero() && !s.CreatedAt.Before(q.To):
		return false
	}
	return true
}

// compareListed orders two rows as the list's sort does, direction applied.
func compareListed(q SnapshotQuery, a, b Snapshot) int {
	var c int
	switch q.SortOrDefault() {
	case SortFilename:
		c = strings.Compare(strings.ToLower(a.Filename), strings.ToLower(b.Filename))
	case SortSize:
		c = cmp.Compare(a.Size, b.Size)
	case SortRun:
		if c = strings.Compare(a.RunID, b.RunID); c == 0 {
			c = a.CreatedAt.Compare(b.CreatedAt)
		}
	default:
		c = a.CreatedAt.Compare(b.CreatedAt)
	}
	if c == 0 {
		c = strings.Compare(a.ID, b.ID)
	}
	if q.Desc {
		return -c
	}
	return c
}

// TruncateSnapshots empties the projection (rebuild-projections parity).
func (m *Mem) TruncateSnapshots(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshots = map[string]Snapshot{}
	return nil
}

var (
	_ AttachmentDB = (*Mem)(nil)
	_ SnapshotDB   = (*Mem)(nil)
)
