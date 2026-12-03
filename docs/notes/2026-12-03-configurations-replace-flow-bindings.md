# Configurations replace flow bindings

## Why

Starting a run took a flow, the skillsets and parameter overrides, every
time, and a workshop held one set of values per flow (`flow_bindings`) plus
one required default flow. "The same flow, with the careful reviewer" had
nowhere to live but the overrides of each start, and an automation could not
say "runs of this kind use these values and these skillsets". The owner's
design (`docs/plans/flow-configurations-plan.md`, decided 2026-12-02) names
the thing that does: a **configuration**.

## What now

- **A configuration** (`confstore.Configuration`, `flow_configurations`) is a
  workshop's name, description, flow (its owner's or a built-in), values for
  the flow's parameters and the workshop owner's skillsets
  (`flow_configuration_skillsets`, always their latest version). A workshop
  holds any number, several per flow.
- **A save checks what is stored** (`Service.check`): the flow resolves and
  parses, the values pass `flow.ParseBound`, nothing is left unbound, the
  workshop's stored side holds what the flow names
  (`resolution.StoredRefs`, which the engine's `preflightFlowRefs` now calls
  too), every skillset is the owner's (`Service.Skillsets`, injected: the
  skill store imports confstore). What needs a live resolution — model
  lists, credential probes — stays at the start and in preflight.
- **A configuration can break later** (its flow edited, a command gone). Its
  view carries `problem`, what the same check says now; the next start finds
  it as any start is checked, and its refusal names the configuration (a
  workshop may hold several of one flow). A value for a parameter the flow
  no longer declares is dropped with a warning at the start, as a binding's
  was.
- **Defaults per kind and type** (`configuration_defaults`): which
  configuration a start that names none gets, per kind of work item
  (`workitem.Kind.Types`, `Type`; the ticket kind lists the change types)
  and type, `""` for any. The lookup (`workitem.Registry.On`,
  `Service.DefaultConfiguration`): a merge request named, its default; a
  ticket, its type's default (an empty change type is `feat`), else the
  ticket default for any; else the default for runs on nothing. A default
  whose flow stopped starting on its kind is skipped and shown with its
  problem; one whose flow is gone or no longer parses is not skipped: the
  start is refused naming the configuration, never handed to another
  default. The start form opens on a type's default, else the any-type one,
  only while its flow starts on the item's kind; a broken one it does not
  list, so it passes over it there, in plain sight of the person picking.
  None found refuses the start, naming the kind and the type.
- **A start** names a configuration, or a flow by hand, or nothing. The
  layers are the flow's defaults, the configuration's values, the request's
  values. A request's `skillsets` absent is the configuration's; `[]` is
  none; a listed set is the starter's own (any version) or one the
  configuration lists (latest only). Naming a configuration and a flow is
  refused. `run_created.configuration` records the id, the name then and
  whether the start customized it; a run never reads its configuration
  again. A rerun that names nothing runs as the original ran and records the
  original's configuration, marked `rerun`; one that names a configuration
  gets it as it is now. A rerun that edits the original's skillsets keeps
  each set of the original's it still names (with no version) as an
  unedited rerun would — the starter's at their latest, anyone else's at the
  version the original installed — so a collaborator can untick one of the
  owner's sets or add their own; anything else is the starter's own.
- **The routes decode strictly.** The four starts and the rerun refuse an
  unknown field (400): a mistyped `configuraton` must not start the default.
- **An automation names a configuration and nothing else**
  (`automations.configuration_id`). One without is off and cannot be
  switched on (a CHECK). Its runs get the configuration's skillsets, which
  they could not have before: editing a skillset now reaches the next
  unattended run of every workshop whose configuration lists it. Each firing
  checks the configuration's flow still fits the automation's kind
  (`confstore.AutomationFits`), failing into `last_error`.
- **Deletes.** A configuration an automation names is not deleted (409,
  naming them); the key is `NO ACTION`, so a workshop's deletion with both
  cascades whatever the order. Deleting a configuration takes its defaults.
  A skillset a configuration lists is not deleted (409, naming them).
- **Preflight** checks the configuration named, or each one a default
  names, read from the defaults as stored (not the start's lookup, which
  skips a default its flow no longer fits): the workshop-wide steps run
  once, the flow steps carry the configuration's name, each default gets a
  `default:<kind>/<type>` step that fails where its flow now starts on
  another kind, and with no default they are reported skipped.
  **The environment check** takes one configuration (the request's, else the
  ticket default for any type, else the first default) and says when the
  model and harness steps were skipped, where it used to pass them silently.
- **The upgrade carries nothing over** (`0022_flow_configurations.sql`):
  bindings, default flows and the flows and values automations named are
  dropped, and every automation is switched off. A workshop opens with no
  configuration and no default. `SpecVersion` is 3.0.0. The dev seed makes
  a configuration of its `dev` flow and the ticket default.
- **Two migrations, not three.** The plan split this phase into an additive
  migration and a dropping one so separate pull requests stayed green; the
  branch ships every phase at once, so `0022` adds and drops in one, and
  `0023` is the library's.

This reverses `2026-10-24-no-code-names-a-flow.md` (a required
`default_flow`, the dev seed on the first template) and amends
`2026-10-24-the-built-in-default-flow-is-builder-the-editor-s-layout.md`
("default" was `projects.default_flow`),
`2026-10-23-flow-v4-wait-points-one-scheduler-bound-parameters.md` (the
layers, the stale binding, automations with a flow and parameters),
`2026-10-28-no-model-ids-in-the-tree-unbound-parameters-explicit-stage.md`
(the unbound message now names the configuration; preflight's `parameters`
step is per configuration),
`2026-10-27-parameters-declare-their-type-lists-and-labels-on-the-merge.md`
(the Configure sheet makes configurations),
`2026-10-29-skills-and-skillsets.md` (automations start with the
configuration's skillsets; a configuration also refuses a skillset's
deletion), `2026-11-18-permissions-cedar-roles-sharing-and-scoped-tokens.md`
(a start's skillsets are its starter's and its configuration's),
`2026-10-24-repositories-tab-replaces-the-reviews-tab-the-ui-stays-flow.md`,
`2026-11-17-operates-on-nothing.md` and
`2026-10-24-automations-merge-request-a-run-on-each-merge-request.md` (the
default when unnamed is per kind; automations name a configuration),
`2026-11-15-live-tickets-one-source-per-workshop-no-sync.md` and
`2026-12-01-a-flow-says-whether-its-runs-use-the-caches.md` ("every workshop
binds" is now every configuration).

## Tests

`conftest` (configurations: unique names, delete refused by an automation,
the workshop's deletion with one, another workshop's default, a default's
cascade; on Mem and Postgres); `configurations_test.go` (confstore: every
save refusal, the problem on read, defaults per kind and type);
`TestFlowConfigurationsMigration` (pgstore); `TestStartTable`,
`TestDefaultConfigurationLookup`, `TestRerunTable`,
`TestPreflightPerConfiguration`, `TestConfiguredFlow`,
`TestConfigurationSkillsetsAreTheOwnersAtLatest`,
`TestRerunEditingTheOwnersSkillsets` (engine); the envcheck
tests for a named configuration and none; the watcher tests per kind and
without a configuration; `TestConfigurationAPI`,
`TestStartsNameWhatTheWorkshopRuns`, `TestOperatorsInstallTheirOwnSkillsets`,
`TestRunCannotInstallSomeoneElsesSkillset` (httpapi).
