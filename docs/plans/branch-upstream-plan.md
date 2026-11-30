# Plan: a run's branch tracks itself, never its source

Status: proposed (2026-11-30). Nothing built.
Owner: the agent implementing it. Read `AGENTS.md` first; every rule there
applies (conventional commits, `task fmt`, `task check`, a note in
`docs/notes/` with the change).

## Why

`checkout.BranchScript` (`internal/workspace/checkout`) creates a run's
branch with `git switch -c <branch> origin/<source>`. With git's default
`branch.autoSetupMerge=true`, a branch started from a remote-tracking branch
takes it as its upstream, so the run's branch tracks `origin/main`, or
whatever its source is. Only `push_branch` corrects it, with
`git push -u origin HEAD:refs/heads/<branch>` (`internal/engine/sync.go:187`).
A run on a merge request whose branch is on `origin` re-enters it
(`git switch <branch>` guesses `origin/<branch>`) and tracks it correctly;
only a fork's head, which `origin` does not have, is fetched and branched
from `FETCH_HEAD`, with no upstream.

Until the first `push_branch`, in every checkout:

- `git status` reports the branch "ahead of 'origin/main' by N";
- `git pull`, `git pull --rebase` and `git rebase` with no argument act on
  the source branch;
- a plain `git push` is refused under git's default `push.default=simple`
  (the names differ). Under `push.default=upstream`, from an image, a user's
  config or a tool that pushes to the tracked branch, it pushes to `main`;
People in the terminal and agents both make these mistakes. Nothing in the
engine needs the source as upstream: diffs (`prompt.go`), `sync_target` and
`push_branch` all name their refs explicitly (checked 2026-11-30: no `@{u}`,
no argument-less `pull` or `rebase` anywhere in the engine, bootstrap or
shim).

## Decisions

### D1. The upstream is the branch's own remote counterpart, from birth

The branch is created without tracking, and its upstream is set to
`origin/<branch>`, which git accepts before that branch exists on the
remote:

```sh
git switch <branch> 2>/dev/null || git switch --no-track -c <branch> origin/<source>
git config branch.<branch>.remote origin
git config branch.<branch>.merge  refs/heads/<branch>
```

The fetched form (a merge request's head) is left with no upstream from the
branch step. (As built, D2's `autoSetupRemote` gives it one on its first
plain push, like any branch without one; `push_branch` still refuses a
fork.)

- `git config` runs whether the branch was just made or already existed, so
  an existing workspace is fixed the next time its branch step runs (every
  provision, wake and rebuild runs it). A branch that already existed on the
  remote (`git switch` guessed `origin/<branch>`) gets the values it already
  had.
- Before the first push, `git status` says the upstream is gone, and
  `git pull` fails ("no such ref"); neither touches `main`. After the push,
  both act on the branch.
- `push_branch`'s `-u` writes the same values: harmless, kept.

### D2. Pushing is pinned in the checkout's config

Bootstrap's `git-config` step (`gitConfigScript`, `internal/workspace/
bootstrap/bootstrap.go`) adds, repository-local:

- `push.default=simple`: an image's or a user's global `upstream` or
  `matching` cannot widen a plain `git push`;
- `push.autoSetupRemote=true` (git ≥ 2.37; older git ignores the key): a
  branch a person creates by hand pushes to its own name too.

The step runs for the primary and for each additional checkout.

### D3. Updating from the source is explicit

With no upstream on the source, `git rebase origin/<source>` (or `git merge`)
is spelled out. The prompt's `# REPOSITORIES` section, and a single-repo
run's equivalent, name each checkout's branch and say it forks from
`origin/<source>`. Every run's prompt carries this line, not only multi-repo
ones (`internal/engine/prompt.go`). The `sync_target` action is unchanged.

## Steps

One branch, one PR.

- [ ] `checkout.BranchScript`: D1. The provisioner runs it
      in the sandbox before the devcontainer build
      (`host_k8s.go`, `ensureCheckout`), and bootstrap runs it in the
      workspace for the primary and every additional checkout. One change
      covers all three.
- [ ] `gitConfigScript`: D2.
- [ ] Prompt: D3's line, with its golden or assertion updated.
- [ ] `docs/flow-language.md` (*Several repositories* and the workspace
      section): each branch tracks itself, and plain `git push` and
      `git pull` act on it, never the source.
- [ ] A note,
      `docs/notes/<date>-a-runs-branch-tracks-itself-never-its-source.md`.

## Tests

- [ ] `internal/workspace/checkout`: `BranchScript`'s text for both forms
      (`--no-track` and the two `git config` lines for a branch off the
      source, run on both the create and the re-enter path; none for the
      fetched form).
- [ ] A real-git test (temp bare remote with `main`, a clone, the script
      run under bash):
      - a fresh branch: `git rev-parse --abbrev-ref @{u}` names
        `origin/<branch>`; `git status -sb` mentions no `main`; a commit,
        then a plain `git push`, creates `refs/heads/<branch>` on the remote
        and leaves its `main` where it was; `git pull` afterwards succeeds;
      - with `-c push.default=upstream` on the push: still `<branch>`, never
        `main` (the repository-local `simple` from D2 wins);
      - the `FETCH_HEAD` form: no upstream from the branch step;
      - a branch made by hand: a plain `git push` creates it on the remote;
      - re-running the script on an existing branch that tracks
        `origin/main` (today's workspaces) moves its upstream to
        `origin/<branch>`.
- [ ] `internal/workspace/bootstrap`: the git-config step sets both keys, in
      every checkout.
- [ ] `internal/engine`: `push_branch` and `sync_target` unchanged
      (existing tests green); the prompt line present.

## Rollout

No migration: the branch step re-runs on every provision, wake and rebuild,
and sets the upstream then. A workspace that is never woken again keeps the
old upstream, which is harmless once it no longer runs.

## Out of scope

- Pushing to a fork: `push_branch` refuses it, and so does a plain push
  (D1). Nothing here adds a fork remote.
- Protecting `main` on the remote: the repository host's business.
