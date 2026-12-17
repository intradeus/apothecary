# Saved views filter tickets and merge requests

## Why

The Tickets and Merge requests pages filtered on a workshop and free text,
and nothing else. Worse, an empty search on a remote tracker quietly meant
the adapter's own default, "assigned to me" (Jira `assignee =
currentUser()`, GitHub `assignee:@me`, GitLab `scope=assigned_to_me`): a
filter nobody chose. People want named sets of filters they pick, one
sub-tab each.

## What now

**A view** is a name, a kind (`tickets` or `merge_requests`) and a set of
optional filters, AND-ed. It belongs to the person who made it and has a
position among their views of that kind. Each page shows an **All** tab and
one sub-tab per view; the tab is in the URL (`?view=<id>`).

**Where views are stored.** One row per view in the `views` table
(migration `0025_views.sql`): `id`, `user_id` (cascading with the user),
`kind` (a CHECK), `name` (unique per user and kind), `position` and
`filters jsonb`. The filters are a typed Go struct
(`confstore.ViewFilters`: `trackerport.TicketFilter` or
`repoport.MRQuery`, plus workshop, repository, done and text), validated per
kind in `confstore` and never queried in SQL, so a filter added later needs
no migration and no table per filter. Ordering is `position`, rewritten
whole by a reorder that must name exactly the person's views of that kind,
the pattern of `ReplaceTrackerStatuses`. A create appends at the next
position; creates and reorders of one person's views of a kind take a
transaction-scoped advisory lock on (person, kind), so concurrent creates
never share a position (row locks cannot cover the first view, where there
is no row yet). Views are per person, like flows
(`2026-12-03-flows-belong-to-a-person.md`): `/api/me/views`, and another
person's view is not found.

**How *me* is resolved.** It is stored as a flag (`UserMatch.Me`), never
as a username, and read at query time:

- tickets: pushed into the tracker's own current-user construct, so the
  tracker answers who the credential is: Jira `assignee = currentUser()`,
  GitHub `assignee:@me`, GitLab `scope=assigned_to_me`; the fake compares
  with its configured `User`. GitLab and GitHub answer a search for one
  issue's key by reading that issue (search text `#5` would match every
  issue mentioning it), so there the adapter checks the issue against the
  filter itself, *me* against the token's user (`Whoami`); a Whoami
  failure fails the search. Within a project filter, a short key (`#5`)
  is that project's issue and a key of another project matches nothing.
  Jira resolves a bare number (`12`, `#12`) in the filter's project when
  it names one by key, else in the configured or recently active
  projects, and re-asks JQL with every filter whether the hits match;
- merge requests: `engine/mrs.Service.ListMRs` asks the integration's
  `RepoHost.Whoami` and puts the login in every field that said *me*
  (assignee, author, reviewer), so adapters only ever see usernames. A
  Whoami failure fails the list, naming the repository.

**Which filters the host applies, and which the engine applies.** The
engine filters only where the host has no parameter, and says so in a
comment there.

|Filter|Jira|GitHub issues|GitLab issues|Internal tracker|
|---|---|---|---|---|
|assignee me / name / none|JQL `assignee`|`assignee:@me`, `assignee:x`, `no:assignee`|`scope=assigned_to_me`, `assignee_username`, `assignee_id=None`|**not applied** (warning: no assignee)|
|project|`project = "X"`|`repo:o/n` among the integration's repositories, else warning|the project among its scopes, else warning|**not applied** (warning: internal tickets belong to no project)|
|statuses|`status in (…)`|`state:open/closed`, one qualifier with done's (search ORs two; a contradiction is an empty page, no call), another name a warning|`state`, another name a warning (the key lookup checks the same)|SQL|
|types|`issuetype in (…)`|`issue` is a no-op, another a warning|`issue_type` for one; several are one list per type, merged (`issue_type` takes one value); an unknown one a warning|SQL|
|labels|`labels = "x"` each|`label:"x"` each|`labels=a,b`|SQL|
|done, text|JQL|qualifiers|params|SQL|

|Filter|GitHub merge requests|GitLab merge requests|
|---|---|---|
|state|REST `pulls?state=`; merged vs closed-unmerged split in the engine (REST has no such parameter)|`state`|
|target branch|REST `base`|`target_branch`|
|assignee, author, reviewer, draft, labels, text|GraphQL `search(type: ISSUE)`: `assignee:` `author:` `review-requested:` `draft:` `label:`, each text word a quoted term|`assignee_username`, `author_username`, `reviewer_username`, `wip`, `labels`, `search`|
|approved|`review:approved` / `-review:approved` (same search)|**engine**: each listed MR's approvals (`MRApproval`); `approved_by_ids=Any` narrows the list for *yes*|

The zero query (state open, nothing else) stays on GitHub's REST `pulls`,
so the watcher and the stacked-on reads keep their rate-limit profile; the
search path has its own budget and GitHub's 1000-result ceiling.

GitHub's search is a query language, and repeated `repo:` qualifiers are
OR-ed: a `repo:` typed in the search box would list another repository the
integration's token reaches, to anyone who may read the workshop. So what
the person typed is never syntax there — each text word is a quoted term,
a user or branch value with a space, quote or parenthesis is quoted — and
the search reads each node's repository and drops one that is not the
bound repository's.

The fakes apply every filter.

**A filter an integration cannot honour** is never ignored silently: the
adapter returns it in `Unapplied{filter, reason}` and the list answers it as
`warnings`, which the page shows above the list. The list is what the other
filters select. A user match of *none* on merge requests is such a filter.

**The old implicit "assigned to me" default is gone.** An empty search on a
remote tracker now has no assignee clause.

- **All** shows the workshop picker and the search box and nothing else:
  every ticket the integration's own scope (its configured JQL,
  repositories, projects, groups) covers, done included (the page sends
  `done=any`; the open/done control left the page, done is a view
  filter); merge requests open ones (the ticket's "open by default") of
  every repository of the workshop, where the page used to read the primary
  only. A person who wants the old list makes a "My tickets" view (assignee
  *me*, done open); none is seeded. A workshop's own Tickets tab is the same
  list as All.
- The tickets API keeps `done=open` when the parameter is absent, so other
  callers (the run start's work items, the terminal client, MCP tools) are
  unchanged.
- **tracker_query automations keep their behaviour, made explicit:**
  `Automation.Query` empty means the source's tickets assigned to its
  integration's account, and the watcher sends *assignee = me* for it. On
  the internal tracker that comes back as a warning and lists every ticket,
  as before. No automation starts polling everyone's tickets.

**Sub-tabs are `Tabs` in link mode**, not `Segmented` as `Tabs`' own
comment would have a view switch be: the tabs must be linkable
(`?view=`) and scroll horizontally on a phone.

**The picker overrides a view's workshop**, All included: on Merge
requests, All picked on a view that names a workshop is `?project=*`
(`EVERY_WORKSHOP`), since an absent `project` means "the view's". The
view's other filters still apply. A tab's link keeps only the workshop
picked (`?project=`): never the one shown for none, the first on Tickets
or a view's own, which would become a filter on the next tab. **Save as
view** sits on All once it has a search or a picked workshop and opens the
sheet with them; on Tickets the first workshop, shown when none is picked,
is not saved.

**A linked view lists nothing until the views are read**: a page opened on
`?view=` waits for the person's views, so the first read already carries
the view's workshop and filters. When the views cannot be read, the list's
place holds an error with a retry, never All. A view that is not there
lists All under a notice.

**A present parameter replaces the view's field, an empty one included**:
`?view=v&label=&q=` clears the view's labels and text. The MCP tools keep
that: an empty string, or an empty list, is a present empty parameter, and
null is no argument. The UI's API wrapper does the same: undefined is
absent, `''` and `[]` are sent (an empty list as one empty value, because
the generated query serializer leaves `[]` off).

**Label filters take labels with spaces**: their `TagInput` splits on
commas and line breaks only (`words`). A label typed is checked against
the integration's list only when that list covers what the view reads: on
Merge requests, the labels of every repository the view reads, of the
workshop it names; the page's workshop, standing in for any, only
suggests.

**View writes go one at a time** (`ViewStore`): a move asked while another
is in flight shows at once and is sent once the first answers, so a late
answer never puts back an older order; after the last, the list is what
the engine saved.

**A view's workshop or repository may be gone** (deleted, or a repository
renamed). The view is left as saved; the page falls back and says so: a
gone workshop reads the picker's workshop (or every one), and a workshop
that has no repository of the view's name is read as if the view named
none, every repository of it, with a notice naming the repository and
those workshops.

**Known limits.**

- GitHub's "reviewer" is `review-requested:`, which stops matching once the
  reviewer has reviewed; GitLab's `reviewer_username` keeps matching.
  GitHub's `review:approved` is its review decision, close to but not the
  same as `MRApproval`'s rule.
- GitLab has no list parameter for approval as `MRApproval` reads it (the
  rules met and someone approved). `approved=yes|no` sits behind a feature
  flag that gitlab.com leaves off, so the host answers every MR to it;
  `approved_by_ids=Any|None` is "anyone approved", and None would drop an
  MR one approval short of its rules. So the adapter reads the approvals of
  each MR the list returned, eight at a time, and keeps those that match:
  one request per listed MR (at most 300) when the filter is set, none
  otherwise. A failed read fails the list.
- GitLab issues of several types were once one list with the types kept in
  the engine; a sparse type then walked the whole source, page after page,
  for one page of results. Each type is now its own host-filtered list,
  merged like several scopes: a page reads a page or two of each list.
- GitLab's draft filter is sent as `wip=yes|no`, which every version
  takes; `draft=` (19.0) and `wip=` together are a 400.
- Jira Cloud matches a named assignee by account id; a display name may not
  match.

## Tests that hold it

- `internal/adapters/jira`: `TestJQLTicketFilter` (one case per filter,
  Example 1, `jql:` in parentheses, escaping), `TestJQL` (no assignee
  clause for an empty search).
- `internal/adapters/github`: `TestIssuesSearchFilterQualifiers` (status
  and done in one state qualifier; a contradiction is no search),
  `mrlist_test.go` (REST zero query, merged/closed split, Example 2's
  search string, mapping; typed text and values stay terms,
  `TestListMRsSearchKeepsToTheBoundRepository`),
  `TestListMRsPagesToThreeHundred`.
- `internal/adapters/gitlab`: `TestGitLabIssuesSearchFilterParams`,
  `TestGitLabIssuesSearchTypesAreOneListEach`,
  `TestGitLabIssuesSearchSparseTypesReadOnePageEach`,
  `TestGitLabIssuesSearchProject`, `TestGitLabIssuesSearchKeyHonoursTheFilter`,
  `TestGitLabIssuesSearchKeyWithinTheProject`,
  `TestGitLabIssuesSearchUnknownStatusesAndTypes`, `TestListMRsQueryPerFilter`,
  `TestListMRsApprovalIsReadPerMergeRequest` (mixed approved/unapproved).
- `internal/adapters/fake`: `TestSearchFilters`, `TestListMRsFilters`.
- `internal/engine/mrs`: `TestListResolvesMeThroughWhoami`,
  `TestListFailsWhenMeCannotBeResolved`.
- `internal/project/automation`: `TestEmptyQueryFiresOnlyOnMyIssues`.
- `internal/project/tickets/live_test.go`: list cache keys distinct for
  every filter field; the internal tracker's unapplied assignee and project.
- `internal/project/confstore/conftest/views.go` (Mem and Postgres; 16
  concurrent creates take distinct positions), `confstore/views_test.go`
  (validation), `pgstore` `TestViewsGoWithTheirUser`.
- `internal/httpapi`: the views routes, and the ticket and merge request
  lists with a view and with ad-hoc parameters;
  `TestMergeRequestListStaysInTheWorkshopRepository` (a viewer's `repo:`
  search on GitHub).
- cpui: `domain/view.test.ts`, `lib/views/*.test.ts`, the filter editors'
  and the lists' tests (`MergeRequestList.test.ts`: a repository the
  workshop no longer has), and the pages' (`routes/merge-requests` and
  `routes/tickets` `page.test.ts`: All over a view's workshop, Save as view,
  each kept through a reload; the tabs' links and what All saves after
  going through a view's tab).
