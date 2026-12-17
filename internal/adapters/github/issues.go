package github

// Issues adapts the ticketsource port — read side for a workshop's live
// ticket list, ticket pages and run starts, write side (trackerport.TicketWriter)
// for a flow's tracker actions — to GitHub Issues, reusing the repository
// host adapter's authenticated client. An issue's key is "owner/repo#123":
// GitHub has no site-wide key, so the repository is part of the identity.
// GitHub issues have two states (the integration's whole status list: open,
// closed), one type and no custom fields; what the write port cannot express
// is refused by name (Projects v2 columns are not reachable through the
// issue itself).

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
)

type IssuesConfig struct {
	BaseURL string
	Token   string
	// Repos narrows search to these "owner/repo" repositories (the Jira
	// adapter's JQL scope); empty searches everything the token sees. A
	// bare "#123" key resolves against the one repository listed.
	Repos []string
}

type Issues struct {
	a     *Adapter
	repos []string
}

func NewIssues(cfg IssuesConfig) *Issues {
	var repos []string
	for _, r := range cfg.Repos {
		if r = strings.TrimSuffix(strings.TrimSpace(r), ".git"); r != "" {
			repos = append(repos, r)
		}
	}
	return &Issues{a: New(Config{BaseURL: cfg.BaseURL, Token: cfg.Token}), repos: repos}
}

var issueKeyRe = regexp.MustCompile(`^(?:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+))?#?(\d+)$`)

// parseKey splits "owner/repo#123" (or "#123" / "123" with one configured
// repo) into its repository and number.
func (s *Issues) parseKey(key string) (repo string, n int, err error) {
	m := issueKeyRe.FindStringSubmatch(strings.TrimSpace(key))
	if m == nil {
		return "", 0, fmt.Errorf("github: issue key %q is not owner/repo#number", key)
	}
	repo = m[1]
	if repo == "" {
		if len(s.repos) != 1 {
			return "", 0, fmt.Errorf("github: issue key %q names no repository (use owner/repo#%s)", key, m[2])
		}
		repo = s.repos[0]
	}
	// A key names an issue of the source, never any repository the token
	// can read: a workshop's viewer reads the source with its owner's
	// token, and must not reach the owner's other repositories through it.
	if !s.holds(repo) {
		return "", 0, fmt.Errorf("github: %s is not a repository of this ticket source: %w", repo, trackerport.ErrTicketNotFound)
	}
	n, _ = strconv.Atoi(m[2])
	return repo, n, nil
}

// holds reports whether repo is one of the source's repositories; a source
// listing none holds every repository the token sees.
func (s *Issues) holds(repo string) bool {
	return len(s.repos) == 0 || slices.ContainsFunc(s.repos, func(r string) bool { return strings.EqualFold(r, repo) })
}

func issuePath(repo string, n int) string { return fmt.Sprintf("/repos/%s/issues/%d", repo, n) }

// Test verifies the token authenticates (GET /user).
func (s *Issues) Test(ctx context.Context) error {
	if s.a.cfg.Token == "" {
		return fmt.Errorf("github: no token configured")
	}
	var user struct {
		Login string `json:"login"`
	}
	_, err := s.a.api(ctx, http.MethodGet, "/user", nil, &user)
	return err
}

type issueJSON struct {
	// ID is the issue's numeric id, stable across a transfer (which moves
	// the key to another repository; GitHub redirects the old path).
	ID            int64  `json:"id"`
	Number        int    `json:"number"`
	Title         string `json:"title"`
	Body          string `json:"body"`
	HTMLURL       string `json:"html_url"`
	State         string `json:"state"`
	UpdatedAt     string `json:"updated_at"`
	RepositoryURL string `json:"repository_url"`
	PullRequest   *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
	Assignee *struct {
		Login string `json:"login"`
	} `json:"assignee"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Milestone *struct {
		Title  string `json:"title"`
		Number int    `json:"number"`
	} `json:"milestone"`
}

// repoOf recovers "owner/repo" from the issue's repository_url
// ("https://api.github.com/repos/owner/repo").
func repoOf(in issueJSON, fallback string) string {
	if i := strings.Index(in.RepositoryURL, "/repos/"); i >= 0 {
		return strings.Trim(in.RepositoryURL[i+len("/repos/"):], "/")
	}
	return fallback
}

func toTicket(in issueJSON, repo string) trackerport.SourceTicket {
	t := trackerport.SourceTicket{
		Key:      fmt.Sprintf("%s#%d", repo, in.Number),
		Title:    in.Title,
		Body:     strings.TrimSpace(in.Body),
		URL:      in.HTMLURL,
		Status:   in.State,
		StatusID: in.State,
		Done:     in.State == "closed",
		Type:     issueType.Name,
		TypeID:   issueType.ID,
	}
	if in.ID != 0 {
		t.RemoteID = strconv.FormatInt(in.ID, 10)
	}
	for _, l := range in.Labels {
		t.Labels = append(t.Labels, l.Name)
	}
	if in.Assignee != nil {
		t.Assignee = in.Assignee.Login
	}
	t.Updated = parseTime(in.UpdatedAt)
	return t
}

// parseTime reads GitHub's RFC 3339 timestamps; unparseable is zero.
func parseTime(s string) time.Time {
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}

// searchCap is the most results GitHub's search API serves for one query,
// however it is paged.
const searchCap = 1000

// Search runs GitHub's issue search over the configured repositories, one
// page (the cursor is the page number) at a time. An issue key looks the
// issue up directly — search has no exact-number qualifier, and "#5" as
// search text matches every issue that mentions it — and the hit is then
// checked against the filter here (keyHit). Anything else is a search whose
// qualifiers come from the filter (issueFilter) and the done filter,
// followed by the text; empty text is no text clause — nothing is implied
// (no "assigned to me" any more). Pull requests (which the issues API also
// returns) are dropped.
func (s *Issues) Search(ctx context.Context, sq trackerport.SearchQuery) (trackerport.SearchPage, error) {
	limit := sq.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	page := 1
	if sq.Cursor != "" {
		n, err := strconv.Atoi(sq.Cursor)
		if err != nil || n < 1 {
			return trackerport.SearchPage{}, fmt.Errorf("github: bad search cursor %q", sq.Cursor)
		}
		page = n
	}
	f := s.issueFilter(sq.Filter, sq.Done)
	query := strings.TrimSpace(sq.Text)
	if m := issueKeyRe.FindStringSubmatch(query); m != nil && page == 1 {
		// A short key ("#5", "5") names its issue in the one repository the
		// project filter narrowed to, as it does in a one-repository source.
		key := query
		if m[1] == "" && f.project != "" {
			key = f.project + "#" + m[2]
		}
		if it, repo, err := s.fetchIssue(ctx, key); err == nil {
			return s.keyHit(ctx, it, repo, f)
		}
	}
	if f.empty {
		return trackerport.SearchPage{Unapplied: f.unapplied}, nil
	}
	q := f.qualifiers()
	if query != "" {
		q += " " + query
	}
	var out struct {
		TotalCount int         `json:"total_count"`
		Items      []issueJSON `json:"items"`
	}
	p := fmt.Sprintf("/search/issues?q=%s&per_page=%d&page=%d&sort=updated&order=desc", url.QueryEscape(q), limit, page)
	if _, err := s.a.api(ctx, http.MethodGet, p, nil, &out); err != nil {
		return trackerport.SearchPage{}, err
	}
	res := trackerport.SearchPage{Unapplied: f.unapplied}
	me := "" // the token's login, asked once an Assignee Me result needs it
	for _, it := range out.Items {
		if it.PullRequest != nil {
			continue
		}
		// An issue of another repository is dropped, whatever the query:
		// the text is GitHub search syntax, and a repo: qualifier in it is
		// OR-ed with the source's own, which would read the owner's other
		// repositories with their token.
		repo := repoOf(it, "")
		if !s.holds(repo) {
			continue
		}
		// Text widens the filter the same way (a repo: or state: of its own
		// is OR-ed with the filter's), so with text each issue is checked
		// against the filter too: the filters AND, whatever was typed.
		if query != "" {
			if f.assignee.Me && me == "" {
				login, err := s.a.Whoami(ctx)
				if err != nil {
					return trackerport.SearchPage{}, err
				}
				me = login
			}
			if !f.matches(it, repo, me) {
				continue
			}
		}
		res.Tickets = append(res.Tickets, toTicket(it, repo))
	}
	if end := page * limit; len(out.Items) == limit && end < min(out.TotalCount, searchCap) {
		res.Next = strconv.Itoa(page + 1)
	}
	return res, nil
}

// keyHit is the page of an issue looked up by its key: the issue when it
// passes the filter, else none, with the filter's Unapplied either way.
// GitHub has no endpoint that checks one issue against search qualifiers,
// so the engine checks the fields search would have matched; Me is the
// token's login (Whoami), asked only when the filter holds it.
func (s *Issues) keyHit(ctx context.Context, it issueJSON, repo string, f issueFilter) (trackerport.SearchPage, error) {
	out := trackerport.SearchPage{Unapplied: f.unapplied}
	if f.empty {
		return out, nil
	}
	me := ""
	if f.assignee.Me {
		login, err := s.a.Whoami(ctx)
		if err != nil {
			return trackerport.SearchPage{}, err
		}
		me = login
	}
	if f.matches(it, repo, me) {
		out.Tickets = []trackerport.SourceTicket{toTicket(it, repo)}
	}
	return out, nil
}

// issueFilter is a ticket filter and a done filter as GitHub can apply
// them, worked out once for both a search (qualifiers) and a key lookup
// (matches):
//   - Project narrows the scope to that repository when it is one of the
//     source's (any "owner/name" when the source lists none — the token's
//     reach is its scope); another is Unapplied, the whole scope searched.
//   - Assignee: Me is GitHub's own @me, None no:assignee.
//   - Statuses are GitHub's fixed open/closed pair: one is a state, both
//     are every issue; a name that is neither is no GitHub status and
//     Unapplied. That state and done's are intersected into at most one
//     state qualifier (two are OR-ed by search); empty is a status that
//     contradicts done, which no issue matches.
//   - Types: an issue has the one type "issue", so a selection holding it
//     is every issue (no clause); one without it is Unapplied.
//   - Labels: one label:"x" each (all must be on the issue).
type issueFilter struct {
	scope     []string // the repositories searched; none is all the token sees
	project   string   // the one repository Project narrowed to, if it did
	assignee  repoport.UserMatch
	state     string // "open", "closed", or "" for either
	labels    []string
	unapplied []repoport.Unapplied
	empty     bool // nothing can match
}

func (s *Issues) issueFilter(f trackerport.TicketFilter, done trackerport.DoneFilter) issueFilter {
	out := issueFilter{scope: s.repos, assignee: f.Assignee}
	if p := strings.TrimSpace(f.Project); p != "" {
		if i := slices.IndexFunc(s.repos, func(r string) bool { return strings.EqualFold(r, p) }); i >= 0 {
			p = s.repos[i] // the source's own spelling
		}
		switch {
		case len(s.repos) == 0 && issueRepoRe.MatchString(p), slices.Contains(s.repos, p):
			out.scope, out.project = []string{p}, p
		default:
			out.unapplied = append(out.unapplied, repoport.Unapplied{Filter: repoport.FilterProject,
				Reason: fmt.Sprintf("%s is not a repository of this ticket source; every one of its repositories is searched", p)})
		}
	}
	var open, closed bool
	var other []string
	for _, st := range f.Statuses {
		switch {
		case strings.EqualFold(st, "open"):
			open = true
		case strings.EqualFold(st, "closed"):
			closed = true
		default:
			other = append(other, st)
		}
	}
	if len(other) > 0 {
		out.unapplied = append(out.unapplied, repoport.Unapplied{Filter: repoport.FilterStatus,
			Reason: fmt.Sprintf("GitHub issues are open or closed, never %s", strings.Join(other, ", "))})
	}
	if open != closed {
		out.state = "open"
		if closed {
			out.state = "closed"
		}
	}
	switch done {
	case trackerport.DoneOpen:
		out.empty = out.state == "closed"
		out.state = "open"
	case trackerport.DoneOnly:
		out.empty = out.state == "open"
		out.state = "closed"
	}
	if len(f.Types) > 0 && !slices.ContainsFunc(f.Types, func(t string) bool {
		return strings.EqualFold(t, issueType.ID) || strings.EqualFold(t, issueType.Name)
	}) {
		out.unapplied = append(out.unapplied, repoport.Unapplied{Filter: repoport.FilterType,
			Reason: fmt.Sprintf("GitHub issues have the one type %q, never %s", issueType.Name, strings.Join(f.Types, ", "))})
	}
	for _, l := range f.Labels {
		if l = strings.TrimSpace(l); l != "" {
			out.labels = append(out.labels, l)
		}
	}
	return out
}

// qualifiers is the search query of the filter, "is:issue" and the
// repository scope first. A login is one search term (searchValue): one
// holding a qualifier would widen the scope.
func (f issueFilter) qualifiers() string {
	q := "is:issue"
	for _, r := range f.scope {
		q += " repo:" + r
	}
	switch a := f.assignee; {
	case a.Me:
		q += " assignee:@me"
	case a.None:
		q += " no:assignee"
	case a.Name != "":
		q += " assignee:" + searchValue(strings.TrimPrefix(strings.TrimSpace(a.Name), "@"))
	}
	if f.state != "" {
		q += " state:" + f.state
	}
	for _, l := range f.labels {
		q += " " + labelQualifier(l)
	}
	return q
}

// matches reports whether the issue of repo passes the filter the way its
// search qualifiers would (logins and labels match without case, as on
// GitHub); me is the login Assignee Me stands for. What is Unapplied
// narrows nothing here either.
func (f issueFilter) matches(it issueJSON, repo, me string) bool {
	if f.empty || (f.project != "" && !strings.EqualFold(repo, f.project)) {
		return false
	}
	if f.state != "" && it.State != f.state {
		return false
	}
	// assignees is every assignee (assignee only the first), as search reads it.
	var logins []string
	for _, a := range it.Assignees {
		logins = append(logins, a.Login)
	}
	assigned := func(login string) bool {
		return slices.ContainsFunc(logins, func(l string) bool { return strings.EqualFold(l, login) })
	}
	switch a := f.assignee; {
	case a.Me:
		if !assigned(me) {
			return false
		}
	case a.None:
		if len(logins) > 0 {
			return false
		}
	case a.Name != "":
		if !assigned(strings.TrimPrefix(strings.TrimSpace(a.Name), "@")) {
			return false
		}
	}
	names := make([]string, len(it.Labels))
	for i, x := range it.Labels {
		names[i] = x.Name
	}
	for _, l := range f.labels {
		// As labelQualifier searches it: a quote inside the name is dropped.
		l = strings.ReplaceAll(l, `"`, "")
		if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, l) }) {
			return false
		}
	}
	return true
}

// issueRepoRe is an "owner/name" repository.
var issueRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// labelQualifier is label:"x"; search has no escape for a quote inside the
// quotes, so one is dropped.
func labelQualifier(l string) string {
	return `label:"` + strings.ReplaceAll(strings.TrimSpace(l), `"`, "") + `"`
}

// Labels lists the labels of the configured repositories (paged), each name
// once, sorted. A source listing no repository has none to list: labels
// belong to a repository.
func (s *Issues) Labels(ctx context.Context) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, r := range s.repos {
		names, err := labelNames(ctx, s.a, "/repos/"+r+"/labels")
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// Fetch returns one issue; a pull request behind the same number is
// refused. A transferred issue answers through GitHub's redirect, under its
// new key. 404 (no such issue, or the token cannot see it) and 410 (the
// issue was deleted) wrap trackerport.ErrTicketNotFound.
func (s *Issues) Fetch(ctx context.Context, key string) (trackerport.SourceTicket, error) {
	it, repo, err := s.fetchIssue(ctx, key)
	if err != nil {
		return trackerport.SourceTicket{}, err
	}
	return toTicket(it, repo), nil
}

// fetchIssue is Fetch's issue as GitHub returns it, and its repository.
func (s *Issues) fetchIssue(ctx context.Context, key string) (issueJSON, string, error) {
	repo, n, err := s.parseKey(key)
	if err != nil {
		return issueJSON{}, "", err
	}
	var it issueJSON
	if status, err := s.a.api(ctx, http.MethodGet, issuePath(repo, n), nil, &it); err != nil {
		if status == http.StatusNotFound || status == http.StatusGone {
			return issueJSON{}, "", fmt.Errorf("%w: %w", trackerport.ErrTicketNotFound, err)
		}
		return issueJSON{}, "", err
	}
	if it.PullRequest != nil {
		return issueJSON{}, "", fmt.Errorf("github: %s#%d is a pull request, not an issue", repo, n)
	}
	return it, repoOf(it, repo), nil
}

// issueType is the one type a GitHub issue has.
var issueType = trackerport.RemoteType{ID: "issue", Name: "Issue"}

// Statuses: an issue is open or closed — that is the whole list.
func (s *Issues) Statuses(context.Context) ([]trackerport.RemoteStatus, error) {
	return []trackerport.RemoteStatus{
		{ID: "open", Name: "Open", Category: trackerport.CategoryNew},
		{ID: "closed", Name: "Closed", Category: trackerport.CategoryDone},
	}, nil
}

// Types: GitHub issues have one type.
func (s *Issues) Types(context.Context) ([]trackerport.RemoteType, error) {
	return []trackerport.RemoteType{issueType}, nil
}

// OpenAttachment: GitHub issues carry no attachments as such (files in a
// body are plain URLs the agent can read), so there is never one to open.
func (s *Issues) OpenAttachment(context.Context, trackerport.SourceAttachment) (io.ReadCloser, error) {
	return nil, fmt.Errorf("github: issues have no attachments")
}

// --- write side (trackerport.TicketWriter) ------------------------------------------

var issueStates = []string{"open", "closed"}

// Transition: an issue is open or closed, nothing else. Anything else a flow
// asks for is unreachable, and the error says what is.
func (s *Issues) Transition(ctx context.Context, key, status string) error {
	repo, n, err := s.parseKey(key)
	if err != nil {
		return err
	}
	want := strings.ToLower(strings.TrimSpace(status))
	var it issueJSON
	if _, err := s.a.api(ctx, http.MethodGet, issuePath(repo, n), nil, &it); err != nil {
		return err
	}
	if want != "open" && want != "closed" {
		return &trackerport.ErrStatusUnreachable{Key: key, From: it.State, To: status, Reachable: issueStates}
	}
	if it.State == want {
		return nil
	}
	body := map[string]any{"state": want}
	if want == "closed" {
		body["state_reason"] = "completed"
	}
	_, err = s.a.api(ctx, http.MethodPatch, issuePath(repo, n), body, nil)
	return err
}

func (s *Issues) Comment(ctx context.Context, key, body string) error {
	repo, n, err := s.parseKey(key)
	if err != nil {
		return err
	}
	_, err = s.a.api(ctx, http.MethodPost, issuePath(repo, n)+"/comments", map[string]any{"body": body}, nil)
	return err
}

// ListComments lists the issue's comments, oldest first (GitHub's order),
// paging to exhaustion.
func (s *Issues) ListComments(ctx context.Context, key string) ([]trackerport.Comment, error) {
	repo, n, err := s.parseKey(key)
	if err != nil {
		return nil, err
	}
	var out []trackerport.Comment
	for page := 1; page < 100; page++ {
		var rows []struct {
			ID   int64 `json:"id"`
			User *struct {
				Login string `json:"login"`
			} `json:"user"`
			Body      string `json:"body"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
		}
		p := fmt.Sprintf("%s/comments?per_page=100&page=%d", issuePath(repo, n), page)
		if _, err := s.a.api(ctx, http.MethodGet, p, nil, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			c := trackerport.Comment{ID: strconv.FormatInt(r.ID, 10), Body: r.Body,
				Created: parseTime(r.CreatedAt), Updated: parseTime(r.UpdatedAt)}
			if r.User != nil {
				c.Author = r.User.Login
			}
			if c.Updated.IsZero() {
				c.Updated = c.Created
			}
			out = append(out, c)
		}
		if len(rows) < 100 {
			break
		}
	}
	return out, nil
}

// issueFields are the only writable "fields" an issue has.
var issueFields = []string{"labels", "assignees", "milestone"}

// SetFields writes labels (replacing the set), assignees or the milestone
// (by title). The engine's append mode merges before calling, so replacing
// is the right primitive here.
func (s *Issues) SetFields(ctx context.Context, key string, fields map[string]string) error {
	repo, n, err := s.parseKey(key)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	patch := map[string]any{}
	for _, name := range names {
		items := splitItems(fields[name])
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "labels":
			if items == nil {
				items = []string{}
			}
			patch["labels"] = items
		case "assignees":
			if items == nil {
				items = []string{}
			}
			patch["assignees"] = items
		case "milestone":
			title := strings.TrimSpace(fields[name])
			if title == "" {
				patch["milestone"] = nil
				continue
			}
			num, err := s.milestone(ctx, repo, title)
			if err != nil {
				return err
			}
			patch["milestone"] = num
		default:
			return &trackerport.ErrFieldUnsupported{Key: key, Field: name, Supported: issueFields}
		}
	}
	if len(patch) == 0 {
		return nil
	}
	_, err = s.a.api(ctx, http.MethodPatch, issuePath(repo, n), patch, nil)
	return err
}

// milestone resolves a milestone title to its number.
func (s *Issues) milestone(ctx context.Context, repo, title string) (int, error) {
	var rows []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	}
	if _, err := s.a.api(ctx, http.MethodGet, "/repos/"+repo+"/milestones?state=all&per_page=100", nil, &rows); err != nil {
		return 0, err
	}
	var titles []string
	for _, m := range rows {
		if strings.EqualFold(m.Title, title) {
			return m.Number, nil
		}
		titles = append(titles, m.Title)
	}
	return 0, &trackerport.ErrFieldUnknown{Key: repo, Field: "milestone " + title, Candidates: titles}
}

func (s *Issues) Fields(ctx context.Context, key string, names []string) (map[string]string, error) {
	repo, n, err := s.parseKey(key)
	if err != nil {
		return nil, err
	}
	var it issueJSON
	if _, err := s.a.api(ctx, http.MethodGet, issuePath(repo, n), nil, &it); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, name := range names {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "labels":
			var ls []string
			for _, l := range it.Labels {
				ls = append(ls, l.Name)
			}
			out[name] = strings.Join(ls, ", ")
		case "assignees":
			var as []string
			for _, a := range it.Assignees {
				as = append(as, a.Login)
			}
			out[name] = strings.Join(as, ", ")
		case "milestone":
			if it.Milestone != nil {
				out[name] = it.Milestone.Title
			} else {
				out[name] = ""
			}
		default:
			return nil, &trackerport.ErrFieldUnsupported{Key: key, Field: name, Supported: issueFields}
		}
	}
	return out, nil
}

// linkMarker is the invisible tag a link comment carries, so a re-entry
// finds the link it already posted instead of posting it again.
func linkMarker(u string) string { return "<!-- apothecary link=" + u + " -->" }

// AddLink posts the link as a comment (GitHub autolinks pull requests), once:
// an existing comment carrying the marker is the link already attached.
func (s *Issues) AddLink(ctx context.Context, key string, link trackerport.TicketLink) error {
	if strings.TrimSpace(link.URL) == "" {
		return fmt.Errorf("github: a link needs a URL")
	}
	existing, err := s.ListComments(ctx, key)
	if err != nil {
		return err
	}
	marker := linkMarker(link.URL)
	for _, c := range existing {
		if strings.Contains(c.Body, marker) {
			return nil
		}
	}
	title := strings.TrimSpace(link.Title)
	if title == "" {
		title = "Link"
	}
	return s.Comment(ctx, key, fmt.Sprintf("%s: %s\n\n%s", title, link.URL, marker))
}

// Attach uploads a file for a comment on the issue: GitHub keeps no files
// on an issue, so it goes where a pasted screenshot does — user-attachments,
// for the issue's repository (Adapter.uploadAttachment).
func (s *Issues) Attach(ctx context.Context, key, name, contentType string, data []byte) (repoport.Attachment, error) {
	repo, _, err := s.parseKey(key)
	if err != nil {
		return repoport.Attachment{}, err
	}
	return s.a.uploadAttachment(ctx, repo, name, contentType, data)
}

func splitItems(value string) []string {
	var out []string
	for part := range strings.SplitSeq(value, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var (
	_ trackerport.TicketSource   = (*Issues)(nil)
	_ trackerport.TicketWriter   = (*Issues)(nil)
	_ trackerport.TicketAttacher = (*Issues)(nil)
	_ trackerport.TicketMetadata = (*Issues)(nil)
	_ trackerport.TicketLabels   = (*Issues)(nil)
)
