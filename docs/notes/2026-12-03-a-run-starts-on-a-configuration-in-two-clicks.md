# A run starts on a configuration in two clicks

## Why

With configurations and defaults per kind and type
(`2026-12-03-configurations-replace-flow-bindings.md`), the start form no
longer needs a flow, skillsets and overrides each time: a ticket whose type
has a default is opened and started. What is left on the form is what one
attempt is about, and what makes a configuration from a start that worked.

## What now

- **The start panel** (`StartRunPanel.svelte`), top to bottom: the ticket's
  Direction; the Configuration (`ConfigurationPicker`, `lib/run`: the
  workshop's configurations whose flow starts on the page's kind, opened on
  the item's default, the type's before the any-type one, "No configuration"
  last); the merge request when the chosen flow starts on one, none
  preselected; **Customize**, closed, the skillsets and parameters over the
  configuration's (it opens by itself when the configuration has a problem,
  and with "No configuration", where it holds the flow picker); **This
  run**, closed, the ticket page's source branch and the files for this
  attempt, with a count; Start. Direction and the source branch stay out of
  a configuration: they say what one attempt is about, not how the work is
  done.
- **A start sends only what the person touched**: `configuration` (or
  `flow` with "No configuration"), `params` when changed, `skillsets` when
  touched. The run records "customized" exactly when it carried its own.
- **"Save as a configuration…"** (`SaveConfigurationDialog`, `lib/run`) is a
  name and a call, offered with `project:author`; it refuses skillsets that
  are the starter's own and not the workshop owner's, as the configuration's
  save would.
- **The run's header, the runs list and the run page** show the
  configuration's name as the run recorded it, with "customized" or "rerun".
- **Analytics** groups runs by `configuration` on the runs grain, by the
  name the run recorded (`run_facts.configuration`), as `flow_name` is.
  `internal/analytics` imports nothing, so there is no lookup of the current
  name: a renamed configuration's runs split, and one name in two workshops
  merges unless grouped by workshop too (the design's choice over the id).
  A built-in dashboard, "Compare configurations"
  (`compare-configurations.json`), sits beside "Compare skillsets".

## Tests

`ConfigurationPicker.test.ts`, `StartRunPanel.test.ts` (a problem opens
Customize; "No configuration" shows the flow picker; the change pill; This
run and its file count), `SaveConfigurationDialog.test.ts`,
`configurationLabel.test.ts`, `RunHeader.test.ts`, `RunTable.test.ts`
(cpui/src/lib/run); `lib/api/index.test.ts` (every start sends `skillsets`
exactly when touched); the analytics contract's `configuration` dimension
case (`internal/analytics/analyticstest`).
