package filestore

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func listIDs(p SnapshotPage) []string {
	out := []string{}
	for _, s := range p.Snapshots {
		out = append(out, s.ID)
	}
	return out
}

// List pages by an opaque cursor that names its order: every row once, the
// last page with no next; a cursor from another order or direction, or one
// it never handed out, is ErrBadCursor. Each row says whether its bytes are
// still stored.
func TestSnapshotListPagesByCursor(t *testing.T) {
	_, snaps, mem, blobs := newStores(t)
	ctx := context.Background()
	var ids []string
	for i := range 5 {
		sn, err := snaps.Capture(ctx, Snapshot{RunID: "r1", Kind: KindOutput, StageID: "plan", Attempt: i + 1,
			Name: "plan", Type: "file", Path: "plan.md", Filename: "plan.md"}, ident, []byte(strings.Repeat("x", i+1)))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sn.ID)
	}
	q := SnapshotQuery{RunIDs: []string{"r1"}, Sort: SortSize, Limit: 2}
	var got []string
	cur := ""
	for range 5 {
		page, err := snaps.List(ctx, q, cur)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, listIDs(page)...)
		if cur = page.Next; cur == "" {
			break
		}
	}
	if !slices.Equal(got, ids) {
		t.Errorf("paged = %v, want %v", got, ids)
	}

	first, _ := snaps.List(ctx, q, "")
	for name, c := range map[string]struct {
		q   SnapshotQuery
		cur string
	}{
		"another sort":      {SnapshotQuery{RunIDs: []string{"r1"}, Sort: SortFilename}, first.Next},
		"another direction": {SnapshotQuery{RunIDs: []string{"r1"}, Sort: SortSize, Desc: true}, first.Next},
		"not base64":        {q, "!!"},
		"not a cursor":      {q, "e30"}, // {}
	} {
		if _, err := snaps.List(ctx, c.q, c.cur); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%s: err = %v, want ErrBadCursor", name, err)
		}
	}

	// Default and capped page sizes; a swept blob lists as not stored.
	sn, _ := mem.GetSnapshot(ctx, ids[0])
	if err := os.Remove(blobs.path(sn.SHA256)); err != nil {
		t.Fatal(err)
	}
	page, err := snaps.List(ctx, SnapshotQuery{RunIDs: []string{"r1"}, Sort: SortSize, Limit: MaxListLimit + 1}, "")
	if err != nil || len(page.Snapshots) != 5 || page.Next != "" {
		t.Fatalf("whole list = %+v, %v", page, err)
	}
	if page.Snapshots[0].Stored || !page.Snapshots[1].Stored {
		t.Errorf("stored = %v, %v; want the swept one gone", page.Snapshots[0].Stored, page.Snapshots[1].Stored)
	}
	if page, _ := snaps.List(ctx, SnapshotQuery{}, ""); len(page.Snapshots) != 0 || page.Snapshots == nil {
		t.Errorf("no runs = %#v, want an empty page", page.Snapshots)
	}
}

func TestSnapshotListFailurePropagates(t *testing.T) {
	boom := errors.New("db down")
	snaps := NewSnapshots(brokenDB{NewMem(), boom}, NewBlobs(t.TempDir()), 1<<20)
	if _, err := snaps.List(context.Background(), SnapshotQuery{RunIDs: []string{"r"}}, ""); !errors.Is(err, boom) {
		t.Errorf("List = %v", err)
	}
}

func TestSnapshotQueryDefaults(t *testing.T) {
	if q := (SnapshotQuery{}); q.SortOrDefault() != SortCreated || !slices.Equal(q.KindsOrDefault(), []SnapshotKind{KindOutput}) {
		t.Errorf("defaults = %s, %v", q.SortOrDefault(), q.KindsOrDefault())
	}
	for _, s := range []SnapshotSort{SortCreated, SortFilename, SortSize, SortRun} {
		if !ValidSort(s) {
			t.Errorf("%s refused", s)
		}
	}
	if ValidSort("name") {
		t.Error("an unknown sort passed")
	}
}

func TestExt(t *testing.T) {
	for name, want := range map[string]string{
		"plan.md": "md", "Shot.PNG": "png", "a.tar.gz": "gz", ".env": "", "notes": "", "trailing.": "",
	} {
		if got := Ext(name); got != want {
			t.Errorf("Ext(%q) = %q, want %q", name, got, want)
		}
	}
}

// Retain vouches for bytes a new reference is about to point at: gone and
// corrupt are refused, and retained bytes are fresh again, so a sweep that
// marked them dead a moment before the row landed leaves them alone.
func TestRetain(t *testing.T) {
	_, snaps, _, blobs := newStores(t)
	ctx := context.Background()
	sn, err := snaps.Capture(ctx, Snapshot{RunID: "r1", Kind: KindLog, StageID: "b"}, ident, []byte("kept"))
	if err != nil {
		t.Fatal(err)
	}
	if !blobs.Has(sn.SHA256) || blobs.Has(strings.Repeat("0", 64)) || blobs.Has("bad") {
		t.Error("Has does not tell stored bytes from missing or malformed ones")
	}
	for _, sha := range []string{strings.Repeat("0", 64), "bad"} {
		if err := blobs.Retain(sha); !errors.Is(err, ErrContentGone) {
			t.Errorf("Retain(%q) = %v", sha, err)
		}
	}
	ageBlobs(t, blobs)
	if err := blobs.Retain(sn.SHA256); err != nil {
		t.Fatal(err)
	}
	if removed, _ := blobs.Sweep(map[string]bool{}); removed != 0 {
		t.Errorf("Sweep took %d retained blob(s)", removed)
	}
	if err := os.WriteFile(blobs.path(sn.SHA256), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := blobs.Retain(sn.SHA256); !errors.Is(err, ErrContentCorrupt) {
		t.Errorf("Retain(corrupt) = %v", err)
	}
}

// A sweep decides on a blob's mtime only after it has claimed the blob, so a
// Retain racing its age check is never undone: refreshed before the claim,
// the blob goes back under its name; claimed first, Retain is refused and the
// bytes go. A claim a crashed sweep left behind is settled by the next one.
func TestSweepSettlesAClaimOnItsMtime(t *testing.T) {
	_, snaps, _, blobs := newStores(t)
	ctx := context.Background()
	capture := func(body string) string {
		t.Helper()
		sn, err := snaps.Capture(ctx, Snapshot{RunID: "r1", Kind: KindLog, StageID: "b"}, ident, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return sn.SHA256
	}
	claim := func(sha string) {
		t.Helper()
		if err := os.Rename(blobs.path(sha), blobs.path(sha)+tombSuffix); err != nil {
			t.Fatal(err)
		}
	}
	refreshed, claimed, liveClaim := capture("refreshed"), capture("claimed"), capture("live")
	ageBlobs(t, blobs)

	// The sweep saw it old; Retain refreshed it before the claim landed.
	if err := blobs.Retain(refreshed); err != nil {
		t.Fatal(err)
	}
	claim(refreshed)
	// The claim landed first: Retain finds nothing to keep.
	claim(claimed)
	if err := blobs.Retain(claimed); !errors.Is(err, ErrContentGone) {
		t.Errorf("Retain(claimed) = %v", err)
	}
	// Old, but referenced by the time the next sweep reads it.
	claim(liveClaim)

	removed, err := blobs.Sweep(map[string]bool{liveClaim: true})
	if err != nil || removed != 1 {
		t.Fatalf("sweep removed %d (%v), want 1", removed, err)
	}
	if !blobs.Has(refreshed) || !blobs.Has(liveClaim) {
		t.Error("a refreshed or live blob was not put back")
	}
	if blobs.Has(claimed) {
		t.Error("an old, unreferenced claimed blob was kept")
	}
	if _, err := os.Stat(blobs.path(refreshed) + tombSuffix); !os.IsNotExist(err) {
		t.Errorf("a settled claim was left behind: %v", err)
	}
}

// An attachment made from a snapshot is the caller's, unclaimed, and points at
// the snapshot's bytes: nothing new is stored. No upload policy applies (a
// verdict's JSON is off the allowlist here); bytes that are gone are refused.
func TestAttachmentFromSnapshot(t *testing.T) {
	att, snaps, mem, blobs := newStores(t)
	ctx := context.Background()
	sn, err := snaps.Capture(ctx, Snapshot{RunID: "r1", Kind: KindOutput, StageID: "review", Name: "verdict", Type: "verdict",
		Path: "artifacts/verdict.json", Filename: "verdict.json"}, ident, []byte(`{"verdict":"APPROVE"}`))
	if err != nil {
		t.Fatal(err)
	}
	before := countBlobs(t, blobs)
	a, err := att.FromSnapshot(ctx, "u1", sn)
	if err != nil {
		t.Fatal(err)
	}
	if a.SHA256 != sn.SHA256 || a.Size != sn.Size || a.Mime != sn.Mime || a.Filename != "verdict.json" || a.UserID != "u1" || !a.Unclaimed() {
		t.Errorf("attachment = %+v, from %+v", a, sn)
	}
	if got, _ := mem.GetAttachment(ctx, a.ID); got.ID != a.ID {
		t.Error("the attachment was not recorded")
	}
	if n := countBlobs(t, blobs); n != before {
		t.Errorf("blobs %d → %d: the bytes were copied", before, n)
	}
	if err := os.Remove(blobs.path(sn.SHA256)); err != nil {
		t.Fatal(err)
	}
	if _, err := att.FromSnapshot(ctx, "u1", sn); !errors.Is(err, ErrContentGone) {
		t.Errorf("gone = %v", err)
	}

	boom := errors.New("db down")
	broken := NewAttachments(brokenDB{NewMem(), boom}, blobs, 1<<20, nil)
	kept, _ := snaps.Capture(ctx, Snapshot{RunID: "r1", Kind: KindLog, StageID: "b"}, ident, []byte("log"))
	if _, err := broken.FromSnapshot(ctx, "u1", kept); !errors.Is(err, boom) {
		t.Errorf("insert failure = %v", err)
	}
}
