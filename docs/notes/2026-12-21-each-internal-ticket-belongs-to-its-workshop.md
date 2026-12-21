# Each internal ticket belongs to its workshop

Reverses, for internal tickets only, the "owned by no workshop" point of
`2026-11-15-live-tickets-one-source-per-workshop-no-sync.md`: a remote
issue's record still belongs to no workshop, and every workshop on its
source sees it. Current behaviour: `docs/ticket-sources.md`.

## Why

A ticket on the built-in tracker belonged to no workshop, so every workshop
of one owner on the internal tracker showed the same tickets: one made in
workshop A appeared in workshop B too. A ticket should be the workshop's it
was made in.

## What now

- **`tickets.project_id`** (migration `0026_ticket_workshop.sql`): an
  internal ticket's workshop, `ON DELETE CASCADE`; NULL on a remote record
  (`CHECK (source_kind = 'internal' OR project_id IS NULL)`) and on an
  orphan. `confstore.Ticket.ProjectID` carries it. `CreateTicket` requires
  the owner's workshop (`ErrInvalid` otherwise); no write changes it after
  (the pg upsert never sets it on conflict, `Mem` keeps the stored one,
  `UpdateTicket` copies it). `RecordTicket` never sets it.
- **Reads are the workshop's.** `ListInternalTickets` and
  `InternalTicketLabels` take the workshop; `tickets.Live.List`, `Issue`
  and `Labels` take the reading workshop's id (a remote tracker ignores
  it), and `internalIssue` answers `ErrTicketNotFound` for another
  workshop's ticket as for another tracker's. Every workshop ticket route
  goes through `issueAt`, so read, edit, delete, history, restore, files,
  status, labels, comments and a run start are all 404 from another
  workshop, and so are the assistant's and MCP tools, which call the same
  routes.
- **The workshop-less links.** `GET /api/tickets/{id}` lists only an
  internal ticket's own workshop (while it reads the ticket's source), so
  the record page (`/tickets/{id}`) opens it there whatever `?workshop=`
  says; `ticketWorkshop` (the `ScopeTicket` guard) resolves an internal
  ticket to its own workshop alone, under the same token and member checks.
- **Run start.** `tickets.Factory.RunTicket` refuses an internal ticket of
  another workshop, an orphan included, with `tickets.ErrOtherWorkshop`:
  `runinput.ErrTicketElsewhere` (which the engine knows without importing
  `tickets`) and `confstore.ErrNotFound`. `freshRunTicket` returns it and
  `createRun` refuses the start; every other read failure still starts from
  the caller's copy. `runStartErr` answers it 404.
- **Automations.** `validateAutomation` refuses a cron pin of another
  workshop's internal ticket; the watcher's `pinnedInWorkshop` refuses one
  at firing time into `last_error`; a `tracker_query` on the internal
  tracker lists only its workshop's tickets.
- **Analytics.** The tickets grain leaves out the runs of an internal ticket
  made in a workshop other than its own (only legacy runs can be); records,
  deleted tickets and orphans keep the per-workshop grain. The runs grain is
  unchanged: a run stays its workshop's.

## Owner decisions

- **Deleting a workshop deletes its internal tickets** (`ON DELETE
  CASCADE`): their comments, links, versions and attachment rows go through
  their own cascades, and the blob sweep reclaims the bytes (it keys on the
  rows left). Runs keep their own snapshot.
- **At upgrade, an internal ticket whose owner has no workshop stays with no
  workshop** (`project_id` NULL): no workshop shows it, and a run's link to
  it opens the "last seen" page.

## Choices

- **The upgrade's choice** is the workshop of the ticket's earliest run
  (`runs.created_at`, then `run_id`) among the owner's workshops still
  there, else the owner's oldest workshop (`created_at`, then `id`). It
  reads the `runs` projection, which a pending rebuild replaces only after
  the migrations run; a ticket whose runs it cannot see falls back to the
  oldest workshop.
- **Cron automations** pinned to an internal ticket that went to another
  workshop are disabled saying why; one its workshop refused already
  (another owner's ticket, another source's, `0006`) keeps its reason.
- **Legacy cross-workshop runs** stay listed as their workshop's runs, no
  longer count in its tickets grain, and a rerun of one is refused (404):
  the ticket belongs elsewhere. The one-active-run lock still spans
  workshops, which is harmless.

## Tests that hold it

- `internal/adapters/pgstore/migrate_test.go`: `TestTicketWorkshopMigration`
  (first run's workshop, a deleted one skipped, the oldest on a tie, no
  workshop, a record, the CHECK, the automations, the cascade);
  `TestLiveTicketsMigration` (the column is back); `scoping_test.go`:
  `TestListInternalTickets`.
- The `confstore` contract suite (`conftest`), Postgres and `Mem`: "an
  internal tracker's list is one workshop's, …", "its workshop, status and
  type must exist", "an update replaces all but created_at and the
  workshop", "a workshop's deletion takes its internal tickets", "an
  internal ticket is its tracker's own issue, in its workshop", "a remote
  issue's record is made once and follows the issue" (no workshop), "an
  internal tracker's list narrows by status, type and label names".
- `internal/project/confstore`: `TestValidateTicket`, `TestDeleteProject`,
  `TestAutomationValidates` (a sibling workshop's pin).
- `internal/project/tickets`: `TestAnInternalTicketIsItsWorkshops`,
  `TestAnInternalTicketRunsOnlyInItsWorkshop`,
  `TestEachWorkshopNamesTheBaseBranch`.
- `internal/engine/ticketrefresh_test.go`:
  `TestRunStartRefusesATicketOfAnotherWorkshop`,
  `TestRunStartFallsBackToTheCallersTicket`.
- `internal/project/automation/watcher_test.go`:
  `TestTrackerQueryOnTheInternalTrackerIsTheWorkshops`,
  `TestCronRefusesASiblingWorkshopsTicket`.
- `internal/analytics`: `TestTicketsGrainIsPerWorkshop`; the contract's "an
  internal ticket counts in its own workshop alone".
- `internal/httpapi`: `TestInternalTicketBelongsToItsWorkshop`,
  `TestTicketRoutes`, `TestTicketEditKeepsItsOwner`,
  `TestAutomationCannotPinSomeoneElsesTicket`,
  `TestCronAutomationByTicketKey`, `TestScopedTokenLifecycle`.
- `cpui/src/routes/tickets/[ticketId]/page.test.ts`: an internal ticket
  opens in its own workshop whatever the link names.
