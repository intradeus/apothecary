# Post review posts only threads

## Why

`post_review` posted every review with a summary on top: the
`review_threads` document's `summary`, a GitLab note or the GitHub review's
body, with any note whose line was outside the change folded into it
(`FoldedNotes`). The owner found the summary useless on the merge request:
what the author acts on are the threads. This corrects
`2026-10-24-flow-v4-mr-merge-and-post-review.md` (the summary note, the
folding) and `2026-10-30-review-memory-poll-first-never-twice-curated-gates.md`
(the `{summary, notes, replies}` shape, a curation's `summary?`).

## What now

- **No summary anywhere.** It left the `review_threads` schema (whose
  `additionalProperties: false` now refuses one from an agent, a clear
  `output_invalid`), `reviewfile.Review`, `reviewfile.Curation` and its
  `Rewritten` keys, `repoport.Review`, the reviewer flow's prompt, the
  curation page and the API. A review with no notes and no replies is
  empty and posts nothing.
- **A note outside the change is a thread of its own**, its place quoted
  ahead of its text (`repoport.PlacedNote`, `` `path:line` — body ``) and
  carrying its own `NoteMarker`, so a retry finds it:
  - GitLab: an unanchored discussion; also when GitLab refuses to anchor
    a note (400/422).
  - GitHub: a file-level review comment (`subject_type: file`, on the head
    the review read, else the pull request's) when its file is in the
    diff, posted after the review, one by one, after reading the existing
    comments for its marker. A note on a file not in the diff has nowhere
    to go: it is not posted and is counted as `skipped`.
  - `review_posted.folded` keeps its key and now counts these; it gains
    `skipped`. Old events' `folded` read as "in threads of their own"
    though they were folded into a summary: a cosmetic mislabel of history.
- **GitHub's review body is its marker alone.** GitHub wants a body for a
  COMMENT review, and the marker is the batch's idempotency key; rendered,
  it is empty. `MRThreads` skips a review whose body is only factory
  markers (`repoport.OnlyMarkers`), so it never reads as an empty
  conversation of ours. No review is created when no note goes on a line.
- **A legacy `summary` still reads.** `ParseReview` decodes strictly, and
  documents written before this change still carry one: every raise-time
  snapshot of a past gate, a gate pending across the upgrade, a review
  file an agent wrote just before it. It accepts the key and drops it —
  a deliberate exception to removing every trace, since refusing would
  break the curation history and pending gates. Recorded events
  (`review_curated`, `ping_answered`) decode leniently and need nothing.
- **API.** `summary` disappears from the curation and ping-answer shapes;
  `readJSON` is lenient, so a stale client sending one is ignored.
  `SpecVersion` stays 3.0.0: an optional field removed, nothing a client
  must act on.

## What holds it

- `internal/flow/reviewfile`: `TestParseReview` (a legacy `summary` in
  YAML and JSON parses with its notes and replies; a summary alone is
  empty), `TestCurationOfAReview`, `TestEncodeByExtension`.
- `internal/ports/repoport`: `TestPlacedNotesAndMarkers`.
- `internal/adapters/gitlab`: `TestPostReview`,
  `TestPostReviewUnanchorsWhatGitLabWillNotAnchor`,
  `TestPostReviewRetryPostsTheRest` — no `/notes` POST, an unanchored
  discussion per outside note, nothing posted twice.
- `internal/adapters/github`: `TestPostReview` (marker-only body,
  file-level comment, skipped note, a retry posting only the missing
  comment on the pull request's head, no review without line comments),
  `TestPostReviewPagesAndFailures`, `TestMRThreadsPagesAndFiltersDown`
  (a marker-only review body is no thread).
- `internal/adapters/fake`: `TestPostReview`.
- `internal/engine`: `TestGateCurationPostsWhatThePersonKept` (its golden:
  an empty re-review posts nothing), `TestARejectedCurationReachesTheRedo`.
- `internal/httpapi`: `TestPingCuration` decoding a snapshot that still
  carries `summary`.
