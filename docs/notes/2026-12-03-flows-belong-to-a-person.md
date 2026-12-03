# Flows belong to a person

## Why

`2026-08-29-flows-belong-to-a-project.md` moved flows into workshops: a flow
shared by every workshop could hold only what is true everywhere. Parameters
(`2026-10-23-flow-v4-wait-points-one-scheduler-bound-parameters.md`) and now
configurations changed that: a flow says `run_ref: $verify`, the
configuration says which command it is. So the document can be shared
again, and a flow that works no longer spreads by "Copy" into each
workshop, each copy then drifting. The owner decided (2026-12-02) that flows
are a person's library, like skills.

## What now

- **Storage** (`0023_flow_library.sql`). `flows` is keyed `(user_id, name)`,
  `flow_versions` `(user_id, hash)`. A workshop resolves a name in its
  owner's library, then in the built-ins (`flowSource` looks the owner up by
  the workshop; `flow.Source` keeps its signature). Pinned versions are read
  by the run's owner and the hash, as `run_created` recorded them, never
  through the workshop (`flow.PinnedSource` takes the owner where it took
  the workshop): one owner's rows of a hash are one document, its name being
  inside the hash, and a run of a deleted workshop still reads its own.
  Saved flows are dropped by the upgrade; versions stay, re-keyed by their
  workshop's owner, so runs made before keep their stage view and runs in
  flight their document. A workshop's deletion no longer takes flows with
  it. `schema` and `validate` are reserved names.
- **Saving under a built-in's name** shadows it in every workshop of that
  person (the design's choice). A save and a delete answer with the
  configurations of the person's workshops that now have a problem
  (`ConfigurationProblems`); they go through anyway.
- **Delete rules**, carried over: refused while a live run of one of the
  owner's workshops is on the flow; with a built-in underneath, the delete is
  the reset to it and the configurations keep running on it; otherwise
  refused while a configuration names it, naming them.
- **Permissions.** `flow:read`, `flow:write`: a personal kind like skills —
  a guest creates none, a demoted owner's are frozen. `project:author` is a
  workshop's configurations, defaults and automations.
- **The library's routes are always the caller's own.** `/api/flows…` reads
  and writes the signed-in account's library and the built-ins under it; no
  path names another person. A maintainer's `PUT /api/flows/x` saves the
  maintainer's own `x`.
- **Reading through a workshop is a handler filter on `project:read`**
  (Cedar knows a resource's owner, workshop and kind, nothing of which
  configuration names which flow). `GET /api/projects/{id}/flows` and
  `…/flows/{name}` serve the flows the workshop's configurations name and
  the built-ins its owner saved nothing over; with `project:author` (the
  owner, a maintainer), the owner's whole library. `…/flows/{name}/versions`
  declares `project:author`. `…/flow-versions/{hash}` serves a version a run
  of the workshop is pinned to, or a built-in's; `project:author` reads any
  of the owner's. A hash alone opens nothing: hashes travel in telemetry.
  The run page does not read through the workshop, which the plan had it
  do: a workshop is deleted once its runs are archived, and its runs stay.
  `GET /api/runs/{id}/flow-version` (`run:read`) serves the run's own
  version by its recorded owner and hash, and nothing else.
  The configuration sheet reads the workshop's harnesses, their models and
  the owner's skillsets' names through the workshop too
  (`…/harnesses`, `…/harnesses/{hid}/models`, `…/skillsets`): a maintainer's
  sheet used to filter the maintainer's own integrations and showed none.
  A maintainer who puts a skillset in a configuration can read its contents
  from a run's workspace.
- **Two read-through tools.** `list_workshop_flows` and `get_workshop_flow`
  sit beside the library's `list_flows` and `get_flow`: a tool is one route,
  and an operator's agent needs the flow a configuration runs, which its
  library does not hold. The versions route declares `project:author`, so it
  is no tool (`TestMCPCatalog`).
- **Starting the custom way.** The owner and `project:author` holders name
  any flow the workshop resolves; anyone else a flow a configuration of the
  workshop names, or a built-in its owner did not shadow (403 otherwise).
  A rerun is held to the same rule for the flow it runs on: the one it
  names, else the original's, so leaving `flow` out does not rerun an
  owner's run on a flow no configuration names
  (`TestOperatorRerunOfAnUnconfiguredFlowIsRefused`).
- **Secrets.** A flow that reads a workshop secret runs there only when
  someone holding `project:secrets` agreed to the pairing: saving a
  configuration of it needs `project:secrets`; a start or a rerun of it runs
  when a configuration names the flow or the starter holds `project:secrets`
  (`runinput.Input.MaySecrets`, checked where the engine resolves the flow);
  a retry re-pins to a document reading a secret the pinned one did not only
  under the same condition, else keeps its pin. On a library write, a
  document reading a secret saved by a scoped token needs that token to
  hold `project:secrets` with no workshop limit; a person's session or a
  full-access token always may. This replaces the per-workshop
  `flowSecretsAllowed`. Which secrets a document reads, for both gates and
  the configuration's view, is `flow.DocSecrets`: the references in its
  MCP servers' env and headers as YAML decodes them (every declared
  server, used or not), with any the bytes spell. A scan of the bytes
  alone missed a quoted escape (`"${\x73ecrets.key}"`) a run decodes into a
  reference (`TestDocSecretsAreTheDecodedDocuments`, and the escaped cases
  of `TestAuthoringStopsAtSecretsAndRuns` and
  `TestStartsNameWhatTheWorkshopRuns`).
- **A limited token never writes a flow.** Every workshop of the owner runs
  the library, so `flow:write` reaches past any workshop limit: the upgrade
  gives `flow:read` and `flow:write` only to tokens holding
  `project:author` with no workshop limit; the mint refuses the grant to a
  limited one (`authz.ValidateGrant(actions, limited)`) and a Cedar forbid
  (`token-flows`) holds past it. The Authoring purpose holds `flow:write`, so
  the token form leaves it out when workshops are ticked.
- **The assistant keeps writing flows**: it never wrote with its own token.
  It reads with its session token, which holds `flow:read`; it writes
  through acts the person confirms, `create_flow` and `update_flow` among
  them.

## What the plan left to verify

- **The catalogue routes stay `project:read`.** `/api/flows/schema`,
  `/api/flows/validate`, `/api/flow-templates`, `/api/actions`,
  `/api/harness-options` and `/api/signals` describe the flow language and
  the built-ins, nobody's data. On the instance `project:read` is in the
  browse group (anyone signed in), every token purpose holds it, and the
  run page and the configuration sheet read the registries too; moving them
  to `flow:read` would take them from a migrated limited token that kept
  `project:read` and gained no flow action.
- **The assistant writes the library by confirmed acts**: a session opened
  on a workshop page and one opened with no workshop each list and read the
  person's flows with the session token, propose `update_flow`, and the
  confirmed act saves (`TestAssistantWritesTheLibraryByConfirmedActs`).
- **Handing the seeded workshop to the claimed account.** The one
  documented hand-over (the SQL in `TestDevBootRunsAFlowAndRecoversIt`)
  reassigned projects and integrations only; the `dev` flow, now the owner
  `''`'s, would have stayed behind and its configuration found no flow. It
  now moves `flows` and `flow_versions` of the owner `''` too.
- **`usage.go`** counts every person's library flows (`ListFlows(ctx, "")`).
- **`FlowVersionLabels`** numbers versions per `(user_id, name)` and filters
  by the owners of the workshops the caller may see.

This reverses `2026-08-29-flows-belong-to-a-project.md` (identity by
workshop, copying in place of sharing, the workshop's deletion taking its
flows) and amends `2026-11-18-permissions-cedar-roles-sharing-and-scoped-tokens.md`
(personal configuration gains flows; a limited token cannot hold
`flow:write`) and `2026-11-19-outside-agents-act.md` (what `project:author`
covers; the secrets rule moves from saving a flow to saving a configuration
and starting one).

## Tests

`TestFlowLibraryMigration` (a run pinned to a version, a limited and an
unlimited token), `TestNobodyReadsAnotherPersonsLibrary`,
`TestDeleteFlowReferences`, `TestConfigurationAndAutomationEdges` (pgstore);
`flows_test.go` (confstore); `TestSecretsRule`,
`TestRetryKeepsThePinOnANewSecret` (engine); `TestFlowRoutes`,
`TestBuiltinDefaultsAPI`, `TestLibraryOutage`,
`TestSharedWorkshopReadsFlowsThrough`,
`TestRunReadsItsFlowVersionAfterItsWorkshopIsGone`,
`TestStartsNameWhatTheWorkshopRuns`,
`TestAuthoringStopsAtSecretsAndRuns`,
`TestAssistantWritesTheLibraryByConfirmedActs`, `TestMCPCatalog`,
`TestMCPPurposesCoverTheTools` (internal/httpapi); `TestPolicyMatrix`,
`TestTokenIsAnIntersection`, `TestValidateGrant` (internal/account/authz);
`TestFlowSessionReadsTheLibrary` (internal/assistant).
