# Plan: flow configurations, and flows in a person's library

Status: built 2026-12-03 on `feat/flow-configuration-pm1x`, all four phases on
one branch (the owner's answer of 2026-12-03). The design below is the
owner's, as written on 2026-12-02. Where the tree differed from what it
cites, the build followed the tree:

- the rerun handler is `rerunRun` (`runs.go`); the engine's entry is
  `Engine.Rerun`;
- `runinput.Ticket.ChangeType` is a string, not a `trackerport.ChangeType`;
  an empty or unknown one reads as `feat`;
- the UI's client dropped an empty skillset list on two start paths, not
  three; every start now sends the list exactly when the person touched it;
- `mrs.go` and `nothingruns.go` already refused a body that did not decode,
  but accepted unknown fields; every start and the rerun now refuse them;
- `personalKinds` and `frozenForGuests` are test variables of
  `authz_test.go`; `mcpPurposes`, `MCPActions` and `checkActs` live in
  `internal/httpapi`;
- `internal/assistant/pages.go` had no binding: the flow editor handed the
  assistant the binding (`FlowEditorPage.svelte`);
- preflight did not report the flow steps it skipped when the binding did
  not resolve; they are reported as skipped now;
- the schema changes in two migrations, one per phase that changes it
  (`0022_flow_configurations.sql`, `0023_flow_library.sql`): the whole
  branch ships at once, so the additive/drop split meant to keep separate
  pull requests green was not needed.

Read `AGENTS.md` first; every rule there applies
(conventional commits, no model ids, `task fmt`, `task check`, a note in
`docs/notes/` with each decision or deviation).

Two marks are used below:

- **verify**: not confirmed when this plan was written. Settle it in the
  phase that names it, and record what you found in that phase's note.
- **plan's choice**: a decision this plan made that the owner has not. The
  owner may overrule it.

Each phase is one pull request, in this order, and leaves the tree green and
the product working. A phase that changes the schema adds one numbered
migration and runs `task migrations:sum`; a phase that adds, removes or
changes any route (they are declared in `confapi.go`, `tickets.go`,
`runs.go` and others, not only `routes.go`) runs `task api`.

**plan's choice**: the owner releases once phase 4 is in. The upgrade drops
what people saved (below), and it should do so once.

## Why

Starting a run takes too many choices: a flow, the skillsets, and parameter
overrides under Advanced, every time. And a workshop can hold only one set of
parameter values per flow (`flow_bindings`, keyed by workshop and flow name),
so "the same flow, but with the careful reviewer" has nowhere to live except
in the overrides of each start.

Flows also belong to one workshop (`flows`, keyed by `project_id, name`), so a
flow that works spreads only by "Copy", and each copy then drifts.

The aim: a run starts in two clicks, and an automation can say "runs of this
kind use configuration `abc`" and get its parameters and its skillsets.

## What the owner decided (2026-12-02)

1. **Flows are per person**, a library like skills. Not per workshop, not
   instance-wide. A shared workshop's configurations name its owner's flows
   and the built-ins; a maintainer manages configurations and no longer
   edits flows there.
2. **A configuration is per workshop**: a name, a flow, parameter values and
   skillsets. A workshop may hold several for one flow. The verb in the UI
   stays "Configure a flow"; the thing it makes is a "configuration".
3. **A configuration's skillsets are the workshop owner's** (the rule
   automations already follow). A collaborator who starts a run with it
   installs them.
4. **Skillsets in a configuration follow the latest version.** The run pins
   the version at its start, as now.
5. **An automation names a configuration and nothing else**: no flow, no
   overrides of its own.
6. **Starting stays possible the custom way**: flow, skillsets and
   parameters chosen by hand.
7. **The upgrade carries nothing over.** Nobody uses the product yet, so
   saved flows, the values workshops bound and their default flows are
   dropped, not migrated.
8. **Defaults are set per kind of work item and per type.** A workshop says
   which configuration its feature tickets get, which its fixes get, which
   its merge requests get. They are what the start form opens on and what a
   start that names nothing uses (an agent's, the assistant's). An
   automation names its own.
9. **A maintainer reads the owner's flow library** and the names of the
   owner's skillsets, through the workshop.
10. **An operator starts only configured flows and built-ins** the custom
    way; the owner and maintainers start any.
11. **Tokens limited to some workshops do not write flows.** The assistant
    keeps reading and writing flows.
12. **Saving a flow that breaks a configuration warns and saves.** A broken
    configuration is found at its next start, as any start is checked.
13. **A start that names only a flow gets the flow's defaults**, not the
    workshop's values: there is no such layer any more. The defaults of
    decision 8 are what stands in for it.
14. **Conversations with the assistant about a flow start again** once flows
    are in the library.

## This reverses an earlier decision

Flows were global until `docs/notes/2026-08-29-flows-belong-to-a-project.md`
moved them into workshops: "The global flow was a fiction. A command stage
runs `make verify`; an agent's prompt knows where this repository keeps its
migrations." A flow shared by every workshop could hold only what is true
everywhere.

What changed since: parameters (`docs/notes/2026-10-23-flow-v4-wait-points-one-scheduler-bound-parameters.md`).
A flow now says `run_ref: $verify` and the workshop says which command that
is. The configuration is where a workshop's truth goes, so the document can be
shared again. What stays true from that note: a flow with one repository's
details written into it is right for that workshop only. Nothing prevents
one; the library just holds it beside the others.

The phase notes must name the notes they reverse or amend; the list is at the
end.

## What exists today

| Thing | Where | What changes |
|---|---|---|
| A workshop's flows | `flows`, `flow_versions` (`project_id` in both keys); `confstore.FlowRow`; `/api/projects/{id}/flows…`; the name is inside the document and inside its hash (`SaveFlow` refuses a document named otherwise) | the library, phase 3 |
| A workshop's values for a flow | `flow_bindings`; `confstore/bindings.go`; `engine.FlowBindings` read in `resolveParams` (`internal/engine/params.go`) | configurations, phase 1 |
| The workshop's default | `projects.default_flow`, required; `Resolution.DefaultFlow`; read by run creation, by `PreflightProject` (`engine.go`) and by the environment check (`envcheck.go`, `BoundFlow`) | defaults per kind and type, phase 1 |
| Skillsets on a start | `runinput.Input.Skillsets`, the starter's only (`resolveSkillsets`) | also the configuration's, phase 1 |
| Automations | `automations.flow`, `.params` laid over the binding; the watcher passes them to `CreateRunWith` | `configuration_id`, phase 1 |
| Where runs start in the UI | `StartRunPanel.svelte` (ticket and merge request pages), `NothingRunForm.svelte`, `RerunModal.svelte`, and the Start on each row of `MergeRequestsTab.svelte` | configuration first, phases 1 and 2 |
| Where runs start outside the UI | the MCP tool `start_run` (the only start that is a tool), `retry_run`; the assistant acts through the write tools. The terminal client starts nothing and names no flow | phase 1 |
| What a run records | `run_created`: `flow_name` (the document's), `flow_hash`, the resolved `params`, the skillset pins, the owner | plus its configuration, phase 1 |
| Flow tools for agents | `list_flows`, `get_flow`, `create_flow`, `update_flow`, `list_flow_bindings`, `list_flow_versions`, `get_flow_version`, `validate_flow`, `list_flow_templates`, `get_flow_schema`, `list_`/`create_`/`update_automation` | phases 1 and 3 |

What already helps:

- A flow names its workshop's commands (`run_ref`), harness kinds and
  secrets as free text, checked against the workshop when a run is created.
  The document needs no grammar change. No flow names another flow.
- The flow editor reads nothing from a workshop
  (`cpui/src/lib/flow/FlowInspector.svelte`: "this editor takes NOTHING from
  any project"), and validation is pure parsing. Only its storage routes,
  its write gate, its links and its assistant session are per workshop.
- `flow.Source.Get(ctx, projectID, name)` already takes the workshop, and
  the owner is known at every call (`Resolution.UserID`, `run.View.UserID`).
  The signature stays; what it looks in changes.
- `StartRunOptions` takes the layer under its parameter fields as a prop
  (`under`). It has no such thing for skillsets.
- A ticket has a type already: `trackerport.ChangeType` (`feat`, `fix`,
  `hotfix`, `perf`, `docs`, `chore`), on `runinput.Ticket.ChangeType`.
- Workshop ownership never changes and accounts are never deleted, so "the
  owner's library" is stable. Nothing in the login, provider or credential
  code reads flows or bindings.

## The model

### Configuration

`confstore.Configuration`, table `flow_configurations`:

| Field | Notes |
|---|---|
| `id` | generated; what requests, automations and `run_created` name |
| `project_id` | the workshop; deleted with it |
| `name` | unique in the workshop; what people pick |
| `description` | optional, one line under the name in the picker |
| `flow_name` | a flow of the workshop owner's library, or a built-in |
| `params` | values for the flow's parameters; an empty value is not stored |
| `created_at`, `updated_at` | as every configuration table |

Its skillsets are rows of `flow_configuration_skillsets (configuration_id,
skillset_id, position)`, the shape of `skillset_skills`: the skillset's
foreign key refuses its deletion while a configuration lists it (409, naming
the configurations). Today only a live run refuses that delete
(`pgstore/skills.go`). No version column: always the latest.

**Saving checks what is stored.** A save (create or update) is refused
unless: the flow exists and parses; the values resolve (`flow.ParseBound`);
nothing is left unbound (`flow.UnboundError`); the workshop's stored side
holds (its `run_ref`s are the workshop's commands, its harness kinds are in
the workshop's set, its secrets and services exist); every skillset is the
workshop owner's.

- The stored-side helpers are in `internal/project/resolution` already;
  `preflightFlowRefs` (`engine.go`) moves there so the engine and confstore
  share it.
- The skillset check is injected (as `KindValid` is): the skill store
  imports confstore, so the reverse import is a cycle.
- What needs a live resolution (model lists, credential probes) stays at
  the start and in preflight: `archtest` lets only `cmd/` import
  `internal/project/integrations`.

**A configuration can break later**: its flow is edited or deleted, a
command or a secret of the workshop goes. Nothing prevents that.

- The next start finds it, as any start is checked, and says which
  configuration and why.
- The view of a configuration carries a `problem` (empty, or what the save
  check says of it now), so the workshop and the pickers can show it before
  a start does. The view also carries the flow's `operates_on`, the
  skillsets' names and the flow's secret names.
- A value for a parameter the flow no longer declares is dropped with a
  warning at a start (today's rule for a binding).
- Saving a flow answers with the configurations it leaves with a problem,
  in every workshop of the owner, and the editor lists them. It saves
  anyway.

**Delete** is refused while an automation names the configuration (409,
naming them). The foreign key is the default `NO ACTION`, not `RESTRICT`:
both tables cascade from `projects`, and a workshop's deletion must not
depend on the order of the cascade. `conftest`'s project deletion gains the
case. Runs keep only its id and name, so they never hold it.

**Ids are global**, so every route that takes one checks it belongs to the
workshop in the path (for a rerun, the run's workshop) and answers 404
otherwise, as `automationOf` does.

**The cost of dropping the workshop layer.** Values that were one fact about
the workshop (the four status parameters, `enable_cache`, the verify
command) are now repeated in each configuration of the flow. "Duplicate" is
how a second configuration starts.

### Defaults

A workshop sets which configuration a start gets when it names none, per
kind of work item and per type of that kind:

| Kind | Types | Example |
|---|---|---|
| ticket | the change types (`feat`, `fix`, `hotfix`, `perf`, `docs`, `chore`), or any | features get `ABC` (the builder), fixes get `DEF` (a fast builder), every other ticket gets `ABC` |
| merge request | none yet: one default | merge requests get `GHI` (a one-time reviewer) |
| nothing | none: one default | |

- Table `configuration_defaults (project_id, kind, type, configuration_id)`,
  keyed by the first three; `type` empty means every item of the kind with
  no default of its own. Deleting a configuration removes the defaults that
  named it (cascade), and the delete dialog says which.
- A kind says which types its items have (`workitem.Kind` gains that, and
  how to read the type off a start): the ticket kind lists the change
  types, the others none. More types for a kind later are a longer list,
  not a new table.
- Setting a default is refused unless the configuration's flow starts on
  that kind (`operates_on`). A flow edited to another kind afterwards leaves
  a default that no longer fits: it is skipped, and shown with its problem.
  These are service tests, not `conftest` ones: the contract suite stores
  `"yaml of " + hash` and cannot parse a flow.
- **Lookup**, for a start that names neither a configuration nor a flow: a
  merge request named, the merge request default; else a ticket, the
  default of its type (an empty `ChangeType` is `feat`), else the ticket
  default for any type; else the default for runs on nothing. None found is
  refused, naming the kind and the type.
- Who uses it: the start forms, to choose what they open on; `start_run`
  from an agent or the assistant, when it names no configuration (it may
  name one, or pass `params` over the default). Not automations.
- Setting a default needs `project:author` (the default flow was
  `project:write`).

### How a start names what it wants

`runinput.Input` and every route that starts a run take `configuration` (an
id) beside today's `flow`, `params` and `skillsets`. The routes that decode
loosely today (`tickets.go`, `runs.go` discard the error) decode strictly: a
mistyped field must not start the default.

| Request says | The run gets |
|---|---|
| nothing | the workshop's default for what the start is on (above) |
| `params` or `skillsets` only | that default, with them over it |
| `configuration` | that configuration as it is now |
| `configuration` + `params` | the configuration, with those values over its own, key by key |
| `configuration` + `skillsets` | that list in place of the configuration's |
| `flow` (+ `params`, `skillsets`) | the custom start: the flow's defaults under the request's values, the starter's skillsets |
| `configuration` and `flow` | refused: a configuration names its flow |

- **Layers**, in `resolveParams`: the flow's defaults, then the
  configuration's values, then the request's. A start that names a `flow`
  and nothing else is refused when a model is unbound, and otherwise runs
  on the flow's defaults. This is the API's breaking change of phase 1
  (`SpecVersion` goes to the next major there; nothing polices that
  constant, it is documentation).
- **Skillsets: absent is not empty.** No `skillsets` field means the
  configuration's; an empty list means none (the rerun's rule today). The
  UI's client drops an empty list on three of four start paths
  (`cpui/src/lib/api/index.ts`) and the rerun modal always sends one: both
  change to "send the list exactly when the person touched it".
- **Whose skillsets.** A start may name its starter's own skillsets, and the
  ones its configuration lists (the workshop owner's). The configuration's
  resolve at the latest version only: a request cannot pin an older version
  of a set that is not the starter's (`skills.Ref` carries a version and
  `ResolveSkillsets` honours it). Anyone else's stays "not found".
  `TestSkillsetsAreTheStarters`, `TestOperatorsInstallTheirOwnSkillsets` and
  `TestRunCannotInstallSomeoneElsesSkillset` stay and gain the
  configuration's case; `RepinSkillsets` is untouched.
- **What the run records.** `run_created` gains `configuration`: its id, its
  name as it was, and `customized` (the request carried `params` or
  `skillsets`; the merge request picked is not customization). The resolved
  parameters and the skillset pins are already there, so a run never reads
  its configuration again. `runinput` may import only `internal/skills` and
  `event` may not import confstore (`archtest`), so the field is plain
  strings.

**Rerun** (`RerunRun`, `runs.go`):

| Request says | The rerun gets |
|---|---|
| nothing | as the original ran: its values, its skillsets carried over, its flow as that name reads now. It records the original's configuration, marked as a rerun |
| `configuration` | that configuration as it is now (**plan's choice**) |
| `flow`, `params`, `skillsets` | today's behaviour: over the original's values |

**Retry** keeps its meaning (`retryPin`: the current document, when it still
resolves with the run's values).

### Automations

`automations.configuration_id` replaces `flow` and `params`, in phase 1: the
binding they leaned on for their model goes in that phase.

- The watcher passes `Input.Configuration` and nothing else. An automation's
  runs get the configuration's skillsets, which they could not have before.
- Saving checks what `validateAutomation` checks today, against the
  configuration's flow: its kind fits the automation's (a ticket, a merge
  request, nothing), and the cron rules about `ticket_id`. The same at each
  firing, failing into `last_error` as now. A configuration's flow may be
  changed while an automation names it only if the automation still passes.
- A consequence to state in the note: editing a skillset now reaches the
  next unattended run of every workshop whose configuration lists it.

### Checks that read "the default flow as the workshop binds it"

- **Preflight** (`POST /api/projects/{id}/preflight`, Workshop → Health):
  takes an optional `configuration`; without one it checks each
  configuration a default names. The workshop-wide steps (repositories, the
  agent guide) run once; the flow steps are named after their
  configuration. No default: the flow steps are reported as skipped, not
  passed.
- **Environment check** (`POST …/envcheck`, `apothecaryd envcheck`): it
  writes one flow's agents into a throwaway workspace, so it takes one
  configuration: the request's, else the ticket default for any type, else
  the first default. It swallows a flow error today (`ferr == nil`); with no
  configuration it must say that the model and harness steps were skipped.
- `Resolution.DefaultFlow` goes; `Engine.BoundFlow` and `envcheck.Flows`
  take a configuration.

## Flows in a person's library

- `flows` is keyed `(user_id, name)` and `flow_versions` `(user_id, hash)`;
  `project_id` leaves both. A workshop resolves a name in its owner's
  library, then in the built-ins. `flow.Source.Get(ctx, projectID, name)`
  keeps its signature; `SaveFlow` and its siblings take the owner.
- `flows.user_id` has no foreign key to `users`: the dev seed's workshop has
  the owner `''`, as skills allow.
- **Pinned versions are read by the run's owner and the hash**
  (`run_created` records the owner). The hash covers the document's bytes,
  name included, so one owner's rows of one hash are one document. The
  built-in layer matches on the hash alone. The HTTP read stays scoped
  (below): hashes are exported in telemetry, and a read by hash alone would
  serve anyone's document.
- Saving a library flow under a built-in's name still shadows the built-in,
  now for every workshop of that person. The save's answer lists the
  configurations that were on the built-in. **plan's choice**; the other
  reading is read-only built-ins and "Copy" to a new name.
- `schema` and `validate` become reserved flow names: the library's routes
  are `/api/flows/{name}`, beside `/api/flows/schema` and
  `/api/flows/validate`.
- Deleting a workshop no longer takes flows with it.

**Deleting a flow**, today's three rules (`pgstore/conf.go`, `DeleteFlow`)
carried over:

- refused while a live run of the owner's workshops is on it;
- with a built-in of the same name underneath, the delete is the reset to
  the built-in: allowed while configurations name it, and they keep running
  on the built-in (possibly with a problem);
- otherwise refused while a configuration names it (409, naming the
  workshops the caller may see).

Versions stay, for the runs pinned to them.

## Who may read, start and write

Flows become a personal kind, `flow:read` and `flow:write`
(`internal/account/authz/actions.go`), like skills: only the owner's sessions
and tokens write them, a guest creates none, a demoted owner's are frozen.
`project:author` becomes "a workshop's configurations, its defaults and its
automations". The policy matrix, `schema.cedarschema`, `personalKinds`,
`frozenForGuests` and `mcpPurposes` follow.

**Reading through a workshop.** A member's reads cannot be Cedar (a resource
has an owner, a project and a kind, nothing about configurations): they are
handler filters on project-scoped routes, each with one action.

| Who | Reads |
|---|---|
| `project:read` | the current document of any flow one of the workshop's configurations names; any version a run of the workshop pinned (`…/flow-versions/{hash}` checks that a run of this workshop has the hash, or a built-in does). The run page reads its flow this way, so runs of deleted or edited configurations keep their stage view |
| `project:author` | also the owner's library: every flow's document, and the name and description of every skillset |
| the owner | everything, and the library's own routes |

The view of a configuration shows its skillsets' names to every reader. A
maintainer who puts a skillset in a configuration can read its contents from
a run's workspace; the note says so.

**Starting the custom way.** The owner and holders of `project:author` may
name any flow the workshop resolves. Anyone else (an operator) may name a
flow that a configuration of the workshop names, or a built-in.

**Secrets.** A flow is code that reads the secrets of the workshop it runs
in. Today every flow a workshop can start was saved under `project:secrets`
on that workshop (`flowSecretsAllowed`). The rule to keep: *a flow that names
a secret runs in a workshop only when someone holding `project:secrets` there
agreed to that pairing.*

- Saving a configuration whose flow names a secret needs `project:secrets`
  beside `project:author`. The sheet shows the secret names. This is
  stricter than `putFlowBinding`, which has no secrets check.
- At a start: a resolved flow that names a secret runs if a configuration of
  the workshop names that flow, or the starter holds `project:secrets`. This
  covers the custom start and the rerun. The handler passes what the caller
  holds in `runinput.Input`; the engine checks where it resolves the flow.
- At a retry: the run re-pins to a document that names a secret the pinned
  one did not only under the same condition; otherwise it keeps its pin.
- A token writes a flow that names a secret only if it holds
  `project:secrets` and is not limited to some workshops. A person's
  session always may. **plan's choice.** Until the library exists (phases 1
  and 2) the check on the project's flow routes stays as it is.

**Tokens.** `0014_split_token_actions.sql` is the precedent for appending
actions when one splits. Here appending would widen: a token limited to some
workshops (`project_ids`) that gained `flow:write` would change what every
workshop runs. So the migration gives `flow:read` and `flow:write` to tokens
that hold `project:author` and have no workshop limit, and nothing to
limited ones, which keep their workshops' configurations and automations and
lose `create_flow` and `update_flow` (a tool the token lacks the action for
is simply not listed, with no error). A limited token cannot be granted
`flow:write`.

**The assistant keeps writing flows.** It never wrote one with its own
token:

- it reads with its session token, minted from the face's read actions
  (`assistant/service.go`, `MCPActions()`), which gain `flow:read` when the
  flow tools declare it. That token is limited to the session's workshop,
  and a limit does not reach personal kinds (`token-projects` in
  `policies.cedar`);
- it writes by filling the editor, which the person saves, and by acts the
  person confirms, which are the platform's write tools (`checkActs`,
  `assistant.go`): `create_flow` and `update_flow` stay among them
  (`assistant_test.go` requires `create_flow`).
- **verify** in phase 3, with a test: an assistant session opened on a
  workshop page, and one opened on a flow, lists and reads the person's
  flows, proposes `update_flow`, and the confirmed act saves.

**The MCP face.**

- Phase 1: `list_configurations`, `get_configuration`,
  `create_configuration`, `update_configuration`, and reading and setting
  the defaults; `start_run`, `create_automation` and `update_automation`
  take a configuration; `list_flow_bindings` goes; `argFlow`,
  `mcpInstructions`, the `start_run` and `validate_flow` texts and the
  assistant's `request` text (it lists the write tools by name) follow. A
  read route that declares `project:author` cannot be a tool
  (`TestMCPCatalog`), so the owner's library through a workshop is no tool.
- Phase 3: the flow tools take the library; `get_flow` and `list_flows` with
  a workshop keep reading through it. **verify** which action the schema,
  validate and registry routes declare (`/api/flows/schema`,
  `/api/flows/validate`, `/api/actions`, `/api/harness-options`,
  `/api/signals` are unscoped `project:read` today).
- An act the assistant proposed before a deploy and the person confirms
  after fails with "unknown argument" where its tool changed. Accepted.
- Phase 4: a flow's assistant session no longer needs a workshop
  (`assistant/service.go` refuses one without today; the skill kind is the
  precedent). Its page context lists the configurations of the person's
  workshops that name the flow, where it listed the one binding
  (`pages.go`). Sessions are keyed by workshop and flow name, so earlier
  ones are not carried over. The run page's "open in the flow editor" is
  the owner's only.

## The UI

Wording: the tab is **Configurations**, its action **Configure a flow**, a
row is a **configuration**. Everything follows `docs/frontend-standards.md`.
Constraints that shape where things go:

- `cpui/scripts/check-layers.mjs`: `flow` and `skills` are peers below
  `run`, which is below `mrs`, which is below `workshop`. The configuration
  picker is used by all three, so it lives in `lib/run`. The sheet stays in
  `lib/workshop` (it needs `ParamFields` and the skillset picker); "Save as
  a configuration…" in `lib/run` is a name dialog and an API call, not the
  sheet.
- `cpui/scripts/check-tests.mjs` lists the two routes under
  `w/[workshop]/flows/[name]` as untested; the entries go when the routes
  do, and each new route needs its test.
- Coverage floors only rise (`cpui/vite.config.ts`).

**Workshop → Configurations** (new, beside the Flows tab until phase 4):

- **Defaults**, at the top: one line per kind. Tickets: "any ticket", and a
  line for each type given its own ("fixes"), with "Add a type". Merge
  requests and runs on nothing: one line each. Each line picks among the
  configurations whose flow starts on that kind.
- **Configurations**, grouped by flow: name, description, skillsets, what
  it is the default for, and its problem when it has one. "Configure a
  flow" picks a flow, then opens the sheet (`FlowBindingSheet.svelte`
  grown: name, description, `ParamFields`, skillsets, the flow's secret
  names). A row offers Edit, Duplicate, Delete.

Two things the sheet needs that a non-owner cannot read today:

- **The owner's skillsets.** `SkillsetPicker` lists the caller's own, drops
  every id it does not know from the bound value, and offers a version per
  set. It gains a mode that takes its options from the workshop (names, no
  versions) and never drops an id. Its other mount is the assistant's
  settings.
- **The workshop's harnesses and their models.** The sheet filters the
  caller's own integrations by the workshop's harness ids, so a maintainer
  gets an empty harness picker and no model suggestions, today already.
  **verify**, and if so add project-scoped reads of the workshop's harness
  kinds and their model lists (`project:read`).

**Starting a run** (`StartRunPanel.svelte`), top to bottom:

1. what the work item brings: a ticket's **Direction**;
2. **Configuration**: the workshop's configurations whose flow starts on
   this page's kind of item, each with its flow's name, opened on the
   default for this item (a fix opens on the fixes' default); last entry
   "No configuration". The ticket page lists merge request configurations
   too, as it lists those flows today;
3. the **merge request**, when the chosen flow starts on one: in view, with
   none preselected (today the first open one is). It is what the run is
   about, not a setting;
4. **Customize**, closed: the skillsets and the parameters, showing the
   configuration's as the layer underneath (`under`, with a third label,
   "configuration", beside "workshop" and "run"). The configuration's
   skillsets show by name and can be unticked; the starter's own can be
   added. It opens by itself when the configuration has a problem, and with
   "No configuration", where it shows the flow picker without its empty
   entry. A pill counts the changes. "Save as a configuration…" is offered
   with `project:author`, and refuses a skillset that is not the owner's;
5. **This run**, closed, on the ticket page only: the **Source branch** and
   the files for this run, with a count when files are attached;
6. Start.

A ticket whose type has a default: open it, press Start.

**Direction and source branch stay out of a configuration.** A configuration
says how the work is done; these say what this attempt is about. Direction
is a note for one attempt at one ticket: it stays in view, optional, and an
automation never sets it. The source branch depends on the work: a merge
request's run starts from the request's own branch and ignores it, a
ticket's defaults to the repository's default branch, so it moves into "This
run" and shows that default. Tickets that should fork from another branch (a
hotfix off a release branch) are a rule about the ticket's change type or
the workshop: later work.

**The other places a run starts:**

- `MergeRequestsTab.svelte`: each row's Start lists the merge request
  configurations, the default first, where it listed flows.
- `NothingRunForm.svelte` (New run's third tab): the same picker above its
  own fields (name, branch).
- `RerunModal.svelte`: "As the original ran", then each configuration that
  fits the original's work item, then a flow by hand as today. It sends
  `skillsets` only when touched: today a collaborator's rerun of a run with
  the owner's sets would send an empty list.
- `AutomationsTab.svelte`: a configuration where it had a flow and
  `StartRunOptions`; an automation with none says so and cannot be switched
  on.

**Everything else that reads the default flow or a binding** changes in
phase 1: `OverviewTab.svelte` (the defaults, a nudge when there is none),
the workshop cards (`routes/w/+page.svelte`), `FlowHeader.svelte` (its
"default" pill goes), `FlowEditorPage.svelte` (the values it hands the
assistant), `ProjectForm.svelte`, `form/WorkshopSection.svelte`,
`routes/w/new` and `SettingsTab.svelte` (the required default-flow field
goes), `HealthTab` and its text, `flow/skeleton.ts` (the comment it writes
into every new flow), `test/fixtures.ts`.

**Flows** (phase 4): a page beside Skills, `/flows` and `/flows/[name]`.

- The list (a `lib/flow` component; routes stay thin): the person's flows
  and the built-ins, each with its kind and the workshops that configure
  it.
- The editor at `/flows/[name]`: the library's storage routes; a write gate
  from the account, not `fleet.can('', …)`, which grants everything for an
  empty workshop; texts that say "this workshop" rewritten; saving a
  built-in's name says it changes every workshop; the list of
  configurations a save left with a problem; `CopyFlow` and
  `NameFlowDialog` copy within the library. No picker of a workshop to
  check against: the editor never read one.
- A member of a shared workshop opens a configured flow read-only from the
  Configurations tab; the old addresses under `/w/[workshop]/flows` go
  there for a member and to the library for the owner.
- The workshop's Flows tab goes; `?tab=flows` lands on Configurations; a
  sidebar entry (`nav.ts`).

**Elsewhere**: the run's header and the runs list show the configuration's
name (with "customized", or "rerun"); `task flows:check` is unaffected (its
script reads only `flowdoc.ts`).

## Migrations: what the upgrade drops

Nothing people saved about flows is carried over (decision 7). Each
migration is plain SQL. The release notes and `docs/operations.md` say what
goes, and that the daemon refuses a database holding a migration it does not
ship (`pgstore.go`), so an older version cannot be put back without a dump.

**Phase 1.**

- New: `flow_configurations`, `flow_configuration_skillsets`,
  `configuration_defaults`, `automations.configuration_id` (nullable),
  `run_facts.configuration` (the recorded name; **verify** what else
  `runFactsCols` and the fold need).
- Dropped: `flow_bindings`, `projects.default_flow`, `automations.flow`,
  `automations.params`.
- Every automation is switched off and left without a configuration; it
  keeps its schedule, query and repository. Saving or switching one on
  needs a configuration. **plan's choice**; deleting them is the other
  reading.
- After it, a workshop has no configuration and no default: its overview
  says so, and a start opens on "No configuration".
- The older migration tests seed `default_flow` and `automations.flow` and
  then apply every later migration; this one must pass on those rows.

**Phase 3.**

- `flows` is emptied and rekeyed `(user_id, name)`. Configurations that
  named a saved flow show "flow not found" unless a built-in has the name.
- `flow_versions` keeps its rows, for the pages of runs already made and
  for runs in flight: `user_id` from each row's workshop owner, one row per
  `(user_id, hash)`, `project_id` dropped. Drop the old key before
  rewriting (the 2026-08-29 note records that trap). **plan's choice**:
  emptying it too is simpler by four lines and leaves old runs without
  their stage view.
- `api_tokens.actions` as "Tokens" says.
- `FlowVersionLabels` (`pgstore/analytics.go`) numbers versions per
  `(project_id, name)` and filters by workshop; it must number per
  `(user_id, name)` and filter by the owners of the workshops the caller
  may see. Its test (`analyticstest`) pins the labels.

Each migration gets a test in `internal/adapters/pgstore/migrate_test.go`
of the kind `TestAskThreadsMigration` is: rows written at the version
before, the migration applied, the rows read back.

## Phases

### Phase 1: configurations replace bindings

The largest phase. It lands whole: its migration removes the layer every
start reads, so the store, the engine, the routes and every screen that
starts a run or names the default go together.

- Store and service: `Configuration`, its rules, the defaults, mem and
  pgstore; the migration; the skillset delete rule.
- `workitem.Kind`: the types of a kind, and the type of a start.
- Engine: the start table, the default lookup, the skillset rule, the rerun
  table, `run_created.configuration`, the projections; preflight and the
  environment check on a configuration; `engine.FlowBindings` becomes the
  configuration reader.
- Automations on `configuration_id`: store, validation, watcher.
- Routes: `/api/projects/{id}/configurations` and
  `/api/projects/{id}/configuration-defaults` (read: `project:read`; write:
  `project:author`, plus `project:secrets` where a configuration's flow
  names a secret); the binding routes go; project create and update lose
  `default_flow`; the four start routes and the rerun; strict decoding; the
  MCP tools; `SpecVersion`.
- The dev seed (`cmd/apothecaryd/main.go`) makes a configuration of its
  `dev` flow and the ticket default, or `task dev:up` cannot start a run
  with nothing named.
- UI: everything under "The UI" except the Flows page, "Save as", "This
  run" and the names on the run pages.
- Docs that become wrong now: `docs/flow-language.md` (principle 4, the §1
  sample, Cache, pinning, Where flows live, Parameters, Validation and the
  §8 comments say "binding" or "the project binds"); `README.md` (the tour
  and the four status parameters); `docs/mcp.md`; `docs/ticket-sources.md`;
  `examples/flows/README.md`; the message in `internal/flow/flow.go` that
  says where to bind; the comments in the built-in flows (editing those
  changes the built-ins' hashes, as any release that edits them does);
  `Taskfile.yml`'s lint message; `AGENTS.md` where it says models are bound
  per project.

Tests: `conftest` for the store's rules (unique names, delete refused, the
workshop's deletion with an automation, another workshop's id, a default's
cascade); service tests for the save checks, the problem on read, a default
for a kind its flow does not start on; engine tests for each row of both
tables, the default lookup (a fix with and without its own default, a merge
request, nothing, none set), and whose skillsets at which version; httpapi
tests for each route's action, the secrets rule, strict decoding, a
configuration of another workshop (404); watcher tests for each kind and
for an automation with no configuration; the migration test; a test beside
each new or changed component. About 25 Go test files and 14 UI ones set a
default flow or a binding today.

### Phase 2: starting in two clicks

- "This run" closed by default; "Save as a configuration…".
- The configuration's name on the run header and the runs list.
- Analytics: a `configuration` dimension on the runs grain, by its recorded
  name (as `flow_name` is; `internal/analytics` imports nothing, so no
  lookup of the current name: a renamed configuration's runs split, and one
  name in two workshops merges unless grouped by workshop too); a built-in
  "Compare configurations" beside `builtin/compare-skillsets.json`.
  **plan's choice** on the name over the id.

Tests: beside each component; the analytics contract for the dimension.

### Phase 3: flows have an owner

Storage and permissions, with no screen of its own yet. The workshop's Flows
tab keeps working for one phase through the project-scoped flow routes: they
read and write the workshop owner's library, writes for the owner alone, and
the tab's write gate becomes "is the owner" (it is `project:author` today,
which would show a maintainer buttons that answer 403).

- The migration; resolution in the owner's library; pinned reads by owner
  and hash; the delete rules; the list of configurations a save leaves with
  a problem.
- `flow:read`, `flow:write`; the library's routes at `/api/flows…` (list,
  create, get, update, delete, copy to a new name, versions). The existing
  `GET /api/flows` (`listAllFlows`, which no screen calls) becomes the
  library's list; `copyFlow` into another workshop and `copyFlowTemplate`
  go.
- Reading through a workshop, custom starts by non-owners, the secrets rules
  for starts, retries and tokens, the token migration, the flow tools, the
  assistant's test.
- `cmd/apothecaryd/usage.go` counts flows with `ListFlows(ctx, "")`; say
  what it counts now. The dev seed's flow belongs to the owner `''`;
  **verify** the documented way of handing a seeded workshop to the claimed
  account also hands over its flows.
- `foldCheck` and `crash_test.go` stay green; recovery of a run created
  before the migration is the case to add.

Tests: `TestProjectCannotBorrowAnotherProjectsFlow`,
`TestDeleteFlowReferences` and `TestFlowBindingAndAutomationEdges`
(`scoping_test.go`) are rewritten for the new rules; nobody reads another
person's library; what a viewer, an operator and a maintainer of a shared
workshop read and may start; the policy matrix and
`TestMCPPurposesCoverTheTools`; the migration test, with a run pinned to a
version, a limited token and an unlimited one.

### Phase 4: the Flows page

- `/flows`, `/flows/[name]`; the workshop's Flows tab and the
  project-scoped flow writes go.
- The assistant on a flow without a workshop.
- Docs: `docs/flow-language.md` (Where flows live), the README's tour,
  `docs/mcp.md`, the release notes on what the upgrade drops.

Tests: beside each component and route; `task flows:check`; a built-in
rebuilt in the library's editor (the flow-editor parity rule); a member
opening a configured flow and a run's flow.

## Notes this plan reverses or amends

A phase's note names the ones it touches.

Reversed:

- `2026-08-29-flows-belong-to-a-project.md`: identity by workshop, copying
  in place of sharing, the workshop's deletion taking its flows.
- `2026-10-24-no-code-names-a-flow.md`: a required `default_flow`, the dev
  seed on the first template.

Amended:

- `2026-10-24-the-built-in-default-flow-is-builder-the-editor-s-layout.md`:
  "default" is `projects.default_flow`.
- `2026-10-23-flow-v4-wait-points-one-scheduler-bound-parameters.md`: the
  layers, the stale binding, automations with a flow and parameters.
- `2026-10-28-no-model-ids-in-the-tree-unbound-parameters-explicit-stage.md`:
  the unbound message, preflight's `parameters` step.
- `2026-10-27-parameters-declare-their-type-lists-and-labels-on-the-merge.md`:
  the Configure sheet.
- `2026-10-29-skills-and-skillsets.md`: automations start with no
  skillsets; only a live run refuses a skillset's deletion.
- `2026-11-18-permissions-cedar-roles-sharing-and-scoped-tokens.md`: a
  start's skillsets are its starter's; a rerun never reaches a version its
  starter did not have; personal configuration is never shared.
- `2026-11-19-outside-agents-act.md`: what `project:author` covers; the
  secrets rule on saving a flow.
- `2026-10-24-repositories-tab-replaces-the-reviews-tab-the-ui-stays-flow.md`,
  `2026-11-17-operates-on-nothing.md`,
  `2026-10-24-automations-merge-request-a-run-on-each-merge-request.md`:
  the default flow when unnamed; automations name a flow.
- `2026-11-15-live-tickets-one-source-per-workshop-no-sync.md`,
  `2026-12-01-a-flow-says-whether-its-runs-use-the-caches.md`: "every
  workshop binds".
- `2026-11-19-the-assistant.md`,
  `2026-11-25-one-assistant-two-modes-in-one-corner-over-the-page.md`:
  sessions per workshop, the flow's bound parameters.

## Not in this plan

- **New automation triggers**, such as "merge requests assigned to me".
  Today's merge request automation takes each one others open, once. Phase 1
  only makes its answer "use configuration `abc`" possible.
- **Types for merge requests** (by label, by author). The defaults table
  takes them when a kind lists some.
- **Sharing a flow between people.** The YAML tab copies one out and in.
  Copying a flow into another person's workshop goes with `copyFlow`.
- **Source branch rules per change type or workshop.**
- **A Start button on each ticket of the tickets list.**
- **Checking a flow against a workshop in the editor.** The editor never
  did; a configuration's problem is where a mismatch shows.
