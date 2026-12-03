# The assistant's repositories have no remote

Refines `2026-11-19-the-assistant-pod.md` (the clone, "a fetch"),
`2026-11-19-the-assistant.md` (the prompt's repositories) and
`2026-11-20-the-permanent-assistant.md` (a warm, now one in flight per
person and workshop, one client clock per workshop).

## Why

The Ask assistant's instructions said, every session, that the workshop's
repositories were in its working directory and their history behind the
git tool. Often neither held: the general conversation opened on a page of
no workshop fetched nothing and attached no git server; the working
directory was the workshop's folder, which the session's Landlock rules do
not let it list; a failed fetch dropped the tool silently. A model told it
had a tool it did not have said it could not read history. The ticket
asked for read-only git with write made impossible, "a read-only
credential" included.

Git has no read-only mode, and no well-known read-only wrapper exists: the
read-only git MCP servers found (readonly-mcp, mcp-git-readonly,
mcp-git-insights, repo-reader-mcp) are small single-maintainer projects
built on an argv allowlist, the technique `shim git-mcp` already uses; the
reference `mcp-server-git` commits, resets and checks out; GitHub's
`github-mcp-server --read-only` is GitHub's API alone, no GitLab, no blame.
So the filter stays a clean refusal, and what makes a write impossible
sits below it, where nothing parses arguments.

## What now

- **No credential in the assistant's reach, instead of a read-only one**
  (the task's owner's call). The fetch keeps the integration's token,
  inside the pod's `git` container only, on stdin and as a header, during
  the fetch; the `agent` container never holds one. A token scoped
  read-only per integration remains possible later; it would narrow only
  what a container escape reaches.
- **A clone keeps no remote.** `shim fetch` inits a new folder and fetches
  by URL, never through a named remote, so `.git/config` names no URL:
  `git push` has no destination, a URL given has no credential and no
  route (the gateway opens the repository host to the `git` container's
  fetch alone). A folder cloned before this (with `origin`) loses its
  remotes on its next fetch.
- **Every branch and tag.** The fetch takes `refs/heads/*` into
  `refs/remotes/origin/*` and every tag, pruned as upstream deletes them,
  then checks out the workshop's default branch (`FetchItem.Branch`; the
  remote's HEAD when the workshop names none) and resets it hard. A
  repository with thousands of branches costs the person's volume more
  disk; no setting bounds it.
- **The working directory is the first repository's checkout** (the
  primary, when it came), which the rules read; with none, the session's
  home.
- **The primary goes by its URL's name, or by `repo` when an extra has
  that name.** An extra's name is the person's (any slug but `repo`), the
  primary's comes from its URL, so a primary at `…/api.git` and an extra
  named `api` would share a folder and a git tool name, and the fetch
  refuses a folder named twice: no repository would come. `repo`, the
  name runs give the primary, no extra may take.
- **The prompt says what the turn has, every turn**: the repositories that
  came with their paths and git tool names, the working directory marked;
  those that failed and why; or no repository and why (no workshop on
  screen, none attached, none fetched). The shared instructions claim no
  repository. The git server is attached exactly when one came, as before.
- **A conversation whose repositories changed moves to a process of its
  turn's.** A harness session takes its MCP servers when opened, and the
  shim answers a session already live as it is, in the process holding it.
  A process is its command line and its rules, which name the
  repositories: a repository gone or come (a fetch failing or mended) is
  another process. The shim's session answer names the process holding
  the session (`proc`); when it is not the turn's, the engine stops it (its
  git server with it) and loads the session into the turn's, its context
  kept, as a replaced token already did. A sidecar that names none is
  taken as holding it in the turn's process.
- **The fetch starts on warm.** Typing on a workshop's page warms with that
  workshop (`POST /api/assistant/warm {workshop_id}`, once a minute per
  workshop in the CPUI); after the pod is up it fetches unless fresh. A
  fetch is single-flight per person and workshop, on its own deadline: a
  turn arriving mid-fetch waits for it. On page mount was rejected: it
  would start every visitor's pod. Its "fetching" repos frame always has
  an end, the repositories or a "failed" frame with the error, so a warm
  that fails in the background does not leave the drawer fetching; a
  conversation moved to another workshop stops showing the old one's fetch.
- **The git tool's refusals point somewhere**: fetch and pull at the
  conversation start and Refresh, branch and tag at `for-each-ref`, push,
  commit, remote, reset and config at the clone being read-only with no
  remote.

## Tests

- `workspace/shim`: `TestLiveSessionSwitches` (the answer names the
  process holding the session), `TestFetchClonesThenFollows` (no remote,
  every branch and tag, upstream's additions and deletions followed),
  `TestFetchDropsAnOldRemote`, `TestFetchBranchDefaultsToRemoteHead`,
  `TestFetchCredentialIsAHeaderOnly` (kept), `TestGitToolOnAFetchedClone`
  (the last five commits, blame, branches and tags; each write refused
  with its alternative).
- `internal/adapters/assistant`: `TestStartRequestRules` (the cwd is the
  first repository's, inside the rules), `TestFetchOpensTheHostsForItsLength`
  (each repository's branch sent); the live `TestLiveK8sAssistantPod`
  (in the agent container: no remote, `push` and `push <url>` fail,
  `branch new` fails, every branch listed).
- `internal/assistant`: `TestATurn`, `TestATurnSaysWhichRepositoriesItReads`,
  `TestRepositoriesChangedMoveTheLiveSession` (the live session's process,
  rules and git tool follow the repositories, turn after turn),
  `TestAWarmFetchesAndATurnWaitsForIt`, `TestAWarmFetchThatFailsSaysSo`,
  `TestInstructionsClaimNoRepository`.
- `cmd/apothecaryd`: `TestAssistantAdapters` (a multi-repository
  workshop's branches; an extra named like the primary's URL).
  `internal/httpapi`: `TestAssistantWarm`.
- CPUI: `conversation.svelte.test.ts` (warm per workshop; a failed fetch,
  a move to another workshop mid-fetch),
  `AssistantPanel.test.ts` ("No workshop on screen"), `api/index.test.ts`.
