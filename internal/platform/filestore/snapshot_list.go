package filestore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// SnapshotSort names an order of the snapshot list. Every order ends in the
// row id, so equal sort values still page deterministically.
type SnapshotSort string

const (
	// SortCreated is capture time, then id (the default, newest first).
	SortCreated SnapshotSort = "created_at"
	// SortFilename is the lowercased filename compared bytewise, then id.
	SortFilename SnapshotSort = "filename"
	// SortSize is the stored byte count, then id.
	SortSize SnapshotSort = "size"
	// SortRun groups by run id, then capture time, then id.
	SortRun SnapshotSort = "run"
)

// ValidSort reports an order the list knows.
func ValidSort(s SnapshotSort) bool {
	return s == SortCreated || s == SortFilename || s == SortSize || s == SortRun
}

// TypeUnknown in SnapshotQuery.Types matches a row with no recorded port
// type: an output captured before the type was stored (or a log or ping
// file, which have none).
const TypeUnknown = "unknown"

// DefaultListLimit and MaxListLimit bound one page of the list.
const (
	DefaultListLimit = 50
	MaxListLimit     = 200
)

// ErrBadCursor refuses a cursor this list did not hand out, or one handed
// out for another order: reusing it there would silently skip rows.
var ErrBadCursor = errors.New("invalid cursor")

// SnapshotQuery is one page of the snapshot list. RunIDs is the visibility
// boundary and is required: no run ids, no rows. Every other filter is
// optional and they combine with AND; values within one filter combine with
// OR.
type SnapshotQuery struct {
	RunIDs []string
	// Kinds defaults to outputs only: a ping file is a raise-time copy of
	// an output and a log is opt-in.
	Kinds   []SnapshotKind
	StageID string
	// Types are port types; TypeUnknown matches a NULL type.
	Types []string
	// Exts match the filename's extension, case-insensitively, without
	// the dot ("md", "json").
	Exts       []string
	MimePrefix string
	// Text matches a case-insensitive substring of the filename, the
	// workspace path or the output name.
	Text string
	// From is inclusive, To exclusive; zero is unbounded.
	From, To time.Time
	Sort     SnapshotSort // "" = SortCreated
	Desc     bool
	// After is the last row of the previous page (keyset paging): only
	// rows strictly past it in this order are returned.
	After *Snapshot
	Limit int
}

// SortOrDefault is the query's order, SortCreated when unset.
func (q SnapshotQuery) SortOrDefault() SnapshotSort {
	if q.Sort == "" {
		return SortCreated
	}
	return q.Sort
}

// KindsOrDefault is the query's kinds, outputs only when unset.
func (q SnapshotQuery) KindsOrDefault() []SnapshotKind {
	if len(q.Kinds) == 0 {
		return []SnapshotKind{KindOutput}
	}
	return q.Kinds
}

// ListedSnapshot is a list row: the snapshot, and whether its bytes are still
// stored (retention may have swept them; the record stands).
type ListedSnapshot struct {
	Snapshot
	Stored bool `json:"stored"`
}

// SnapshotPage is one page of the list; Next is the opaque cursor of the
// page after it, "" on the last one.
type SnapshotPage struct {
	Snapshots []ListedSnapshot
	Next      string
}

// cursor is what a Next cursor encodes: its order, so a cursor reused under
// another order is refused, and the last row's sort values.
type cursor struct {
	Sort      SnapshotSort `json:"s"`
	Desc      bool         `json:"d,omitempty"`
	ID        string       `json:"i"`
	RunID     string       `json:"r,omitempty"`
	CreatedAt time.Time    `json:"c"`
	Filename  string       `json:"f,omitempty"`
	Size      int64        `json:"z,omitempty"`
}

func encodeCursor(q SnapshotQuery, last Snapshot) string {
	b, _ := json.Marshal(cursor{Sort: q.SortOrDefault(), Desc: q.Desc, ID: last.ID, RunID: last.RunID,
		CreatedAt: last.CreatedAt, Filename: last.Filename, Size: last.Size})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(q SnapshotQuery, s string) (*Snapshot, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c cursor
	if err := json.Unmarshal(b, &c); err != nil || c.ID == "" || c.Sort != q.SortOrDefault() || c.Desc != q.Desc {
		return nil, ErrBadCursor
	}
	return &Snapshot{ID: c.ID, RunID: c.RunID, CreatedAt: c.CreatedAt, Filename: c.Filename, Size: c.Size}, nil
}

// List returns one page of the snapshots of q.RunIDs, newest first unless q
// says otherwise. cursor is the previous page's Next ("" for the first);
// one from another order is ErrBadCursor. Each row says whether its bytes
// are still stored.
func (s *Snapshots) List(ctx context.Context, q SnapshotQuery, cur string) (SnapshotPage, error) {
	if cur != "" {
		after, err := decodeCursor(q, cur)
		if err != nil {
			return SnapshotPage{}, err
		}
		q.After = after
	}
	if q.Limit <= 0 {
		q.Limit = DefaultListLimit
	}
	q.Limit = min(q.Limit, MaxListLimit)
	limit := q.Limit
	q.Limit++ // one past the page says whether there is a next one
	rows, err := s.db.ListSnapshots(ctx, q)
	if err != nil {
		return SnapshotPage{}, err
	}
	page := SnapshotPage{Snapshots: make([]ListedSnapshot, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		page.Next = encodeCursor(q, rows[limit-1])
	}
	for _, r := range rows {
		page.Snapshots = append(page.Snapshots, ListedSnapshot{Snapshot: r, Stored: s.blobs.Has(r.SHA256)})
	}
	return page, nil
}

// Ext is a filename's extension, lowercased and without the dot; "" when it
// has none (a leading dot alone, as in .env, is a name, not an extension).
func Ext(filename string) string {
	i := strings.LastIndexByte(filename, '.')
	if i <= 0 || i == len(filename)-1 {
		return ""
	}
	return strings.ToLower(filename[i+1:])
}
