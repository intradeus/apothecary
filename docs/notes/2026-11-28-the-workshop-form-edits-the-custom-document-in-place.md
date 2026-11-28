# The workshop form edits the custom document in place

Phases 5 and 6 of `docs/plans/custom-definition-plan.md`: the workshop
form, and the documentation (`docs/custom-workspace.md`).

## Why

The document lives on the workshop, so the workshop form is where it is
written. The owner asked that the engine and the UI name the wrong key.

## What now

- **Workspace → Workspace definition** (`WorkspaceDefinitionField`): the
  repository's devcontainer, or *Set up here*. Picking *Set up here* with
  nothing written fills the commented example (`CUSTOM_EXAMPLE`); a
  document already written is kept, under either pick.
- **The editor is the flow editor's `YamlEditor`**, with the document's
  JSON Schema (`CUSTOM_SCHEMA`: completion, hover, structural lint) and,
  as the person types, the engine's own reading through a new route,
  `POST /api/workspace/custom/validate` (`validateCustomWorkspace`), whose
  errors carry their line ("line 3: …"), which the editor puts on that
  line. The parser stays the authority; the schema only helps.
- **The editor loads when picked** (a dynamic import, as the flow
  editor's YAML tab): a devcontainer workshop never pays for CodeMirror,
  and the forms around it render in tests without CodeMirror's JSON
  schema package, which jsdom cannot load.
- **The runtime pick says why a runtime will not do**:
  `runtimeProblem` answers `noCustom` for a workshop set up here on a
  runtime that does not contain its sandbox, before the save refuses it.
- The Docker switch's help says what it does for a workspace set up
  here: the sandbox's daemon beside it, its socket the dev user's.

## Tests

- `WorkspaceDefinitionField.test.ts`, `customWorkspace.test.ts` (the
  example uses the keys the schema knows), `sandbox.test.ts`
  (`noCustom`), `SandboxRuntimeField.test.ts`, `ProjectForm.test.ts`
  (a custom workshop's definition and document come back as written),
  the API layer's round trip and `checkCustomWorkspace`.
- `httpapi`: `TestValidateCustomWorkspace`.
