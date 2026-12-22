package filestore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Attachment is a file a human gave the factory — an upload or a tracker
// import. Ownership is structural: exactly one of TicketID / RunID is set
// after the claim (PingID rides RunID for answer files); all empty =
// unclaimed, GC-eligible. There are deliberately no stage fields here — an
// attachment cannot be confused with the engine's record (DESIGN-FILES §2).
type Attachment struct {
	ID string `json:"id"`
	// UserID is whoever uploaded it: the owner from the moment it lands,
	// before anything claims it.
	UserID    string    `json:"user_id,omitempty"`
	TicketID  string    `json:"ticket_id,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	PingID    string    `json:"ping_id,omitempty"`
	Filename  string    `json:"filename"`
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	CreatedAt time.Time `json:"created_at"`
	// RemoteID is the tracker's id for a file imported from it ('' for an
	// upload): the ticket sync copies only ids its ticket does not hold yet.
	// Unique per ticket once claimed.
	RemoteID string `json:"remote_id,omitempty"`
	// Chat is the run's chat a file came in on (ChatTakeOver, ChatAsk), ''
	// for every other: a chat file is the run's, but neither a goal file nor
	// an answer's.
	Chat string `json:"chat,omitempty"`
	// ChatName is the name a chat file is delivered as in its chat's folder
	// (image.png, image-2.png): given when its message is accepted, past the
	// names the run's chat holds already, and never changed after — so the
	// path the agent was told is the file's for good, whatever is sent later.
	// Unique in the run's chat; '' for a file in no chat.
	ChatName string `json:"chat_name,omitempty"`
}

// The run's chats a file can come in on.
const (
	ChatTakeOver = "takeover"
	ChatAsk      = "ask"
)

// ErrNotClaimable refuses a chat claim naming an id that is not one of the
// sender's own unclaimed uploads (someone else's, already claimed, or none).
// Its words never say "not found": the API reads that as a missing run.
var ErrNotClaimable = errors.New("an attachment is not one of your unsent uploads")

// ValidChat reports a chat a file can come in on.
func ValidChat(chat string) bool { return chat == ChatTakeOver || chat == ChatAsk }

// ChatFileName is the name a file claimed into a chat is delivered as: its
// stored name, or name-2.ext and so on past the names taken holds (the
// chat's, then the message's earlier files'). taken gains it.
func ChatFileName(filename string, taken map[string]bool) string {
	return UniqueName(SafeName(filename), taken)
}

// Unclaimed reports a fresh upload no owner has claimed yet.
func (a Attachment) Unclaimed() bool { return a.TicketID == "" && a.RunID == "" }

// AttachmentDB is the metadata persistence port (implemented by pgstore and
// the in-package Mem). Claims are one-shot and the uploader's: implementations
// update ONLY rows of that user that are still unclaimed, so an id can never
// be re-parented, nor taken by someone who learned it.
type AttachmentDB interface {
	InsertAttachment(ctx context.Context, a Attachment) error
	GetAttachment(ctx context.Context, id string) (Attachment, error)
	// ClaimAttachments sets the owner columns on userID's still-unclaimed
	// rows. Exactly one of ticketID / runID must be non-empty (pingID rides
	// runID).
	ClaimAttachments(ctx context.Context, userID string, ids []string, ticketID, runID, pingID string) error
	// ClaimAttachmentsForChat binds userID's uploads to a run's chat
	// (ChatTakeOver, ChatAsk), all or nothing: when any id is not one of
	// the user's unclaimed uploads, none is claimed (ErrNotClaimable). An
	// unknown chat or no run is refused whatever the ids match. Each file
	// gets its ChatName in the same step, in the order ids gives them
	// (ChatFileName past the names the run's chat holds); two claims into
	// one chat name their files one after the other, never alike.
	ClaimAttachmentsForChat(ctx context.Context, userID string, ids []string, runID, chat string) error
	// UnclaimAttachmentsForChat undoes that claim: userID's files among ids
	// that the run's chat holds are unclaimed again, their ChatName given
	// up. Rows of anyone else, another run or another chat are left as they
	// are.
	UnclaimAttachmentsForChat(ctx context.Context, userID string, ids []string, runID, chat string) error
	AttachmentsForTicket(ctx context.Context, ticketID string) ([]Attachment, error)
	// AdoptRemoteAttachment gives a ticket's attachment that has no remote
	// id yet the tracker's id for it (a file imported before remote ids were
	// kept); adopted=false when no such row (that id, on that ticket, with
	// remote_id '') exists. The per-ticket uniqueness of remote ids holds.
	AdoptRemoteAttachment(ctx context.Context, ticketID, id, remoteID string) (adopted bool, err error)
	AttachmentsForRun(ctx context.Context, runID string) ([]Attachment, error)
	AttachmentsForPing(ctx context.Context, pingID string) ([]Attachment, error)
	DeleteAttachmentsForRun(ctx context.Context, runID string) error
	DeleteAttachmentsForTicket(ctx context.Context, ticketID string) error
	// UnclaimedAttachmentIDsBefore lists one user's never-claimed uploads
	// older than cutoff (the orphan GC; "" = everyone's).
	UnclaimedAttachmentIDsBefore(ctx context.Context, userID string, cutoff time.Time) ([]string, error)
	DeleteAttachments(ctx context.Context, ids []string) error
}

// UploadLimits is the client-visible upload policy (GET /api/attachments/limits),
// so the browser can reject a bad pick inline instead of after a failed
// round trip.
type UploadLimits struct {
	MaxBytes  int64    `json:"max_bytes"`
	MaxFiles  int      `json:"max_files"`
	MimeAllow []string `json:"mime_allow"`
}

// MaxUploadFiles caps one multipart request (and one picker selection).
const MaxUploadFiles = 8

// Attachments is the upload-policy store: MIME allowlist + hard size reject.
// Blob deletion is never done here — rows are deleted and the blob sweep
// reclaims unreferenced content (§3.1).
type Attachments struct {
	db        AttachmentDB
	blobs     *Blobs
	max       int64
	allowList []string
	allow     func(string) bool
	now       func() time.Time // injectable for tests
}

// NewAttachments builds the store. maxBytes caps each file; allow is the
// MIME allowlist (exact types or "text/*" wildcards).
func NewAttachments(db AttachmentDB, blobs *Blobs, maxBytes int64, allow []string) *Attachments {
	return &Attachments{
		db: db, blobs: blobs, max: maxBytes,
		allowList: allow, allow: mimeAllowFunc(allow),
		now: time.Now,
	}
}

// Limits reports the upload policy for client-side mirroring.
func (s *Attachments) Limits() UploadLimits {
	return UploadLimits{MaxBytes: s.max, MaxFiles: MaxUploadFiles, MimeAllow: s.allowList}
}

// Save streams one upload into the blob store (capped, hashed, deduped),
// sniffs + allowlists its MIME type, and records an unclaimed row. A
// rejected upload may leave an unreferenced blob behind — that is the
// sweep's problem, not a correctness one (never-unlink rule).
func (s *Attachments) Save(ctx context.Context, userID, filename, declaredMime string, r io.Reader) (Attachment, error) {
	return s.save(ctx, userID, "", filename, declaredMime, r)
}

// SaveImported is Save for a file copied from a tracker, recording the
// tracker's id for it (Attachment.RemoteID). Same limits, same allowlist.
func (s *Attachments) SaveImported(ctx context.Context, userID, remoteID, filename, declaredMime string, r io.Reader) (Attachment, error) {
	return s.save(ctx, userID, remoteID, filename, declaredMime, r)
}

func (s *Attachments) save(ctx context.Context, userID, remoteID, filename, declaredMime string, r io.Reader) (Attachment, error) {
	var head sniffHead
	sha, size, err := s.blobs.PutStream(io.TeeReader(r, &head), s.max)
	if err != nil {
		return Attachment{}, err
	}
	mimeType := detectMime(head, filename, declaredMime)
	if !s.allow(mimeType) {
		return Attachment{}, ErrMimeType
	}
	a := Attachment{
		ID: newID(), UserID: userID, Filename: SafeName(filename), Mime: mimeType,
		Size: size, SHA256: sha, RemoteID: remoteID, CreatedAt: s.now().UTC(),
	}
	if err := s.db.InsertAttachment(ctx, a); err != nil {
		return Attachment{}, err
	}
	return a, nil
}

// FromSnapshot records an unclaimed attachment of userID's whose bytes are a
// snapshot's: the blob is content-addressed, so the new row points at the
// same sha and nothing is copied. Retain checks the bytes are still there
// and intact (ErrContentGone, ErrContentCorrupt) and keeps the sweep off
// them until the row lands; from then the row itself keeps them live.
// Neither the MIME allowlist nor the size cap applies: the engine captured
// this content under its own cap, and a verdict or a review is as fit an
// input as an upload. The caller has checked userID may see the snapshot.
func (s *Attachments) FromSnapshot(ctx context.Context, userID string, snap Snapshot) (Attachment, error) {
	if err := s.blobs.Retain(snap.SHA256); err != nil {
		return Attachment{}, err
	}
	a := Attachment{
		ID: newID(), UserID: userID, Filename: SafeName(snap.Filename), Mime: snap.Mime,
		Size: snap.Size, SHA256: snap.SHA256, CreatedAt: s.now().UTC(),
	}
	if err := s.db.InsertAttachment(ctx, a); err != nil {
		return Attachment{}, err
	}
	return a, nil
}

// ClaimForTicket binds userID's still-unclaimed uploads to a ticket.
// Already-claimed ids are a no-op, so re-sending a full list on update is
// safe; so is someone else's id, which stays theirs.
func (s *Attachments) ClaimForTicket(ctx context.Context, userID string, ids []string, ticketID string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.ClaimAttachments(ctx, userID, ids, ticketID, "", "")
}

// ClaimForRun binds userID's still-unclaimed uploads to a run (goal files) or,
// with a pingID, to an answer within that run.
func (s *Attachments) ClaimForRun(ctx context.Context, userID string, ids []string, runID, pingID string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.ClaimAttachments(ctx, userID, ids, "", runID, pingID)
}

// ClaimForChat binds userID's uploads to a run's chat, all or nothing: a
// message refused here records nothing, and its files stay unclaimed (the
// orphan sweep's). At most MaxUploadFiles, as one upload request.
func (s *Attachments) ClaimForChat(ctx context.Context, userID string, ids []string, runID, chat string) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > MaxUploadFiles {
		return fmt.Errorf("a message carries at most %d files", MaxUploadFiles)
	}
	return s.db.ClaimAttachmentsForChat(ctx, userID, ids, runID, chat)
}

// UnclaimForChat gives back a chat claim whose message was then refused
// (its files could not be delivered): they are the sender's unsent uploads
// again, to send once more or for the orphan sweep.
func (s *Attachments) UnclaimForChat(ctx context.Context, userID string, ids []string, runID, chat string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.UnclaimAttachmentsForChat(ctx, userID, ids, runID, chat)
}

func (s *Attachments) Get(ctx context.Context, id string) (Attachment, error) {
	return s.db.GetAttachment(ctx, id)
}

// Bytes returns an attachment's content in hand (workspace delivery).
func (s *Attachments) Bytes(ctx context.Context, id string) ([]byte, Attachment, error) {
	a, err := s.db.GetAttachment(ctx, id)
	if err != nil {
		return nil, Attachment{}, err
	}
	data, err := s.blobs.Bytes(a.SHA256)
	if err != nil {
		return nil, Attachment{}, err
	}
	return data, a, nil
}

// Open returns a verified, seekable handle for streaming (the API byte
// route); the caller closes it.
func (s *Attachments) Open(ctx context.Context, id string) (io.ReadSeekCloser, Attachment, error) {
	a, err := s.db.GetAttachment(ctx, id)
	if err != nil {
		return nil, Attachment{}, err
	}
	f, err := s.blobs.Open(a.SHA256)
	if err != nil {
		return nil, Attachment{}, err
	}
	return f, a, nil
}

// AdoptRemote records the tracker's id on a ticket's attachment that has none
// (AttachmentDB.AdoptRemoteAttachment): the ticket sync's way of recognising
// a file imported before remote ids were kept, instead of copying it again.
func (s *Attachments) AdoptRemote(ctx context.Context, ticketID, id, remoteID string) (bool, error) {
	return s.db.AdoptRemoteAttachment(ctx, ticketID, id, remoteID)
}

func (s *Attachments) ForTicket(ctx context.Context, ticketID string) ([]Attachment, error) {
	return s.db.AttachmentsForTicket(ctx, ticketID)
}

func (s *Attachments) ForRun(ctx context.Context, runID string) ([]Attachment, error) {
	return s.db.AttachmentsForRun(ctx, runID)
}

func (s *Attachments) ForPing(ctx context.Context, pingID string) ([]Attachment, error) {
	return s.db.AttachmentsForPing(ctx, pingID)
}

// DeleteForRun removes a run's attachment rows (archive). Blobs are the
// sweep's job.
func (s *Attachments) DeleteForRun(ctx context.Context, runID string) error {
	return s.db.DeleteAttachmentsForRun(ctx, runID)
}

// DeleteForTicket removes a ticket's attachment rows — the fix for the old
// ticket_goal leak, called by the ticket factory's Delete.
func (s *Attachments) DeleteForTicket(ctx context.Context, ticketID string) error {
	return s.db.DeleteAttachmentsForTicket(ctx, ticketID)
}

// GCOrphans removes one user's never-claimed uploads older than olderThan
// ("" = everyone's; rows only, the blob sweep reclaims the bytes).
func (s *Attachments) GCOrphans(ctx context.Context, userID string, olderThan time.Duration) (int, error) {
	ids, err := s.db.UnclaimedAttachmentIDsBefore(ctx, userID, s.now().Add(-olderThan))
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	if err := s.db.DeleteAttachments(ctx, ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}
