# The Flows page is a person's library

## Why

Once flows are a person's (`2026-12-03-flows-belong-to-a-person.md`), a
workshop is the wrong place to edit them: a maintainer manages a workshop's
configurations, and only the owner writes the flows they run. The workshop's
Flows tab, and the project-scoped flow writes behind it, go.

## What now

- **`/flows`** (`FlowLibrary.svelte`, a sidebar entry beside Skills): the
  person's flows and the built-ins, each with what it starts on, "built-in"
  or "shadows built-in", and the workshops that configure it. New flow,
  Copy, Open; a guest's are disabled.
- **`/flows/[name]`**: the editor on the library's routes. Its write gate is
  the account (a member writes, a guest does not), not `fleet.can('', …)`,
  which grants everything for an empty workshop. Saving under a built-in's
  name says it changes every workshop of the person. After a save or a
  delete the page lists the configurations it left with a problem, each
  linking to its workshop's Configurations tab. Copy and the name dialog
  copy within the library. The editor never checked a flow against a
  workshop, and still does not: a configuration's problem is where a
  mismatch shows.
- **The workshop's Flows tab is gone**: `?tab=flows` lands on
  Configurations, whose flows link to `/w/[workshop]/flows/[name]`. That
  address sends the owner to `/flows/[name]` and shows anyone else the
  workshop's flow read-only, read through the workshop
  (`…/projects/{id}/flows/{name}`), with its stages. The project-scoped flow
  writes, the copy into a workshop and the copy of a template are gone from
  the API.
- **The assistant on a flow has no workshop.** Its page context lists the
  configurations of the person's workshops that name the flow, where the
  editor used to hand it the workshop's binding. Sessions were found by
  workshop and flow name, so the conversations about a flow start again.
  The run page's "open in the flow editor" hands the fill to the library
  editor and is the workshop owner's only; anyone else may copy the YAML.
- **The upgrade drops what people saved** about flows once, now that every
  phase is in: `docs/operations.md` says what goes, and that a database the
  new daemon migrated cannot be put back under an older one without a dump.

This amends `2026-11-19-the-assistant.md` and
`2026-11-25-one-assistant-two-modes-in-one-corner-over-the-page.md`
(sessions per workshop; the flow's bound parameters in its context).

## Tests

`FlowLibrary.test.ts`, `FlowEditorPage.test.ts`, `flowEditor.svelte.test.ts`,
`FlowHeader.test.ts`, `CopyFlow.test.ts` (cpui/src/lib/flow); the route
tests of `routes/flows` and `routes/flows/[name]` (a built-in rebuilt in the
library editor), and of `routes/w/[workshop]/flows/[name]` (the owner
redirected, a member reading it); `routes/w/[workshop]/page.test.ts` (the
tab order, `?tab=flows`); `nav.test.ts`, `Rail.test.ts`;
`TestFlowSessionReadsTheLibrary` (internal/assistant); `task flows:check`.
