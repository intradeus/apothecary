# Plan: run files live outside the checkouts

Status: proposed (2026-11-29), reviewed against the code (2026-11-30).
Phases 0, 1 and 2 built on `feat/run-directory` (2026-11-30); what each
check found is under it, and the note is
`docs/notes/2026-11-30-run-files-live-outside-the-checkouts.md`. C4 was not
run (below).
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

1. **Files are lost from commits, deleted, or replaced.** In a repository
   with its own `artifacts/`, a file the agent adds there never reaches
   `git add -A` (`internal/engine/structured.go:143`,
   `internal/engine/sync.go:109`). Tracked files there get mixed in with run
   outputs, and `clearOutputs` (`internal/engine/stage_command.go:177`) runs
   `rm` on them. A repository that tracks its own `AGENTS.md` while the
   project's guide is set elsewhere has that file **replaced** by the link
   (`ln -sf`), and `git add -A` commits the file turned into a symlink.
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
next to the checkout, mounted (devcontainer) or linked (custom definition)
at that path. It survives stop, wake and rebuild exactly like the checkout,
and is gone when the workspace is destroyed. The engine's own files
(`run.env`, `provider.env`, `git-credentials`, sockets) stay where they are,
outside the guard's root. Workspace names are `apo-<slug>-<suffix>`
(`internal/workspace/wsname`), so `rundir` never collides with the checkout
folder.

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
repository and nothing else: bootstrap creates no folder in them, writes no
exclude line and makes no link (D8).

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
  (`adapter.go:1094`), so physical in means physical out. `Logical`
  cleans the path first (`path.Clean`) and refuses one that still leaves
  the run directory, so `/apothecary/run/../run.env` never becomes a
  logical path.

Rules:

- A port's `to:` must start with `artifacts/`; anything else is a parse
  error that names the fix. `from:` inherits the rule, because a path no
  stage writes is already an error (`internal/flow/flow.go:61`). In a flow,
  `artifacts/…` **always** means the run directory, and a repository file is
  written `repo:`. Every built-in flow complies (checked 2026-11-30).
- This is a deliberate loss: a flow can no longer declare a repository file
  (an ADR, a CHANGELOG) as an output the engine checks for. A project flow
  that does fails to parse with the fix in the error; nothing rewrites it.
- **Agent-supplied references** (`ask_human`'s `artifacts`; MR-body links)
  take three forms:
  - `artifacts/…`, the human files' folder, or `/apothecary/run/…`: a run
    file, recorded logical;
  - any other relative path: a file of the primary checkout, as today
    (`engine.go:2019` accepts `docs/design.md`);
  - any other absolute path: refused.

  Agents don't write `repo:`, and requiring it would break them. The cost:
  a repository's own `artifacts/` file can't be passed back.

### D4. The port's path convention

| Path | Resolves to | Guarded against |
|---|---|---|
| relative | the primary checkout (unchanged) | the checkout (unchanged) |
| absolute, under `/apothecary/run/` | itself | **`/apothecary/run`** (new) |
| any other absolute path | itself; engine-owned, never derived from a flow | — (unchanged) |

Today every absolute path skips the guard (`adapter.go:982-994`). The
new middle row is the one that matters: a link `artifacts/plan.md ->
/apothecary/run.env` must still be refused. Engine scripts that `rm` or
`mkdir` a flow path (`clearOutputs`, `clearJournalFiles`) get the same guard.
The guard's root is resolved the way the checkout's is
(`cd /apothecary/run && pwd -P`): under the custom definition the path goes
through two links (`/apothecary` → `state/`, `run` → `rundir/`).

### D5. `APOTHECARY_RUN_DIR`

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

### D8. The agent guide is named in the prompt, never linked

The `AGENTS.md` link goes, with its exclude line, in Phase 1. The prompt
already names the guide (`guideSection`, `internal/engine/prompt.go:174`)
whenever the project sets one and the checkout holds it; that is the only
mechanism. No harness gets a user-level guide file. Check C7 covers the Ask
pane.

## Rollout

No migration code. A run in flight across the upgrade has no
`/apothecary/run`, and its earlier outputs are in its checkout: it fails on
missing outputs and is rerun. The release notes say to let runs finish (or
drain them) before upgrading. Project flows with a `to:` outside
`artifacts/` fail to parse (D3) and are fixed by their owner.

## Phase 0: checks and decisions (no production code)

Each check gets a pass criterion. Record each result here, under the check,
with the date and what was run. Phase 1 starts only when every check passes
and O1–O2 are settled. A failed check changes the decision it names first.

### Checks

- [x] **C1, editor.** code-server (the bundled version) opens a
      `.code-workspace` path given as its positional argument, and keeps
      doing so for a state directory that last opened `$HOME/repo`. If it
      doesn't, add `--ignore-last-opened` or pass `?workspace=`. On failure,
      D7 stays single-folder and the run directory is added as a second
      folder some other way.
      **2026-11-30**: the bundle's code-server (`apothecary/tools:dde74f3881cc7e14`,
      4.143.1) in a Debian container, one user-data dir, `GET /` read for its
      redirect. Opened on `/root/repo` and visited, its state records
      `{"query":{"folder":"/root/repo"}}`. Then started on a workspace file
      as its positional argument: `/` redirects to `?folder=/root/repo` —
      the last-opened folder wins. Started with `--ignore-last-opened` and
      the file: `/` redirects to `?workspace=<file>`, which serves 200.
      **Passes with `--ignore-last-opened`**, which D7 uses.
- [x] **C2, custom definition.** Prototype `apo-sandbox` linking
      `$run/state/run -> $run/rundir` (`deploy/images/sandbox/apo-sandbox:41`),
      then rebuild. The new pod links, *then* `customDef.Up` runs
      `find $run/state -mindepth 1 -delete` (`def_custom.go:89-91`), which
      removes the link but not the data. Pass: after a rebuild, `Up` itself
      (`ln -sfn`, after the `find`) or the re-run bootstrap
      (`internal/engine/rebuild.go:87`) restores the link, and `rundir`'s
      contents are intact. A pod `volumeMount` is ruled out: Kata forbids
      `subPath` (`internal/adapters/workspace/runtime.go:27`).
      **Passed 2026-11-30**: `Up` makes the link on every up, after the
      sweep (and `apo-sandbox` at pod start). `task sandbox:test:sysbox`'s
      custom run of `TestLiveSandboxLifecycle` (`liveRunDir`), as the `dev`
      user: `/apothecary/run` is there, the user's, named in
      `APOTHECARY_RUN_DIR`; a link out is refused; a run file written there
      reads back after `Rebuild`.
- [x] **C3, devcontainer mount.** The bind source must exist before
      `devcontainer up`, or docker refuses the mount. Create it beside the
      clone (`host_k8s.go:925-929`). Pass, in the live provisioner suite:
      an image-based devcontainer, a compose devcontainer (the override
      already carries the shim mount, `def_devcontainer.go:84-87`), and a
      Kata raw-block claim (`vmSeedDir`) each see `/apothecary/run`, owned
      by the remote user after `rootInit` (`adapter.go:825`).
      **Passed 2026-11-30 for an image-based devcontainer**, under the
      privileged runtime (`task sandbox:test:privileged`) and sysbox
      (`task sandbox:test:sysbox`): `liveRunDir` as above, the run file kept
      by `Rebuild`. The first privileged run found a bug — a write into a
      folder not yet made was refused as an escape — fixed in the guard.
      **Not run**: a compose devcontainer (no live test provisions one; the
      mount is the same `--mount` the shim's already rides into the compose
      override) and a Kata raw-block claim (no Kata rig here; `sandbox:test:kata`
      in CI).
- [ ] **C4, harnesses.** For each harness (Claude Code, Codex, opencode,
      omp), one live turn with a prompt that names an absolute output path.
      Pass: the file lands in `/apothecary/run/artifacts/`, and nothing lands
      in the checkout. Note any harness that drifts to a relative
      `artifacts/` write; that data decides O2.
      **Not run (2026-11-30)**: a live turn needs a real model and its
      credentials. O2 was settled without its data, on the side that holds
      whatever a harness does (a warning, and a missing output that says
      where it was looked for). To run before release: a `builder` run per
      harness, then `ls ~/repo/artifacts` (want: no such folder).
- [x] **C5, opencode read-only agents.** With opencode 1.17.8,
      `readOnlyPermission` (`internal/adapters/opencode/opencode.go:199`)
      takes absolute `edit` patterns, and an `external_directory` allow
      covers `/apothecary/run`. Pass: a read-only agent writes its output
      and is refused an edit in the checkout.
      **Passed 2026-11-30**, with a change of shape. opencode's source (read
      in the 1.19.6 binary, then run against 1.17.8) checks an edit against
      the file's path *relative to the worktree* (`../../apothecary/run/…`),
      not an absolute one, and checks `external_directory` against the
      file's folder + `/*`; a pattern's `*` matches across `/`. So an output's
      allow is `*../apothecary/run/<path>`, and the global config allows
      `external_directory` `/apothecary/run/*` for every agent (reads of the
      inbox included). Run: `TestOpencodeConformance` (the pinned 1.17.8 of
      the bundle, its ACP face against a fake Anthropic) in `golang:1.26.4`
      with the bundle mounted, as `task sandbox:test:harness` runs it. The
      read-only reviewer wrote `/apothecary/run/artifacts/review.md` and
      `…/shots/nested/a.md` and was refused `…/other.md`, `…/shots.md`, the
      checkout's own `artifacts/review.md`, `src/main.go` and an edit of
      `README.md`; the builder, the control, wrote all of them.
- [x] **C6, caller inventory.** Make a complete list of every place that
      names a flow path or one of the old folders, and append it to this
      plan as a table (file:line, kind, change). The greps must cover at
      least:
      - `Envp\.(ReadFile|ListFiles|WriteFile)` in all of `internal/`, not
        only the engine: `internal/project/kinds/fake.go:225`,
        `internal/workspace/envcheck`;
      - `Exec` scripts that name a flow path or an old folder:
        `stage_command.go:204` `clearOutputs`, `journal.go:779`
        `clearJournalFiles`, attachment delivery's `mkdir -p … && rm -f`
        and cleanup (`deliver.go:146`, `deliver.go:267`);
      - consumers of `ListFiles` results: snapshots in `capture.go`, MR
        links in `attach.go:122-175`;
      - the literals `artifacts/` and `.apothecary/` in Go, YAML, Svelte,
        TS and the i18n catalogues.

      Pass: every entry has a planned change or a reason to leave it alone.
      **Done 2026-11-30** (greps below, by reading each hit): the table at
      the end of this plan, *C6 inventory*.
- [x] **C7, the Ask pane's guide.** D8 relies on the prompt naming the
      guide. Pass: the Ask pane's session prompt names it as a stage prompt
      does; if it doesn't, Phase 1 adds `guideSection`'s text to it.
      **Failed 2026-11-30**, by reading the code: the Ask agent's prompt is
      the fixed `askPrompt` (`internal/flow/agentspec/ask.go`), and a
      question reaches the session as the asker's words alone
      (`internal/engine/ask/service.go`, `answer`). Nothing names the guide;
      harnesses found it only through the link. Phase 1 opens each new Ask
      session's first question with the guide's sentence.

### Decisions to settle

- [x] **O1, the human files' folder.** `attachments/` would sit beside the
      `actionspec` default `artifacts/attachments/` (files to attach to an
      MR or ticket comment, `internal/flow/actionspec/actionspec.go:205,306`).
      Recommended: `inbox/` for the human's files. The action default keeps
      its name. **Settled: `inbox/`.**
- [x] **O2, stray relative writes.** With no exclude lines, an agent or a
      user's command that still writes a relative `artifacts/x` creates an
      untracked folder in the checkout. The commit takes it, the output
      port reports the file missing, and hand edits list it. Recommended: the
      commit actions (`structured.go`, `sync.go`) post a run note naming
      any new top-level `artifacts/` that the source branch doesn't track,
      and the output contract's "missing" error says where the file was
      expected. Warn, don't fail: a repository may legitimately gain an
      `artifacts/` folder. **Settled as recommended**: the note is an
      `agent_notice` on the commit stage, for a new untracked top-level
      `artifacts/` or `inbox/`; the missing-output error reads
      `artifacts/plan.md (expected at /apothecary/run/artifacts/plan.md)`.

## Phase 1: the run directory

One branch, one PR. Outputs, the human's files, journal and briefs move
together: a half-moved state would have two conventions. The first commit is
C6's table, the last is the note.

### Mounts

- [ ] `folderFor(name)/rundir`, created with the clone (C3).
- [ ] Devcontainer: `--mount type=bind,source=<folder>/rundir,target=/apothecary/run`
      next to the shim and tools mounts (`def_devcontainer.go:84-87`).
      `rootInit` chowns it to the remote user.
- [ ] Custom definition: the link from C2, with `rundir/` beside `state/`,
      never inside it. `apo-sandbox` makes it at pod start, and
      `customDef.Up` makes it again after the rebuild's `find`; without that
      a rebuild leaves no `/apothecary/run` until the next pod.
- [ ] Bootstrap creates the four subfolders (idempotent).

### Path layer

- [ ] The leaf package: `RunDir`, the subfolder names, `Physical`, `Logical`.
      Add it to `internal/archtest`'s allowed imports for the engine, the
      adapters and `internal/flow`.
- [ ] Every C6 entry goes through `Physical` on the way in and `Logical` on
      the way out. `repo:` paths and checkout-relative paths stay as they
      are.
- [ ] `resolvePath` / `containmentGuard` (`adapter.go:964-994`): the
      D4 table. Error texts (`:1012`, `:1042`) name the root that was
      escaped, not "the repository checkout".
- [ ] `clearOutputs`, `clearJournalFiles` and attachment delivery's scripts:
      physical paths, under the guard. Missing `clearOutputs` would let
      attempt 2 pass on attempt 1's stale outputs, the bug it exists to
      prevent.
- [ ] `linkAttachments` (`attach.go:130`) matches each file under all its
      spellings: `artifacts/…`, `./artifacts/…` and `/apothecary/run/…`.
      Prompts now show the physical path, so agents will write it in the
      body.
- [ ] `flow.ValidArtifactPath` (`internal/flow/parse.go:3014`) and the `to:`
      check (`internal/flow/ports.go:293`): the D3 rule.
- [ ] `ask_human`: the D3 reference rule, in both the engine check
      (`engine.go:2019`) and the shim's tool description
      (`workspace/shim/askhuman.go:294,340`).
- [ ] The fake (`internal/adapters/fake/fake.go`): `ReadFile`, `ListFiles`,
      `WriteFile` and `Exec` refuse a relative path starting with
      `artifacts/`, `.apothecary/attachments/`, `.apothecary/journal/` or
      `.apothecary/manual/`. A repository may now own `.apothecary/` itself,
      so the fake must not refuse that folder as a whole. A test whose
      repository really has an `artifacts/` folder (read through `repo:`)
      declares it on the fake env (`RepoDirs`), which lifts the refusal for
      that folder only.

### Writers

- [ ] The human's files (`deliver.go:31`), journal (`journal.go:769` and the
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

- [ ] `agentConfigScript` (`bootstrap.go:288`): drop the `mkdir`, both
      exclude lines, and the `AGENTS.md` link with its exclude line (D8).
      The step then does nothing; remove it.
- [ ] The Ask pane's prompt names the guide, if C7 found it doesn't.
- [ ] `handedits.go`: drop the excluded-folders mention in its header.
- [ ] O2's run note.
- [ ] Existing workspaces: see Rollout.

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
  - command examples (lines 929, 948, 1869, 1874):
    `"${APOTHECARY_RUN_DIR:?}"/artifacts/` inside `run:`;
  - the Sources table row for `artifacts/plan.md`;
  - the `to:` rule and the loss it brings (D3);
  - the forms an agent may pass back (D3);
  - the §5 terminology box;
  - §9 `journal_read`;
  - hand edits;
  - the read-only agent note: read-only on every checkout, writable only in
    `/apothecary/run/artifacts`, not enforced.
- [ ] Code comments that describe the old layout: `workspace/shim/journal.go:13`,
      `handedits.go:9`, `stage_manual.go:125`, `deliver.go:29`.
- [ ] A note, `docs/notes/<commit date>-run-files-live-outside-the-checkouts.md`
      (first line `# Run files live outside the checkouts`): why, D1–D8, the
      rollout, what each Phase 0 check found, and the tests below.

### Tests

- [ ] A repository with tracked `artifacts/` and `.apothecary/` folders: the
      agent adds `artifacts/new.go` and edits a tracked file in each folder,
      and a stage writes the output `artifacts/plan.md`. Pass: the commit
      holds exactly the agent's changes and not `plan.md`; the port reads
      `plan.md`; and `clearOutputs` on a retry leaves the tracked files
      alone.
- [ ] A repository with a tracked `AGENTS.md` and the project's guide set
      elsewhere: after bootstrap the file is unchanged, `git status
      --porcelain` is empty, and `.git/info/exclude` is untouched, in every
      checkout.
- [ ] A retry doesn't pass on stale outputs: attempt 1 writes
      `artifacts/plan.md` and fails; attempt 2 writes nothing; the output
      contract fails attempt 2.
- [ ] Rebuild keeps outputs: write `artifacts/plan.md`, rebuild, read it back
      (devcontainer, compose and custom definitions, in the live provisioner
      suite). The custom one is the test for the link made again after the
      rebuild's `find`.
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
      `docs/x.md` stays a repository file; `/etc/passwd` and
      `/apothecary/run/../run.env` are refused.
- [ ] A command stage sees `APOTHECARY_RUN_DIR`.
- [ ] Prompt goldens show absolute paths.
- [ ] `envcheck` (`internal/workspace/envcheck/envcheck.go:301`): a new
      `rw_rundir` round-trips through `/apothecary/run/artifacts/`. The
      relative round trip stays, since repository files still use the
      checkout, on a path that leaves `git status` clean (under `.git/`),
      and a last step checks the checkout is untouched.

## Phase 2: every checkout on the volume (multi-write groundwork)

Additional repositories are cloned into `~/repos/<name>`
(`bootstrap.go:193-201`). A rebuild deletes them, and with them any unpushed
commits, under both definitions: a devcontainer's home is in the container,
and the custom definition empties `home/` on rebuild (`def_custom.go:83-92`).
Only the primary checkout is on the volume and kept. Several writable
repositories make this a data-loss bug.

- [x] Clone each one in the sandbox, on the volume, as the primary is
      (`host_k8s.go:925-929`), to `<folder>/repos/<name>`; mount it
      (devcontainer) or leave it in place (custom), and keep
      `$HOME/repos/<name>` as a link so the agent-facing contract is
      unchanged. The home is new after a rebuild, so the links are made on
      every up, as `rootInit` does `$HOME/repo` today.
      **Built 2026-11-30, differently**: bootstrap still clones the
      additional repositories — it holds their credentials already (the
      store it writes for push), so moving the clone into the provisioner
      would only add their URLs and credentials to `EnvSpec`. What moved is
      where they land: `<folder>/repos` is made beside the checkout, mounted
      at `/apothecary/repos` (devcontainer) or linked there through the
      state (custom, like `/apothecary/run`), and `rootInit` makes
      `$HOME/repos` one link onto it on every up (never over a real folder:
      a workspace from before keeps its own).
- [x] "Primary" then means only the default working directory and the first
      folder in the editor workspace. List anything else that still treats it
      specially and fix it here.
      **Listed 2026-11-30**: what still names the primary is the default
      working directory by design — a command's directory unless
      `each_repo`, the services' directory, what a relative path, `repo:`
      and an agent's handed-back path name, the editor's first folder.
      `run.git.diff_target`, `run.git.status`, commit, push and hand edits
      already cover every checkout. One stale comment (the commit message
      "lives in the primary checkout") is fixed.
- [x] Test: a multi-repo run commits in an additional repository, rebuilds,
      and the commit is still there, under both definitions.
      `liveRunDir` writes unpushed work under `~/repos/extra/.git` (a file:
      the live image has no git, and a commit is files there), rebuilds and
      finds it, through the `~/repos` link.

## Out of scope

- A per-repository port type (D6 names its convention).
- Enforcing read-only agents through filesystem permissions.
- Repository-level apothecary configuration in `.apothecary/` (this plan
  only frees the name).
- Desktop VS Code through the SSH door opens `$HOME/repo` and doesn't see
  the run directory; the user adds the folder by hand.
- Cross-run caches: a separate, gateway-owned volume per project.

## Done when

- Phase 0's results are recorded here, and O1–O2 are settled.
- A run on a repository with tracked `artifacts/`, `.apothecary/` and
  `AGENTS.md` commits exactly what the agent changed in them, and no retry
  deletes any of it.
- After bootstrap, `git status` is clean and `.git/info/exclude` is
  untouched.
- A retry never passes on an earlier attempt's outputs.
- A rebuild keeps every output and every checkout's commits.
- `task check` and `task flows:check` pass, and the live provisioner suite
  passes in CI.

## C6 inventory

Made 2026-11-30 on `main` at `92ab1c4e`. *Run ref* is a flow port value as
the engine carries it (`flow.FilePath`): a run file's logical path, or a
repository file's path (`repo:` kept only when the path would otherwise
read as a run file). `wsPath` is the engine's one turn from a ref to the
port's path (D3).

### Port calls with a flow path or an old folder

| file:line | kind | change |
|---|---|---|
| `engine/stage_command.go:153` `missingPaths` | ReadFile, ListFiles of ports | through `wsPath`; the message keeps the ref and says where the file was expected (O2) |
| `engine/stage_command.go:177` `clearOutputs` | Exec `rm`/`mkdir` | physical paths, under the run directory's guard (D4) |
| `engine/structured.go:50,91,100` `checkFiles`, `portFiles`, `dirFiles` | ReadFile, ListFiles | through `wsPath`; `dirFiles` returns refs (`Logical` on the way out) |
| `engine/structured.go:190` `actionCommit` | ReadFile of the message | through `wsPath` |
| `engine/capture.go:74,94,105` `publishOutputs`, `publishDir` | ReadFile, ListFiles | through `wsPath`; `Snapshot.Path` stays the ref |
| `engine/capture.go:182` `publishPingFiles` | ReadFile of a ping's refs | through `wsPath` |
| `engine/attach.go:76` `attach` | ReadFile of `ListFiles` results | through `wsPath`; linking matches every spelling (below) |
| `engine/stage_agent.go:627` `writtenOutputs` | ReadFile, ListFiles | through `wsPath` |
| `engine/stage_gate.go:80,90,117` `gateFiles`, `resolveGateInput` | ListFiles; refs recorded on the gate's ping | refs (logical), read through `wsPath` |
| `engine/prompt.go:179` `guideSection` | ReadFile of the guide | unchanged: a repository file |
| `engine/prompt.go:243,251,269` inputs, `filesListing` | ReadFile, ListFiles | through `wsPath`; the prompt shows the physical path |
| `engine/curation.go:170,186` `materialiseCurated` | WriteFile | through `wsPath`; `Curated` stays keyed by ref |
| `engine/review_round.go:42,56,166,176,320` | ReadFile, WriteFile (threads) | through `wsPath` |
| `engine/merge_review.go:36,75,116` | ReadFile | through `wsPath` |
| `engine/ticket.go:216,276` | ReadFile | through `wsPath` |
| `engine/publish.go:101` | ReadFile of the MR body | through `wsPath` |
| `engine/runloop.go:732` `readVerdict` | ReadFile | through `wsPath` |
| `engine/stage_manual.go:127,133` `briefPath` | WriteFile | `briefs/<stage>.md`, physical |
| `engine/deliver.go:31,145,156,266` | Exec `mkdir`/`rm`, WriteFile | `inbox/…` logical, physical at the port, under the guard |
| `engine/journal.go:769,778,1043` | Exec `rm -rf`, prose | `/apothecary/run/journal`, under the guard |
| `engine/provision.go:266`, `bootstrap.go:117,148,161,280` | WriteFile of engine files | unchanged: absolute, engine-owned |
| `engine/secrets.go:88`, `egresscheck.go:68`, `prompt.go:438,486`, `handedits.go:33`, `publish.go:179`, `sync.go`, `structured.go:206` | Exec of git or engine scripts | unchanged: no flow path |
| `engine/stage_command.go:88` | Exec of the user's script | unchanged; the script gets `APOTHECARY_RUN_DIR` (D5) |
| `project/kinds/fake.go:225` | WriteFile of the prompt's outputs | unchanged: it parses the paths the prompt names, now physical |
| `workspace/envcheck/envcheck.go:301,348` | WriteFile, ReadFile round trip | the relative trip moves under `.git/`; a new `rw_rundir` |
| `workspace/bootstrap/bootstrap.go:190,295` `agentConfigScript` | Exec `mkdir`, exclude lines, `ln` | removed; bootstrap makes the run directory's folders |
| `adapters/acpagent/roles.go`, the harness adapters | WriteFile of absolute config | unchanged |
| `assistant/service.go` | its own pods | unchanged: not a run workspace |

### Values recorded or shown

| file:line | kind | change |
|---|---|---|
| `engine/engine.go:2019` `ask_human` refs | recorded on the ping | D3's three forms, recorded logical |
| `engine/engine.go:364` a ping's primary file | API | unchanged: a ref |
| `engine/attach.go:122-175` `linkAttachments` | MR body | each file under `artifacts/…`, `./artifacts/…` and `/apothecary/run/artifacts/…` |
| `engine/deliver.go` `attachedFilesNote`, answer files, take-over paths | agent text | physical in the text; the paths recorded stay logical |
| `engine/prompt.go:105` OUTPUT CONTRACT, `# INPUT`, `# ATTACHED FILES` | prompt | physical paths; "relative to repo root" goes |
| `engine/prompt.go:85` `# REPOSITORIES` | prompt | relative paths are repository files |
| `engine/review_round.go:158` default threads path | write target | unchanged spelling, now a run ref |
| `engine/handedits.go:10`, `stage_manual.go:125`, `deliver.go:5,29`, `journal.go:791`, `provision.go:244` | comments | rewritten |
| `engine/ask/service.go` `answer` | Ask question | a new session's first question names the guide (C7) |
| `flow/parse.go:3014` `validArtifactPath`, `flow/ports.go:293` | `to:` rule | must start with `artifacts/` (D3) |
| `flow/flow.go:154` `FilePath` | ref | keeps `repo:` when the path would read as a run file |
| `flow/bindings.go:470` "read it as from:" | parse error | removed: `repo:x` and a written `x` are now different files |
| `flow/actionspec/actionspec.go:199-381` defaults | `artifacts/…` | unchanged spelling (D3) |
| `flow/parse.go:705` retired-verdict message | text | unchanged |
| `flow/builtin/flows/builder.yaml:173,396` | prose | "never write to /apothecary/run except your OUTPUT CONTRACT's files" |
| `flow/builtin/flows/builder.yaml:292`, `hands-on.yaml:161` | image-link examples | unchanged: logical, D3 accepts them |
| `cmd/apothecaryd/main.go:292-300` | dev flow | unchanged: complies |
| `httpapi/workspace.go:465,481` | API docs | `inbox/takeover/`, `inbox/ask/`, then `task api` |
| `ports/envport/envport.go:213` | port doc | the D4 table |
| `adapters/workspace/adapter.go:962-994` | resolve, guard | D4 |
| `adapters/codex/codex.go:60` `.apothecary/agents` | comment on the retired repo contract | unchanged |
| `workspace/shim/journal.go:13,63,69` | shim writer | `/apothecary/run/journal`, constant duplicated with a test |
| `workspace/shim/askhuman.go:316,362` | tool description | the D3 forms |
| `workspace/shim/browser.go:379` `save` | screenshot path | relative `artifacts/…` resolves under the run directory |
| `workspace/shim/jq.go:8` | comment | unchanged: an example |
| `cpui/src/lib/pings/PingCard.svelte:337` | brief path | `/apothecary/run/briefs/<stage>.md` |
| `cpui/src/lib/i18n/locales/en/routes.ts:547`, `misc.ts:1113` | text | the new folders |
| `cpui/src/lib/core/urls.ts:103` | comment on excluded `artifacts/` | rewritten |
| `cpui/src/lib/flow/PortRows.svelte:48,216`, `inspector/CommandStage.svelte:78,88`, `inspector/ActionStage.svelte:73` | placeholders, defaults | unchanged: logical |
| `cpui/src/lib/i18n/locales/en/misc.ts:1569` | the library's `artifacts/` folder | unchanged: another thing |
| `platform/filestore/filetest`, `flow/testdata`, CPUI fixtures | tests | follow the code |
