# A run's branch tracks itself, never its source

Built from `docs/plans/branch-upstream-plan.md`.

## Why

`checkout.BranchScript` created a run's branch with
`git switch -c <branch> origin/<source>`. Under git's default
`branch.autoSetupMerge=true`, that made the source its upstream, so the
run's branch tracked `origin/main` (or whatever the source was) until
`push_branch`'s `git push -u` corrected it. Until then, in every checkout,
`git status` counted commits "ahead of 'origin/main'", `git pull` and an
argument-less `git rebase` worked against the source, and a plain
`git push` was either refused (`push.default=simple`, names differ) or, under
an image's or a user's `push.default=upstream`, pushed to `main`. People in
the terminal and agents both made these mistakes. Nothing in the engine
needs the source as upstream: diffs, `sync_target` and `push_branch` all
name their refs.

## What now

- **The branch's upstream is its own name.** A branch forked from the
  source is created with `--no-track`, then
  `branch.<branch>.remote=origin` and
  `branch.<branch>.merge=refs/heads/<branch>` are written. git accepts an
  upstream the remote does not hold yet. The two `git config` lines run on
  the create path and the re-enter path alike (`a || b && c` is
  `(a || b) && c`), so a workspace made before this change is corrected at
  its next branch step: every provision, wake and rebuild runs one. No
  migration. Before the first push, `git pull` fails ("no such ref") and
  never touches the source. The fetched form (a merge request's head from
  the ref its host keeps, a fork's included) gets no upstream from it.
- **Pushing is pinned per checkout.** Bootstrap's git-config step, for the
  primary and each additional checkout, sets the repository-local
  `push.default=simple` and `push.autoSetupRemote=true`
  (`checkout.PushConfig`). A global `upstream` or `matching` cannot widen a
  plain `git push`, and a branch a person makes by hand pushes to its own
  name on its first plain push, as on a laptop: in a workspace-only run the
  person publishes, and `git push` is how.
- **The prompt says so.** Every agent prompt carries a branch section: a
  single-repository run gets `# BRANCH` (its branch, what it forked from or
  which merge request it is), a multi-repository run the `# REPOSITORIES`
  list it had, now with each checkout's source spelled `origin/<source>`.
  Both end with one line: a plain pull or push acts on the run's branch,
  and taking in the source names it (`git rebase origin/<source>`).
  `sync_target` and `push_branch` are unchanged.

## A fork's merge request head

A run on a merge request from a fork works on `mr-<iid>`, branched from the
head's fetched ref, with no upstream. `autoSetupRemote` applies to it like
any branch without one: a plain `git push` there creates `mr-<iid>` on
`origin`. Chosen for one rule everywhere over a fork-only exception;
`push_branch` still refuses a fork, so the engine never publishes one.

## Tests

- `internal/workspace/checkout`: `TestBranchScript` (the text of both forms;
  no `git config` in the fetched one) and, against real git with a bare
  remote, `TestBranchTracksItselfNeverItsSource` (upstream, status, pull
  before and after the first push, a plain push and a
  `-c push.default=upstream` push both land on the branch and leave `main`
  alone), `TestCheckoutPushConfigOutweighsGlobal` (a global `matching`
  does not push a local `main`), `TestFetchedHeadHasNoUpstream`,
  `TestHandMadeBranchPushesToItsOwnName`, `TestBranchStepCorrectsAnOldUpstream`
  (a branch tracking `origin/main` moves to `origin/<branch>`) and
  `TestBranchStepReentersARemoteBranch`.
- `internal/workspace/bootstrap`: `TestGitConfigScript`, and
  `TestRunBootstrapExtras` (the push pin runs in every checkout).
- `internal/adapters/workspace`: the k8s provisioner's branch step text.
- `internal/engine`: `TestPromptBranchSection`; `push_branch` and
  `sync_target` tests unchanged and green.
