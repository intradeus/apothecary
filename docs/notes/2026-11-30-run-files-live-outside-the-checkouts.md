# Run files live outside the checkouts

Implements Phases 0, 1 and 2 of `docs/plans/run-directory-plan.md`.

## Why

Apothecary wrote its own files into the primary checkout (`artifacts/`,
`.apothecary/attachments/`, `.apothecary/journal/`, `.apothecary/manual/`, an
`AGENTS.md` link) and hid them with `.git/info/exclude` lines. An exclude line
hides untracked files only. In a repository with its own `artifacts/`, a file
the agent added there never reached `git add -A`. Tracked files there got
mixed in with run outputs, and `clearOutputs` deleted them. A tracked
`AGENTS.md` was replaced by the link, and the next commit took the symlink. A
repository could not keep apothecary config in `.apothecary/`. A chain scoped
to another checkout had to address outputs as `$HOME/repo/artifacts/…`.

## What now

- **One run directory, `/apothecary/run`** (`internal/workspace/rundir`, a
  leaf). It is a folder on the run's volume beside the checkout,
  `<run folder>/rundir`. The sandbox pod creates it right after the clone
  (`host_k8s.go`), before `devcontainer up` binds it. A devcontainer gets it
  as a bind mount; `rootInit` chowns it to the remote user. A custom
  workspace reaches it through the state's link (`/apothecary` → `state/`,
  `run` → `rundir/`). `apo-sandbox` makes that link at pod start, and
  `customDef.Up` makes it on every up, after a rebuild's sweep of `state/`.
  Bootstrap creates `artifacts/`, `inbox/`, `journal/` and `briefs/` in it.
  Checkouts get no folder, no exclude line and no link: the agent-config step
  is gone, and bootstrap no longer knows the guide (`AgentsMDPath` is out of
  `BootstrapSpec`).
- **Logical paths are recorded, physical paths go to the workspace.** The
  engine carries every file as a *ref*, which is `flow.FilePath`'s answer: a
  run file by its logical path (`artifacts/plan.md`, `inbox/ticket/a.png`), or
  a repository file by its own. `FilePath` keeps `repo:` when the stripped
  path would read as a run file (`repo:artifacts/x.json`), so the repository's
  own `artifacts/` stays reachable. `engine/runfiles.go` holds the one turn
  from a ref to the port's path, `wsPath`: `rundir.Physical` for a run file,
  relative for a repository file. Every read, write and list goes through
  `x.readFile`, `x.writeFile` and `x.dirFiles`. Listings come back as refs
  (`rundir.Logical`, which cleans first and refuses `/apothecary/run/../x`).
  Snapshots, events, pings and the API keep refs.
- **Prompts show the physical path**: the OUTPUT CONTRACT (whose head now
  says where the files go), `# INPUT`, `# ATTACHED FILES`, file listings, a
  verdict's file headings and attachments, the human's-files note, the
  journal's ledger, the manual brief's path. *Deviation*: prose an agent reads
  is rendered once. Where that prose is also recorded (a verdict carried on an
  edge, a stage failure's text), it holds the physical path. Path *fields*
  never do.
- **D4, the guard.** `containmentGuard` now holds a path under
  `/apothecary/run` inside the run directory, resolving the root through its
  links. It resolves the path's deepest existing ancestor, so a write into a
  folder not made yet is allowed (a missing folder is no link). A relative
  path is still held inside the checkout, and other absolute paths pass. The error names the root that was escaped.
  `envport.ErrOutsideCheckout` keeps its name; its text is now
  `symlink escape`. Engine scripts that remove run files (`clearOutputs`, the
  journal's clearing, attachment delivery and its undo) use `runDirGuard`. It
  acts on each path whose *folder* resolves inside the run directory, skips
  the rest and says so, and never follows the leaf. The journal's folder is
  emptied and kept rather than removed.
- **D3, the rules.** A `to:` must start with `artifacts/`; the parse error
  spells the fix. The bindings check "repo: on a file the flow writes" is
  gone: `repo:x` and a written `x` are now different files. `ask_human`'s
  files follow D3's three forms (`agentRef`). A path under the run directory
  outside `artifacts/` and `inbox/` (the journal's, a brief) is refused: it is
  the engine's, not the agent's to hand back. An MR body's links match each
  file under `/apothecary/run/…`, `artifacts/…` and `./artifacts/…`.
- **D5**: `APOTHECARY_RUN_DIR=/apothecary/run` comes last in `workspaceEnv`,
  so no project variable moves it. It reaches every exec and, through
  `syncSidecarEnv`, the sidecar. It is not in `run.env`.
- **D7**: the editor opens `/apothecary/code-server/run.code-workspace`
  (`$HOME/repo`, each `$HOME/repos/*`, `/apothecary/run`). The file is
  rewritten on each start, through `apothecary-shim jq`, and opened with
  `--ignore-last-opened` (C1).
- **D8**: the prompt names the guide (`guideSection`). C7 found that the Ask
  pane did not, so a new Ask session's first question now opens with the same
  sentence (`ask.guideNote`), on the fresh-session fallback too.
- **opencode**, by C5: the global config allows `external_directory`
  `/apothecary/run/*` for every agent, and a read-only agent's output allow is
  `*../apothecary/run/<path>`.
- **The shim**: `journal_read` writes under `/apothecary/run/journal`. A
  named screenshot under `artifacts/` lands in the run directory. Both use a
  copy of the constant, held equal to `rundir` by a test. The `ask_human`
  description gives D3's forms.
- **O1**: `inbox/`. **O2**: a commit (and a sync's continue) posts an
  `agent_notice` naming a new untracked top-level `artifacts/` or `inbox/`. A
  missing output reads `artifacts/plan.md (expected at /apothecary/run/artifacts/plan.md)`.
- **envcheck**: the relative round trip moved under `.git/`. `rw_rundir`
  round-trips through the run directory, and `checkout_clean` checks
  `git status --porcelain` last.
- **The fake** refuses a relative path in `artifacts/`, `inbox/` or the old
  `.apothecary/` folders (on read, write and list), and a script that names an
  old folder. A test whose repository has such a folder declares it
  (`RepoDirs`). The fake also deletes on the engine's guarded remove.

## Phase 2: every checkout on the volume

Additional repositories were cloned into `$HOME/repos/<name>`, in the home,
which a rebuild replaces under both definitions: their unpushed commits went
with it. Now `<run folder>/repos` is made beside the checkout and the run
directory, mounted at `/apothecary/repos` (devcontainer) or linked there
through the state (custom; `customDef.Up` and `apo-sandbox` make the link,
like `run`). `rootInit` makes `$HOME/repos` a link onto it on every up, but
never over a real `$HOME/repos`: a workspace from before keeps its own.
*Deviation*: the plan cloned them in the sandbox as the primary is.
Bootstrap still clones them, since it already holds their credentials (the
store it writes for push). Moving the clone would only add their URLs and
credentials to `EnvSpec`. What moved is where they land.

"Primary" now means the default working directory: where a command runs
unless `each_repo`, the services' directory, what a relative path, `repo:`
and an agent's handed-back path name, and the editor's first folder.
`run.git.diff_target`, `run.git.status`, commit, push and hand edits already
cover every checkout.

## After review

- **A real `$HOME/repos` is moved, not left.** Left alone, bootstrap kept
  cloning into the ephemeral home (an upgraded workspace, an image that
  ships the folder), and the next rebuild lost its commits. `rootInit`
  (`homeReposScript`) moves each entry onto `/apothecary/repos`, hidden ones
  included, then makes the link. A name both hold stops the start (exit 4)
  rather than pick one.
- **What the volume kept is the remote user's.** A rebuild may change the
  user or its uid, and the run directory's files and the additional
  checkouts would stay the old uid's, so cleanup, writes and git fail. For a
  non-root user, `rootInit` runs `chown -R -h` on `/apothecary/run/.` and
  `/apothecary/repos/.`, as on the checkout. `-h` everywhere, the
  checkout's chown included, because this runs as root and must not follow
  a link the agent planted.
- **A custom workspace's link replaces a real directory.** `ln -sfn` over a
  real directory makes the link inside it, so files kept landing in the
  state a rebuild sweeps. `keptLink` merges such a directory's files into
  the kept folder (`cp -a`), removes it, then links.
- **No folder is made before the guard.** Attachment delivery and a files
  output's clearing ran `mkdir -p` before `runDirGuard`, so a planted
  `inbox/` link could have folders made where it pointed, the checkout
  included. The guard now judges each path's folder by its deepest existing
  part, resolved, and the `mkdir` runs inside it, only for a path it lets
  through.

Tests: `TestHomeReposMoveOntoTheVolume` and `TestKeptLinkMergesARealDirectory`
(`internal/adapters/workspace`), `TestRunDirGuardMakesNoFolderOutside`
(`internal/engine`), each running the fragment under a real shell.

## Rollout

No migration code. A run in flight across the upgrade has no
`/apothecary/run`, and its earlier outputs are in its checkout, so it fails on
missing outputs and is rerun. Let runs finish, or drain them, before
upgrading. A project flow with a `to:` outside `artifacts/` fails to parse,
with the fix in the error. A project command that writes a relative
`artifacts/x` must write `"${APOTHECARY_RUN_DIR:?}"/artifacts/x`: the output
contract says where it looked, and the commit notes the stray folder.

## Phase 0

- C1, editor: passes with `--ignore-last-opened` (a recorded last-opened
  folder beats the command line without it). Run against the bundle's
  code-server 4.143.1 in a container.
- C2, custom definition: passes, through the sysbox suite's custom run
  (as `dev`, the link made again after `Rebuild`'s sweep).
- C3, devcontainer mount: passes for an image-based devcontainer under the
  privileged runtime and sysbox. Its first run found a write into a folder
  not yet made refused as an escape; the guard now resolves the deepest
  existing ancestor. A compose devcontainer (same `--mount` as the shim's)
  and a Kata raw-block claim were not run here.
- C4, harnesses: not run. It needs real models and credentials. O2 was
  settled without its data.
- C5, opencode: passes, with the pattern shape above. Run with the pinned
  1.17.8 through `TestOpencodeConformance`.
- C6: the inventory table at the end of the plan.
- C7: failed (the Ask pane never named the guide), and fixed as above.

## Tests

- `internal/workspace/rundir`: both spellings, `Logical`'s refusals,
  `IsRunRef`.
- `internal/adapters/workspace`: `TestContainmentGuardHoldsEachRoot` runs the
  generated guard under bash against a temp tree. The run directory sits
  behind a link; a link out, a linked folder out and `/apothecary/run/../x`
  are refused; a link within is allowed; a relative path is held to the
  checkout. Also: the error names its root; the devcontainer mount; the
  custom definition's link on every up, made after the sweep, with `rundir`
  never swept; `APOTHECARY_RUN_DIR` comes last and wins; the editor script.
- `internal/engine`: `TestARepositoryKeepsItsOwnRunFolders` runs the engine's
  real scripts (guarded removes, run-directory folders, git config, status,
  add, commit) against a temp git repository that tracks `artifacts/`,
  `.apothecary/` and `AGENTS.md`. Attempt 1 adds `artifacts/new.go`, edits a
  tracked file in each folder, writes one output and fails. The retry's
  clearing removes the stale output and leaves the repository's files. The
  commit holds exactly the three changes, the checkout is clean (ignored files
  included), and `.git/info/exclude` and `AGENTS.md` are untouched.
  `TestAStrayRelativeOutputIsNamed` covers O2's note.
  `TestRunDirGuardRuns` runs the guarded remove for real. Also: `agentRef`
  (D3), `wsPath`/`refOf`, `expectedAt`, MR links under every spelling, and
  `ask_human` refusing `/etc/passwd`, `/apothecary/run/../run.env`, the
  journal's folder and `../x`.
- `internal/flow`: `to: docs/plan.md` is refused with the fix;
  `repo:artifacts/plan.md` beside a stage writing `artifacts/plan.md` binds.
  `task flows:check` binds every built-in flow clean.
- `internal/workspace/bootstrap`: no bootstrap script touches the checkout
  (exclude lines, links, `AGENTS.md`, old folders).
- `workspace/shim`: the journal's and the screenshots' folder, and the
  constants held equal to `rundir`.
- `internal/project/kinds`: `TestOpencodeConformance` (C5), with the
  reviewer's outputs in the run directory and the checkout's own
  `artifacts/review.md` refused.
- Live, `TestLiveSandboxLifecycle` (`liveRunDir`): `/apothecary/run` is there,
  owned by the remote user and named in the environment. A link out of it is
  refused, the checkout stays clean, and a run file survives `Rebuild`, as
  does unpushed work in `~/repos/extra/.git` (Phase 2). Run
  2026-11-30: `task sandbox:test:privileged` and `task sandbox:test:sysbox`
  (devcontainer and custom), all passing.
- `TestClaudeCodeConformance`: a read-only (plan mode) session reads a file
  in the run directory's inbox, as the Ask pane does — without asking (a
  setting naming the run directory turned out not to be needed).
