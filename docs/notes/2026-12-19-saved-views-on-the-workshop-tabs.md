# Saved views on the workshop tabs

## Why

Saved views (`2026-12-16-saved-views-filter-tickets-and-merge-requests.md`)
came to the global Tickets and Merge requests pages only. A workshop's own
Tickets and Merge requests tabs had none, and the Merge requests tab read
only the primary repository's open merge requests, with no search, no
filters and no warnings. This is a frontend change: the engine already
answers `?view=` and the filter parameters on a workshop's lists.

## What now

**The same views as the global pages.** Each tab makes one `ViewStore` of
its kind (`tickets`, `merge_requests`), the one the global page reads;
there is no set of views per workshop. A tab's view is in the URL as
`?tab=<tickets|mrs>&view=<id>` (`to.workshop(id, tab, { view })`); the
section tabs are built without it, so leaving the tab drops the view.

**The page's workshop overrides the view's.** The tab passes the list the
view's filters with `workshop` left out — removed, not set to this
workshop, since `filtersEmpty` counts a workshop as a filter and All would
then read as filtered (no empty-state New ticket, "no match" in its
place). A view naming another workshop is read on this one under a callout
(`views.otherWorkshop`); one naming a deleted workshop says
`filters.workshopGone` with this workshop's name. There is no workshop
picker on the tabs. New view and Save as view (on All, once there is a
search) start a view on this workshop: `workshop` is prefilled, and the
editor (`TicketFilterEditor` / `MRFilterEditor`) reads this workshop's
labels. Edit keeps the view's own filters untouched. A New view prefilled
with the workshop is still titled "New view": `ViewSheet` takes `fresh`
for it, which `ActiveView.openNew` sets.

**Every repository on the Merge requests tab.** The tab lists through the
shared `MergeRequestList` with `projectId` = this workshop: every
published repository of it, as global All reads every repository of every
workshop. A view's `repo` narrows it to that repository; one this
workshop has no repository of that name reads every repository under
`filters.repoGone`, as on the global page. The count says "open" only when
the view does not ask for another state (`filters.mrs.count`).

**How Start was kept.** `MergeRequestList` takes an optional `action`
snippet, given `{ projectId, repo, row }`, rendered as a trailing column
(the header gains an empty cell; on a phone it spans both rows beside the
title and the run's state, as the tab's own rows did), and exports
`reload()`. The tab renders its Start button there, keeps the
configuration picker (the default first, `run:operate`, the stacked-on
warning), the "no configuration" help and the toast, and re-reads the
list after a start through `reload()`. The list's own 30 s refresh (only
while visible, stopped on unmount) replaces the tab's timer.

We extended the shared list rather than feed the tab's own rows the
filtered query because the list already does what the tab would have had
to copy: reading each repository, `repoGone`, a failure per repository,
the unapplied-filter warnings, the debounced search with the latest read
winning, and links into a row's repository. The tab's host-link glyph and
"all N runs" link are gone: the title opens the merge request's page,
which has both, `MrMeta` says how many runs it went through, and adding
them to the shared row would have changed the global page. iids repeat
across repositories, so the busy key is `repo/iid`, and a start on a row
of another repository than the primary sends its `repo`; the primary's is
still exactly `{ configuration }`.

**Shared view logic.** `views/activeView.svelte.ts` (`ActiveView`) holds
what all four hosts did alike: the store, the `?view=` from a getter, the
`pending`/`failed`/`gone` states with the global pages' definitions, the
href builder, `go`, the sheet and manage state, `onsaved` and `ondeleted`
(deleting the active view goes back to All). `views/ViewGate.svelte` is
the pending skeleton / failed error card with a retry / list block. The
global pages use both, their `?project=` logic fed in through the href
builder; the callouts stay in each host, which words and orders them its
own way.

## Tests that hold it

- `cpui/src/lib/core/urls.test.ts`: `to.workshop` with a view, without
  one, and on Overview.
- `cpui/src/lib/views/activeView.svelte.test.ts`: pending, failed and its
  retry, gone, a view saved after a failed read, the sheet (`openSheet`,
  `openNew`), `onsaved`, `ondeleted` only for the active view.
- `cpui/src/lib/views/ViewGate.test.ts`; `ViewSheet.test.ts` "is a New view
  when the page starts one on filters of its own".
- `cpui/src/lib/mrs/MergeRequestList.test.ts`: "ends each row with the
  host's action, given the row and its repository", "has no action column
  when the host brings none", "reads every source again when the host
  asks".
- `cpui/src/lib/workshop/TicketsTab.test.ts`: All (`done: 'any'`) and the
  three New ticket links; a view's filters reach `projects.tickets('p1',
  …)`; "reads a view naming another workshop on this one, and says so";
  "reads a view whose workshop is gone on this one, and says so"; "starts
  a new view on this workshop"; "saves All's search as a view of this
  workshop"; the gone, pending and failed views; the views warning; the
  unapplied filters; deleting the active view.
- `cpui/src/lib/workshop/MergeRequestsTab.test.ts`: "reads every
  repository of the workshop on All"; "keeps to the repository a view
  names"; the `repoGone` case; a view's filters and the count; the search;
  the other and the gone workshop; New view and Save as view; the gone,
  pending and failed views; the warnings; "starts on a view's list, offers
  the run, and reads the list again"; "starts on a merge request of
  another repository there"; the busy start by repository; the
  configuration picker's cases and the 30 s refresh.
- `cpui/src/routes/w/[workshop]/page.test.ts`: "keeps a saved view to its
  own tab: the section links drop it".
- The global pages' `routes/tickets` and `routes/merge-requests`
  `page.test.ts` are unchanged and pass on `ActiveView` and `ViewGate`.
