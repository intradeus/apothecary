# Plan: run files live outside the checkouts

Status: proposed (2026-11-29). Nothing built.
Owner: the agent implementing it. Read `AGENTS.md` first; every rule there
applies (conventional commits, no model ids, `task fmt`, `task check`, a note
in `docs/notes/` with the change).

Items marked **verify** were not confirmed against the code or a running
cluster when this plan was written. Settle each one in the phase that names
it, before building on it.

## Why

Apothecary writes its own files into the repository checkout:

| Today | What it is | Written by |
|---|---|---|
| `<repo>/artifacts/` | stage outputs (`artifacts/plan.md`, `artifacts/commit.json`…) | agents, commands, actions |
| `<repo>/.apothecary/attachments/` | the human's files: ticket, ping answers, take-over, Ask | `internal/engine/deliver.go:31` |
| `<repo>/.apothecary/journal/` | `journal_read` output | `internal/engine/journal.go:769`, `workspace/shim/journal.go:68` |
| `<repo>/.apothecary/manual/<stage>.md` | manual-stage briefs | `internal/engine/stage_manual.go:127` |
| `<repo>/AGENTS.md` (symlink) | the agent guide, when it lives elsewhere | `internal/workspace/bootstrap/bootstrap.go:298` |

Bootstrap hides them with `.git/info/exclude` lines (`bootstrap.go:289-300`).
That fails in three ways:

1. **Files silently lost from commits.** An exclude line hides only untracked
   files. In a repository with its own `artifacts/` (or `AGENTS.md`) folder, a
   new file the agent creates there never reaches `git add -A`
   (`internal/engine/structured.go:145`, `internal/engine/sync.go:109`), and
   edits to that folder's tracked files get mixed in with run outputs.
2. **Repository config is blocked.** A repository can never keep apothecary
   configuration of its own in `.apothecary/` (a startup script, for
   example): the hardcoded rule hides it.
3. **Multi-repo is lopsided.** Outputs and attachments live in the primary
   checkout, so a chain scoped to another checkout addresses them as
   `$HOME/repo/artifacts/…` (`docs/flow-language.md` §2, *On a subject*).
   Several writable repositories would make "the primary" an arbitrary choice.

## Decisions

### D1. One run directory, at a fixed path: `/apothecary/run`

Not `$HOME/.apothecary`, because `$HOME` fails on three counts:

- **A rebuild wipes it.** A devcontainer's home is in the container's own
  filesystem, which `--remove-existing-container` deletes. The custom
  definition deletes `home/` on rebuild (`internal/adapters/workspace/def_custom.go:83-92`).
  Today outputs survive a rebuild because they sit in the checkout, which is on
  the run's volume.
- **It changes per image** (`/root`, `/home/node`, `/home/vscode`; see
  `internal/workspace/wshome`). Flows, prompts, docs and scripts could not name
  it.
- **It holds harness credentials** (`~/.codex/auth.json`, Claude's and
  opencode's auth files). The containment guard needs a root with nothing
  secret under it.

`/apothecary/run` is a **bind mount of a folder on the run's volume**, a
sibling of the checkout. It therefore survives stop, wake and rebuild exactly as the
checkout does, and is gone when the workspace is destroyed, as today. It
sits under `/apothecary`, the namespace already reserved in every image, but
is mounted separately from the engine's own files there (`run.env`,
`provider.env`, `git-credentials`, sockets). Those stay where they are and
outside the guard's root.

### D2. Layout

```
/apothecary/run/
  artifacts/        stage outputs                     (was <repo>/artifacts/)
  attachments/      the human's files, mode 0444      (was <repo>/.apothecary/attachments/)
    ticket/  <ping-ref>/  takeover/  ask/
  journal/          journal_read files                (was <repo>/.apothecary/journal/)
  briefs/           manual-stage briefs               (was <repo>/.apothecary/manual/)
```

Checkouts hold the repository and nothing else: no folder created, no
exclude line written.

### D3. Logical paths everywhere, the physical path in one place

The flow grammar already separates the two kinds of file source: a path some
stage writes (`artifacts/plan.md`) and a file of the repository
(`repo:docs/spec.md`). It keeps its spelling; what changes is where
`artifacts/…` resolves.

- **Logical** (`artifacts/plan.md`, `attachments/ticket/spec.pdf`): what
  flows, events, snapshots (`Snapshot.Path`), the journal, the API and the UI
  store and show. Nothing recorded ever holds `/apothecary/run`.
- **Physical** (`/apothecary/run/artifacts/plan.md`): what the provisioner
  port, prompts and environment variables get. One function maps logical to
  physical. Moving the directory later changes one constant and one mount.

Rules:

- A port's `to:` must start with `artifacts/` (a parse error otherwise,
  naming the fix). Every built-in flow, example and spec snippet already
  complies.
- `artifacts/…` **always** means the run directory, even in a repository
  that has its own `artifacts/` folder. A file of the repository is named
  with `repo:`, in flows and in agent-supplied references (`ask_human`'s
  `artifacts` list) alike.
- An agent may pass either form back (`artifacts/x` or
  `/apothecary/run/artifacts/x`); the engine normalises it to the logical form
  before recording it.

### D4. The port's path convention

`envport` path arguments become:

| Path | Resolves to | Guarded against |
|---|---|---|
| relative | the primary checkout (unchanged) | the checkout (unchanged) |
| absolute, under `/apothecary/run/` | itself | **`/apothecary/run`** (new) |
| any other absolute path | itself; engine-owned, never derived from a flow | — (unchanged) |

Today every absolute path skips the guard
(`internal/adapters/workspace/devcontainer.go:976`). The new middle row is
the one that matters: `artifacts/plan.md -> /apothecary/run.env` must still be
refused.

### D5. Environment

`run.env` exports `APOTHECARY_RUN_DIR=/apothecary/run`. Scripts use
`"$APOTHECARY_RUN_DIR"/artifacts/x` and never hardcode the path. A command
stage still runs in its checkout, so `make coverage > artifacts/coverage.txt`
becomes `make coverage > "$APOTHECARY_RUN_DIR"/artifacts/coverage.txt`.

### D6. Per-repository outputs are a naming convention, not a layout

Outputs belong to the run. When one is genuinely per repository (an
`each_repo` command's report, one merge-request body per repository once
several are writable), it goes in `artifacts/<repo>/…`. No engine support is
needed for that now. A future per-repository port type builds on the same
convention.

### D7. The editor sees the run directory without it being in the repo

code-server opens a multi-root workspace file, written by the engine to
`/apothecary/code-server/run.code-workspace`, that lists every checkout and
`/apothecary/run`. It replaces the single `$HOME/repo` folder it opens today
(`internal/adapters/workspace/bridge.go:218`). That file is also the
multi-repo editor setup. **verify**: code-server accepts a `.code-workspace`
path as its open argument.

## Phase 1: the run directory

One branch, one PR. Outputs, attachments, journal and briefs move together:
a half-moved state has two conventions.

### Mounts

- [ ] A run-directory folder on the volume beside the checkout:
      `folderFor(name)/rundir` (`internal/adapters/workspace/devcontainer.go:312`).
- [ ] Devcontainer: add
      `--mount type=bind,source=<folder>/rundir,target=/apothecary/run` next to
      the shim and tools mounts (`internal/adapters/workspace/def_devcontainer.go:87`).
      `rootInit` chowns it to the remote user, as it does the workspace folder
      (`devcontainer.go:830-845`). **verify**: compose-based devcontainers get
      the mount through the same override as the shim mount.
- [ ] Custom definition: `/apothecary` there is the run's `state/` on the
      claim, which a rebuild empties (`def_custom.go:89`). Point
      `/apothecary/run` at `<folder>/rundir` (apo-sandbox link or pod
      `volumeMount`), and make sure the rebuild's `find … -delete` neither
      empties it nor follows into it. **verify** which of the two apo-sandbox
      supports.
- [ ] Bootstrap creates the four subfolders (idempotent).

### Path resolution

- [ ] A leaf package owns the layout: `RunDir`, the four subfolder names, and
      `Physical(logical string) string` / `Logical(path string) (string, bool)`.
      Keep it a leaf so `internal/archtest` allows the engine, the adapters
      and `internal/flow` to import it.
- [ ] Every engine call that passes a flow path to `Envp.ReadFile` /
      `ListFiles` / `WriteFile` goes through `Physical`. The callers are
      `capture.go`, `structured.go`, `prompt.go`, `stage_agent.go`,
      `stage_command.go`, `runloop.go`, `merge_review.go`, `review_round.go`,
      `publish.go`, `ticket.go`, `attach.go`, `curation.go`
      (`grep -n 'Envp\.\(ReadFile\|ListFiles\|WriteFile\)' internal/engine`).
      `repo:` paths stay relative.
- [ ] `devcontainer.go` `resolvePath` / `containmentGuard`: the D4 table.
- [ ] `internal/adapters/fake` refuses a relative path starting with
      `artifacts/` or `.apothecary/`, so any caller the sweep missed fails a
      test instead of reading the checkout.
- [ ] `flow.ValidArtifactPath` and `ports.go:293`: the `to:` rule from D3.
- [ ] `ask_human` references (`workspace/shim/askhuman.go:289,335`, the
      engine's check at `engine.go:2025`): both forms accepted, recorded
      logical.

### Writers

- [ ] `deliver.go:31` attachments, `journal.go:769` and the shim's twin
      `workspace/shim/journal.go:68`, `stage_manual.go:127` briefs,
      `review_round.go:158`: physical paths under the run directory. The shim
      cannot import `internal/`: duplicate the constant and add a test that
      fails when the two copies differ.
- [ ] Browser screenshots (`workspace/shim/browser.go:382`): a relative
      filename resolves against `/apothecary/run`, so
      `artifacts/shots/home.png` keeps landing where a `files` port reads it.
- [ ] `actionspec` default paths (`internal/flow/actionspec/actionspec.go`):
      unchanged spelling, now resolved by the engine.

### Bootstrap and git

- [ ] `agentConfigScript` (`bootstrap.go:289-300`): drop the
      `mkdir artifacts .apothecary/attachments` and both exclude lines. The
      `AGENTS.md` symlink stays until phase 2.
- [ ] Existing workspaces: none to migrate (unreleased); a workspace
      provisioned before the change is rebuilt or rerun.
- [ ] `handedits.go` and the hand-edits paragraph in the spec: nothing to
      exclude any more; drop the mention.

### Prompts and harnesses

- [ ] OUTPUT CONTRACT (`internal/engine/prompt.go:105`): absolute paths, not
      "relative to repo root". `# INPUT`, `# ATTACHED FILES` and the journal
      tool's result give absolute paths too.
- [ ] `# REPOSITORIES` (`prompt.go:85`): "relative paths in this prompt are
      here" now covers only `repo:` files; say so.
- [ ] opencode (`internal/adapters/opencode/opencode.go:95,199`): allow
      `external_directory` for `/apothecary/run`; `readOnlyPermission`
      patterns become absolute. **verify** against opencode 1.17.8's
      permission schema.
- [ ] Claude Code (`bypassPermissions`) and Codex (`danger-full-access`):
      no change; confirm with one live turn each.
- [ ] A read-only agent (planner, reviewer) can now be read-only on every
      checkout and writable only in `/apothecary/run/artifacts`. Note it in
      the docs; enforcing it is out of scope here.

### UI

- [ ] `cpui/src/lib/pings/PingCard.svelte:336`: the brief's path.
- [ ] Port placeholders (`PortRows.svelte`, `ActionStage.svelte`,
      `CommandStage.svelte`) keep `artifacts/…`. Unchanged.
- [ ] Run Files and the zip (`internal/httpapi/files.go`) show logical paths
      already. Unchanged.

### Editor

- [ ] D7: write the `.code-workspace` file at editor start, and open it.

### Docs

- [ ] `docs/flow-language.md`: the browser paragraph (§2), *On a subject*
      (drop `$HOME/repo/artifacts/…`), the command examples (`artifacts/` →
      `"$APOTHECARY_RUN_DIR"/artifacts/` inside `run:`), the Sources table row
      for `artifacts/plan.md`, the terminology box (§5), `journal_read` (§9),
      hand edits.
- [ ] A note, `docs/notes/2026-11-29-run-files-live-outside-the-checkouts.md`
      (first line `# Run files live outside the checkouts`): why (the three
      failures), what now (D1–D6), the tests below.

### Tests

- [ ] A repository with a tracked `artifacts/` folder: the agent adds
      `artifacts/new.go` to the repository, a stage writes the output
      `artifacts/plan.md`; the commit holds `artifacts/new.go` and not
      `plan.md`, and the output port reads `plan.md`.
- [ ] Rebuild keeps outputs: write `artifacts/plan.md`, rebuild, read it
      back (devcontainer and custom definitions; extend the live provisioner
      test).
- [ ] Containment: `artifacts/plan.md` as a symlink to `/apothecary/run.env`
      is refused on read and write; the same through a symlinked
      `artifacts/` directory.
- [ ] The fake refuses relative `artifacts/…` paths (D4); the whole engine
      suite stays green with it on.
- [ ] Parser: `to: plan.md` is refused with the fix spelled out; every built-in
      flow still binds clean (`task flows:check`).
- [ ] Prompt goldens show absolute paths.
- [ ] `ask_human` with `/apothecary/run/artifacts/x.md` records
      `artifacts/x.md`.
- [ ] `envcheck`'s `rw_relative` round trip (`internal/workspace/envcheck/envcheck.go:301`)
      writes into the run directory, and a second step checks it is not in
      the checkout.

## Phase 2: no apothecary file in any checkout

- [ ] Drop the `AGENTS.md` symlink and its exclude line
      (`bootstrap.go:298-300`). Point each harness at the guide from its
      user-level config instead: Codex `~/.codex/AGENTS.md`, Claude Code
      `~/.claude/CLAUDE.md`, opencode `~/.config/opencode/AGENTS.md`, omp's
      equivalent, each written by the harness's `Prepare` as a one-line
      pointer to the repository's guide path. `prompt.go:182` already names
      the guide in the prompt. **verify** each harness reads its user-level
      file and that a project-level one still wins.
- [ ] A test that bootstrap leaves `git status --porcelain` empty and
      `.git/info/exclude` untouched in every checkout.

## Phase 3: every checkout on the volume (multi-write groundwork)

Additional repositories are cloned into the container's `~/repos/<name>`
(`bootstrap.go:193-201`). Under the devcontainer definition a rebuild deletes
them, and with them any unpushed commits. Only the primary checkout is on
the volume. Several writable repositories make this a data-loss bug.

- [ ] Clone every additional repository in the sandbox, on the volume, as
      the primary is (`host_k8s.go:929`), to `<folder>/repos/<name>`; mount it,
      and keep `$HOME/repos/<name>` as a symlink so the agent-facing contract
      is unchanged.
- [ ] "Primary" then means only the default working directory and the first
      folder in the editor workspace. List anything else that still treats it
      specially and fix it here.
- [ ] Test: a multi-repo run commits in an additional repository, rebuilds,
      and the commit is still there.

## Out of scope

- A per-repository port type (D6 names the convention it will use).
- Enforcing read-only agents through filesystem permissions.
- Repository-level apothecary configuration in `.apothecary/` (this plan only
  frees the name).
- Cross-run caches (agreed, not built): a separate, gateway-owned volume per
  project, not the run directory.

## Done when

- A run on a repository with tracked `artifacts/`, `.apothecary/` and
  `AGENTS.md` folders commits exactly what the agent changed in them.
- After bootstrap, `git status` is clean and `.git/info/exclude` is untouched.
- A rebuild keeps every output and every checkout's commits.
- `task check` and `task flows:check` pass, and the live provisioner suite
  passes in CI.
