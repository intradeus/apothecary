// Package filetest is the filestore port contract (AttachmentDB and
// SnapshotDB), run against every implementation: Mem in filestore's own
// tests, Postgres in pgstore's. Production runs only Postgres, so what it
// does is what this asserts: a Mem that differs makes the unit tier prove the
// wrong thing.
package filetest

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"apothecary/internal/platform/filestore"
)

// DB is both ports: one store implements them.
type DB interface {
	filestore.AttachmentDB
	filestore.SnapshotDB
}

var t0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// asRead is a time the way a timestamptz column hands it back: whole
// microseconds, truncated rather than rounded, in the process's zone.
func asRead(at time.Time) time.Time { return at.Truncate(time.Microsecond).Local() }

func upload(id, user string, at time.Time) filestore.Attachment {
	return filestore.Attachment{ID: id, UserID: user, Filename: id + ".txt", Mime: "text/plain", Size: 3, SHA256: "sha-" + id, CreatedAt: at}
}

func logOf(id, run, stage string, attempt int, at time.Time) filestore.Snapshot {
	return filestore.Snapshot{ID: id, RunID: run, Kind: filestore.KindLog, StageID: stage, Attempt: attempt,
		Filename: "f.log", Mime: "text/plain", Size: 1, SHA256: "sha-" + id, CreatedAt: at}
}

func pingFile(id, run, ping string, at time.Time) filestore.Snapshot {
	return filestore.Snapshot{ID: id, RunID: run, Kind: filestore.KindPingFile, StageID: "plan", PingID: ping, Path: "a/f.md",
		Filename: "f.md", Mime: "text/markdown", Size: 1, SHA256: "sha-" + id, CreatedAt: at}
}

func sessionOf(id, run, stage string, attempt int, at time.Time) filestore.Snapshot {
	return filestore.Snapshot{ID: id, RunID: run, Kind: filestore.KindSession, StageID: stage, Attempt: attempt,
		Filename: stage + ".session.jsonl", Mime: "application/x-ndjson", Size: 1, SHA256: "sha-" + id, CreatedAt: at}
}

func insertAll(t *testing.T, db DB, rows ...filestore.Attachment) {
	t.Helper()
	for _, a := range rows {
		if err := db.InsertAttachment(context.Background(), a); err != nil {
			t.Fatalf("insert %s: %v", a.ID, err)
		}
	}
}

func captureAll(t *testing.T, db DB, rows ...filestore.Snapshot) {
	t.Helper()
	for _, s := range rows {
		if err := db.InsertSnapshot(context.Background(), s); err != nil {
			t.Fatalf("insert %s: %v", s.ID, err)
		}
	}
}

func get(t *testing.T, db DB, id string) filestore.Attachment {
	t.Helper()
	a, err := db.GetAttachment(context.Background(), id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return a
}

func attachmentIDs(rows []filestore.Attachment, err error) []string {
	if err != nil {
		return []string{"error: " + err.Error()}
	}
	out := []string{}
	for _, a := range rows {
		out = append(out, a.ID)
	}
	return out
}

func snapshotIDs(rows []filestore.Snapshot, err error) []string {
	if err != nil {
		return []string{"error: " + err.Error()}
	}
	out := []string{}
	for _, s := range rows {
		out = append(out, s.ID)
	}
	return out
}

// RunContract exercises one implementation. open must return a fresh, empty
// store.
//
// seedTicket makes a ticket row exist: attachments.ticket_id is a foreign key
// in Postgres and the port has no way to make the parent. Mem has no tickets
// table, so it passes nil; the one case only that key can fail then does not
// run, which leaves a claim onto a missing ticket visible to Postgres alone.
func RunContract(t *testing.T, open func(t *testing.T) DB, seedTicket func(t *testing.T, db DB, id string)) {
	t.Helper()
	ctx := context.Background()
	ticket := func(t *testing.T, db DB, id string) {
		t.Helper()
		if seedTicket != nil {
			seedTicket(t, db, id)
		}
	}

	t.Run("attachment roundtrip", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		in := filestore.Attachment{ID: "a1", UserID: "u1", Filename: "spec.md", Mime: "text/markdown", Size: 1 << 40, SHA256: "ab12", CreatedAt: t0}
		onTicket := upload("a2", "u1", t0)
		onTicket.TicketID, onTicket.RemoteID = "t1", "10001"
		onRun := upload("a3", "u1", t0)
		onRun.RunID = "r1"
		onPing := upload("a4", "u1", t0)
		onPing.RunID, onPing.PingID = "r1", "p1"
		insertAll(t, db, in, onTicket, onRun, onPing)
		for _, want := range []filestore.Attachment{in, onTicket, onRun, onPing} {
			want.CreatedAt = asRead(want.CreatedAt)
			if got := get(t, db, want.ID); !reflect.DeepEqual(got, want) {
				t.Errorf("roundtrip = %+v, want %+v", got, want)
			}
		}
		if got := get(t, db, "a1"); !got.Unclaimed() {
			t.Errorf("a fresh upload reads as claimed: %+v", got)
		}
		if got := get(t, db, "a3"); got.Unclaimed() {
			t.Errorf("a row inserted with a run reads as unclaimed: %+v", got)
		}
		// No owner column is required: an upload with nobody behind it stands.
		insertAll(t, db, upload("a5", "", t0))
		if got := get(t, db, "a5"); got.UserID != "" {
			t.Errorf("empty owner = %q", got.UserID)
		}
	})

	t.Run("attachment timestamps are stored in microseconds", func(t *testing.T) {
		db := open(t)
		at := time.Date(2026, 3, 4, 7, 6, 7, 999_999_999, time.FixedZone("elsewhere", 2*60*60))
		insertAll(t, db, upload("a1", "u1", at))
		got := get(t, db, "a1").CreatedAt
		if want := asRead(at); !reflect.DeepEqual(got, want) {
			t.Errorf("created_at = %v, want %v", got, want)
		}
		insertAll(t, db, upload("a2", "u1", time.Time{}))
		if got := get(t, db, "a2").CreatedAt; !got.IsZero() {
			t.Errorf("zero time = %v", got)
		}
	})

	t.Run("attachment insert refuses what the schema does", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		first := upload("a1", "u1", t0)
		insertAll(t, db, first)
		dup := upload("a1", "u2", t0.Add(time.Hour))
		dup.Filename = "other.txt"
		if err := db.InsertAttachment(ctx, dup); err == nil {
			t.Error("a duplicate id was stored")
		}
		if got := get(t, db, "a1"); got.UserID != "u1" || got.Filename != first.Filename {
			t.Errorf("duplicate insert overwrote the row: %+v", got)
		}
		twoOwners := upload("a2", "u1", t0)
		twoOwners.TicketID, twoOwners.RunID = "t1", "r1"
		if err := db.InsertAttachment(ctx, twoOwners); err == nil {
			t.Error("a row with a ticket and a run was stored")
		}
		noRun := upload("a3", "u1", t0)
		noRun.PingID = "p1"
		if err := db.InsertAttachment(ctx, noRun); err == nil {
			t.Error("a ping file without a run was stored")
		}
		pingOnTicket := upload("a4", "u1", t0)
		pingOnTicket.TicketID, pingOnTicket.PingID = "t1", "p1"
		if err := db.InsertAttachment(ctx, pingOnTicket); err == nil {
			t.Error("a ping file on a ticket was stored")
		}
		for _, id := range []string{"a2", "a3", "a4"} {
			if _, err := db.GetAttachment(ctx, id); !errors.Is(err, filestore.ErrNotFound) {
				t.Errorf("refused %s = %v", id, err)
			}
		}
	})

	// What a text column cannot hold never gets in. Lookups with such text are
	// not here: Postgres answers with a raw encoding error, not ErrNotFound.
	t.Run("text columns refuse NUL and invalid UTF-8", func(t *testing.T) {
		db := open(t)
		for _, bad := range []string{"a\x00b", "a\xffb"} {
			a := upload("a1", "u1", t0)
			a.Filename = bad
			if err := db.InsertAttachment(ctx, a); err == nil {
				t.Errorf("attachment filename %q stored", bad)
			}
			s := logOf("s1", "r1", "b", 0, t0)
			s.Filename = bad
			if err := db.InsertSnapshot(ctx, s); err == nil {
				t.Errorf("snapshot filename %q stored", bad)
			}
		}
		if _, err := db.GetAttachment(ctx, "a1"); !errors.Is(err, filestore.ErrNotFound) {
			t.Errorf("a refused attachment is readable: %v", err)
		}
		if _, err := db.GetSnapshot(ctx, "s1"); !errors.Is(err, filestore.ErrNotFound) {
			t.Errorf("a refused snapshot is readable: %v", err)
		}
	})

	t.Run("attachment not found", func(t *testing.T) {
		db := open(t)
		if _, err := db.GetAttachment(ctx, "nope"); !errors.Is(err, filestore.ErrNotFound) {
			t.Errorf("missing = %v, want ErrNotFound", err)
		}
		// A reader of nothing gets nil, not an empty slice.
		if rows, err := db.AttachmentsForTicket(ctx, "nope"); rows != nil || err != nil {
			t.Errorf("for ticket = %#v, %v", rows, err)
		}
		if rows, err := db.AttachmentsForRun(ctx, "nope"); rows != nil || err != nil {
			t.Errorf("for run = %#v, %v", rows, err)
		}
		if rows, err := db.AttachmentsForPing(ctx, "nope"); rows != nil || err != nil {
			t.Errorf("for ping = %#v, %v", rows, err)
		}
	})

	t.Run("a claim names exactly one owner", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		insertAll(t, db, upload("a1", "u1", t0))
		for _, c := range [][3]string{{"", "", ""}, {"t1", "r1", ""}, {"", "", "p1"}, {"t1", "r1", "p1"}} {
			if err := db.ClaimAttachments(ctx, "u1", []string{"a1"}, c[0], c[1], c[2]); err == nil {
				t.Errorf("claim ticket=%q run=%q ping=%q accepted", c[0], c[1], c[2])
			}
			// The same refusal with nothing to claim: the arguments are wrong
			// whatever they match.
			if err := db.ClaimAttachments(ctx, "u1", nil, c[0], c[1], c[2]); err == nil {
				t.Errorf("empty claim ticket=%q run=%q ping=%q accepted", c[0], c[1], c[2])
			}
		}
		if got := get(t, db, "a1"); !got.Unclaimed() || got.PingID != "" {
			t.Errorf("refused claim wrote: %+v", got)
		}
	})

	t.Run("a claim is the uploader's and one shot", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		ticket(t, db, "t2")
		insertAll(t, db, upload("mine", "u1", t0), upload("theirs", "u2", t0), upload("taken", "u1", t0), upload("ticketed", "u1", t0), upload("nobodys", "", t0))
		if err := db.ClaimAttachments(ctx, "u1", []string{"taken"}, "", "r0", ""); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"ticketed"}, "t1", "", ""); err != nil {
			t.Fatal(err)
		}
		// One list of everything a caller might re-send: only the uploader's
		// still-unclaimed row moves, and nothing complains.
		ids := []string{"mine", "mine", "theirs", "taken", "ticketed", "ghost", "nobodys"}
		if err := db.ClaimAttachments(ctx, "u1", ids, "", "r1", "p1"); err != nil {
			t.Fatalf("mixed claim = %v", err)
		}
		if got := get(t, db, "mine"); got.RunID != "r1" || got.PingID != "p1" || got.TicketID != "" {
			t.Errorf("mine = %+v", got)
		}
		if got := get(t, db, "theirs"); !got.Unclaimed() {
			t.Errorf("someone else's upload was taken: %+v", got)
		}
		if got := get(t, db, "taken"); got.RunID != "r0" || got.PingID != "" {
			t.Errorf("a claimed row was re-parented: %+v", got)
		}
		if got := get(t, db, "ticketed"); got.TicketID != "t1" || got.RunID != "" || got.PingID != "" {
			t.Errorf("a ticket's row was re-parented: %+v", got)
		}
		if got := get(t, db, "nobodys"); !got.Unclaimed() {
			t.Errorf("an owner-less row went to a user: %+v", got)
		}
		// Re-claiming onto a ticket, or adding a ping afterwards, is no way in.
		if err := db.ClaimAttachments(ctx, "u1", []string{"mine"}, "t2", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"taken"}, "", "r0", "p9"); err != nil {
			t.Fatal(err)
		}
		if got := get(t, db, "mine"); got.TicketID != "" || got.RunID != "r1" {
			t.Errorf("claimed twice: %+v", got)
		}
		if got := get(t, db, "taken"); got.PingID != "" {
			t.Errorf("a ping was added to a claimed row: %+v", got)
		}
		// "" is a user like any other in a claim, not a wildcard: it reaches
		// only owner-less rows.
		if err := db.ClaimAttachments(ctx, "", []string{"theirs", "nobodys"}, "", "r2", ""); err != nil {
			t.Fatal(err)
		}
		if got := get(t, db, "theirs"); !got.Unclaimed() {
			t.Errorf("the empty user took a row: %+v", got)
		}
		if got := get(t, db, "nobodys"); got.RunID != "r2" {
			t.Errorf("owner-less row = %+v", got)
		}
		for _, ids := range [][]string{nil, {}} {
			if err := db.ClaimAttachments(ctx, "u1", ids, "", "r1", ""); err != nil {
				t.Errorf("claim of no ids (%#v) = %v", ids, err)
			}
		}
	})

	t.Run("a ticket claim cannot carry a ping", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		insertAll(t, db, upload("a1", "u1", t0), upload("a2", "u1", t0), upload("a3", "u2", t0))
		// A ping rides a run. The schema says so row by row, all or nothing...
		if err := db.ClaimAttachments(ctx, "u1", []string{"a1", "a2"}, "t1", "", "p1"); err == nil {
			t.Error("a claim put a ping on a ticket")
		}
		for _, id := range []string{"a1", "a2"} {
			if got := get(t, db, id); !got.Unclaimed() || got.PingID != "" {
				t.Errorf("refused claim wrote %s: %+v", id, got)
			}
		}
		// ...so one that matches no row has nothing to refuse.
		if err := db.ClaimAttachments(ctx, "u1", []string{"a3", "ghost"}, "t1", "", "p1"); err != nil {
			t.Errorf("claim matching nothing = %v", err)
		}
	})

	t.Run("a chat claim takes every id or none", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		insertAll(t, db, upload("mine", "u1", t0), upload("mine2", "u1", t0), upload("theirs", "u2", t0),
			upload("taken", "u1", t0), upload("ticketed", "u1", t0))
		if err := db.ClaimAttachments(ctx, "u1", []string{"taken"}, "", "r0", ""); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"ticketed"}, "t1", "", ""); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"theirs", "taken", "ticketed", "ghost"} {
			err := db.ClaimAttachmentsForChat(ctx, "u1", []string{"mine", bad}, "r1", filestore.ChatTakeOver)
			if !errors.Is(err, filestore.ErrNotClaimable) {
				t.Errorf("claim with %s = %v, want ErrNotClaimable", bad, err)
			}
			if got := get(t, db, "mine"); !got.Unclaimed() || got.Chat != "" {
				t.Errorf("a refused claim (%s) took mine: %+v", bad, got)
			}
		}
		if got := get(t, db, "taken"); got.RunID != "r0" || got.Chat != "" {
			t.Errorf("a refused claim re-parented a claimed row: %+v", got)
		}
		// An id named twice is one file.
		if err := db.ClaimAttachmentsForChat(ctx, "u1", []string{"mine", "mine2", "mine"}, "r1", filestore.ChatAsk); err != nil {
			t.Fatalf("claim = %v", err)
		}
		for _, id := range []string{"mine", "mine2"} {
			if got := get(t, db, id); got.RunID != "r1" || got.Chat != filestore.ChatAsk || got.PingID != "" || got.TicketID != "" {
				t.Errorf("%s = %+v", id, got)
			}
		}
		if got := attachmentIDs(db.AttachmentsForRun(ctx, "r1")); !slices.Equal(got, []string{"mine", "mine2"}) {
			t.Errorf("run's files = %v", got)
		}
		// One shot, like every claim.
		if err := db.ClaimAttachmentsForChat(ctx, "u1", []string{"mine"}, "r2", filestore.ChatTakeOver); !errors.Is(err, filestore.ErrNotClaimable) {
			t.Errorf("second claim = %v", err)
		}
		for _, ids := range [][]string{nil, {}} {
			if err := db.ClaimAttachmentsForChat(ctx, "u1", ids, "r1", filestore.ChatTakeOver); err != nil {
				t.Errorf("claim of no ids (%#v) = %v", ids, err)
			}
		}
	})

	t.Run("a chat unclaim gives back exactly that claim", func(t *testing.T) {
		db := open(t)
		insertAll(t, db, upload("mine", "u1", t0), upload("other-run", "u1", t0), upload("other-chat", "u1", t0),
			upload("theirs", "u2", t0), upload("goal", "u1", t0))
		claim := func(user, id, runID, chat string) {
			t.Helper()
			if err := db.ClaimAttachmentsForChat(ctx, user, []string{id}, runID, chat); err != nil {
				t.Fatal(err)
			}
		}
		claim("u1", "mine", "r1", filestore.ChatAsk)
		claim("u1", "other-run", "r2", filestore.ChatAsk)
		claim("u1", "other-chat", "r1", filestore.ChatTakeOver)
		claim("u2", "theirs", "r1", filestore.ChatAsk)
		if err := db.ClaimAttachments(ctx, "u1", []string{"goal"}, "", "r1", ""); err != nil {
			t.Fatal(err)
		}
		all := []string{"mine", "other-run", "other-chat", "theirs", "goal", "ghost"}
		if err := db.UnclaimAttachmentsForChat(ctx, "u1", all, "r1", filestore.ChatAsk); err != nil {
			t.Fatalf("unclaim = %v", err)
		}
		if got := get(t, db, "mine"); !got.Unclaimed() || got.Chat != "" || got.ChatName != "" {
			t.Errorf("mine = %+v, want unclaimed", got)
		}
		for id, want := range map[string][2]string{
			"other-run": {"r2", filestore.ChatAsk}, "other-chat": {"r1", filestore.ChatTakeOver},
			"theirs": {"r1", filestore.ChatAsk}, "goal": {"r1", ""},
		} {
			if got := get(t, db, id); got.RunID != want[0] || got.Chat != want[1] {
				t.Errorf("%s = %+v, want run %q chat %q", id, got, want[0], want[1])
			}
		}
		// Given back, it can be sent again.
		claim("u1", "mine", "r1", filestore.ChatAsk)
	})

	t.Run("a chat claim names each file for good, past the chat's names", func(t *testing.T) {
		db := open(t)
		shot := func(id string, minute int) filestore.Attachment {
			a := upload(id, "u1", t0.Add(time.Duration(minute)*time.Minute))
			a.Filename = "image.png"
			return a
		}
		insertAll(t, db, shot("older", 0), shot("newer", 1), shot("x", 2), shot("y", 3), shot("asked", 4), shot("elsewhere", 5))
		claim := func(runID, chat string, ids ...string) {
			t.Helper()
			if err := db.ClaimAttachmentsForChat(ctx, "u1", ids, runID, chat); err != nil {
				t.Fatal(err)
			}
		}
		names := func() map[string]string {
			out := map[string]string{}
			for _, id := range []string{"older", "newer", "x", "y", "asked", "elsewhere"} {
				out[id] = get(t, db, id).ChatName
			}
			return out
		}
		// Sent the other way round from how they were made: the first sent
		// keeps image.png when the older one follows.
		claim("r1", filestore.ChatTakeOver, "newer")
		claim("r1", filestore.ChatTakeOver, "older")
		// One message's files, in the order it gives them.
		claim("r1", filestore.ChatTakeOver, "y", "x", "y")
		// Each chat of each run has names of its own.
		claim("r1", filestore.ChatAsk, "asked")
		claim("r2", filestore.ChatTakeOver, "elsewhere")
		want := map[string]string{"newer": "image.png", "older": "image-2.png", "y": "image-3.png", "x": "image-4.png",
			"asked": "image.png", "elsewhere": "image.png"}
		if got := names(); !maps.Equal(got, want) {
			t.Errorf("names = %v, want %v", got, want)
		}
		// A name given back is free again; the others stay as they were.
		if err := db.UnclaimAttachmentsForChat(ctx, "u1", []string{"older"}, "r1", filestore.ChatTakeOver); err != nil {
			t.Fatal(err)
		}
		insertAll(t, db, shot("again", 6))
		claim("r1", filestore.ChatTakeOver, "again")
		if got := get(t, db, "again").ChatName; got != "image-2.png" {
			t.Errorf("after a name was given back = %q", got)
		}
		want["older"] = ""
		if got := names(); !maps.Equal(got, want) {
			t.Errorf("names after = %v, want %v", got, want)
		}
	})

	t.Run("a chat claim names its run and one of its chats", func(t *testing.T) {
		db := open(t)
		insertAll(t, db, upload("a1", "u1", t0))
		for _, c := range [][2]string{{"r1", ""}, {"r1", "shout"}, {"", filestore.ChatTakeOver}} {
			for _, ids := range [][]string{{"a1"}, nil} {
				if err := db.ClaimAttachmentsForChat(ctx, "u1", ids, c[0], c[1]); err == nil || errors.Is(err, filestore.ErrNotClaimable) {
					t.Errorf("claim run=%q chat=%q ids=%v = %v", c[0], c[1], ids, err)
				}
			}
		}
		if got := get(t, db, "a1"); !got.Unclaimed() || got.Chat != "" {
			t.Errorf("refused claim wrote: %+v", got)
		}
	})

	t.Run("a chat file is its run's and no answer's", func(t *testing.T) {
		db := open(t)
		ok := upload("ok", "u1", t0)
		ok.RunID, ok.Chat, ok.ChatName = "r1", filestore.ChatTakeOver, "ok.txt"
		insertAll(t, db, ok)
		if got := get(t, db, "ok"); got.Chat != filestore.ChatTakeOver || got.RunID != "r1" || got.ChatName != "ok.txt" {
			t.Errorf("read = %+v", got)
		}
		for name, bad := range map[string]func(*filestore.Attachment){
			"unknown chat": func(a *filestore.Attachment) { a.RunID, a.Chat, a.ChatName = "r1", "shout", "b.txt" },
			"no run":       func(a *filestore.Attachment) { a.Chat, a.ChatName = filestore.ChatAsk, "b.txt" },
			"an answer's": func(a *filestore.Attachment) {
				a.RunID, a.PingID, a.Chat, a.ChatName = "r1", "p1", filestore.ChatAsk, "b.txt"
			},
			"no name in its chat": func(a *filestore.Attachment) { a.RunID, a.Chat = "r1", filestore.ChatAsk },
			"a name in no chat":   func(a *filestore.Attachment) { a.RunID, a.ChatName = "r1", "b.txt" },
			"a name its chat has": func(a *filestore.Attachment) { a.RunID, a.Chat, a.ChatName = "r1", filestore.ChatTakeOver, "ok.txt" },
		} {
			a := upload("bad", "u1", t0)
			bad(&a)
			if err := db.InsertAttachment(ctx, a); err == nil {
				t.Errorf("%s: stored", name)
			}
		}
		if _, err := db.GetAttachment(ctx, "bad"); !errors.Is(err, filestore.ErrNotFound) {
			t.Errorf("a refused row is readable: %v", err)
		}
	})

	// Only the foreign key can fail this; Mem has no tickets to check against.
	if seedTicket != nil {
		t.Run("a claim onto a missing ticket is refused", func(t *testing.T) {
			db := open(t)
			insertAll(t, db, upload("a1", "u1", t0), upload("a2", "u1", t0))
			if err := db.ClaimAttachments(ctx, "u1", []string{"a1", "a2"}, "ghost", "", ""); err == nil {
				t.Error("claim onto a missing ticket succeeded")
			}
			for _, id := range []string{"a1", "a2"} {
				if got := get(t, db, id); !got.Unclaimed() {
					t.Errorf("refused claim wrote %s: %+v", id, got)
				}
			}
			// The key is checked on the rows the UPDATE touched: none, no check.
			if err := db.ClaimAttachments(ctx, "u2", []string{"a1"}, "ghost", "", ""); err != nil {
				t.Errorf("claim matching nothing = %v", err)
			}
		})
	}

	t.Run("a ticket holds one copy of each remote file", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		ticket(t, db, "t2")
		remote := func(id, user, remoteID string) filestore.Attachment {
			a := upload(id, user, t0)
			a.RemoteID = remoteID
			return a
		}
		held := remote("held", "u1", "r-1")
		held.TicketID = "t1"
		// Unclaimed copies of one file stand side by side: two imports racing
		// each save theirs before either claims.
		insertAll(t, db, held, remote("again", "u1", "r-1"), remote("twin", "u1", "r-1"),
			remote("new", "u1", "r-2"), remote("elsewhere", "u1", "r-1"), upload("plain", "u1", t0), upload("plain2", "u1", t0))
		if got := get(t, db, "again"); got.RemoteID != "r-1" || !got.Unclaimed() {
			t.Errorf("unclaimed copy = %+v", got)
		}
		// A second row of r-1 on t1, inserted or claimed, is refused whole.
		dup := remote("dup", "u1", "r-1")
		dup.TicketID = "t1"
		if err := db.InsertAttachment(ctx, dup); err == nil {
			t.Error("a second copy of a remote file was stored on its ticket")
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"new", "again"}, "t1", "", ""); err == nil {
			t.Error("a claim put a second copy of a remote file on its ticket")
		}
		if got := get(t, db, "new"); !got.Unclaimed() {
			t.Errorf("refused claim wrote new: %+v", got)
		}
		// Two copies in one claim collide with each other.
		if err := db.ClaimAttachments(ctx, "u1", []string{"again", "twin"}, "t2", "", ""); err == nil {
			t.Error("one claim put two copies of a remote file on a ticket")
		}
		// Another ticket, another file, a run, and uploads ('' is no id) are free.
		for _, c := range []struct {
			ids         []string
			ticket, run string
		}{{[]string{"elsewhere"}, "t2", ""}, {[]string{"new", "plain", "plain2"}, "t1", ""}, {[]string{"twin"}, "", "r1"}} {
			if err := db.ClaimAttachments(ctx, "u1", c.ids, c.ticket, c.run, ""); err != nil {
				t.Errorf("claim %v = %v", c.ids, err)
			}
		}
		if got := attachmentIDs(db.AttachmentsForTicket(ctx, "t1")); !slices.Equal(got, []string{"held", "new", "plain", "plain2"}) {
			t.Errorf("t1 = %v", got)
		}
		if got := get(t, db, "elsewhere"); got.TicketID != "t2" || got.RemoteID != "r-1" {
			t.Errorf("elsewhere = %+v", got)
		}
	})

	t.Run("a ticket's file without a remote id can adopt one", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		ticket(t, db, "t2")
		onTicket := func(id, ticketID, remoteID string) filestore.Attachment {
			a := upload(id, "u1", t0)
			a.TicketID, a.RemoteID = ticketID, remoteID
			return a
		}
		insertAll(t, db, onTicket("legacy", "t1", ""), onTicket("legacy2", "t1", ""), onTicket("held", "t1", "r-1"),
			onTicket("theirs", "t2", ""), upload("free", "u1", t0))
		adopt := func(ticketID, id, remoteID string) bool {
			t.Helper()
			ok, err := db.AdoptRemoteAttachment(ctx, ticketID, id, remoteID)
			if err != nil {
				t.Fatalf("adopt %s on %s = %v", id, ticketID, err)
			}
			return ok
		}
		if !adopt("t1", "legacy", "r-2") {
			t.Error("a legacy file was not adopted")
		}
		if got := get(t, db, "legacy"); got.RemoteID != "r-2" || got.TicketID != "t1" {
			t.Errorf("adopted = %+v", got)
		}
		// Only a row of that ticket, without a remote id, is adopted.
		for _, c := range [][3]string{{"t1", "legacy", "r-3"}, {"t1", "held", "r-3"}, {"t1", "theirs", "r-3"},
			{"t1", "free", "r-3"}, {"", "free", "r-3"}, {"t1", "ghost", "r-3"}} {
			if adopt(c[0], c[1], c[2]) {
				t.Errorf("adopt %s on %q took", c[1], c[0])
			}
		}
		if got := get(t, db, "held"); got.RemoteID != "r-1" {
			t.Errorf("held = %+v", got)
		}
		// A remote id the ticket already holds is refused, the row untouched.
		if ok, err := db.AdoptRemoteAttachment(ctx, "t1", "legacy2", "r-1"); ok || err == nil {
			t.Errorf("a second copy of r-1 was adopted: %v, %v", ok, err)
		}
		if got := get(t, db, "legacy2"); got.RemoteID != "" {
			t.Errorf("refused adopt wrote legacy2: %+v", got)
		}
		// Another ticket may hold the same remote id.
		if !adopt("t2", "theirs", "r-1") {
			t.Error("t2 could not adopt r-1")
		}
	})

	t.Run("attachment readers: scope and order", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		ticket(t, db, "t2")
		// Inserted out of order: created_at, then id on a tie.
		insertAll(t, db, upload("c", "u1", t0.Add(time.Minute)), upload("b", "u1", t0), upload("a", "u1", t0),
			upload("d", "u1", t0.Add(-time.Minute)), upload("other-run", "u1", t0), upload("other-ticket", "u1", t0), upload("free", "u1", t0))
		if err := db.ClaimAttachments(ctx, "u1", []string{"a", "b"}, "", "r1", "p1"); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"c"}, "", "r1", ""); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"d"}, "", "r1", "p2"); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"other-run"}, "", "r2", ""); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"other-ticket"}, "t2", "", ""); err != nil {
			t.Fatal(err)
		}
		// A ping's files are the run's too.
		if got := attachmentIDs(db.AttachmentsForRun(ctx, "r1")); !slices.Equal(got, []string{"d", "a", "b", "c"}) {
			t.Errorf("for run = %v", got)
		}
		if got := attachmentIDs(db.AttachmentsForPing(ctx, "p1")); !slices.Equal(got, []string{"a", "b"}) {
			t.Errorf("for ping = %v", got)
		}
		if got := attachmentIDs(db.AttachmentsForTicket(ctx, "t2")); !slices.Equal(got, []string{"other-ticket"}) {
			t.Errorf("for ticket = %v", got)
		}
		if rows, err := db.AttachmentsForTicket(ctx, "t1"); rows != nil || err != nil {
			t.Errorf("ticket with nothing = %#v, %v", rows, err)
		}
		// "" names nothing: unclaimed rows are nobody's run, ticket or ping.
		if rows, err := db.AttachmentsForRun(ctx, ""); rows != nil || err != nil {
			t.Errorf(`for run "" = %#v, %v`, rows, err)
		}
		if rows, err := db.AttachmentsForTicket(ctx, ""); rows != nil || err != nil {
			t.Errorf(`for ticket "" = %#v, %v`, rows, err)
		}
		if rows, err := db.AttachmentsForPing(ctx, ""); rows != nil || err != nil {
			t.Errorf(`for ping "" = %#v, %v`, rows, err)
		}
	})

	t.Run("attachment deletes take what they name", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		ticket(t, db, "t2")
		insertAll(t, db, upload("goal", "u1", t0), upload("answer", "u1", t0), upload("other", "u1", t0),
			upload("tick", "u1", t0), upload("tock", "u1", t0), upload("free", "u1", t0))
		for id, owner := range map[string][3]string{
			"goal": {"", "r1", ""}, "answer": {"", "r1", "p1"}, "other": {"", "r2", ""}, "tick": {"t1", "", ""}, "tock": {"t2", "", ""},
		} {
			if err := db.ClaimAttachments(ctx, "u1", []string{id}, owner[0], owner[1], owner[2]); err != nil {
				t.Fatal(err)
			}
		}
		left := func() []string {
			t.Helper()
			var out []string
			for _, id := range []string{"goal", "answer", "other", "tick", "tock", "free"} {
				if _, err := db.GetAttachment(ctx, id); err == nil {
					out = append(out, id)
				} else if !errors.Is(err, filestore.ErrNotFound) {
					t.Fatal(err)
				}
			}
			return out
		}
		// "" and an unknown owner match nothing, least of all unclaimed rows.
		for _, id := range []string{"", "ghost"} {
			if err := db.DeleteAttachmentsForRun(ctx, id); err != nil {
				t.Errorf("delete for run %q = %v", id, err)
			}
			if err := db.DeleteAttachmentsForTicket(ctx, id); err != nil {
				t.Errorf("delete for ticket %q = %v", id, err)
			}
		}
		if got := left(); len(got) != 6 {
			t.Fatalf("deleting nothing took rows: %v", got)
		}
		// A run takes its ping files, and only its own.
		if err := db.DeleteAttachmentsForRun(ctx, "r1"); err != nil {
			t.Fatal(err)
		}
		if got := left(); !slices.Equal(got, []string{"other", "tick", "tock", "free"}) {
			t.Errorf("after run delete = %v", got)
		}
		if rows, _ := db.AttachmentsForPing(ctx, "p1"); rows != nil {
			t.Errorf("ping files survived their run: %+v", rows)
		}
		if err := db.DeleteAttachmentsForTicket(ctx, "t1"); err != nil {
			t.Fatal(err)
		}
		if got := left(); !slices.Equal(got, []string{"other", "tock", "free"}) {
			t.Errorf("after ticket delete = %v", got)
		}
		// By id: unknown ids are ignored, nothing listed is nothing done, and
		// a row goes whatever owns it.
		for _, ids := range [][]string{nil, {}} {
			if err := db.DeleteAttachments(ctx, ids); err != nil {
				t.Errorf("delete of no ids (%#v) = %v", ids, err)
			}
		}
		if err := db.DeleteAttachments(ctx, []string{"other", "free", "ghost"}); err != nil {
			t.Fatal(err)
		}
		if got := left(); !slices.Equal(got, []string{"tock"}) {
			t.Errorf("after delete by id = %v", got)
		}
	})

	t.Run("orphan listing", func(t *testing.T) {
		db := open(t)
		ticket(t, db, "t1")
		insertAll(t, db, upload("old-u1", "u1", t0), upload("old-u2", "u2", t0), upload("young-u1", "u1", t0.Add(2*time.Hour)),
			upload("old-run", "u1", t0), upload("old-ticket", "u1", t0), upload("old-nobody", "", t0))
		if err := db.ClaimAttachments(ctx, "u1", []string{"old-run"}, "", "r1", ""); err != nil {
			t.Fatal(err)
		}
		if err := db.ClaimAttachments(ctx, "u1", []string{"old-ticket"}, "t1", "", ""); err != nil {
			t.Fatal(err)
		}
		// The SQL has no ORDER BY, so the suite sorts: order is not promised.
		orphans := func(user string, cutoff time.Time) []string {
			t.Helper()
			ids, err := db.UnclaimedAttachmentIDsBefore(ctx, user, cutoff)
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(ids)
			return ids
		}
		cutoff := t0.Add(time.Hour)
		// "" is everyone's, unlike in a claim.
		if got := orphans("", cutoff); !slices.Equal(got, []string{"old-nobody", "old-u1", "old-u2"}) {
			t.Errorf("everyone's = %v", got)
		}
		if got := orphans("u1", cutoff); !slices.Equal(got, []string{"old-u1"}) {
			t.Errorf("u1's = %v", got)
		}
		if got := orphans("", t0.Add(3*time.Hour)); !slices.Equal(got, []string{"old-nobody", "old-u1", "old-u2", "young-u1"}) {
			t.Errorf("later cutoff = %v", got)
		}
		// The cutoff is exclusive.
		if got := orphans("", t0); got != nil {
			t.Errorf("at the cutoff = %#v", got)
		}
		if got := orphans("", t0.Add(time.Microsecond)); len(got) != 3 {
			t.Errorf("a microsecond past = %v", got)
		}
		// Both sides of the comparison are in microseconds: nanoseconds apart
		// is the same instant, so not yet before it.
		if got := orphans("", t0.Add(999*time.Nanosecond)); got != nil {
			t.Errorf("under a microsecond past = %#v", got)
		}
		if got := orphans("ghost", cutoff); got != nil {
			t.Errorf("a user with nothing = %#v", got)
		}
		late := upload("nanos", "u3", t0.Add(100*time.Nanosecond))
		insertAll(t, db, late)
		if got := orphans("u3", t0.Add(900*time.Nanosecond)); got != nil {
			t.Errorf("within one microsecond = %#v", got)
		}
	})

	t.Run("snapshot roundtrip, each kind", func(t *testing.T) {
		db := open(t)
		output := filestore.Snapshot{ID: "s1", RunID: "r1", Kind: filestore.KindOutput, StageID: "plan", Attempt: 3,
			Name: "plan", Type: "file", Path: "artifacts/plan.md", Filename: "plan.md", Mime: "text/markdown", Size: 1 << 40, SHA256: "ab", Truncated: true, CreatedAt: t0}
		untyped := filestore.Snapshot{ID: "s4", RunID: "r1", Kind: filestore.KindOutput, StageID: "plan", Attempt: 1,
			Name: "plan", Path: "artifacts/plan.md", Filename: "plan.md", Mime: "text/markdown", Size: 1, SHA256: "ab", CreatedAt: t0}
		log := logOf("s2", "r1", "_provision", 0, t0)
		ping := pingFile("s3", "r1", "p1", t0)
		session := sessionOf("s5", "r1", "plan", 2, t0)
		captureAll(t, db, output, untyped, log, ping, session)
		for _, want := range []filestore.Snapshot{output, untyped, log, ping, session} {
			got, err := db.GetSnapshot(ctx, want.ID)
			want.CreatedAt = asRead(want.CreatedAt)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("roundtrip = %+v, %v, want %+v", got, err, want)
			}
		}
	})

	t.Run("snapshot timestamps are stored in microseconds", func(t *testing.T) {
		db := open(t)
		at := time.Date(2026, 3, 4, 7, 6, 7, 999_999_999, time.FixedZone("elsewhere", 2*60*60))
		captureAll(t, db, logOf("s1", "r1", "b", 0, at))
		got, err := db.GetSnapshot(ctx, "s1")
		if want := asRead(at); err != nil || !reflect.DeepEqual(got.CreatedAt, want) {
			t.Errorf("created_at = %v, %v, want %v", got.CreatedAt, err, want)
		}
	})

	t.Run("snapshots are insert-only", func(t *testing.T) {
		db := open(t)
		captureAll(t, db, logOf("s1", "r1", "b", 0, t0))
		again := logOf("s1", "r2", "c", 4, t0.Add(time.Hour))
		if err := db.InsertSnapshot(ctx, again); err == nil {
			t.Error("a duplicate id was stored")
		}
		if got, err := db.GetSnapshot(ctx, "s1"); err != nil || got.RunID != "r1" || got.StageID != "b" {
			t.Errorf("duplicate insert overwrote the row: %+v, %v", got, err)
		}
	})

	t.Run("snapshot attribution is the schema's", func(t *testing.T) {
		db := open(t)
		good := filestore.Snapshot{ID: "bad", RunID: "r1", StageID: "b", Filename: "f", Mime: "m", SHA256: "aa", CreatedAt: t0}
		for name, s := range map[string]func(*filestore.Snapshot){
			"no kind":             func(s *filestore.Snapshot) {},
			"unknown kind":        func(s *filestore.Snapshot) { s.Kind = "bogus" },
			"output without name": func(s *filestore.Snapshot) { s.Kind, s.Path = filestore.KindOutput, "p" },
			"output without path": func(s *filestore.Snapshot) { s.Kind, s.Name = filestore.KindOutput, "n" },
			"output with ping":    func(s *filestore.Snapshot) { s.Kind, s.Name, s.Path, s.PingID = filestore.KindOutput, "n", "p", "x" },
			"log with name":       func(s *filestore.Snapshot) { s.Kind, s.Name = filestore.KindLog, "n" },
			"log with path":       func(s *filestore.Snapshot) { s.Kind, s.Path = filestore.KindLog, "p" },
			"log with ping":       func(s *filestore.Snapshot) { s.Kind, s.PingID = filestore.KindLog, "x" },
			"log with type":       func(s *filestore.Snapshot) { s.Kind, s.Type = filestore.KindLog, "file" },
			"ping file with type": func(s *filestore.Snapshot) {
				s.Kind, s.PingID, s.Path, s.Type = filestore.KindPingFile, "x", "p", "file"
			},
			"ping file, no ping":  func(s *filestore.Snapshot) { s.Kind, s.Path = filestore.KindPingFile, "p" },
			"ping file, no path":  func(s *filestore.Snapshot) { s.Kind, s.PingID = filestore.KindPingFile, "x" },
			"ping file with name": func(s *filestore.Snapshot) { s.Kind, s.PingID, s.Path, s.Name = filestore.KindPingFile, "x", "p", "n" },
			"session with name":   func(s *filestore.Snapshot) { s.Kind, s.Name = filestore.KindSession, "n" },
			"session with path":   func(s *filestore.Snapshot) { s.Kind, s.Path = filestore.KindSession, "p" },
			"session with ping":   func(s *filestore.Snapshot) { s.Kind, s.PingID = filestore.KindSession, "x" },
			"session with type":   func(s *filestore.Snapshot) { s.Kind, s.Type = filestore.KindSession, "file" },
		} {
			bad := good
			s(&bad)
			if err := db.InsertSnapshot(ctx, bad); err == nil {
				t.Errorf("%s: stored", name)
			}
		}
		if _, err := db.GetSnapshot(ctx, "bad"); !errors.Is(err, filestore.ErrNotFound) {
			t.Errorf("a refused row is readable: %v", err)
		}
	})

	t.Run("snapshot not found", func(t *testing.T) {
		db := open(t)
		if _, err := db.GetSnapshot(ctx, "nope"); !errors.Is(err, filestore.ErrNotFound) {
			t.Errorf("missing = %v, want ErrNotFound", err)
		}
		if rows, err := db.SnapshotsForRun(ctx, "nope"); rows != nil || err != nil {
			t.Errorf("for run = %#v, %v", rows, err)
		}
		if rows, err := db.SnapshotsForPing(ctx, "nope"); rows != nil || err != nil {
			t.Errorf("for ping = %#v, %v", rows, err)
		}
	})

	t.Run("snapshots for a run: stage, attempt, time, id", func(t *testing.T) {
		db := open(t)
		captureAll(t, db,
			logOf("z", "r1", "plan", 2, t0),
			logOf("y", "r1", "plan", 10, t0), // numeric: 10 sorts after 2
			logOf("x", "r1", "build", 1, t0.Add(time.Hour)),
			logOf("c", "r1", "plan", 1, t0.Add(time.Minute)),
			logOf("b", "r1", "plan", 1, t0),
			logOf("a", "r1", "plan", 1, t0),
			logOf("elsewhere", "r2", "plan", 1, t0),
		)
		want := []string{"x", "a", "b", "c", "z", "y"}
		if got := snapshotIDs(db.SnapshotsForRun(ctx, "r1")); !slices.Equal(got, want) {
			t.Errorf("for run = %v, want %v", got, want)
		}
	})

	// stage_id sorts by the database's collation, en_US.utf8 on the image
	// every deployment and pgtest run: punctuation does not weigh, so the
	// real _provision stage lands among the p's, not first as in byte order.
	// Ids that differ only in punctuation (plan-2, plan2) are left out: their
	// order is glibc's position rule, which Mem does not reproduce.
	t.Run("snapshot stages sort by collation", func(t *testing.T) {
		db := open(t)
		stages := []string{"test", "review_3", "_provision", "review-2", "plan2", "plan", "fix-tests", "build", "fixup"}
		for i, stage := range stages {
			captureAll(t, db, logOf("s"+stage, "r1", stage, 0, t0.Add(time.Duration(i)*time.Second)))
		}
		var got []string
		rows, err := db.SnapshotsForRun(ctx, "r1")
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range rows {
			got = append(got, s.StageID)
		}
		want := []string{"build", "fix-tests", "fixup", "plan", "plan2", "_provision", "review-2", "review_3", "test"}
		if !slices.Equal(got, want) {
			t.Errorf("stages = %v, want %v", got, want)
		}
	})

	t.Run("snapshots for a ping: time, id, across runs", func(t *testing.T) {
		db := open(t)
		captureAll(t, db,
			pingFile("c", "r1", "p1", t0.Add(time.Minute)),
			pingFile("b", "r2", "p1", t0),
			pingFile("a", "r1", "p1", t0),
			pingFile("elsewhere", "r1", "p2", t0),
			logOf("log", "r1", "plan", 0, t0),
		)
		if got := snapshotIDs(db.SnapshotsForPing(ctx, "p1")); !slices.Equal(got, []string{"a", "b", "c"}) {
			t.Errorf("for ping = %v", got)
		}
		// Rows without a ping are nobody's: "" finds none of them.
		if rows, err := db.SnapshotsForPing(ctx, ""); rows != nil || err != nil {
			t.Errorf(`for ping "" = %#v, %v`, rows, err)
		}
	})

	// The artifacts library's query: every filter alone and combined, every
	// order both ways with its id tiebreak, and keyset paging over ties.
	t.Run("snapshot list", func(t *testing.T) {
		db := open(t)
		out := func(id, run, stage, name, typ, path, filename, mime string, size int64, at time.Duration) filestore.Snapshot {
			return filestore.Snapshot{ID: id, RunID: run, Kind: filestore.KindOutput, StageID: stage, Attempt: 1, Name: name, Type: typ,
				Path: path, Filename: filename, Mime: mime, Size: size, SHA256: "sha-" + id, CreatedAt: t0.Add(at)}
		}
		review := out("o3", "r1", "review", "review", "", "artifacts/Review.YAML", "Review.YAML", "application/yaml", 20, 2*time.Minute)
		review.Attempt = 2
		lg := logOf("l1", "r1", "build", 1, t0.Add(4*time.Minute))
		lg.Filename = "build.log"
		captureAll(t, db,
			out("o1", "r1", "plan", "plan", "file", "artifacts/plan.md", "plan.md", "text/markdown", 30, 0),
			out("o2", "r1", "review", "verdict", "verdict", "artifacts/verdict.json", "verdict.json", "application/json", 10, time.Minute),
			review,
			out("o4", "r2", "build", "shot", "files", "artifacts/shots/Shot.PNG", "Shot.PNG", "image/png", 30, 2*time.Minute),
			out("o5", "r2", "build", "notes", "journal_notes", "a/notes", "notes", "text/plain", 5, 3*time.Minute),
			out("o6", "r3", "plan", "plan", "file", "artifacts/plan.md", "plan.md", "text/markdown", 30, 0),
			out("o7", "r2", "build", "env", "file", "a/.env", ".env", "text/plain", 1, 6*time.Minute),
			lg,
			pingFile("p1", "r1", "q1", t0.Add(5*time.Minute)),
			sessionOf("x1", "r1", "build", 1, t0.Add(7*time.Minute)),
		)
		both := []string{"r1", "r2"}
		list := func(q filestore.SnapshotQuery) []string {
			return snapshotIDs(db.ListSnapshots(ctx, q))
		}
		for name, c := range map[string]struct {
			q    filestore.SnapshotQuery
			want []string
		}{
			"outputs of the runs, oldest first": {filestore.SnapshotQuery{RunIDs: both}, []string{"o1", "o2", "o3", "o4", "o5", "o7"}},
			"no runs, no rows":                  {filestore.SnapshotQuery{}, []string{}},
			"one run":                           {filestore.SnapshotQuery{RunIDs: []string{"r1"}}, []string{"o1", "o2", "o3"}},
			"logs":                              {filestore.SnapshotQuery{RunIDs: both, Kinds: []filestore.SnapshotKind{filestore.KindLog}}, []string{"l1"}},
			"sessions":                          {filestore.SnapshotQuery{RunIDs: both, Kinds: []filestore.SnapshotKind{filestore.KindSession}}, []string{"x1"}},
			"logs and sessions": {filestore.SnapshotQuery{RunIDs: both, Kinds: []filestore.SnapshotKind{filestore.KindLog, filestore.KindSession}},
				[]string{"l1", "x1"}},
			"outputs and ping files": {filestore.SnapshotQuery{RunIDs: both, Kinds: []filestore.SnapshotKind{filestore.KindOutput, filestore.KindPingFile}},
				[]string{"o1", "o2", "o3", "o4", "o5", "p1", "o7"}},
			"stage":                          {filestore.SnapshotQuery{RunIDs: both, StageID: "review"}, []string{"o2", "o3"}},
			"type":                           {filestore.SnapshotQuery{RunIDs: both, Types: []string{"verdict"}}, []string{"o2"}},
			"unknown type":                   {filestore.SnapshotQuery{RunIDs: both, Types: []string{filestore.TypeUnknown}}, []string{"o3"}},
			"types":                          {filestore.SnapshotQuery{RunIDs: both, Types: []string{"verdict", filestore.TypeUnknown}}, []string{"o2", "o3"}},
			"ext":                            {filestore.SnapshotQuery{RunIDs: both, Exts: []string{"md"}}, []string{"o1"}},
			"ext, case-insensitive":          {filestore.SnapshotQuery{RunIDs: both, Exts: []string{"YAML"}}, []string{"o3"}},
			"exts":                           {filestore.SnapshotQuery{RunIDs: both, Exts: []string{"png", "json"}}, []string{"o2", "o4"}},
			"a dotfile has no extension":     {filestore.SnapshotQuery{RunIDs: both, Exts: []string{"env"}}, []string{}},
			"mime prefix":                    {filestore.SnapshotQuery{RunIDs: both, MimePrefix: "application/"}, []string{"o2", "o3"}},
			"text in the filename":           {filestore.SnapshotQuery{RunIDs: both, Text: "SHOT"}, []string{"o4"}},
			"text in the path":               {filestore.SnapshotQuery{RunIDs: both, Text: "shots/"}, []string{"o4"}},
			"text in the name":               {filestore.SnapshotQuery{RunIDs: both, Text: "verd"}, []string{"o2"}},
			"from is inclusive":              {filestore.SnapshotQuery{RunIDs: both, From: t0.Add(2 * time.Minute)}, []string{"o3", "o4", "o5", "o7"}},
			"to is exclusive":                {filestore.SnapshotQuery{RunIDs: both, To: t0.Add(2 * time.Minute)}, []string{"o1", "o2"}},
			"from and to":                    {filestore.SnapshotQuery{RunIDs: both, From: t0.Add(time.Minute), To: t0.Add(3 * time.Minute)}, []string{"o2", "o3", "o4"}},
			"filters combine":                {filestore.SnapshotQuery{RunIDs: both, StageID: "build", MimePrefix: "text/"}, []string{"o5", "o7"}},
			"limit":                          {filestore.SnapshotQuery{RunIDs: both, Limit: 2}, []string{"o1", "o2"}},
			"newest first, ties by id":       {filestore.SnapshotQuery{RunIDs: both, Desc: true}, []string{"o7", "o5", "o4", "o3", "o2", "o1"}},
			"filename, lowercased":           {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortFilename}, []string{"o7", "o5", "o1", "o3", "o4", "o2"}},
			"filename, descending":           {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortFilename, Desc: true}, []string{"o2", "o4", "o3", "o1", "o5", "o7"}},
			"size, ties by id":               {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortSize}, []string{"o7", "o5", "o2", "o3", "o1", "o4"}},
			"size, descending":               {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortSize, Desc: true}, []string{"o4", "o1", "o3", "o2", "o5", "o7"}},
			"run, then time":                 {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortRun}, []string{"o1", "o2", "o3", "o4", "o5", "o7"}},
			"run, descending":                {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortRun, Desc: true}, []string{"o7", "o5", "o4", "o3", "o2", "o1"}},
			"a page past a row, in its sort": {filestore.SnapshotQuery{RunIDs: both, Sort: filestore.SortSize, After: &filestore.Snapshot{ID: "o1", Size: 30}}, []string{"o4"}},
		} {
			if got := list(c.q); !slices.Equal(got, c.want) {
				t.Errorf("%s = %v, want %v", name, got, c.want)
			}
		}
		// Paging two at a time past each page's last row returns every row
		// exactly once, in order, ties included.
		for _, sort := range []filestore.SnapshotSort{filestore.SortCreated, filestore.SortFilename, filestore.SortSize, filestore.SortRun} {
			for _, desc := range []bool{false, true} {
				q := filestore.SnapshotQuery{RunIDs: both, Sort: sort, Desc: desc}
				whole := list(q)
				var paged []string
				q.Limit = 2
				for range 10 {
					rows, err := db.ListSnapshots(ctx, q)
					if err != nil {
						t.Fatal(err)
					}
					paged = append(paged, snapshotIDs(rows, nil)...)
					if len(rows) < q.Limit {
						break
					}
					last := rows[len(rows)-1]
					q.After = &last
				}
				if !slices.Equal(paged, whole) {
					t.Errorf("%s desc=%v paged = %v, want %v", sort, desc, paged, whole)
				}
			}
		}
	})
}
