# Plan: run files live outside the checkouts

Status: proposed (2026-11-29), reviewed against the code (2026-11-30).
Nothing built. Phase 0 gates everything after it.
Owner: the agent implementing it. Read `AGENTS.md` first; every rule there
applies (conventional commits, no model ids, `task fmt`, `task check`, a note
in `docs/notes/` with the change).

## Why

Apothecary writes its own files into the repository checkout and hides them
with `.git/info/exclude` lines (`internal/workspace/bootstrap/bootstrap.go:288-302`):

| Today | What it is | Written by |
|---|---|---|
| `<repo>/artifacts/` | stage outputs | agents, commands, actions |
| `<repo>/.apothecary/attachments/` | the human's files: ticket, ping answers, take-over, Ask | `internal/engine/deliver.go:31` |
| `<repo>/.apothecary/journal/` | `journal_read` output | `internal/engine/journal.go:769`, `workspace/shim/journal.go:68` |
| `<repo>/.apothecary/manual/<stage>.md` | manual-stage briefs | `internal/engine/stage_manual.go:127` |
| `<repo>/AGENTS.md` (symlink) | the agent guide, when it lives elsewhere | `bootstrap.go:298-300` |

An exclude line hides untracked files only, which breaks three things:

1. **Files are lost from commits, or deleted.** In a repository with its own
   `artifacts/`, a file the agent adds there never reaches `git add -A`
   (`internal/engine/structured.go:143`, `internal/engine/sync.go:109`).
   Tracked files there get mixed in with run outputs, and `clearOutputs`
   (`internal/engine/stage_command.go:177`) runs `rm` on them.
2. **A repository can't keep apothecary config in `.apothecary/`.**
3. **Multi-repo is lopsided.** Outputs live in the primary checkout, so a
   chain scoped to another checkout has to address them as
   `$HOME/repo/artifacts/…`.

## Decisions

### D1. One run directory at a fixed path: `/apothecary/run`

It isn't under `$HOME` for three reasons:

- A rebuild wipes the home (devcontainer `--remove-existing-container`; the
  custom definition at `internal/adapters/workspace/def_custom.go:83-92`).
- The home's path differs per image (`internal/workspace/wshome`).
- It holds harness credentials, and the containment guard needs a root
  with nothing secret under it.

`/apothecary/run` is a folder on the run's volume, `folderFor(name)/rundir`,
next to the checkout. It survives stop, wake and rebuild, exactly like the
checkout. The engine's own files (`run.env`, `provider.env`,
`git-credentials`, sockets) stay where they are, outside the guard's root.
Workspace names are `apo-<slug>-<suffix>` (`internal/workspace/wsname`), so
`rundir` never collides with the checkout folder.

### D2. Layout

```
/apothecary/run/
  artifacts/        stage outputs                     (was <repo>/artifacts/)
  <human files>/    the human's files, mode 0444      (was <repo>/.apothecary/attachments/)
    ticket/  <ping-ref>/  takeover/  ask/
  journal/          journal_read files                (was <repo>/.apothecary/journal/)
  briefs/           manual-stage briefs               (was <repo>/.apothecary/manual/)
```

Phase 0 decision O1 names the human files' folder. Checkouts hold the
repository and nothing else: bootstrap creates no folder in them and writes
no exclude line.

### D3. Logical paths are recorded; physical paths appear in one place

- **Logical** (`artifacts/plan.md`): what flows, events, snapshots
  (`Snapshot.Path`), the journal, the API and the UI store and show. Nothing
  recorded ever holds `/apothecary/run`.
- **Physical** (`/apothecary/run/artifacts/plan.md`): what the provisioner
  port, shell scripts, prompts and environment get.
- One leaf package owns the mapping, in both directions:
  `Physical(logical) string` and `Logical(path) (string, bool)`. Every path
  going into the port goes through `Physical`. Every path coming back from
  it goes through `Logical`: `ListFiles` returns `dir + "/" + name`
  (`devcontainer.go:1052`), so physical in means physical out.

Rules:

- A port's `to:` must start with `artifacts/`; anything else is a parse
  error that names the fix. `from:` inherits the rule, because a path no
  stage writes is already an error (`internal/flow/flow.go:61`). In a flow,
  `artifacts/…` **always** means the run directory, and a repository file is
  written `repo:`.
- **Agent-supplied references** (`ask_human`'s `artifacts`; MR-body links)
  take three forms:
  - `artifacts/…`, the human files' folder, or `/apothecary/run/…`: a run
    file, recorded logical;
  - any other relative path: a file of the primary checkout, as today
    (`engine.go:2019` accepts `docs/design.md`);
  - any other absolute path: refused.

  Agents don't write `repo:`, and requiring it would break them.

### D4. The port's path convention

| Path | Resolves to | Guarded against |
|---|---|---|
| relative | the primary checkout (unchanged) | the checkout (unchanged) |
| absolute, under `/apothecary/run/` | itself | **`/apothecary/run`** (new) |
| any other absolute path | itself; engine-owned, never derived from a flow | — (unchanged) |

Today every absolute path skips the guard (`devcontainer.go:985-997`). The
new middle row is the one that matters: a link `artifacts/plan.md ->
/apothecary/run.env` must still be refused. Engine scripts that `rm` or
`mkdir` a flow path (`clearOutputs`, `clearJournalFiles`) get the same guard.

### D5. Environment

Every process the engine starts gets `APOTHECARY_RUN_DIR=/apothecary/run`
through `workspaceEnv` (`internal/adapters/workspace/wsenv.go:143`), and the
sidecar gets it through `syncSidecarEnv`. It does **not** go in `run.env`:
only the shim reads that file (0600, it holds the run token). Docs and
examples write `"${APOTHECARY_RUN_DIR:?}"/artifacts/x`, so a missing variable
fails instead of writing `/artifacts/x`.

### D6. Per-repository outputs are a naming convention

An output that is genuinely per repository goes in `artifacts/<repo>/…`. No
engine support is needed now.

### D7. The editor opens a multi-root workspace

The engine writes `/apothecary/code-server/run.code-workspace`, listing every
checkout and `/apothecary/run`. code-server opens it instead of `$HOME/repo`
(`internal/adapters/workspace/bridge.go:218`). Check C1 gates this decision.

## Phase 0: checks and decisions (no production code)

Each check gets a pass criterion. Record each result here, under the check,
with the date and what was run. Phase 1 starts only when every check passes
and O1–O2 are settled. A failed check changes the decision it names first.

### Checks

- [ ] **C1, editor.** code-server (the bundled version) opens a
      `.code-workspace` path given as its positional argument, and keeps
      doing so for a state directory that last opened `$HOME/repo`. If it
      doesn't, add `--ignore-last-opened` or pass `?workspace=`. On failure,
      D7 stays single-folder and the run directory is added as a second
      folder some other way.
- [ ] **C2, custom definition.** Prototype `apo-sandbox` linking
      `$run/state/run -> $run/rundir`, then rebuild. The new pod links,
      *then* `customDef.Up` runs `find $run/state -mindepth 1 -delete`
      (`def_custom.go:89-91`), which removes the link but not the data.
      Pass: after a rebuild, the re-run bootstrap (`internal/engine/rebuild.go:87`)
      or `Up` itself restores the link, and `rundir`'s contents are intact.
      A pod `volumeMount` is ruled out: Kata forbids `subPath`
      (`internal/adapters/workspace/runtime.go:27`).
- [ ] **C3, devcontainer mount.** The bind source must exist before
      `devcontainer up`, or docker refuses the mount. Create it beside the
      clone (`host_k8s.go:925-929`). Pass, in the live provisioner suite:
      an image-based devcontainer, a compose devcontainer (the override
      already carries the shim mount, `def_devcontainer.go:84-87`), and a
      Kata raw-block claim (`vmSeedDir`) each see `/apothecary/run`, owned
      by the remote user after `rootInit` (`devcontainer.go:828`).
- [ ] **C4, harnesses.** For each harness (Claude Code, Codex, opencode,
      omp), one live turn with a prompt that names an absolute output path.
      Pass: the file lands in `/apothecary/run/artifacts/`, and nothing lands
      in the checkout. Note any harness that drifts to a relative
      `artifacts/` write; that data decides O2.
- [ ] **C5, opencode read-only agents.** With opencode 1.17.8,
      `readOnlyPermission` (`internal/adapters/opencode/opencode.go:199`)
      takes absolute `edit` patterns, and an `external_directory` allow
      covers `/apothecary/run`. Pass: a read-only agent writes its output
      and is refused an edit in the checkout.
- [ ] **C6, caller inventory.** Make a complete list of every place that
      names a flow path or one of the old folders, and append it to this
      plan as a table (file:line, kind, change). The greps must cover at
      least:
      - `Envp\.(ReadFile|ListFiles|WriteFile)` in all of `internal/`, not
        only the engine: `internal/project/kinds/fake.go:225`,
        `internal/workspace/envcheck`;
      - `Envp\.Exec` scripts that name a flow path:
        `stage_command.go:204` `clearOutputs`, `journal.go:778`
        `clearJournalFiles`;
      - consumers of `ListFiles` results: snapshots in `capture.go`, MR
        links in `attach.go:122-175`;
      - the literals `artifacts/` and `.apothecary/` in Go, YAML, Svelte,
        TS and the i18n catalogues.

      Pass: every entry has a planned change or a reason to leave it alone.

### Decisions to settle

- [ ] **O1, the human files' folder.** `attachments/` would sit beside the
      `actionspec` default `artifacts/attachments/` (files to attach to an
      MR or ticket comment, `internal/flow/actionspec/actionspec.go:205,306`).
      Recommended: `inbox/` for the human's files. The action default keeps
      its name.
- [ ] **O2, stray relative writes.** With no exclude lines, an agent or a
      user's command that still writes a relative `artifacts/x` creates an
      untracked folder in the checkout. The commit takes it, the output
      port reports the file missing, and hand edits list it. Recommended: the
      commit actions (`structured.go`, `sync.go`) post a run note naming
      any new top-level `artifacts/` that the source branch doesn't track,
      and the output contract's "missing" error says where the file was
      expected. Warn, don't fail: a repository may legitimately gain an
      `artifacts/` folder.

## Phase 1: the run directory

One branch, one PR. Outputs, attachments, journal and briefs move together:
a half-moved state would have two conventions. The first commit is C6's
table, the last is the note.

### Mounts

- [ ] `folderFor(name)/rundir`, created with the clone (C3).
- [ ] Devcontainer: `--mount type=bind,source=<folder>/rundir,target=/apothecary/run`
      next to the shim and tools mounts (`def_devcontainer.go:84-87`).
      `rootInit` chowns it to the remote user.
- [ ] Custom definition: the link from C2, restored after a rebuild.
- [ ] Bootstrap creates the four subfolders (idempotent).

### Path layer

- [ ] The leaf package: `RunDir`, the subfolder names, `Physical`, `Logical`.
      Add it to `internal/archtest`'s allowed imports for the engine, the
      adapters and `internal/flow`.
- [ ] Every C6 entry goes through `Physical` on the way in and `Logical` on
      the way out. `repo:` paths and checkout-relative paths stay as they
      are.
- [ ] `resolvePath` / `containmentGuard` (`devcontainer.go:967-997`): the
      D4 table. Error texts (`:1012`, `:1042`) name the root that was
      escaped, not "the repository checkout".
- [ ] `clearOutputs` and `clearJournalFiles`: physical paths, under the
      guard.
- [ ] `linkAttachments` (`attach.go`) matches both the logical and the
      physical form of each file.
- [ ] `flow.ValidArtifactPath` (`internal/flow/parse.go:3014`) and the `to:`
      check (`internal/flow/ports.go:293`): the D3 rule.
- [ ] `ask_human`: the D3 reference rule, in both the engine check
      (`engine.go:2019`) and the shim's tool description
      (`workspace/shim/askhuman.go:294,340`).
- [ ] The fake (`internal/adapters/fake/fake.go`): `ReadFile`, `ListFiles`,
      `WriteFile` and `Exec` refuse a relative path starting with
      `artifacts/`, `.apothecary/attachments/`, `.apothecary/journal/` or
      `.apothecary/manual/`. A repository may now own `.apothecary/` itself,
      so the fake must not refuse that folder as a whole.

### Writers

- [ ] Attachments (`deliver.go:31`), journal (`journal.go:769` and the
      shim's `workspace/shim/journal.go:68`), briefs (`stage_manual.go:127`),
      threads (`review_round.go:158`): physical paths. The shim can't import
      `internal/`, so it duplicates the constant, with a test that fails
      when the two copies differ.
- [ ] Browser screenshots (`workspace/shim/browser.go:379`): a relative name
      starting with `artifacts/` resolves against `/apothecary/run`; any
      other relative name still resolves against the agent's working
      directory.
- [ ] `APOTHECARY_RUN_DIR` in `workspaceEnv` (D5).
- [ ] `actionspec` defaults: same spelling, now resolved by the engine.

### Bootstrap and git

- [ ] `agentConfigScript` (`bootstrap.go:288`): drop the `mkdir` and both
      exclude lines. The `AGENTS.md` symlink stays until phase 2.
- [ ] `handedits.go`: drop the excluded-folders mention in its header.
- [ ] O2's run note.
- [ ] Existing workspaces: nothing to migrate (unreleased). A workspace
      provisioned before the change gets rebuilt or rerun.

### Prompts, flows, harnesses

- [ ] OUTPUT CONTRACT (`internal/engine/prompt.go:105`, "relative to repo
      root"): absolute paths. So are `# INPUT`, `# ATTACHED FILES` and the
      journal tool's result.
- [ ] `# REPOSITORIES` (`prompt.go:85`): "relative paths in this prompt are
      here" now covers repository files only.
- [ ] Built-in flow prose: `builder.yaml:173,396` ("Never write to
      .apothecary/ or artifacts/") becomes "never write to /apothecary/run
      except the files your OUTPUT CONTRACT names". The image-link examples
      (`builder.yaml:292`, `hands-on.yaml:161`) stay logical; D3 accepts
      them.
- [ ] opencode: C5's permission shape.

### UI and API text

- [ ] `cpui/src/lib/pings/PingCard.svelte:337`: the brief's path.
- [ ] i18n: `cpui/src/lib/i18n/locales/en/routes.ts:547` and `misc.ts:1113`.
- [ ] API docs: `internal/httpapi/workspace.go:465,481`, then `task api`.
- [ ] Port placeholders, Run Files, the zip: they already show logical
      paths. Unchanged.

### Editor

- [ ] D7, per C1.

### Docs

- [ ] `docs/flow-language.md`:
  - §2: the browser paragraph and *On a subject* (drop
    `$HOME/repo/artifacts/…`);
  - command examples: `"${APOTHECARY_RUN_DIR:?}"/artifacts/` inside `run:`;
  - the Sources table row for `artifacts/plan.md`;
  - the §5 terminology box;
  - §9 `journal_read`;
  - hand edits;
  - the read-only agent note: read-only on every checkout, writable only in
    `/apothecary/run/artifacts`, not enforced.
- [ ] A note, `docs/notes/<commit date>-run-files-live-outside-the-checkouts.md`
      (first line `# Run files live outside the checkouts`): why, D1–D7,
      what each Phase 0 check found, and the tests below.

### Tests

- [ ] A repository with tracked `artifacts/` and `.apothecary/` folders: the
      agent adds `artifacts/new.go` and edits a tracked file in each folder,
      and a stage writes the output `artifacts/plan.md`. Pass: the commit
      holds exactly the agent's changes and not `plan.md`; the port reads
      `plan.md`; and `clearOutputs` on a retry leaves the tracked files
      alone.
- [ ] Rebuild keeps outputs: write `artifacts/plan.md`, rebuild, read it back
      (devcontainer, compose and custom definitions, in the live provisioner
      suite).
- [ ] Containment: `artifacts/plan.md` as a link to `/apothecary/run.env` is
      refused on read, write, list and `clearOutputs`; the same through a
      linked `artifacts/` directory.
- [ ] The fake's refusals (Phase 1, *Path layer*): the whole engine suite
      stays green with them on.
- [ ] `ListFiles` results and snapshots are logical: a `files` port's
      snapshot paths start with `artifacts/`.
- [ ] MR links: a body naming `artifacts/shots/a.png`, and one naming
      `/apothecary/run/artifacts/shots/a.png`, both get the upload's link.
- [ ] Parser: `to: plan.md` is refused, with the fix spelled out.
      `task flows:check` binds every built-in flow clean.
- [ ] `ask_human`: `/apothecary/run/artifacts/x.md` records `artifacts/x.md`;
      `docs/x.md` stays a repository file; `/etc/passwd` is refused.
- [ ] A command stage sees `APOTHECARY_RUN_DIR`.
- [ ] Prompt goldens show absolute paths.
- [ ] `envcheck`'s `rw_relative` (`internal/workspace/envcheck/envcheck.go:301`)
      round-trips in the run directory, and a second step checks the
      checkout is untouched.

## Phase 2: no apothecary file in any checkout

Starts with its own check:

- [ ] **C7.** Each harness reads a user-level guide (Codex
      `~/.codex/AGENTS.md`, Claude Code `~/.claude/CLAUDE.md`, opencode
      `~/.config/opencode/AGENTS.md`, omp's equivalent), and a project-level
      one still wins over it.

Then:

- [ ] Drop the `AGENTS.md` symlink and its exclude line (`bootstrap.go:298-300`).
      Each harness's `Prepare` writes a one-line pointer to the repository's
      guide. `prompt.go:182` already names the guide.
- [ ] Test: after bootstrap, `git status --porcelain` is empty and
      `.git/info/exclude` is untouched, in every checkout.

## Phase 3: every checkout on the volume

Additional repositories are cloned into the container's `~/repos/<name>`
(`bootstrap.go:193-201`). A devcontainer rebuild deletes them, and with them
any unpushed commits.

- [ ] Clone each one in the sandbox, on the volume, as the primary is
      (`host_k8s.go:925-929`), to `<folder>/repos/<name>`. Mount it there,
      and keep `$HOME/repos/<name>` as a symlink.
- [ ] List and fix anything else that still treats the primary specially,
      beyond the default working directory and the editor's first folder.
- [ ] Test: a multi-repo run commits in an additional repository, rebuilds,
      and the commit is still there.

## Out of scope

- A per-repository port type (D6 names its convention).
- Enforcing read-only agents through filesystem permissions.
- Repository-level apothecary configuration in `.apothecary/` (this plan
  only frees the name).
- Cross-run caches: a separate, gateway-owned volume per project.

## Done when

- Phase 0's results are recorded here, and O1–O2 are settled.
- A run on a repository with tracked `artifacts/`, `.apothecary/` and
  `AGENTS.md` commits exactly what the agent changed in them, and no retry
  deletes any of it.
- After bootstrap, `git status` is clean and `.git/info/exclude` is
  untouched.
- A rebuild keeps every output and every checkout's commits.
- `task check` and `task flows:check` pass, and the live provisioner suite
  passes in CI.
