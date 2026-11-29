# Plans live in docs/plans

## Why

Plans had two homes: newer ones in `docs/plans/`, older ones loose in
`docs/` beside the reference documents (the flow language, Kubernetes,
operations), so a plan and the documentation of what was built looked
alike. Research behind a plan had no home in the tree at all.

## What now

Every plan, and every write-up of a planned piece of work, is in
`docs/plans/`. These moved there from `docs/`, under the same file names:

- `assistant-plan.md`
- `clean-architecture-plan.md`
- `kubernetes-only-plan.md`
- `model-providers-plan.md`
- `observability-analytics-plan.md`
- `plain-runtime-and-startup-ticket.md`
- `run-directory-plan.md`
- `sandbox-runtimes-plan.md`
- `ticket-sync-plan.md`

`docs/` keeps the reference documents. Research reports are in
`docs/reports/`, and the notes each report was written from are in
`docs/research_notes/<the report's title>/`.

Every mention in code, docs and plans now names the new path, with two
exceptions, which keep the old one:

- **Migrations** (`0001_init.sql`, `0013_assistant.sql`,
  `0019_sandbox_sizes.sql`, `0020_sandbox_idle.sql`): an applied migration
  is frozen, comments included, and boot refuses one edited after it ran.
- **Older notes**, which only the branch that added them edits. A path
  `docs/<name>-plan.md` in a note means `docs/plans/<name>-plan.md`.

## Tests

`go test ./internal/devtools/...` (note names and first lines);
`task api` regenerated `api/openapi.yaml` and the CPUI client from the doc
string in `internal/httpapi/credentials.go`.
