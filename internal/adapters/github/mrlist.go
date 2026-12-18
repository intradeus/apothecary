package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"apothecary/internal/ports/repoport"
)

// listMRsMax bounds a merge request list: three pages of 100, newest first.
const listMRsMax = 300

// ListMRs lists the pull requests the query selects, newest first, up to
// 300. A query of state and target only — the zero one the watcher and the
// stacked-on reads send included — stays on the REST pulls list (listPulls),
// so those reads keep the core rate budget; any other filter takes GraphQL
// search (searchPulls), whose qualifiers express them all. A user match
// with None (merge requests are never "unassigned" here), or a Me the
// caller did not resolve (engine/mrs resolves it through Whoami), is
// Unapplied and the list reads as if it were not set.
func (a *Adapter) ListMRs(ctx context.Context, q repoport.MRQuery) (repoport.MRList, error) {
	var unapplied []repoport.Unapplied
	for _, u := range []struct {
		filter string
		match  *repoport.UserMatch
	}{{repoport.FilterAssignee, &q.Assignee}, {repoport.FilterAuthor, &q.Author}, {repoport.FilterReviewer, &q.Reviewer}} {
		switch {
		case u.match.None:
			unapplied = append(unapplied, repoport.Unapplied{Filter: u.filter, Reason: "a merge request list cannot ask for no one"})
		case u.match.Me:
			unapplied = append(unapplied, repoport.Unapplied{Filter: u.filter, Reason: "@me was not resolved to a GitHub user"})
		default:
			continue
		}
		*u.match = repoport.UserMatch{}
	}
	q.Text = strings.TrimSpace(q.Text)
	var (
		mrs []repoport.MRInfo
		err error
	)
	if q.Assignee.IsZero() && q.Author.IsZero() && q.Reviewer.IsZero() && q.Draft == repoport.TriAny &&
		q.Approved == repoport.TriAny && len(q.Labels) == 0 && q.Text == "" {
		mrs, err = a.listPulls(ctx, q.State, q.Target)
	} else {
		mrs, err = a.searchPulls(ctx, q)
	}
	if err != nil {
		return repoport.MRList{}, err
	}
	return repoport.MRList{MRs: mrs, Unapplied: unapplied}, nil
}

// listPulls reads the REST pulls list by state and base. REST knows only
// open, closed and all, and its closed includes merged: for merged and
// closed the engine keeps the merged (merged_at set) or the unmerged ones —
// the host has no such parameter. The 300 bound counts the pulls read.
func (a *Adapter) listPulls(ctx context.Context, state repoport.MRStateFilter, target string) ([]repoport.MRInfo, error) {
	rest := "open"
	switch state {
	case repoport.MRListMerged, repoport.MRListClosed:
		rest = "closed"
	case repoport.MRListAny:
		rest = "all"
	}
	base := ""
	if target = strings.TrimSpace(target); target != "" {
		base = "&base=" + url.QueryEscape(target)
	}
	var out []repoport.MRInfo
	for page := 1; page <= listMRsMax/100; page++ {
		var ps []ghPull
		if _, err := a.api(ctx, http.MethodGet, fmt.Sprintf("%s/pulls?state=%s%s&sort=created&direction=desc&per_page=100&page=%d", a.repoPath(), rest, base, page), nil, &ps); err != nil {
			return nil, err
		}
		for i := range ps {
			m := ps[i].info()
			if (state == repoport.MRListMerged && m.State != repoport.MRMerged) || (state == repoport.MRListClosed && m.State != repoport.MRClosed) {
				continue
			}
			out = append(out, m)
		}
		if len(ps) < 100 {
			break
		}
	}
	return out, nil
}

const searchPullsQuery = `query($q:String!,$after:String){
  search(type:ISSUE,query:$q,first:100,after:$after){
    pageInfo{hasNextPage endCursor}
    nodes{... on PullRequest{number url title body state isDraft isCrossRepository reviewDecision
      repository{nameWithOwner}
      headRefName baseRefName headRefOid author{login}
      assignees(first:50){nodes{login}}
      reviewRequests(first:50){nodes{requestedReviewer{... on User{login}}}}
      labels(first:100){nodes{name}}}}}}`

// gqlPull is a search node: a pull request (the query is is:pr, so every
// node is one).
type gqlPull struct {
	Number            int     `json:"number"`
	URL               string  `json:"url"`
	Title             string  `json:"title"`
	Body              string  `json:"body"`
	State             string  `json:"state"`
	IsDraft           bool    `json:"isDraft"`
	IsCrossRepository bool    `json:"isCrossRepository"`
	ReviewDecision    *string `json:"reviewDecision"`
	Repository        struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	HeadRefOid  string `json:"headRefOid"`
	Author      *struct {
		Login string `json:"login"`
	} `json:"author"`
	Assignees struct {
		Nodes []ghLogin `json:"nodes"`
	} `json:"assignees"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *ghLogin `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Labels struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
}

// pullSearch is the search qualifiers for q over the bound repository,
// newest first. Closed is is:closed is:unmerged (GitHub's closed includes
// merged); reviewer is review-requested:, which stops matching once that
// reviewer has reviewed; approved is GitHub's review decision. What the
// caller typed — the text and every value — is search terms, never search
// syntax: a qualifier, OR or parenthesis in it would widen the repository
// and the filters above (repeated repo: qualifiers are OR-ed).
func (a *Adapter) pullSearch(q repoport.MRQuery) string {
	parts := []string{"repo:" + a.cfg.Locator, "is:pr"}
	switch q.State {
	case repoport.MRListOpen:
		parts = append(parts, "is:open")
	case repoport.MRListMerged:
		parts = append(parts, "is:merged")
	case repoport.MRListClosed:
		parts = append(parts, "is:closed", "is:unmerged")
	}
	if q.Assignee.Name != "" {
		parts = append(parts, "assignee:"+searchValue(q.Assignee.Name))
	}
	if q.Author.Name != "" {
		parts = append(parts, "author:"+searchValue(q.Author.Name))
	}
	if q.Reviewer.Name != "" {
		parts = append(parts, "review-requested:"+searchValue(q.Reviewer.Name))
	}
	switch q.Draft {
	case repoport.TriYes:
		parts = append(parts, "draft:true")
	case repoport.TriNo:
		parts = append(parts, "draft:false")
	}
	switch q.Approved {
	case repoport.TriYes:
		parts = append(parts, "review:approved")
	case repoport.TriNo:
		parts = append(parts, "-review:approved")
	}
	if t := strings.TrimSpace(q.Target); t != "" {
		parts = append(parts, "base:"+searchValue(t))
	}
	for _, l := range q.Labels {
		parts = append(parts, labelQualifier(l))
	}
	// Each word of the text is one quoted term; search has no escape for a
	// quote inside the quotes, so one is dropped.
	for _, w := range strings.Fields(strings.ReplaceAll(q.Text, `"`, " ")) {
		parts = append(parts, `"`+w+`"`)
	}
	return strings.Join(append(parts, "sort:created-desc"), " ")
}

// searchValue is a qualifier's value as one search term: as it is when it
// holds nothing search reads as syntax, else quoted (a quote inside dropped).
func searchValue(v string) string {
	v = strings.TrimSpace(v)
	if !strings.ContainsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`"()`, r) }) {
		return v
	}
	return `"` + strings.ReplaceAll(v, `"`, "") + `"`
}

// searchPulls runs the GraphQL search, paged to the 300 bound. Approved is
// the review decision: APPROVED is true, any other false; GitHub says null
// when the repository requires no review and none decided — false when the
// query asked about approval (it is not approved), nil otherwise (the list
// did not say). A node of another repository is dropped, whatever the
// query: the list is the bound repository's, and its numbers are this
// repository's merge requests.
func (a *Adapter) searchPulls(ctx context.Context, q repoport.MRQuery) ([]repoport.MRInfo, error) {
	vars := map[string]any{"q": a.pullSearch(q)}
	var out []repoport.MRInfo
	for page := 1; page <= listMRsMax/100; page++ {
		var data struct {
			Search struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []gqlPull `json:"nodes"`
			} `json:"search"`
		}
		if err := a.graphql(ctx, searchPullsQuery, vars, &data); err != nil {
			return nil, err
		}
		for _, p := range data.Search.Nodes {
			if p.Number == 0 || !strings.EqualFold(p.Repository.NameWithOwner, a.cfg.Locator) {
				continue
			}
			out = append(out, p.info(q.Approved != repoport.TriAny))
		}
		if !data.Search.PageInfo.HasNextPage {
			break
		}
		vars["after"] = data.Search.PageInfo.EndCursor
	}
	return out, nil
}

func (p *gqlPull) info(askedApproved bool) repoport.MRInfo {
	st := repoport.MROpen
	switch p.State {
	case "MERGED":
		st = repoport.MRMerged
	case "CLOSED":
		st = repoport.MRClosed
	}
	m := repoport.MRInfo{Ref: repoport.MRRef{IID: p.Number, URL: p.URL}, Title: p.Title, Body: p.Body,
		State: st, Draft: p.IsDraft, Source: p.HeadRefName, Target: p.BaseRefName, Head: p.HeadRefOid,
		HeadRef: fmt.Sprintf("refs/pull/%d/head", p.Number), Fork: p.IsCrossRepository}
	if p.Author != nil {
		m.Author = p.Author.Login
	}
	for _, u := range p.Assignees.Nodes {
		m.Assignees = append(m.Assignees, u.Login)
	}
	for _, r := range p.ReviewRequests.Nodes {
		if r.RequestedReviewer != nil && r.RequestedReviewer.Login != "" {
			m.Reviewers = append(m.Reviewers, r.RequestedReviewer.Login)
		}
	}
	for _, l := range p.Labels.Nodes {
		m.Labels = append(m.Labels, l.Name)
	}
	if p.ReviewDecision != nil || askedApproved {
		approved := p.ReviewDecision != nil && *p.ReviewDecision == "APPROVED"
		m.Approved = &approved
	}
	return m
}

// Labels lists the bound repository's labels (paged), sorted.
func (a *Adapter) Labels(ctx context.Context) ([]string, error) {
	out, err := labelNames(ctx, a, a.repoPath()+"/labels")
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// labelNames reads a repository's label list to its end.
func labelNames(ctx context.Context, a *Adapter, path string) ([]string, error) {
	rows, err := everyPage[struct {
		Name string `json:"name"`
	}](ctx, a, path)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out, nil
}

var _ repoport.LabelLister = (*Adapter)(nil)
