# Snapshots store their port type and become attachments without a copy

The artifacts library (`GET /api/snapshots`, the sidebar's Artifacts page and
the workshop's `artifacts` tab) lists every output snapshot a caller can see,
and the one attachment picker can attach them. Three decisions shaped it.

## The port type is a column

### Why

The library filters by output type (`type=verdict`). The type was not stored
on a snapshot row: only `snapshot_captured` carried it (`port_type`, which
the run journal reads). Filtering in Go after the query would break paging,
and parsing every run's flow again to type its rows would be slow.

### What now

- Migration `0021_snapshot_type.sql` adds a nullable `snapshots.type`. A
  CHECK allows a type only on an output, and the migration adds the
  indexes the list uses.
- `capture` (`internal/engine/capture.go`) no longer takes a port type.
  The caller sets `Snapshot.Type` (an output's `b.Type`; a log or a ping
  file has none), and the event copies `PortType` from the stored row, so
  the row and the event cannot disagree.
- The projection fold writes `PortType` into the column, so
  `rebuild-projections` restores it.
- Rows captured before the column stay NULL: the API answers `type: ""`
  and the UI shows "unknown". `type=unknown` filters them. There is no
  backfill. A rebuild fills in the rows whose events already carried a
  type.
- Visibility is the run list's: `runsSeen` and `run.Reader.List`, then
  `run_id = ANY(...)` in the store. Each order ends in the id (ids and run
  ids compare `COLLATE "C"`, as `Mem` does), and the opaque cursor names
  its order: a cursor reused under another order is a 400, never a silent
  skip.

Tests: `TestCapturedSnapshotsRecordTheirPortType` (engine),
`TestRebuildRestoresSnapshotTypes` (pgstore), the `snapshot list` and
roundtrip cases of the filestore contract (Mem and Postgres),
`TestSnapshotLibrary` and `TestSnapshotLibraryIsTheRunListsReach` (httpapi).

## An attachment made from a snapshot shares its blob

### Why

Reusing an output as an input (attach a spike's result to a new ticket)
must deliver it like an upload. It must not copy bytes that are already
content-addressed.

### What now

- `POST /api/attachments/from-snapshots` checks every id first: a missing
  id, or one whose run the caller may not read, is 404, so an id confirms
  nothing. It then calls `Attachments.FromSnapshot` for each one, which
  inserts an unclaimed attachment of the caller's with the snapshot's sha.
  The ticket, run and answer requests claim it by id, like an upload.
- `Blobs.Retain` bumps the blob's mtime, then checks the bytes before the
  row is inserted: gone bytes are 410, and so are bytes that fail their
  hash. An expired snapshot's blob may already be marked dead by a sweep
  in progress; the fresh mtime puts it inside `Sweep`'s one-hour grace
  window until the new row lands.
- A sweep's age check alone would race that bump: old when read, fresh a
  moment later, deleted anyway. So `Sweep` first claims an old,
  unreferenced blob by renaming it to `<sha>.sweep`, and only then reads
  its mtime again (`settle`): fresh or live, it goes back; still old, it
  is removed. A Retain before the claim is seen; one after it finds no
  blob and is refused. Rename is atomic on a shared volume too, so this
  needs no lock between replicas, and a claim a crashed sweep left behind
  is settled by the next one.
- The route takes at most `MaxUploadFiles` distinct ids, and refuses the
  request at the first one past it.
- `pgstore.LiveBlobSHAs` already unions every `attachments.sha256` with no
  retention window. Once the snapshot expires, the attachment keeps the
  blob alive with no change to that query.
- The upload policy does not apply. The MIME allowlist and the size cap
  are for files coming from a browser. A verdict's JSON or a review's YAML
  must be attachable, and the capture cap already bounds the size. Such a
  file can reach the agent with an active type, as snapshots already can.
  `serveFile` still forces active types to download, so nothing renders
  inline.
- The route takes `run:operate`, like uploads: making an unclaimed file
  of one's own is what an upload does.

Tests: `TestAttachmentsFromSnapshots` (no new blob, claimed by a ticket and
a run, delivered under `.apothecary/attachments/`),
`TestAttachmentsFromSnapshotsRefusals` (httpapi), `TestRetain`,
`TestSweepSettlesAClaimOnItsMtime` and `TestAttachmentFromSnapshot`
(filestore), `TestLiveBlobSHAsAttachmentFromSnapshotKeepsTheBlob` (pgstore).

## The viewer comments only when asked

### Why

Opening an artifact should look like the review workbench, without
offering to comment on a file that belongs to no question.

### What now

- `review/FileViewer.svelte` is the file list, the outline and the file
  view, with j/k stepping. It reads files through `ReviewFiles`, whose
  source is `{ping}`, `{snapshots}` or `{run}`.
- A ping's few files are still all read in the background once the first
  is open. Artifacts and a run's outputs are read only as each is opened:
  a library page holds 50 rows, each up to the capture cap (25 MiB by
  default), and reading them all to show one could fetch over a gigabyte.
  The library gives each viewer it builds (another page loaded, a filter
  changed) one `DocCache`, keyed by snapshot id, so nothing it read is
  fetched again; a failed read is not cached.
- Commenting is opt-in (`commenting`, off by default). Only with it does
  the viewer render the side pane, the selection composer and the
  selection hook. `DocReview` turns it on and keeps its drafts and its
  gate and ask answering. The artifacts library opens the viewer
  read-only, with previous/next, a download link and the run link.
- The library keeps its filters and sort in the URL, so a filtered view
  can be linked. The picker's artifacts tab uses the same browser with
  the current workshop preset, which the user can widen, and never
  touches the URL.

Tests: `FileViewer.test.ts`, `files.svelte.test.ts`,
`ArtifactsLibrary.test.ts`, `ArtifactsBrowser.test.ts`,
`AttachModal.test.ts`, `AttachFiles.test.ts`, and `DocReview.test.ts`
(its earlier cases unchanged).
