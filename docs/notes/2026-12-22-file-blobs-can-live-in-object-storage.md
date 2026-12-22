# File blobs can live in object storage

Every file the engine keeps — snapshots, attachments, skill files — is a
content-addressed blob (`filestore.Blobs`), and until now its bytes could
only live on the runs volume, one `ReadWriteOnce` PVC that fills as runs
accumulate. A deployment can now keep them in an S3-compatible bucket
(AWS S3, R2, RustFS, …). The database is unchanged: rows still reference
blobs by `sha256` alone, and no migration was needed.

## The seam

`Blobs` is a front over a `filestore.Backend`. `Blobs` keeps what makes a
blob a blob: the sha guard (`ValidSHA`), hashing what `Put` is given, the
integrity check of `Open`/`Bytes`/`Retain` (one code path for
`ErrContentCorrupt` on every backend), and the sweep's grace. A backend
stores: `Put(sha, data)`, `PutStream` (it hashes, since only it knows where
the stream is spooled), `Has`, `Refresh` (Retain's freshness step), `Open`
(raw bytes, seekable), `List`, and `Sweep(live, grace)`.

`Sweep` is one backend method rather than list-plus-delete in `Blobs`,
because how a sweep claims a blob is the backend's: a rename on a
filesystem, a conditional create in a bucket. `Open` now returns an
`io.ReadSeekCloser` instead of `*os.File`; the attachment upload sniffs
its MIME type from the first 512 bytes captured while streaming (there is
no path to reopen on S3), the same bytes it read from the stored file
before.

- **Filesystem** (`FSBackend`, `NewBlobs(runsDir)`): today's code, moved
  unchanged — temp file and rename, `put-*` strays aged out, `chtimes` to
  refresh, rename-to-`.sweep` claims settled on the mtime read after the
  rename. It is the default.
- **S3** (`internal/platform/filestore/s3blobs`, AWS SDK v2): keys
  `<prefix>/<sha[:2]>/<sha>`; claims `<prefix>/sweep/<sha>`. Static keys
  when given, else the SDK's default chain (IRSA, pod identity, instance
  metadata). Checksums are "when required" (third-party stores differ on
  the SDK's newer defaults) and `Put` sends its own SHA-256.
  - `Put`/`PutStream` never overwrite: `HEAD`, then one `PutObject` with
    `If-None-Match: *` (a 412 means stored already) and
    `x-amz-checksum-sha256`, so the store checks the bytes in transit too.
    `PutStream` spools to an unlinked temp file in `<RunsDir>/tmp/blobs`
    while hashing, under the same `LimitReader(max+1)` cap, then uploads:
    the key is unknown until the last byte, and a multipart upload to a
    temporary key would leave objects and uploads to reap. Memory stays at
    the SDK's buffers. One PUT stores at most 5 GiB, so config refuses
    upload or snapshot caps above that with a bucket set.
  - `Open` downloads into an unlinked spool file; a 404 is
    `ErrContentGone`, any other failure an error (never "content gone": the
    bytes may be there). `Blobs` then hashes it as on the volume.

## Sweep claims and grace on S3

Object storage has no rename and no settable mtime. Freshness is the
object's `LastModified`; `Refresh` copies the object onto itself
(`MetadataDirective=REPLACE`, a `retained-at` value: a self-copy must change
something), which sets it to the store's now. The copy's
`x-amz-copy-source` is percent-encoded byte by byte (all but unreserved
characters and the separating slashes): the store URL-decodes it and the
SDK sends it as given, so a prefix such as `tenant%2Fprod` or one with a
`+` or a space would otherwise copy from another key.

The guarantee to keep: a `Retain` that returns nil is never followed by
the sweep deleting that blob. The protocol:

- **Sweep:** list the blobs; for each one not live whose `LastModified` is
  past the grace, create its claim key with `If-None-Match: *` (another
  sweep's claim skips the blob), `HEAD` the claim and the blob, and delete
  the blob only if it is older than the claim's own `LastModified` minus
  the grace. The blob is deleted **before** the claim.
- **Retain:** refresh **first**, then look for a claim; while one younger
  than the stale bound exists, poll until it is gone; then `Blobs.Retain`
  opens the blob, verified.

A refresh that lands before the sweep's `HEAD` makes the blob fresh and it
stays. One that lands after it finds the claim still there (it is deleted
last), waits it out, and its `Open` then reports `ErrContentGone`. One after
the delete fails the copy (404). No successful Retain is followed by a
delete.

**Why not the ETag-conditional delete the ticket suggested:** a self-copy
of identical bytes keeps the same ETag (an MD5 of the content), so an
`If-Match` delete cannot tell a refreshed blob from a stale one; and on
AWS, conditioning a delete on its modified time is for directory buckets
only.

**Crashed sweeps:** a claim older than ten minutes was left by a sweep
that died (one blob's claim–check–delete takes milliseconds, and its
requests share one 30 s deadline). `Retain` does not wait for it, and the
next sweep deletes it and claims the blob afresh. Only a key that is
exactly `<prefix>/sweep/<sha>` is a claim: anything else under `sweep/` —
an operator's file, a key with more segments, the keys of a store whose
prefix is `<prefix>/sweep` — is never touched. This assumes one sweeper at
a time, which holds: the engine is one pod (Recreate, one replica). Two
concurrent sweeps settling the same stale claim could open a window; the
provider must also support conditional writes (`If-None-Match`) — AWS S3,
R2 and RustFS do, GCS interop is unverified.

**Clocks:** every age the protocol decides on is the store's clock read
against itself, so the engine's clock may be off by any amount. The sweep's
delete compares the blob's and the claim's `LastModified`. A claim's age
is the `Date` of the response that read it (the `HEAD` in `Retain`, the
list page in the sweep) minus its `LastModified`; the shortlist's cutoff
is the list page's `Date` minus the grace. Only the comparison of a
`LastModified` with a `Date` crosses clocks, and only the store's own (two
nodes of a clustered store share NTP; a proxy that rewrites `Date` is
not supported). A store that sends no `Date` proves no claim stale: the
sweep leaves such a claim (and its blob) in place, and `Retain` waits
until it has watched the same claim (same `LastModified`) for the stale
bound on its own monotonic clock, by which time the claim is at least
that old whatever either wall clock says.

**Kept on purpose:** `Put` of bytes already stored returns without
refreshing them, as on the volume, so a sweep can take an old orphan that a
new snapshot row is about to reference. Both backends keep that behaviour;
fixing it is its own change.

**Cost:** `Has` (the list's "still stored") and the journal's verified
`Open` become network round-trips, and every `Open` spools the blob to the
runs volume first, so the PVC needs room for the largest concurrent opens.

## Configuration

`APOTHECARY_BLOBS_BACKEND` (`filesystem`|`s3`; unset: `s3` when a bucket is
set) and `APOTHECARY_BLOBS_S3_ENDPOINT`, `_REGION`, `_BUCKET`, `_PREFIX`,
`_PATH_STYLE`, `_ACCESS_KEY_ID`/`_SECRET_ACCESS_KEY` (both or neither),
env only. A bucket that cannot be reached refuses boot, naming bucket and
endpoint, never the keys. The chart's `engine.blobs` sets them, the keys
through `engine.blobs.s3.existingSecret` (`envFrom`), and
`engine.serviceAccount.annotations` reaches IRSA;
`ci/object-storage-values.yaml` is the example. The runs PVC stays: exec
logs, markers and the spool live there.

## Moving an install to a bucket

`apothecaryd blobs copy` (`filestore.CopyBlobs`) copies every blob on the
volume that the bucket lacks: read verified from the volume, uploaded,
opened verified in the bucket. A blob already there is skipped, so a re-run
costs one `HEAD` per blob; a corrupt or missing one is reported and the
rest go on, and the command fails at the end. It reads the bucket whatever
`APOTHECARY_BLOBS_BACKEND` says and never deletes a local file.

1. `helm upgrade` with the `engine.blobs.s3` settings and
   `engine.blobs.backend: filesystem`: the pod gets the bucket's settings
   and credentials and keeps serving from the volume.
2. `kubectl -n apothecary exec deploy/apothecaryd -- apothecaryd blobs copy`
   (re-runnable).
3. `helm upgrade` with `backend` empty (or `s3`).
4. Run `blobs copy` again at once, for blobs written between 2 and 3:
   until it finishes they read as "content expired". Do 3 and 4 with no
   runs active.
5. Delete `<runs>/blobs` once satisfied — the operator's call.

## Tests that hold it

- `blobtest.RunContract`, the one contract both backends pass, through
  `Blobs` with a 3 s grace aged in real time (an object's time cannot be
  set back): put and dedup, the stream cap and a failing stream, `Has`,
  `Open`'s missing, malformed, corrupt and removed cases and seeking,
  `Retain`, a sweep that keeps the live and the fresh, retain after the
  grace, and Retain racing sweeps (every Retain that returned nil still
  opens). `TestFSBackendContract` runs it on `t.TempDir()`,
  `TestS3BackendContract` on RustFS.
- `s3blobs_test.go`: a fresh claim makes `Retain` wait for the sweep's
  decision either way; a stale claim is not waited for and the next sweep
  removes it, while a fresh one makes the sweep skip the blob; prefixes
  keep stores apart and foreign keys are neither listed nor swept; only
  `<prefix>/sweep/<sha>` is cleaned up, never a foreign key under `sweep/`
  nor a store at `<prefix>/sweep` (`TestOnlyClaimsAreCleanedUp`); a prefix
  of reserved or percent-encoded-looking characters puts, retains and
  opens (`TestAPrefixOfReservedCharacters`); with the store's clock eleven
  minutes behind or ahead of the engine's (a transport shifting `Date` and
  every `LastModified`), a live claim still holds `Retain` and survives a
  sweep, and a stale one still does not (`TestClaimAgeIsTheStoresClock`);
  a store that sends no `Date` has `Retain` wait the stale bound itself and
  the sweep leave the claim (`TestAStoreWithNoDate`); the spool holds no
  file; an unreachable store is never `ErrContentGone`; a missing bucket
  refuses `New`.
- The volume's own tests are unchanged (tombs, `put-*` strays,
  `snapshot_list_test.go`), as are httpapi, engine and skillstore's.
- `config/blobs_test.go` (every `APOTHECARY_BLOBS_*` rule),
  `copy_test.go` (copy, re-run, a corrupt source), and
  `cmd/apothecaryd/blobs_test.go` (the default volume, an unreachable
  bucket refusing boot without the secret, blobs landing in the bucket,
  the `blobs copy` command and its refusals). `chart:lint` renders the
  example and refuses `backend: gcs` and `backend: s3` with no bucket.

The S3 tests run against a throwaway RustFS container
(`s3blobs/s3test`, `rustfs/rustfs:1.0.7` pinned), one per test binary with
a bucket per test, as `pgtest` does Postgres. RustFS (Apache-2.0) rather
than MinIO, whose licence the project does not take on. They skip with a
message without `TEST_S3`; `task go:test` (and so CI and `task check`)
sets it, where a missing docker is a failure; `task go:test:s3` runs only
them.
