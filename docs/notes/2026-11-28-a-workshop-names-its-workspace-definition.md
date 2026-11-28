# A workshop names its workspace definition

Phase 4 of `docs/plans/custom-definition-plan.md`: `custom` works through
the API.

## Why

The owner's design puts the definition on the workshop, not in the
repository: a workshop picks `devcontainer` (the repository's own, the
default) or `custom` (a YAML document in the workshop's settings). The
plan's earlier draft read a file from the repository; that is gone.

## What now

- **The document** is read by `internal/workspace/customdef`, a leaf
  package that knows only the port. It is strict: `version: 1`, and two
  moments each taking one key, `on_sandbox_start.as_root` and
  `on_workspace_create.as_user`. An unknown key, the other moment's key
  (`as_root` at workspace creation), a script that is not text, two
  documents, a script over 64 KiB: each refused, the error naming the key
  and its line (yaml.v3's nodes, not `KnownFields`, whose messages name
  Go types). The key names say when and who, at the owner's asking, so
  nothing rests on a comment.
- **The setting**: `WorkspaceConfig.Definition` (`""` the devcontainer,
  `custom`) and `WorkspaceConfig.Custom`, the document kept as written,
  comments included, in the `projects.workspace` JSON column (no
  migration). Saving reads it under `custom` (`validateDefinition`), a
  400 naming the line. A document kept under `devcontainer` is not read,
  so switching back loses nothing.
- **The runtime check follows the definition.** `RuntimeChoice.Needs`,
  one value for every definition (a devcontainer's nested containers),
  is gone, and so is `workspace.Needs()`. `chooseRuntime` asks for the
  workshop's definition's needs (`envport.DefinitionNeeds`) with its own,
  so a `custom` workshop on `privileged` is refused when saved, naming
  sysbox and kata and saying that the root script runs in the sandbox
  itself.
- **The resolution** carries `WorkspaceDefinition`, `WorkspaceCustom` and
  `WorkspaceDefinitionErr` (a stored document that no longer reads); like
  a refused runtime, the error refuses only a new sandbox
  (`SandboxRuntime`). `ensureEnv`, `runEnvSpec` and envcheck pass them in
  the `EnvSpec`.
- **Preflight** asks a workshop for a devcontainer only on the
  devcontainer definition (`checkDefinition`); `PreflightProject`'s step
  is `definition`. A repository without one is told it can add one or set
  the workshop's workspace up itself.
- **The rebuild hint** for a custom workspace compares what it was built
  from (the document and the Docker switch) with what the workshop says
  now, through `ProjectDefinition` (wired like `ProjectEnv`). Unknown is
  not dirty.
- A user's command with no directory starts in the checkout (`env
  --chdir`), as a devcontainer's does in its workspace folder: found by
  the live suite, whose wake check writes a file in the working directory.

## Tests

- `customdef`: `TestParse`, `TestParseRefusals` (100% of the package).
- `confstore`: `TestValidateDefinition`; the conformance fixture sets both
  fields.
- `integrations`: `TestCheckRuntime`'s custom cases (sysbox passes,
  privileged refused with and without Docker).
- `envport`: `TestRuntimeChoiceChoose`, `TestDefinitions`.
- `engine`: `TestPreflightTakesACustomWorkspaceWithoutDevcontainer`, the
  preflight table's `definition` step, `TestTheWorkshopsDefinitionReachesTheSandbox`.
- `envcheck`: `TestRunChecksTheSandboxRuntime` checks the definition reaches
  the provision.
- `httpapi`: `TestWorkshopCustomDefinitionIsChecked`.
- The adapter: `TestCustomConfigDirty`, `TestDefinitionsNeedWhatThePortSays`.
