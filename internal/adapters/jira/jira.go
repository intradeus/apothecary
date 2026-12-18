// Package jira adapts the TicketSource port to Jira's REST API (Cloud v3 and
// Data Center v2), with no vendor SDK and no Jira types across the port
// boundary. Auth is Basic email+API-token (Cloud) or Bearer PAT (Data Center,
// signalled by leaving the email empty).
//
// Two Jira-shaped details are absorbed here rather than leaking outward:
// descriptions arrive as ADF (Atlassian Document Format) JSON on v3 and as
// wiki markup on v2 — both become markdown (adf.go) — and the search endpoint
// moved from /search to /search/jql on Cloud, so search tries the new route
// and falls back to the old one for older deployments.
package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"apothecary/internal/platform/secrets"
	"apothecary/internal/platform/telemetry"
	"apothecary/internal/ports/trackerport"
)

type Config struct {
	// BaseURL is the site root ("https://acme.atlassian.net"), NOT the API
	// path — attachment download URLs the API hands back are absolute under
	// this host and are checked against it.
	BaseURL string
	// Email + Token = Cloud Basic auth. Email empty ⇒ Token is a Data Center
	// personal access token, sent as Bearer.
	Email string
	Token string
	// JQL narrows every search to the operator's scope ("project = PROJ");
	// empty searches the whole site the token can see.
	JQL string
	// APIVersion is "3" (Cloud, ADF descriptions) or "2" (Data Center).
	APIVersion string
}

type Client struct {
	cfg  Config
	http *http.Client

	// projects caches the keys a bare issue number is tried against; nil =
	// not looked up yet, empty = looked up and there is nothing to try.
	projMu   sync.Mutex
	projects []string

	// fieldList caches GET /field (fields.go) for the client's life.
	fieldMu   sync.Mutex
	fieldList []fieldJSON
}

func New(cfg Config) *Client {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.Email = strings.TrimSpace(cfg.Email)
	// A token pasted from a browser easily carries a trailing newline or a
	// stray space; both produce an unexplained 401.
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.APIVersion == "" {
		cfg.APIVersion = "3"
	}
	return &Client{cfg: cfg, http: &http.Client{Transport: telemetry.HTTPTransport(http.DefaultTransport), Timeout: 30 * time.Second}}
}

// isCloud reports an Atlassian-hosted site. Cloud REJECTS a bearer API token
// ("Client must be authenticated to access this resource"), which is the same
// 401 body a wrong password gives — so the deployment is detected from the
// host and the mismatch named before it can masquerade as a bad credential.
func (c *Client) isCloud() bool {
	host := c.cfg.BaseURL
	if u, err := url.Parse(c.cfg.BaseURL); err == nil && u.Host != "" {
		host = u.Host
	}
	host = strings.ToLower(host)
	return strings.HasSuffix(host, ".atlassian.net") || strings.HasSuffix(host, ".jira.com")
}

// credentialMismatch names a configuration that CANNOT authenticate, before a
// request is spent on it. Only the certain case lives here: an *.atlassian.net
// host with no email. Everything else is a guess (Cloud supports custom
// domains, so a non-atlassian.net host proves nothing) and belongs in the
// 401 hint instead.
func (c *Client) credentialMismatch() string {
	if c.isCloud() && c.cfg.Email == "" {
		return "jira: this is a Jira Cloud site, which needs the ACCOUNT EMAIL alongside the API token — the two are sent as basic auth. " +
			"With the email empty the token goes out as a bearer token, which only Data Center accepts, and Cloud answers " +
			`401 "Client must be authenticated to access this resource". Fill in the email of the account that created the token.`
	}
	return ""
}

// hint401 is what to check when the credential was plausible but Jira refused
// it. Jira's own 401 body is the same generic sentence for every cause, so it
// diagnoses nothing on its own.
func (c *Client) hint401() string {
	var h []string
	if c.cfg.Email == "" {
		h = append(h, "the account email is empty, so the token was sent as a BEARER token (Data Center style) — a Jira Cloud site on a custom domain still needs email + token")
	} else {
		h = append(h, "the email must be the login of the account that created the token (an account id or display name will not do)")
	}
	h = append(h,
		"a token created WITH SCOPES is only accepted on Atlassian's api.atlassian.com gateway, not on your site URL — for this integration create an UNSCOPED API token",
		"the token must be pasted whole and un-expired (Atlassian shows it once; re-create it if unsure)",
		`the site URL must be the root ("https://acme.atlassian.net"), with no /rest/... path`,
	)
	if !c.isCloud() && c.cfg.APIVersion == "3" {
		h = append(h, "self-hosted Jira (Data Center/Server) serves REST API v2, not v3 — set the API version to 2")
	}
	return "check: " + strings.Join(h, "; ") + "."
}

func (c *Client) apiBase() string { return "/rest/api/" + c.cfg.APIVersion }

// authorize applies the configured credential. Basic for Cloud (email + API
// token), Bearer for a Data Center PAT.
func (c *Client) authorize(req *http.Request) {
	if c.cfg.Token == "" {
		return
	}
	if c.cfg.Email != "" {
		enc := base64.StdEncoding.EncodeToString([]byte(c.cfg.Email + ":" + c.cfg.Token))
		req.Header.Set("Authorization", "Basic "+enc)
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
}

// api performs one authenticated JSON call; out may be nil. The status is
// returned alongside the error so callers can branch on it (the search
// endpoint's 404/410 fallback).
func (c *Client) api(ctx context.Context, method, path string, body, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, rd)
	if err != nil {
		return 0, err
	}
	c.authorize(req)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusTooManyRequests {
		return resp.StatusCode, &trackerport.ErrRateLimited{Tracker: "jira " + method + " " + path,
			Detail:     fmt.Sprintf("%d: %s", resp.StatusCode, errText(data)),
			RetryAfter: trackerport.RetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("jira %s %s: %d: %s", method, path, resp.StatusCode, errText(data))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("jira %s %s: decode: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// Test verifies the credential authenticates (GET /myself).
func (c *Client) Test(ctx context.Context) error {
	if c.cfg.BaseURL == "" {
		return fmt.Errorf("jira: no base URL configured")
	}
	if c.cfg.Token == "" {
		return fmt.Errorf("jira: no API token configured")
	}
	if msg := c.credentialMismatch(); msg != "" {
		return errors.New(msg)
	}
	var me struct {
		DisplayName string `json:"displayName"`
	}
	status, err := c.api(ctx, http.MethodGet, c.apiBase()+"/myself", nil, &me)
	if err != nil {
		if status == http.StatusUnauthorized {
			return fmt.Errorf("%w — %s", err, c.hint401())
		}
		return err
	}
	return nil
}

// issueFields is the field set search and fetch request. Asking explicitly
// matters: the new /search/jql endpoint returns only the id + key unless
// fields are named. The status comes with its statusCategory (Done).
const issueFields = "summary,description,status,issuetype,assignee,updated,labels"

type issueJSON struct {
	// ID is the numeric issue id: stable across a project move, where the
	// key is not.
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Summary     string          `json:"summary"`
		Description json.RawMessage `json:"description"`
		Updated     string          `json:"updated"`
		Labels      []string        `json:"labels"`
		Status      struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			StatusCategory struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"status"`
		IssueType struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"issuetype"`
		Assignee struct {
			DisplayName string `json:"displayName"`
		} `json:"assignee"`
		Attachment []struct {
			// id is a string on Cloud and a number on some Data Center
			// versions; decode it loosely and normalize (itoa).
			ID       any    `json:"id"`
			Filename string `json:"filename"`
			MimeType string `json:"mimeType"`
			Size     int64  `json:"size"`
			Content  string `json:"content"`
		} `json:"attachment"`
	} `json:"fields"`
}

func (c *Client) toTicket(in issueJSON) trackerport.SourceTicket {
	t := trackerport.SourceTicket{
		RemoteID: in.ID,
		Key:      in.Key,
		Title:    in.Fields.Summary,
		Body:     ToMarkdown(in.Fields.Description),
		URL:      c.cfg.BaseURL + "/browse/" + in.Key,
		Status:   in.Fields.Status.Name,
		StatusID: in.Fields.Status.ID,
		Done:     trackerport.StatusCategory(in.Fields.Status.StatusCategory.Key) == trackerport.CategoryDone,
		Type:     in.Fields.IssueType.Name,
		TypeID:   in.Fields.IssueType.ID,
		Labels:   in.Fields.Labels,
		Assignee: in.Fields.Assignee.DisplayName,
		Updated:  parseTime(in.Fields.Updated),
	}
	for _, a := range in.Fields.Attachment {
		t.Attachments = append(t.Attachments, trackerport.SourceAttachment{
			ID: itoa(a.ID), Filename: a.Filename, Mime: a.MimeType, Size: a.Size, URL: a.Content,
		})
	}
	return t
}

// parseTime reads a Jira timestamp: "2026-07-31T10:04:00.000+0200" — RFC3339
// with no colon in the offset, so it needs its own layout. Unparseable is
// the zero time.
func parseTime(s string) time.Time {
	if ts, err := time.Parse("2006-01-02T15:04:05.999-0700", s); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}

// Search runs the JQL derived from the operator's free text, done filter and
// ticket filter (see JQL) and returns one page of the matching issues, most
// recently updated first. Every ticket filter is expressible in JQL, so the
// page never reports one Unapplied.
//
// A BARE ISSUE NUMBER ("2624") is resolved first, the way Jira's own quick
// search does it: JQL has no way to match a key by its number half, so the
// candidate keys are built from the filter's project, else the project(s)
// in scope, and looked up directly (numberHits). Those lead the first page;
// whatever the text search also finds follows. Under a ticket filter the
// hits are re-checked through JQL (`key in (…)` is safe there: every key in
// it exists), since only Jira can tell whether an issue is assigned to
// currentUser().
func (c *Client) Search(ctx context.Context, q trackerport.SearchQuery) (trackerport.SearchPage, error) {
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	var page trackerport.SearchPage
	if n := issueNumber(q.Text); n != "" && q.Cursor == "" {
		page.Tickets = c.numberHits(ctx, n, q)
	}
	issues, next, err := c.search(ctx, c.JQL(q), q.Cursor, limit)
	if err != nil {
		// A number that already resolved to a real issue is a good answer on
		// its own; don't discard it because the text half failed.
		if len(page.Tickets) > 0 {
			return page, nil
		}
		return trackerport.SearchPage{}, err
	}
	seen := map[string]bool{}
	for _, t := range page.Tickets {
		seen[t.Key] = true
	}
	for _, i := range issues {
		if seen[i.Key] {
			continue
		}
		page.Tickets = append(page.Tickets, c.toTicket(i))
	}
	page.Next = next
	return page, nil
}

// doneMatches reports whether a ticket's done state passes the filter.
func doneMatches(f trackerport.DoneFilter, done bool) bool {
	switch f {
	case trackerport.DoneOpen:
		return !done
	case trackerport.DoneOnly:
		return done
	}
	return true
}

// numberHits is byNumber narrowed to the query's done and ticket filters.
// The candidate projects are the filter's own project when it names one by
// its key (a view scoped to a project outside the recent ones still finds
// its tickets by number), else the ones in scope (scopeProjects). The done
// state is on the fetched issue; a ticket filter — the project's included,
// with the configured filter ANDed by buildJQL — is re-asked of Jira, and a
// failure there drops the hits (best-effort, like byNumber).
func (c *Client) numberHits(ctx context.Context, number string, q trackerport.SearchQuery) []trackerport.SourceTicket {
	var projects []string
	if p := strings.TrimSpace(q.Filter.Project); projectKeyRe.MatchString(p) {
		projects = []string{strings.ToUpper(p)}
	} else {
		projects = c.scopeProjects(ctx)
	}
	hits := c.byNumber(ctx, projects, number)
	if len(hits) == 0 {
		return nil
	}
	if len(filterClauses(q.Filter)) == 0 {
		var out []trackerport.SourceTicket
		for _, t := range hits {
			if doneMatches(q.Done, t.Done) {
				out = append(out, t)
			}
		}
		return out
	}
	keys := make([]string, len(hits))
	for i, t := range hits {
		keys[i] = quoteJQL(t.Key)
	}
	issues, _, err := c.search(ctx, c.buildJQL("key in ("+strings.Join(keys, ", ")+")", q.Done, q.Filter), "", len(hits))
	if err != nil {
		return nil
	}
	keep := map[string]bool{}
	for _, i := range issues {
		keep[i.Key] = true
	}
	var out []trackerport.SourceTicket
	for _, t := range hits {
		if keep[t.Key] {
			out = append(out, t)
		}
	}
	return out
}

// Search cursors name the endpoint that answered the previous page: the
// current one pages by token, the classic one by offset.
const (
	cursorToken = "t:"
	cursorStart = "s:"
)

// search runs one JQL query for a page of up to limit issues, and returns
// the cursor of the next page ("" on the last). Cloud's current endpoint
// first; older deployments (and Data Center) answer 404 or 410 there, so a
// first page falls back to the classic one rather than reporting a missing
// route as a search failure. A later page stays on the endpoint that served
// its cursor.
func (c *Client) search(ctx context.Context, jql, cursor string, limit int) ([]issueJSON, string, error) {
	fields := strings.Split(issueFields, ",")
	start := 0
	switch {
	case cursor == "" || strings.HasPrefix(cursor, cursorToken):
		body := map[string]any{"jql": jql, "maxResults": limit, "fields": fields}
		if token := strings.TrimPrefix(cursor, cursorToken); token != "" {
			body["nextPageToken"] = token
		}
		var out struct {
			Issues        []issueJSON `json:"issues"`
			NextPageToken string      `json:"nextPageToken"`
			IsLast        bool        `json:"isLast"`
		}
		status, err := c.api(ctx, http.MethodPost, c.apiBase()+"/search/jql", body, &out)
		if err == nil {
			next := ""
			if out.NextPageToken != "" && !out.IsLast {
				next = cursorToken + out.NextPageToken
			}
			return out.Issues, next, nil
		}
		if cursor != "" || (status != http.StatusNotFound && status != http.StatusGone &&
			status != http.StatusMethodNotAllowed) {
			return nil, "", err
		}
	case strings.HasPrefix(cursor, cursorStart):
		n, err := strconv.Atoi(strings.TrimPrefix(cursor, cursorStart))
		if err != nil || n < 0 {
			return nil, "", fmt.Errorf("jira: bad search cursor %q", cursor)
		}
		start = n
	default:
		return nil, "", fmt.Errorf("jira: bad search cursor %q", cursor)
	}
	var out struct {
		Issues []issueJSON `json:"issues"`
		Total  int         `json:"total"`
	}
	p := fmt.Sprintf("%s/search?jql=%s&startAt=%d&maxResults=%d&fields=%s",
		c.apiBase(), url.QueryEscape(jql), start, limit, url.QueryEscape(issueFields))
	if _, err := c.api(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, "", err
	}
	next := ""
	if end := start + len(out.Issues); len(out.Issues) > 0 && end < out.Total {
		next = cursorStart + strconv.Itoa(end)
	}
	return out.Issues, next, nil
}

var looseKeyRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)[\s_-]+([0-9]+)$`)

// normalizeQuery repairs the ways a key gets typed in practice — "proj 2624",
// "PROJ_2624", "PROJ - 2624" all mean PROJ-2624 — so they take the exact-key
// path instead of falling through to a text search that cannot match a key.
func normalizeQuery(q string) string {
	q = strings.TrimSpace(q)
	q = strings.TrimPrefix(q, "#")
	if strings.HasPrefix(q, "jql:") {
		return q
	}
	if m := looseKeyRe.FindStringSubmatch(q); m != nil {
		return m[1] + "-" + m[2]
	}
	return q
}

// issueNumber extracts a query that is nothing but an issue number ("2624",
// "#2624") — the bare-number case Jira's own quick search resolves against
// your projects. "" for anything else, including a full key, which JQL
// already looks up exactly.
func issueNumber(query string) string {
	q := normalizeQuery(query)
	if q == "" || strings.TrimLeft(q, "0123456789") != "" {
		return ""
	}
	return q
}

// byNumber resolves a bare issue number against the candidate projects. JQL
// cannot match a key by its number half, and `key in (…)` errors outright on a
// key that doesn't exist — so each candidate is fetched directly and a 404 is
// simply "not that project". Best-effort: errors yield no hits rather than
// failing the search the operator asked for.
func (c *Client) byNumber(ctx context.Context, projects []string, number string) []trackerport.SourceTicket {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		hits = make([]trackerport.SourceTicket, len(projects))
		sem  = make(chan struct{}, 4)
	)
	for i, p := range projects {
		wg.Add(1)
		go func(i int, key string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if t, err := c.Fetch(ctx, key+"-"+number); err == nil {
				mu.Lock()
				hits[i] = t
				mu.Unlock()
			}
		}(i, p)
	}
	wg.Wait()
	// Keep the candidate order (configured filter first, then most recently
	// active project) rather than whichever request finished first.
	out := make([]trackerport.SourceTicket, 0, len(hits))
	for _, t := range hits {
		if t.Key != "" {
			out = append(out, t)
		}
	}
	return out
}

// scopeProjects lists the project keys a bare number could belong to: the ones
// named by the configured filter if it names any (no request needed), else the
// most recently active projects the account can see, fetched once and cached.
func (c *Client) scopeProjects(ctx context.Context) []string {
	if keys := projectKeysFromJQL(c.cfg.JQL); len(keys) > 0 {
		return keys
	}
	c.projMu.Lock()
	defer c.projMu.Unlock()
	if c.projects != nil {
		return c.projects
	}
	c.projects = []string{} // negative-cache: don't re-probe on every keystroke
	var out struct {
		Values []struct {
			Key string `json:"key"`
		} `json:"values"`
	}
	// Cloud + recent DC: a paged search ordered by activity. Older DC serves
	// the unpaged /project, which decodes as a bare array.
	p := c.apiBase() + "/project/search?maxResults=" + strconv.Itoa(maxNumberProbes) + "&orderBy=lastIssueUpdatedTime"
	if _, err := c.api(ctx, http.MethodGet, p, nil, &out); err != nil {
		var all []struct {
			Key string `json:"key"`
		}
		if _, err := c.api(ctx, http.MethodGet, c.apiBase()+"/project", nil, &all); err != nil {
			return c.projects
		}
		for _, v := range all {
			out.Values = append(out.Values, v)
		}
	}
	for _, v := range out.Values {
		if v.Key != "" && len(c.projects) < maxNumberProbes {
			c.projects = append(c.projects, v.Key)
		}
	}
	return c.projects
}

// maxNumberProbes caps how many projects a bare number is tried against — one
// GET each, so this is the latency budget of an interactive search box.
const maxNumberProbes = 8

// projectKeyRe is a Jira project key ("ABC", "ZED_2"), as a key's first half.
var projectKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

var (
	projectEqRe = regexp.MustCompile(`(?i)\bproject\s*=\s*"?([A-Za-z][A-Za-z0-9_]*)"?`)
	projectInRe = regexp.MustCompile(`(?i)\bproject\s+in\s*\(([^)]*)\)`)
)

// projectKeysFromJQL pulls the project keys out of the configured scope filter
// (`project = PROJ`, `project in (A, B)`), so a site with a filter never needs
// the project-listing request.
func projectKeysFromJQL(jql string) []string {
	var keys []string
	add := func(s string) {
		s = strings.Trim(strings.TrimSpace(s), `"'`)
		if s != "" && !strings.EqualFold(s, "currentUser()") {
			keys = append(keys, strings.ToUpper(s))
		}
	}
	for _, m := range projectEqRe.FindAllStringSubmatch(jql, -1) {
		add(m[1])
	}
	for _, m := range projectInRe.FindAllStringSubmatch(jql, -1) {
		for part := range strings.SplitSeq(m[1], ",") {
			add(part)
		}
	}
	return keys
}

// Fetch returns one issue with its attachment metadata. key may be the
// issue key or its numeric id (/issue/{idOrKey}); the answer carries the
// CURRENT key, so a fetch by id after a project move learns the new one. A
// 404 wraps trackerport.ErrTicketNotFound.
func (c *Client) Fetch(ctx context.Context, key string) (trackerport.SourceTicket, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return trackerport.SourceTicket{}, fmt.Errorf("jira: no issue key given")
	}
	if err := c.inScope(key); err != nil {
		return trackerport.SourceTicket{}, err
	}
	var issue issueJSON
	p := fmt.Sprintf("%s/issue/%s?fields=%s,attachment", c.apiBase(), url.PathEscape(key), issueFields)
	if status, err := c.api(ctx, http.MethodGet, p, nil, &issue); err != nil {
		if status == http.StatusNotFound {
			return trackerport.SourceTicket{}, fmt.Errorf("%w: %w", trackerport.ErrTicketNotFound, err)
		}
		return trackerport.SourceTicket{}, err
	}
	if issue.Key == "" {
		issue.Key = key
	}
	if err := c.inScope(issue.Key); err != nil {
		return trackerport.SourceTicket{}, err
	}
	return c.toTicket(issue), nil
}

// FetchByRemoteID is Fetch by the issue's numeric id, which survives a
// project move: Jira serves /issue/{id} under the issue's current key. A
// non-numeric id is no issue's (ErrTicketNotFound), so a key passed by
// mistake is never read as one.
func (c *Client) FetchByRemoteID(ctx context.Context, remoteID string) (trackerport.SourceTicket, error) {
	remoteID = strings.TrimSpace(remoteID)
	if remoteID == "" || strings.Trim(remoteID, "0123456789") != "" {
		return trackerport.SourceTicket{}, fmt.Errorf("jira: issue id %q: %w", remoteID, trackerport.ErrTicketNotFound)
	}
	return c.Fetch(ctx, remoteID)
}

// OpenAttachment streams an attachment's bytes. The URL comes from Jira's own
// response, but it is re-checked against the configured site before the
// credential is attached — a tracker must not be able to aim an authenticated
// engine request at an arbitrary host.
func (c *Client) OpenAttachment(ctx context.Context, a trackerport.SourceAttachment) (io.ReadCloser, error) {
	if a.URL == "" {
		return nil, fmt.Errorf("jira: attachment %s has no content URL", a.Filename)
	}
	u, err := url.Parse(a.URL)
	if err != nil {
		return nil, fmt.Errorf("jira: attachment %s: %w", a.Filename, secrets.ScrubURL(err))
	}
	base, err := url.Parse(c.cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if !u.IsAbs() {
		u = base.ResolveReference(u)
	}
	if !strings.EqualFold(u.Host, base.Host) {
		return nil, fmt.Errorf("jira: attachment %s points outside %s (%s) — refusing to send credentials there",
			a.Filename, base.Host, u.Host)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, secrets.ScrubURL(err)
	}
	c.authorize(req)
	// Cloud answers with a redirect to a pre-signed media host; Go drops the
	// Authorization header on the cross-host hop, which is exactly right.
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, secrets.ScrubURL(err)
	}
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		return nil, fmt.Errorf("jira: download %s: %d: %s", a.Filename, resp.StatusCode, errText(data))
	}
	return resp.Body, nil
}

var issueKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)

// JQL turns a search query into JQL, scoped by the configured filter. The
// free text becomes one clause:
//   - an issue key ("PROJ-123") looks that issue up directly;
//   - a "jql:" prefix passes the rest through verbatim (the power-user hatch);
//   - anything else is a text search;
//   - empty adds no clause at all — there is no implicit "assigned to me";
//     that is the explicit Filter.Assignee Me now.
//
// The done filter is ANDed on as a statusCategory clause and each ticket
// filter as its own clause (see filterClauses). An ORDER BY is kept at the
// end (the written one, else the configured filter's) or appended.
func (c *Client) JQL(q trackerport.SearchQuery) string {
	query := normalizeQuery(q.Text)
	var clause string
	switch {
	case query == "": // no text clause
	case issueKeyRe.MatchString(query):
		clause = "key = " + quoteJQL(strings.ToUpper(query))
	default:
		if raw, ok := strings.CutPrefix(query, "jql:"); ok {
			clause = strings.TrimSpace(raw)
			break
		}
		clause = "text ~ " + quoteJQL(query+"*")
	}
	return c.buildJQL(clause, q.Done, q.Filter)
}

// buildJQL ANDs the configured filter, a text clause, the done clause and
// the ticket filter's clauses. The configured filter and the text clause are
// written JQL — either may hold an OR — so each is parenthesized once it has
// company; the generated clauses are single comparisons and stand bare.
func (c *Client) buildJQL(clause string, done trackerport.DoneFilter, f trackerport.TicketFilter) string {
	filter, filterOrder := splitOrderBy(c.cfg.JQL)
	clause, order := splitOrderBy(clause)
	if order == "" {
		order = filterOrder
	}
	if order == "" {
		order = "ORDER BY updated DESC"
	}
	var written, generated []string
	for _, p := range []string{filter, clause} {
		if p != "" {
			written = append(written, p)
		}
	}
	if d := doneClause(done); d != "" {
		generated = append(generated, d)
	}
	generated = append(generated, filterClauses(f)...)
	var parts []string
	if len(written)+len(generated) == 1 {
		parts = append(written, generated...)
	} else {
		for _, w := range written {
			parts = append(parts, "("+w+")")
		}
		parts = append(parts, generated...)
	}
	if len(parts) == 0 {
		return order
	}
	return strings.Join(parts, " AND ") + " " + order
}

// doneClause is the JQL for a done filter; "" for any.
func doneClause(f trackerport.DoneFilter) string {
	switch f {
	case trackerport.DoneOpen:
		return "statusCategory != Done"
	case trackerport.DoneOnly:
		return "statusCategory = Done"
	}
	return ""
}

// filterClauses renders a ticket filter as JQL comparisons, one per set
// field and one per label (labels are all-of), every value a quoted string
// literal. Me is Jira's own currentUser(); a named assignee goes through as
// written (Cloud matches an accountId there, a display name may not).
// Blank list entries are skipped.
func filterClauses(f trackerport.TicketFilter) []string {
	var out []string
	if p := strings.TrimSpace(f.Project); p != "" {
		out = append(out, "project = "+quoteJQL(p))
	}
	switch a := f.Assignee; {
	case a.Me:
		out = append(out, "assignee = currentUser()")
	case a.None:
		out = append(out, "assignee is EMPTY")
	case strings.TrimSpace(a.Name) != "":
		out = append(out, "assignee = "+quoteJQL(strings.TrimSpace(a.Name)))
	}
	if l := quoteList(f.Statuses); l != "" {
		out = append(out, "status in ("+l+")")
	}
	if l := quoteList(f.Types); l != "" {
		out = append(out, "issuetype in ("+l+")")
	}
	for _, l := range f.Labels {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, "labels = "+quoteJQL(l))
		}
	}
	return out
}

// quoteList renders the non-blank values as a comma-separated list of JQL
// string literals; "" when there are none.
func quoteList(vs []string) string {
	var q []string
	for _, v := range vs {
		if v = strings.TrimSpace(v); v != "" {
			q = append(q, quoteJQL(v))
		}
	}
	return strings.Join(q, ", ")
}

// orderByRe finds a JQL ORDER BY once string literals are blanked out.
var orderByRe = regexp.MustCompile(`(?i)\border\s+by\b`)

// splitOrderBy splits JQL into its condition and its ORDER BY ("" for
// none), so the condition can be ANDed with others and the order kept last.
// Text inside a string literal is never an ORDER BY.
func splitOrderBy(jql string) (where, order string) {
	jql = strings.TrimSpace(jql)
	masked := jqlStringRe.ReplaceAllStringFunc(jql, func(s string) string { return strings.Repeat(" ", len(s)) })
	loc := orderByRe.FindStringIndex(masked)
	if loc == nil {
		return jql, ""
	}
	return strings.TrimSpace(jql[:loc[0]]), strings.TrimSpace(jql[loc[0]:])
}

// jqlStringRe matches a JQL string literal: text inside one is never syntax.
var jqlStringRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)

// quoteJQL renders a JQL string literal, escaping the two characters that can
// break out of one.
func quoteJQL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// errText pulls Jira's own message out of an error body: it answers
// {"errorMessages":[…],"errors":{…}} on most failures and HTML on a few.
func errText(data []byte) string {
	var body struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
		Message       string            `json:"message"`
	}
	if err := json.Unmarshal(data, &body); err == nil {
		var parts []string
		parts = append(parts, body.ErrorMessages...)
		for k, v := range body.Errors {
			parts = append(parts, k+": "+v)
		}
		if body.Message != "" {
			parts = append(parts, body.Message)
		}
		if len(parts) > 0 {
			return truncate(strings.Join(parts, "; "), 300)
		}
	}
	return truncate(strings.TrimSpace(string(data)), 300)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// itoa keeps the attachment id readable when Jira returns it as a number.
func itoa(v any) string {
	switch n := v.(type) {
	case string:
		return n
	case float64:
		return strconv.FormatInt(int64(n), 10)
	}
	return ""
}

// Statuses lists every workflow status the site has (GET /status), each
// with its statusCategory key — new, indeterminate or done; Jira's
// "undefined" category (and none) is unknown.
func (c *Client) Statuses(ctx context.Context) ([]trackerport.RemoteStatus, error) {
	var list []struct {
		ID             any    `json:"id"`
		Name           string `json:"name"`
		StatusCategory struct {
			Key string `json:"key"`
		} `json:"statusCategory"`
	}
	if _, err := c.api(ctx, http.MethodGet, c.apiBase()+"/status", nil, &list); err != nil {
		return nil, err
	}
	out := make([]trackerport.RemoteStatus, 0, len(list))
	for _, s := range list {
		st := trackerport.RemoteStatus{ID: itoa(s.ID), Name: s.Name}
		switch cat := trackerport.StatusCategory(s.StatusCategory.Key); cat {
		case trackerport.CategoryNew, trackerport.CategoryIndeterminate, trackerport.CategoryDone:
			st.Category = cat
		}
		out = append(out, st)
	}
	return out, nil
}

// Types lists every issue type the site has (GET /issuetype), sub-task
// types included: a sub-task can be imported like any issue.
func (c *Client) Types(ctx context.Context) ([]trackerport.RemoteType, error) {
	var list []struct {
		ID   any    `json:"id"`
		Name string `json:"name"`
	}
	if _, err := c.api(ctx, http.MethodGet, c.apiBase()+"/issuetype", nil, &list); err != nil {
		return nil, err
	}
	out := make([]trackerport.RemoteType, 0, len(list))
	for _, t := range list {
		out = append(out, trackerport.RemoteType{ID: itoa(t.ID), Name: t.Name})
	}
	return out, nil
}

// labelPages bounds Labels: a site with more than labelPages × labelPageSize
// labels gets the first ones rather than an unbounded walk.
const (
	labelPageSize = 1000
	labelPages    = 20
)

// Labels lists the site's labels (GET /label, paged by startAt until
// isLast), for the ticket filter editor.
func (c *Client) Labels(ctx context.Context) ([]string, error) {
	var out []string
	start := 0
	for range labelPages {
		var page struct {
			Values []string `json:"values"`
			IsLast bool     `json:"isLast"`
		}
		path := fmt.Sprintf("%s/label?startAt=%d&maxResults=%d", c.apiBase(), start, labelPageSize)
		if _, err := c.api(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Values...)
		if page.IsLast || len(page.Values) == 0 {
			break
		}
		start += len(page.Values)
	}
	return out, nil
}

var (
	_ trackerport.TicketSource     = (*Client)(nil)
	_ trackerport.TicketMetadata   = (*Client)(nil)
	_ trackerport.TicketByRemoteID = (*Client)(nil)
	_ trackerport.TicketLabels     = (*Client)(nil)
)
