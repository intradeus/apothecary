# Changelog

Generated on each release by commitizen (`deploy/release.sh cut`, rules in `.cz.toml`). Do not edit released sections.

## v7.4.0 (2026-12-24)

### Features

- **filestore**: store file blobs in S3-compatible object storage
- **account**: sign in with a passkey alongside the password
- **engine**: save each agent attempt's whole session history

### Fixes

- **filestore**: keep S3 sweep claims to their own keys and store clock
- **account**: keep the passkey autofill from re-asking in a loop
- **engine**: keep a tool call open across a notice in the history
- **engine**: scrub every field of a session history, show its forms

## v7.3.0 (2026-12-21)

### Features

- **tickets**: give each internal ticket the workshop it was made in
- **views**: bring saved views to the workshop's tickets and MRs tabs

### Fixes

- **acpagent**: open each session muted until the runner drives it
- **shim**: mute a session whose mode or model setup fails
- **providers**: hold the auth broker's generation while no token moves
- **engine**: cancel each wake of a muted session, unmute after setup
- **engine**: mute a finished attempt's session and record tree changes

## v7.2.0 (2026-12-18)

### Features

- **views**: save filtered views as sub-tabs on tickets and MRs
- **sandbox**: reserve each sandbox's full size and wait for capacity
- **flow**: post reviews as threads only, without a summary

### Fixes

- **views**: hold GitHub issue filters against typed search text
- **views**: keep GitHub issue search to the source's repositories
- **views**: keep GitHub MR search to the workshop's repository
- **views**: keep a write pending from a closed sheet out of the next one
- **views**: wait for a linked view and let an empty filter clear it
- **views**: resolve a short GitHub issue key in the view's project
- **views**: find a ticket by its key or number under a view's filter
- **views**: send view writes in order and scope GitLab keys to a project
- **views**: read GitLab approval per MR and let All override a view
- **views**: honour filters on GitLab key lookups and lock view creates
- **sandbox**: destroy a capacity waiter's leftovers when its flow drifts
- **sandbox**: keep a capacity waiter's leftovers when aborted mid-load
- **sandbox**: destroy a capacity waiter's leftovers when its run cannot load
- **sandbox**: keep a capacity waiter's leftovers when its runtime is refused
- **sandbox**: archive a capacity waiter aborted before provisioning
- **sandbox**: record a run behind the capacity line as waiting
- **sandbox**: settle a capacity waiter across a pause and a restart
- **github**: reconcile a review's notes by their own markers
- **github**: never report an all-skipped review as already posted
- **cpui**: list the sidebar's workshops by name, not by live runs

## v7.1.0 (2026-12-14)

### Features

- **cpui**: make the phone a first-class screen

## v7.0.1 (2026-12-13)

### Fixes

- **deploy**: lift AppArmor's unconfined restriction on Ubuntu nodes

## v7.0.0 (2026-12-06)

### BREAKING CHANGE

- the API goes to 3.0.0. Flow bindings, a workshop's
default flow and saved flows are dropped by the upgrade, not migrated;
automations are switched off until given a configuration, and tokens
limited to some workshops no longer write flows.

### Features

- **assistant**: read the workshop's repositories through read-only git
- **flow**: let an edge's max read an int parameter
- **BREAKING** **flow**: start runs from workshop configurations of library flows

### Fixes

- **assistant**: keep origin on the assistant's clones, never a credential
- **assistant**: end a fetching repos frame when the fetch fails
- **assistant**: name the primary repo when an extra takes its URL's name
- **assistant**: move a live session when its repositories change
- **flow**: read a run's pinned flow through the run, not its workshop
- **httpapi**: reject trailing JSON on starts; scope library by token
- **envcheck**: probe a configuration's flow with its values bound
- **flow**: gate secrets on the references a flow's YAML decodes to
- **engine**: preflight stored defaults, name a refused configuration
- **cpui**: keep broken defaults, reset overrides per configuration
- **cpui**: save a configuration without values its flow no longer declares
- **engine**: refuse a default whose flow is gone, naming its configuration
- **httpapi**: hold a bare rerun to the custom-start rule
- **engine**: keep the original's skillsets on a rerun that edits them
- **ui**: scroll an HTML page's in-page links inside its frame

## v6.3.0 (2026-12-03)

### Features

- **engine**: link channel messages to the gate or run they are about
- **providers**: add admin-defined OpenAI-compatible custom providers

### Fixes

- **engine**: pass a file too long for a prompt by reference
- **workspace**: never take a read cut short for the file

## v6.2.0 (2026-12-01)

### Features

- **keeper**: add random timerange credential refresh

### Fixes

- **credentials**: allow user to resign into a model provider

## v6.1.0 (2026-12-01)

### Features

- **flow**: a flow says whether its runs use the caches
- **ui**: edit a workshop's cached folders and see what they save
- **workspace**: restore a workshop's cached folders before setup and save them after

### Fixes

- **workspace**: close the cache gaps a review found
- **workspace**: make the devcontainer build cache hit, and cap it
- **gateway**: only a clean run writes the build cache

### Docs

- **plans**: record where the caches as built depart from the plan
- **plans**: revise the cross-run caches plan after the live spike

## v6.0.0 (2026-12-01)

### BREAKING CHANGE

- a flow whose to: is outside artifacts/ no longer parses,
and a command must write its outputs under "${APOTHECARY_RUN_DIR:?}"/.
A run in flight across the upgrade fails on missing outputs and is rerun.

### Features

- **workspace**: keep every checkout on the run's volume
- **BREAKING** **workspace**: run files live outside the checkouts
- **runs**: let abort archive the run and archive all finished runs

### Fixes

- **workspace**: keep the run's volume the only home of its files
- **engine**: read a ping's file up to ten times when it is captured
- **workspace**: guard a path whose folders do not exist yet
- **workspace**: a run's branch tracks itself, never its source
- **engine**: wait out a loop still reading its log before an abort
- **engine**: record a workspace an abort stops in bootstrap or probe
- **engine**: refuse an archive while abort is still archiving the run
- **engine**: keep a parked run's pause from undoing an abort
- **runs**: refuse an unreadable abort body and mark it optional
- **engine**: hold retry and play off a dormant run abort is archiving
- **engine**: end the run on every abort the loop took
- **engine**: add retryable file reads
- **bootstrap**: move cloned read-repos to home folder
- **shim**: end ask_human calls with their server at EOF
- **artifacts**: step next past pages of gone artifacts to a stored one
- **artifacts**: route a workshop's artifact under artifacts-library
- **artifacts**: open each artifact on a page of its own

### Docs

- **notes**: run files live outside the checkouts
- **flow-language**: run files and the run directory
- **plans**: record the run directory's caller inventory and C7
- **plans**: update directory plan

## v5.6.0 (2026-11-30)

### Features

- **artifacts**: browse every run's artifacts and attach them as inputs

### Fixes

- **assistant**: mount a TUN device only when the tunnel needs one
- **docs**: update and standardize plans layout
- **artifacts**: read artifacts only when opened and filter by many types
- **artifacts**: filter by mime prefix and drop stale page and viewer loads
- **shim**: send no ask_human progress after a call is cancelled or answered
- **artifacts**: keep a retained blob safe from a racing sweep

### Docs

- **docs**: update run directory plan

## v5.5.1 (2026-11-29)

### Fixes

- **assistant**: fall back to wireguard-go on a node without the module

## v5.5.0 (2026-11-28)

### Features

- **workspace**: run a custom workspace under userns too
- **ui**: set a workshop's workspace up in its form
- **workshop**: a workshop names its workspace definition
- **workspace**: run a custom workspace in the sandbox container
- **k8s**: the provisioner's Test checks that policies are enforced
- **sandbox**: add plain plan
- **ui**: render HTML artifacts in a sandboxed, commentable frame
- **sandbox**: add new runc-userns runtime sandbox
- **ui**: say when to pick each sandbox runtime
- **ui**: say what each sandbox runtime is for

### Fixes

- **gateway**: keep no blob descriptor cache in the image mirror
- **ci**: fix kata ci sandbox

### Refactors

- **workspace**: reach the workspace through its definition

### Build

- **sandbox**: run the sandbox image on Ubuntu LTS

### Chores

- **sandbox**: remove the compiled apo-runc binary from the tree

### Docs

- **notes**: the custom workspace passes the sysbox and kata suites
- **workspace**: document the custom workspace definition
- **plans**: plan the custom workspace definition
- **plans**: add plan about eks
- **notes**: revert a wider kubelet idsPerPod only after its pods are gone
- **notes**: sysbox cannot run nested user-namespaced pods

## v5.4.2 (2026-11-25)

### Fixes

- **ui**: hide expired personal tokens
- **ui**: assistant hook staying opened too long

## v5.4.1 (2026-11-25)

### Fixes

- **ui**: plenty of small UI fixes, padding, icons, positionning etc.
- **ui**: plenty of small UI fixes, padding, icons, positionning etc.

## v5.4.0 (2026-11-25)

### Features

- **terminal**: keep a run's terminal sessions alive across page loads
- **sandbox**: inject env vars into sandboxes from the UI

### Fixes

- **assistant**: upgrades to the assistant page
- **test**: fix tests
- **ci**: split integration tests and add sysbox tests

## v5.3.0 (2026-11-24)

### Features

- **gateway**: fall back to wireguard-go without kernel WireGuard

### Fixes

- **gateway**: own one wireguard-go and restore every peer on restart

## v5.2.0 (2026-11-23)

### Features

- **sandbox**: add kata container support
- **tickets**: keep ticket and dashboard history, restore a version
- **assistant**: a drawer from every page, a fill modal on each page

### Fixes

- **sandbox**: add tests and fix flaky tests for kata sandboxes
- **ci**: fix kata size in CI
- **ci**: test for kata setup in ci
- **sandbox**: kata sandbox bugfixes
- **assistant**: install a replaced token after a turn that failed
- **assistant**: keep the session's token across turns, not one turn
- **tickets**: treat reordered labels as no new ticket version
- **shim**: let an answer already delivered win over a closed done
- **analytics**: show panel and filter reorders in dashboard history
- **ci**: fix tests under-coverage
- **assistant**: keep a run's flow handoff through a failed store or load
- **assistant**: open a session only once its stream follows
- **assistant**: hold questions and frames while a gap rereads the session
- **assistant**: recover a fill from the record when its frame is lost
- **assistant**: reread a conversation's own session by id after a gap
- **engine**: keep a logged ping's choices and ref in pending pings
- **assistant**: keep an old conversation's models, drop Undo on cancel
- **assistant**: skip only a skillset that is gone, not a failing library
- **assistant**: start a fresh fill on a workshop picked in the modal
- **assistant**: say why the assistant pod is stuck, and keep live suites honest in CI

### Reverts

- **httpapi**: stop waiting for a held run to be running
- **shim**: let an answer already delivered win over a closed done

### Docs

- plan sandbox runtimes, sizes, Kata and stop-on-idle

## v5.1.0 (2026-11-20)

### Features

- **assistant**: act by confirmation, on runs, dashboards and the palette
- **mcp**: write tools for outside agents, on finer actions
- **assistant**: the assistant beside the flow, ticket and skill pages
- **assistant**: run each person's assistant pod, its sessions confined
- **mcp**: serve the engine's read routes as MCP tools

### Fixes

- **tickets**: keep a ticket key inside its source's repositories

### Docs

- **assistant**: plan the assistant and the engine's MCP server

## v5.0.0 (2026-11-19)

### BREAKING CHANGE

- the API's user `admin` field is now `role`;
`apothecaryd user set-admin` is replaced by `user set-role <handle>
admin|member|guest`; admin-only routes now answer 403 by action.

### Features

- **BREAKING** **account**: authorize every request with Cedar roles and grants

### Fixes

- **account**: read a shared workshop's ticket statuses and types
- **account**: strip credentials from a shared tracker's browse address
- **account**: strip a demoted guest's powers over what it owned
- **account**: take skillsets from the starter; show ticket sources
- **account**: find a ticket's workshop within a member token's scope
- **account**: keep a shared workshop's owner integrations in its form
- **account**: close gaps in workspace reach, member writes and leaving
- **account**: close gaps in last-admin, app access and shared uploads

### Chores

- drop the stray root .svelte-kit output and ignore it

## v4.1.0 (2026-11-18)

### Features

- **run**: turn the Files pane into a tabbed, live code viewer

### Fixes

- **run**: relist a folder whose listing had no stat baseline
- **run**: keep a linked line pending when a deleted tab's read fails
- **run**: keep a linked line pending through a failed file tab read
- **run**: drop a Go to path read that lands after the modal closed
- **run**: reopen a closed file tab fresh, without its old scroll
- **run**: ignore a closed file tab's late read after it reopens
- **run**: reveal a linked line in a fresh read of its file tab
- **run**: keep a search match per file tab, not across tabs
- **run**: stop live refresh re-reading a file tab already loading
- **run**: let blank lines be picked from the gutter and annotated
- **run**: keep file tabs' scroll and selection across loading tabs

## v4.0.1 (2026-11-18)

### Fixes

- **builtin-flow**: update built-in reviewer to be less picky
- **builtin-flow**: update built-in reviewer to be less picky
- **flow**: update flow validation and add flow checks in CI

## v4.0.0 (2026-11-17)

### BREAKING CHANGE

- ticket_transition takes free-text `to:` (a tracker
status name or a bound string parameter); `status:` and the step names
are gone. The built-in builder and hands-on flows refuse to run until a
workshop binds todo_status, in_progress_status, in_review_status and
done_status. Migration 0004 is one-way: it drops remote comments,
remote status rows and the sync columns, and disables tracker_query
automations whose source disagrees with their workshop's. The sync and
unlink routes are removed.

### Features

- **records**: add a download all record button
- **run**: let take-over and Ask chat messages carry files
- **flow**: add start_held so an agent stage opens in its owner's hands
- **run**: make archived a run flag so archiving keeps the outcome
- **run**: give each chain its own card in the Watchers pane
- **kinds**: add the Claude Code harness
- **cli**: make ssh-config create, register and use its own SSH key
- **BREAKING** **tickets**: read one ticket source per workshop live, drop sync

### Fixes

- **ui**: move skills to sidebar instead of settings
- **ui**: update the settings UI and reviewer UI for some QoL upgrades
- **ask**: give files back and open no thread when a question fails
- **run**: lock the chat composers while their files upload
- **run**: name a chat file when it is claimed and keep that path
- **ask**: leave no files or thread behind when a question is refused
- **cli**: let the forward daemon answer the request that stops it
- **engine**: write a start hold's opening prompt and its messages at once
- **engine**: hold a start hold's sends until its stage prompt is written
- **cli**: stop the forward daemon deleting a successor's socket
- **engine**: send a start hold's early messages with its stage prompt
- **engine**: let the owner message or release a start hold before its prompt
- **engine**: record a start hold's opening turn so restarts keep it
- **flow**: count start_held among the fields a parameter is read in
- **flow**: add a new operates_on 'nothing' - to start run without any workitem
- **pgstore**: keep a migration's rebuild pending until it commits
- **run**: stop a manual outcome's card pointing at a Run now
- **run**: show a chain's quiet time to the second and fix outcome hint
- **cli**: let a stopping forward daemon finish its answers before exit
- **engine**: hold a release while the agent's question is open
- **engine**: keep the stage clock stopped on a question under a hold
- **engine**: count queued messages when releasing a question-parked hold
- **engine**: park on a live question after a restart past a release
- **engine**: keep a holder's question asked before its turn start is reported
- **engine**: let the holder's turn ask while the loop trails a stop
- **engine**: keep a turn whose question precedes the runner's stop
- **engine**: keep a release made before a question parks the run
- **engine**: hold a release until a delivered message's turn starts
- **engine**: hand a release back only after the holder's messages
- **engine**: decide a take-over's stop under the question lock
- **engine**: leave a turn alone whose question is queued at take-over
- **acpagent**: answer a take-over's stop before the holder's prompt
- **engine**: keep a pending ping's choices when read from the projection
- **cli**: let the forward daemon answer its stop request before closing
- **acpagent**: bound a take-over's stop request by the cancel grace
- **httpapi**: reject trailing data after a take-over body
- **engine**: stop a reattached turn on a forced take-over
- **httpapi**: read a take-over body of unknown length
- **engine**: stop the agent's turn in flight on a take-over
- **records**: remove journal naming attempt number
- **ci**: force ci pass before merge main
- **services**: update how services ports are passed to stage
- **cli**: forward port only if no other port conflict with it
- **cli**: create the ssh-config key owner-only and survive a 409 race
- **cli**: shut the forward daemon down gracefully and keep its socket
- **db**: add migration sum
- **tickets**: retry a moved issue by its stable id on Jira only
- **tickets**: let a cron automation pick its ticket from the live list
- **tickets**: migrate a user's hand-written tickets sharing one key

### Performance

- **session**: improve loading performance of session tab

## v3.6.0 (2026-11-16)

### Features

- **engine**: add port type to outputs
- **engine**: agent notes, the debug summary and the files a person changed
- **engine**: add new journal tool, replace run.ping_answers with run.journal
- **engine**: support for 'impasses' after budgetted verdict rejection
- **engine**: support for 'impasses' after budgetted verdict rejection

### Fixes

- **engine**: reset budget on debug continuation
- **cpui**: close log find on Esc from the log and end URLs at quotes
- **cli**: close the forward daemon's socket as soon as it exits
- **cli**: let the forward daemon answer its last request on exit
- **cli**: leave socket removal to the forward daemon's listener
- **cpui**: end a linkified URL at a quote
- **cpui**: cap log find marks by match count and reset copy tick
- **cpui**: ease copy/paste, links, find and scrolling in terminal and logs

### Refactors

- **artifacts**: refactor of the artifact's name standard

### Chores

- **global**: cleanup plan files

### Docs

- **design**: say log find highlights 300 matches either side

## v3.5.1 (2026-11-15)

### Fixes

- **workspace**: archived runs should be properly destroyed
- **workspace**: report a sandbox that refuses exec as broken and replace it
- **cli**: remove the forward daemon's socket before it exits
- **cpui**: darken the Dark theme and its ping card

### Performance

- **run**: performance upgrades for session events loading in UI

### Reverts

- **cli**: remove the forward daemon's socket before it exits

## v3.5.0 (2026-11-13)

### Features

- **tickets**: make the branch name format a per-workshop setting
- **swarm**: add war room live view of the full agent swarm
- **engine**: make the agent guide optional with no AGENTS.md default
- **ask**: support multiple sessions per run in the Ask pane

### Fixes

- **devcontainer**: add failing test sweep fix
- **devcontainer**: add sensible defaults
- **devcontainer**: updates and testing the CI tests in sandbox
- **devcontainer**: add missing k3d dependencies for integration tests in devcontainer

## v3.4.0 (2026-11-13)

### Features

- **workitems**: add workitem kinds for tickets and merge request, MRs are now first-class citizens
- **deployment**: full k8s native deployment, removed docker-compose version

### Fixes

- **environment**: pin tools version
- **ci**: fix tests and ci
- **ci**: read the pinned helm version past its comment
- **ui**: new merge request in command palette
- **ui**: ui fixes on vitals, logs, egress and mrs
- **ci**: upgrade CI speed and cache
- **ci**: speed upgrades for k8s integration tests

## v3.3.0 (2026-11-10)

### Features

- **flow**: pass ping answers as input

### Fixes

- **devcontainer**: pass the build-cache flags only when there is an image to build
- **tools**: upgrades to tools and usability : retries, provision log, default egress

## v3.2.6 (2026-11-10)

### Fixes

- **ui**: keep the focus on a select closed within a frame
- **workspace**: never keep a container the devcontainer CLI did not create

## v3.2.5 (2026-11-10)

### Fixes

- **workspace**: sandbox permission issue, reaper not working for failed provisions

## v3.2.4 (2026-11-09)

### Fixes

- **engine**: put the checkout on the run's branch before the devcontainer build

## v3.2.3 (2026-11-09)

### Fixes

- **tests**: update golden logs and test timing issues
- **engine**: run the devcontainer CLI on the scoped branch, not main

## v3.2.2 (2026-11-09)

### Fixes

- **deployment**: wireguard deploment issue

## v3.2.1 (2026-11-09)

### Fixes

- **sandbox**: sysbox host user improvements

## v3.2.0 (2026-11-09)

### Features

- **deployment**: add docker outside of docker support to launch containers dynamically in sandbox

### Fixes

- **ci**: fix flaky unit tests
- **ci**: fix CI for k8s
- **analytics**: fix analytics dashboards

## v3.1.0 (2026-11-04)

### Features

- **ci**: add manual release

### Fixes

- **ci**: add github release on release
- **ci**: fixing CI failed timing tests
- **ci**: Commit convention
- **ci**: fixing tests
- **infra**: read keys from /etc/wireguard (AppArmor on Ubuntu 26.04)

## v3.0.0 (2026-11-03)

### Features

- **tools**: reduce tools image size by using multi-stage
- **browser**: use microsoft mcp browser image instead of building custom one, allow overrides
- **ci**: update release mechanism
- add new built-in schema file viewers
- add new manual stage
- add system notifications
- add per-harness options
- full run on observability
- setup CI for test suite + upgrade to test structure
- ticket source syncing, ticket type/status mapping
- add window file pane tree layout
- frontend normalization + test stack
- new theme
- **flow**: reuse_session opts a stage out of keeping its session
- **engine**: a stage keeps its session across attempts
- **BREAKING** **run**: nobody talks to an agent without taking it over
- **engine**: outcomes override everything but a take-over
- **BREAKING** **flow**: a run has one cursor
- add ssh connection through gateway, allows connect vscode

### Fixes

- **ci**: fix CI missing disk space.
- fix built-in schema viewers
- make sure secrets are stripped from logs and spans and other outputs
- fix tests for macos
- refresh client token on pw change, reject nul pwd
- **sshdoor**: an account disabled during its handshake is out
- **wsname**: a run's tail is four characters
- **engine**: an answer the queue holds is accepted
- **engine**: a ping rebuilt from the log keeps its file types
- **engine**: a verb landing while a run parks acts on the parked run
- **engine**: a crash before an attempt's first prompt starts that attempt
- **engine**: recovery after a completion routes it the way the loop would (D1)
- **engine**: a recovered wait keeps its timeout from the first park (D9)
- **engine**: a run parked on its holder stays parked across restarts (D10)
- **engine**: a gate answered while its phase was parked survives a crash (D8)
- **engine**: a harness session is recorded whichever path meets it
- **httpapi**: shutting down ends event streams and ping holds
- **ask**: a pane whose session is gone answers on a fresh one
- **sshdoor**: deliver a request's reply before closing its channel
- add vscode desktop setting's name

### Refactors

- **project**: resolve is integrations
- **internal**: engine/ holds the services around a live run
- **internal**: project/ groups what a project is configured with
- **internal**: workspace/ groups what concerns a run's container
- **internal**: run/ holds what a run is
- **internal**: flow/ holds the language
- **internal**: adapters/ gains what drives the outside
- **internal**: skills/ holds the format and its library
- **internal**: account/ is who a person is
- **internal**: platform/ holds the building blocks
- **BREAKING** **flow**: gates are answered by people
- **adapters**: one shell.Quote and one shell.Tail
- **runinput**: what starts a run leaves the engine
- **engine**: runloop.go splits by stage type
- **runcore**: an attempt's end and a take-over's tables are pure
- **runcore**: the idle tick is planned, the engine carries it out
- **runcore**: the interpreter's functional core leaves the engine
- **engine**: the interpreter's routing decisions are pure functions
- **engine**: the live loop stops repeating what the fold already did
- **engine**: the live loop applies the fold to everything it appends
- **engine**: runState holds the fold and nothing else
- **engine**: the fold is (*runState).apply
- **ports**: the notification port moves to ports/notifyport; ports is a directory of ports
- **ports**: the project-browser port moves to ports/browserport
- **ports**: the egress-gateway port moves to ports/egressport
- **ports**: the issue-tracker port moves to ports/trackerport
- **ports**: the repository-host port moves to ports/repoport
- **ports**: the harness port moves to ports/agentport
- **ports**: the workspace port moves to ports/envport
- **engine**: Verdict and VerdictComment live in the engine
- **httpapi**: split the server and its route table by area
- **apothecaryd**: split serve into wiring, background loops and serving
- **engine**: engine.New(Deps) replaces every setter
- **services**: service shim protocol and run-page control leave the engine
- **browsermcp**: agents' browser sessions leave the engine
- **runports**: port exposure, discovery and the editor leave the engine
- **authsink**: login push and the auth broker leave the engine
- **ask**: the Ask pane service joins its store in internal/ask
- **egress**: live egress controls and the audit trail leave the engine
- **envcheck**: the compliance gate and its job registry leave the engine
- **wsinfo**: workspace reads leave the engine
- **envstate**: workspace op gate and reconciled statuses leave the engine
- **resources**: the resource sampler leaves the engine
- **mrs**: the merge-request read side leaves the engine
- **ports**: review-thread helpers beside IsFactoryReply
- **run**: run.Reader is the shared read side for run views
- **redact**: the secret redactor in its own package
- **modelcheck**: model and credential checks leave the engine
- **bootstrap**: workspace bootstrap in its own package
- **resolution**: Resolution and its checks in their own package
- **agentspec**: Ask agent spec and workspace agent list leave the engine
- **wsname**: workspace naming in its own package
- **shell**: move shellQuote and tail out of the engine

### Chores

- squash migrations before 1.0.0 release
- upgrades to test speeds + new tests
- add test coverage + increase test coverage

### Docs

- add new UI design documents
- the README maps internal/
- **refactor**: the follow-ups to the clean architecture refactor
- **refactor**: the clean architecture refactor is done
- **refactor**: record Phase 4
- **refactor**: record Phase 3 deviations and the post-phase fixes
- **refactor**: record Phase 2 deviations and the phase-end check
- **refactor**: record Phase 1 deviations
- **refactor**: clean architecture plan with baselines

## v2.0.78 (2026-10-30)

Last release of the legacy `v2.0.<ci run>` series (no changelog). Semver releases start after it.
