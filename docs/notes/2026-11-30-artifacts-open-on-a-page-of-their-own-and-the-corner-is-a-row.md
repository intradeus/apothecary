# Artifacts open on a page of their own, and the corner is a row

This corrects two notes: `2026-11-29-snapshots-store-their-port-type-and-become-attachments-without-a-copy.md`
on where the artifacts library opens an artifact, and
`2026-11-25-one-assistant-two-modes-in-one-corner-over-the-page.md` on how
the corner is laid out and where the assistant opens.

## An artifact is a page

### Why

The library drew the viewer above its own list, on the same page, with no
frame between them: the two read as one view overriding the other. Run
pages opened a snapshot's raw bytes in a new tab instead, so one artifact
opened two ways depending on where it was listed.

### What now

- An artifact has a URL of its own: `/artifacts-library/<id>`, or
  `/w/<workshop>/artifacts-library/<id>` through a workshop's Artifacts tab
  (`to.artifact`, `to.workshopArtifact`). Not the plan's
  `/w/<workshop>/artifacts/<id>`: an Apothecary workspace writes `artifacts/`
  to `.git/info/exclude` (`internal/workspace/bootstrap`), which leaves out a
  directory of that name at any depth, so the route's directory would never
  reach a run's commit; the owner chose another name over force-adding it,
  and `artifacts-library` matches the global page. Its query holds the library
  filters the page walks with previous / next. `review/ArtifactPage.svelte`
  is that page: a header (crumbs, the filename, *Back to artifacts* to the
  list with the same filters), the read-only `FileViewer` full page, and
  previous / next, the download and the run link in the file's head.
- Every list of artifacts links there with an ordinary link, in the same
  tab (Ctrl or middle click still opens a new one): the library and a
  workshop's tab (`ArtifactsBrowser`'s `href(row)`, which replaces
  `onopen`), and a run's Record and Timeline, whose links carry the run's
  record as the query (`runRecord`: the run, every kind, oldest first), so
  previous / next walk the record in its order.
- Previous / next and the viewer's own steps replace the history entry:
  one Back returns to the list it came from.
- The page lists with the same loader as the browser, `SnapshotPages`
  (`artifacts-ui/snapshotPages.svelte.ts`), moved out of `ArtifactsBrowser`
  rather than copied. There is no single-snapshot metadata endpoint, so a
  link to an artifact past the first page loads pages until it is listed,
  as `?open=` did; a run's link narrows the list to the run. A gone
  artifact, or one the list ends without, shows "can't be shown" and the
  way back; a failed page shows the error and retries.
- The route reuses `ArtifactPage` while the id changes (not keyed on it),
  so previous / next keep the pages loaded and the `DocCache`.
- An old `?open=<id>` link to the library (a bookmark, a shared link) is
  sent once, replacing the history entry, to the artifact's page, as
  `routes/g/[...rest]` does for old URLs.

Left as they were: the Record's attachments are not snapshots, the viewer
cannot read them and no API lists them, so they still open the raw file in
a new tab. `FileChips` (files on a message) is not a list of artifacts.

## The corner is a row; the assistant opens above its button

### Why

The owner wants the Layout button beside the assistant's, not above it,
and what the assistant opens above its button with their right edges
aligned, not to its left.

### What now

- `FabCorner` lays its buttons in a row: a page's own (a run's Layout) on
  the left, the assistant's in the corner. It publishes its rendered width
  as `--fab-corner-w` on the document root (removed when it goes), so the
  toasts sit left of one button, two, or the assistant's pill. Until it
  has measured, they clear one button.
- The assistant's card sits at `right: var(--fab-inset)`, above the row
  (`bottom` = inset + button + gap), its width
  `min(420px, 100vw − 2 · inset)`. Expanded, the drawer runs from the top of
  the screen down to the same place. It unfolds upwards. On a narrow
  screen it fills the screen above the button, which stays in reach,
  instead of covering it.
- A run's window in the desk's bottom-right corner steps aside by the row,
  `--fab-clear-row` (two buttons, the gap, 12px), instead of 52px. A
  `SaveBar` still clears one button (`--fab-clear-x`): no page with one has
  a Layout button.

## Tests

`cpui/src/lib/core/urls.test.ts` (the two builders),
`artifacts-ui/snapshotPages.svelte.test.ts` (paging, one request at a time,
stale pages dropped), `artifacts-ui/query.test.ts` (`runRecord`),
`artifacts-ui/ArtifactsBrowser.test.ts` (rows as links, gone rows not),
`review/ArtifactPage.test.ts` (viewing, previous / next, finding the
artifact, the URL in step, reads, errors),
`review/ArtifactsLibrary.test.ts` (filters in the URL, row links, the
`?open=` redirect), `run/views/RecordView.test.ts` and
`TimelineView.test.ts` (the artifact page links; attachments raw),
`ui/FabCorner.test.ts` (order, `--fab-corner-w`), `desk/Desk.test.ts`
(`--fab-clear-row` on the corner view only). The dock's placement is CSS
jsdom does not lay out; it was checked in a browser.
