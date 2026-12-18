// Package repoport is the repository-host port (GitLab, GitHub): merge
// requests — open, read, merge, their checks, approvals and review threads —
// and the markers the factory stamps on what it posts, so it can tell its own
// reviews and replies from a reviewer's words without storing a cursor.
package repoport

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// RepoRef identifies a project repo at its repository host.
type RepoRef struct {
	URL           string
	DefaultBranch string
	// Locator is the host-specific repo identifier (GitLab, GitHub) (DESIGN2 §5):
	// GitLab's numeric project id as a string, GitHub's "owner/repo".
	// Filled by the repo picker; adapters parse their own locator.
	Locator string
}

type MRRef struct {
	IID int
	URL string
}

type MRState string

const (
	MROpen   MRState = "open"
	MRMerged MRState = "merged"
	MRClosed MRState = "closed"
)

// Mergeable is what the repository host says about merging a merge request
// into its target. Unknown is "still computing" (GitHub's mergeable:null,
// GitLab's checking/unchecked) and must never be read as a conflict.
type Mergeable string

const (
	MergeClean     Mergeable = "clean"
	MergeConflicts Mergeable = "conflicts"
	MergeUnknown   Mergeable = "unknown"
)

// MRStatus is one poll of a merge request.
type MRStatus struct {
	State     MRState
	Mergeable Mergeable
	HeadSHA   string
	Target    string
	// TargetSHA is the target branch's tip, filled when Mergeable is
	// MergeConflicts: a conflict is one (target tip, head) pair, so a fix a
	// human declined is offered again only once either side moves.
	TargetSHA string
	// MergeableNow is the repository host's own verdict that it would merge
	// the merge request right now: no conflict, its required approvals and
	// checks in, not a draft (GitHub's mergeable_state clean, GitLab's
	// detailed merge status mergeable). Draft is whether it is still marked a
	// draft.
	MergeableNow bool
	Draft        bool
}

// CheckState is a CI check's state on a commit, or the aggregate over all of
// a commit's checks.
type CheckState string

const (
	// ChecksNone: nothing reported for the commit (aggregate only).
	ChecksNone   CheckState = ""
	CheckPending CheckState = "pending"
	CheckSuccess CheckState = "success"
	CheckFailure CheckState = "failure"
	// CheckNeutral is a check that neither passes nor fails the commit:
	// skipped, cancelled, neutral, waiting for a person to start it.
	CheckNeutral CheckState = "neutral"
)

// Check is one CI check reported on a commit: a GitHub check run or commit
// status, a GitLab pipeline or one of its failed jobs.
type Check struct {
	Name  string     `json:"name"`
	State CheckState `json:"state"`
	URL   string     `json:"url,omitempty"`
}

// CIFailure is one failed CI check, said so that what failed can be found and
// run again locally: the CI file that declares it, its job and stage, the
// steps that failed. A check another app reports (not the repository host's
// own CI) has only its name, link and summary.
type CIFailure struct {
	Name    string   `json:"name"`
	URL     string   `json:"url,omitempty"`
	File    string   `json:"file,omitempty"`  // .github/workflows/ci.yml, .gitlab-ci.yml
	Job     string   `json:"job,omitempty"`   // the job's name in that file
	Stage   string   `json:"stage,omitempty"` // GitLab: the job's stage
	Steps   []string `json:"steps,omitempty"` // GitHub Actions: the failed steps, in order
	Summary string   `json:"summary,omitempty"`
}

// Checks are a merge request head's CI checks and what they add up to.
type Checks struct {
	Head  string     `json:"head"`
	State CheckState `json:"state"`
	Items []Check    `json:"items"`
}

// AggregateChecks adds checks up: failure if any failed, else pending if
// any is still running, else success if any passed, else none.
func AggregateChecks(items []Check) CheckState {
	var pending, success bool
	for _, c := range items {
		switch c.State {
		case CheckFailure:
			return CheckFailure
		case CheckPending:
			pending = true
		case CheckSuccess:
			success = true
		}
	}
	switch {
	case pending:
		return CheckPending
	case success:
		return CheckSuccess
	}
	return ChecksNone
}

// Failed lists the failed checks' names, sorted: what one failure of a head
// is (a check failing later on the same head is a new one).
func (c Checks) Failed() []string {
	var out []string
	for _, it := range c.Items {
		if it.State == CheckFailure {
			out = append(out, it.Name)
		}
	}
	sort.Strings(out)
	return out
}

// Approval is whether a merge request is approved, and by whom.
type Approval struct {
	Approved bool     `json:"approved"`
	By       []string `json:"by,omitempty"`
}

// MRInfo is a merge request as the repository host lists it: what a run
// created on it needs to check it out and say whose it is.
type MRInfo struct {
	Ref    MRRef   `json:"ref"`
	Title  string  `json:"title"`
	Body   string  `json:"body,omitempty"`
	Author string  `json:"author"`
	State  MRState `json:"state"`
	Draft  bool    `json:"draft,omitempty"`
	// Source and Target are its branches; Head its head commit.
	Source string `json:"source"`
	Target string `json:"target"`
	Head   string `json:"head"`
	// HeadRef is where its head can be fetched from in this repository, a
	// fork's included: refs/pull/<n>/head, refs/merge-requests/<iid>/head.
	HeadRef string `json:"head_ref"`
	// Fork: its branch lives in another repository — readable through
	// HeadRef, not a branch here anyone can push to.
	Fork bool `json:"fork,omitempty"`
	// Assignees and Reviewers are usernames; Labels its labels.
	Assignees []string `json:"assignees,omitempty"`
	Reviewers []string `json:"reviewers,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	// Approved is whether it is approved; nil when the list did not say
	// (a host that reports approval only per merge request, MRApproval).
	Approved *bool `json:"approved,omitempty"`
}

// UserMatch narrows a list to one person: Me (the integration's own
// account, resolved when the list is read — never stored as a username), a
// Name, or None (no one: unassigned). The zero value matches anyone; at most
// one of the three is set.
type UserMatch struct {
	Me   bool   `json:"me,omitempty"`
	Name string `json:"name,omitempty"`
	None bool   `json:"none,omitempty"`
}

// User match words: what UserMatch.String writes and ParseUserMatch reads.
const (
	UserMe   = "@me"
	UserNone = "@none"
)

// IsZero: the match narrows nothing.
func (u UserMatch) IsZero() bool { return !u.Me && !u.None && u.Name == "" }

// String is "@me", "@none", the name, or "" for anyone.
func (u UserMatch) String() string {
	switch {
	case u.Me:
		return UserMe
	case u.None:
		return UserNone
	}
	return u.Name
}

// ParseUserMatch reads String's words: "@me", "@none", a name, "" = anyone.
func ParseUserMatch(s string) UserMatch {
	switch s = strings.TrimSpace(s); s {
	case UserMe:
		return UserMatch{Me: true}
	case UserNone:
		return UserMatch{None: true}
	}
	return UserMatch{Name: s}
}

// Unapplied is one filter a list did not apply, and why: the integration
// cannot express it. A list never ignores a filter silently — it applies
// it, or names it here for the caller to show. Filter is the filter's name
// as the API takes it (FilterAssignee, …).
type Unapplied struct {
	Filter string `json:"filter"`
	Reason string `json:"reason"`
}

// Filter names, as Unapplied and the list endpoints' query parameters say
// them. Tickets take assignee, project, status, type, label, done and q;
// merge requests state, assignee, author, reviewer, draft, approved,
// target, label and q.
const (
	FilterAssignee = "assignee"
	FilterAuthor   = "author"
	FilterReviewer = "reviewer"
	FilterProject  = "project"
	FilterStatus   = "status"
	FilterType     = "type"
	FilterLabel    = "label"
	FilterDone     = "done"
	FilterState    = "state"
	FilterDraft    = "draft"
	FilterApproved = "approved"
	FilterTarget   = "target"
	FilterText     = "q"
)

// Tri is a yes/no filter that may be left open.
type Tri string

const (
	TriAny Tri = ""    // either
	TriYes Tri = "yes" // only those that are
	TriNo  Tri = "no"  // only those that are not
)

// MRStateFilter narrows a merge request list by state; "" is open.
type MRStateFilter string

const (
	MRListOpen   MRStateFilter = ""
	MRListMerged MRStateFilter = "merged"
	MRListClosed MRStateFilter = "closed"
	MRListAny    MRStateFilter = "any"
)

// MRQuery narrows ListMRs; every field is optional and they combine with
// AND. The zero query is every open merge request. An adapter sees Me only
// when the caller did not resolve it (engine/mrs resolves it through Whoami,
// so adapters see names); None is a tickets-only match and an adapter
// reports it Unapplied.
type MRQuery struct {
	State    MRStateFilter `json:"state,omitempty"`
	Assignee UserMatch     `json:"assignee,omitzero"`
	Author   UserMatch     `json:"author,omitzero"`
	Reviewer UserMatch     `json:"reviewer,omitzero"`
	Draft    Tri           `json:"draft,omitempty"`
	Approved Tri           `json:"approved,omitempty"`
	// Target is the target branch; Labels must all be on it; Text is free
	// text the host searches (title and description).
	Target string   `json:"target,omitempty"`
	Labels []string `json:"labels,omitempty"`
	Text   string   `json:"text,omitempty"`
}

// MRList is what ListMRs answers: the merge requests matching the query,
// newest first, and the filters it could not apply.
type MRList struct {
	MRs       []MRInfo
	Unapplied []Unapplied
}

// LabelLister is the OPTIONAL capability of a repository host that lists
// the labels a merge request filter may name.
type LabelLister interface {
	Labels(ctx context.Context) ([]string, error)
}

// MRBase is the open merge request another is stacked on: the one whose
// branch it targets. Merging the stacked one lands it in that branch, not in
// the branch the base itself goes to.
type MRBase struct {
	IID    int    `json:"iid"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Branch string `json:"branch"`
}

// StackedOn finds, among a repository's open merge requests, the one a merge
// request targeting target is stacked on — nil when target is no open merge
// request's branch. A fork's branch lives in another repository, so a fork
// is never a base.
func StackedOn(target string, open []MRInfo) *MRBase {
	for _, m := range open {
		if !m.Fork && m.State != MRMerged && m.State != MRClosed && m.Source == target {
			return &MRBase{IID: m.Ref.IID, URL: m.Ref.URL, Title: m.Title, Branch: m.Source}
		}
	}
	return nil
}

// Merge methods: a merge commit, one squashed commit, or the branch's
// commits rebased onto the target.
const (
	MergeMethodMerge  = "merge"
	MergeMethodSquash = "squash"
	MergeMethodRebase = "rebase"
)

// MergeOptions is how MergeMR merges.
type MergeOptions struct {
	Method string
	// Head pins the merge: the repository host merges only while the head is
	// still this commit ("" = whatever it is), so nothing pushed after the
	// decision is merged unseen.
	Head string
	// DeleteBranch removes the merge request's branch once merged.
	DeleteBranch bool
}

// ErrMergeRefused is a merge the repository host declined — not mergeable now,
// still a draft, the head moved, a method it does not offer. An outcome a flow
// routes (on_fail), unlike a repository host it cannot reach.
type ErrMergeRefused struct{ Reason string }

func (e *ErrMergeRefused) Error() string { return "the repository refused the merge: " + e.Reason }

// ReviewNote is one comment of a review, on a line of the change: Path is
// the file, Line its line in the new version, Body the text as posted (its
// kind already its leading tag), Kind the note's kind for the marker — so a
// later poll knows what kind of thread the factory opened without reading
// the body.
type ReviewNote struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
	Kind string `json:"kind,omitempty"`
}

// NoteMarker is the marker of a review's i-th note: the review's, with the
// note's kind as an attribute. Adapters post it and look for it with the
// same call, so an attribute never breaks a retry's reconciliation.
func NoteMarker(reviewID string, i int, kind string) string {
	if kind == "" {
		return ReviewMarker(reviewID, fmt.Sprintf("note-%d", i))
	}
	return ReviewMarker(reviewID, fmt.Sprintf("note-%d", i), "kind="+kind)
}

// Review is what PostReview posts: notes on lines of the merge request's
// diff, each a thread of its own. It never approves nor requests changes —
// that decision stays a person's. ID names it in the marker every part
// carries, so a retry after a crash finds what is posted and posts only the
// rest.
type Review struct {
	// Head is the commit the review read ("" = the merge request's head).
	Head  string
	Notes []ReviewNote
	ID    string
}

// ReviewPosted says what PostReview did: notes posted on their line, notes
// whose line is not in the diff (posted as a thread of their own, their
// place quoted: PlacedNote), notes not posted at all (the host has nowhere
// to put them), and whether everything was already there.
type ReviewPosted struct {
	Inline  int  `json:"inline"`
	Folded  int  `json:"folded"`
	Skipped int  `json:"skipped,omitempty"`
	Already bool `json:"already,omitempty"`
}

// ReviewMarker is embedded (an HTML comment, invisible when rendered) in
// every part of a review the factory posts — each note, a batch's body — so
// the part is recognisable as the factory's and a retry posts nothing twice.
// attrs are further "key=value" words (a note's kind); a value holds no
// space.
func ReviewMarker(reviewID, part string, attrs ...string) string {
	return marker(append([]string{"review=" + reviewID, "part=" + part}, attrs...))
}

// marker renders the factory's HTML-comment marker from its words.
func marker(words []string) string {
	return "<!-- apothecary " + strings.Join(words, " ") + " -->"
}

// markerWords reads the first factory marker of a body as its key=value
// words; nil when there is none.
func markerWords(body string) map[string]string {
	_, rest, ok := strings.Cut(body, "<!-- apothecary ")
	if !ok {
		return nil
	}
	inner, _, ok := strings.Cut(rest, "-->")
	if !ok {
		return nil
	}
	words := map[string]string{}
	for _, w := range strings.Fields(inner) {
		if k, v, ok := strings.Cut(w, "="); ok {
			words[k] = v
		}
	}
	return words
}

// MarkerAttr is one word of a body's factory marker ("" when absent): the
// review id, its part, a note's kind, a reply's round, thread or did.
func MarkerAttr(body, key string) string { return markerWords(body)[key] }

// ReviewMarkerOf reads the review id and part a factory review part's
// marker names; ok=false when the body is not one.
func ReviewMarkerOf(body string) (reviewID, part string, ok bool) {
	w := markerWords(body)
	return w["review"], w["part"], w["review"] != ""
}

// MarkerRound is the round a factory reply's marker names, or "".
func MarkerRound(body string) string { return MarkerAttr(body, "run") }

// DiffLines reads one file's unified diff and returns the lines a note may
// anchor to, on the new side: new line → old line (0 for an added line, the
// old number for an unchanged one shown as context).
func DiffLines(patch string) map[int]int {
	out := map[int]int{}
	oldN, newN := 0, 0
	for _, l := range strings.Split(patch, "\n") {
		if strings.HasPrefix(l, "@@") {
			var a, b, c, d int
			if n, _ := fmt.Sscanf(l, "@@ -%d,%d +%d,%d @@", &a, &b, &c, &d); n == 4 {
				oldN, newN = a, c
			} else if n, _ := fmt.Sscanf(l, "@@ -%d +%d,%d @@", &a, &c, &d); n == 3 {
				oldN, newN = a, c
			} else if n, _ := fmt.Sscanf(l, "@@ -%d,%d +%d @@", &a, &b, &c); n == 3 {
				oldN, newN = a, c
			} else if n, _ := fmt.Sscanf(l, "@@ -%d +%d @@", &a, &c); n == 2 {
				oldN, newN = a, c
			}
			continue
		}
		if newN == 0 || l == "" {
			continue
		}
		switch l[0] {
		case '+':
			out[newN] = 0
			newN++
		case '-':
			oldN++
		case ' ':
			out[newN] = oldN
			oldN++
			newN++
		}
	}
	return out
}

// PlacedNote is a note's posted text when its line is not in the diff: its
// place quoted ahead of it, since the thread it opens is not on that line.
func PlacedNote(n ReviewNote) string {
	return fmt.Sprintf("`%s:%d` — %s", n.Path, n.Line, strings.TrimSpace(n.Body))
}

// OnlyMarkers reports whether a body says nothing but the factory's markers:
// a batch's body that exists only to carry its marker.
func OnlyMarkers(body string) bool {
	found := false
	for {
		before, rest, ok := strings.Cut(body, "<!-- apothecary ")
		if !ok {
			return found && strings.TrimSpace(body) == ""
		}
		_, after, ok := strings.Cut(rest, "-->")
		if !ok || strings.TrimSpace(before) != "" {
			return false
		}
		found, body = true, after
	}
}

// ReviewThread is one review conversation on a merge request: an inline
// discussion on a line, or a review's top-level body.
type ReviewThread struct {
	ID       string
	Path     string // "" for a thread not anchored to a file
	Line     int
	DiffHunk string
	Resolved bool
	Comments []ReviewComment // oldest first
}

type ReviewComment struct {
	ID        string
	Author    string
	Body      string
	CreatedAt time.Time
}

// ReplyMarker is embedded (as an HTML comment, invisible when rendered) in
// every reply the factory posts; runID may carry a round suffix. It is how a
// reply is recognised as the factory's — independent of which account the
// token belongs to — and how a reply posted before a crash is found instead
// of posted twice. attrs are further "key=value" words (what the reply did).
func ReplyMarker(runID, threadID string, attrs ...string) string {
	return marker(append([]string{"run=" + runID, "thread=" + threadID}, attrs...))
}

// IsFactoryReply reports whether a comment body carries a ReplyMarker or a
// ReviewMarker: the factory wrote it, so it is never a reviewer's word.
func IsFactoryReply(body string) bool {
	return strings.Contains(body, "<!-- apothecary run=") || strings.Contains(body, "<!-- apothecary review=")
}

// PendingThreads are the review threads still waiting on the factory: not
// resolved, and whose latest comment is not a factory reply (so a reviewer
// spoke after our last reply, or we never replied). Derived from the
// repository host alone — no cursor is stored, so nothing can drift from what
// the reviewer sees.
func PendingThreads(threads []ReviewThread) []ReviewThread {
	var out []ReviewThread
	for _, t := range threads {
		if t.Resolved || len(t.Comments) == 0 {
			continue
		}
		if IsFactoryReply(t.Comments[len(t.Comments)-1].Body) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// NewestPending is the latest reviewer comment across pending threads: its
// time drives the quiet period, its id is the trigger key.
func NewestPending(pending []ReviewThread) (ReviewComment, bool) {
	var newest ReviewComment
	found := false
	for _, t := range pending {
		for _, c := range t.Comments {
			if IsFactoryReply(c.Body) {
				continue
			}
			if !found || c.CreatedAt.After(newest.CreatedAt) {
				newest, found = c, true
			}
		}
	}
	return newest, found
}

// IsReplyTo reports whether a body is the factory's reply in thread
// threadID from round roundID: how a retry tells a reply already posted
// from one still to post.
func IsReplyTo(body, roundID, threadID string) bool {
	return MarkerRound(body) == roundID && MarkerThread(body) == threadID
}

// MarkerThread returns the thread id a factory reply's marker names, or "".
func MarkerThread(body string) string { return MarkerAttr(body, "thread") }

type RepoHost interface {
	// CheckAccess verifies token validity, project reachability and scopes (§1 preflight).
	CheckAccess(ctx context.Context, repo RepoRef) error
	FileExists(ctx context.Context, repo RepoRef, path string) (bool, error)
	// CreateDraftMR opens a draft merge request from branch onto target
	// (empty target = the repo's default branch). A stacked change is MRs
	// whose targets chain: each layer onto the one below.
	CreateDraftMR(ctx context.Context, repo RepoRef, branch, target, title, body string) (MRRef, error)
	// AddMRLabels adds labels to a merge request, keeping the ones it has;
	// a label the repository does not have yet is created. Idempotent.
	AddMRLabels(ctx context.Context, mr MRRef, labels []string) error
	// FindMR locates an already-open merge request from branch onto target.
	// The engine reconciles with it after a crash between creating an MR on
	// the repository host and recording it (PLAN5 M20): the branch is unique
	// per run, so it is a natural idempotency key and needs no stored token.
	// ok=false means "no such MR", which is distinct from an error.
	FindMR(ctx context.Context, repo RepoRef, branch, target string) (ref MRRef, ok bool, err error)
	// BranchURL is the branch's browser page on the repository host, read
	// from the host itself — so it is only ever a link that resolves.
	// ok=false means the branch is not there (not pushed yet), which is
	// distinct from an error.
	BranchURL(ctx context.Context, repo RepoRef, branch string) (url string, ok bool, err error)
	// MRStatus is the merge request's state plus what the repository host
	// knows about merging it: whether it conflicts with its target, its head
	// commit and its target branch. One call on every repository host.
	MRStatus(ctx context.Context, mr MRRef) (MRStatus, error)
	// MRChecks lists the CI checks reported on head (the merge request's
	// head commit, as MRStatus returned it) with their aggregate state.
	MRChecks(ctx context.Context, mr MRRef, head string) (Checks, error)
	// CIFailures says what failed on head, so it can be found and re-run:
	// each failed check's CI file, job, stage and failed steps — never its
	// log. More calls than MRChecks: read once, when a chain needs it.
	CIFailures(ctx context.Context, mr MRRef, head string) ([]CIFailure, error)
	// MRApproval says whether the merge request is approved: by at least one
	// reviewer with no request for changes outstanding (GitHub), or with its
	// approval rules met by at least one approval (GitLab).
	MRApproval(ctx context.Context, mr MRRef) (Approval, error)
	// MRThreads lists the merge request's review threads: inline discussions
	// and review comments, system notes dropped. Resolved threads included
	// (Resolved=true) — the caller decides what is pending.
	MRThreads(ctx context.Context, mr MRRef) ([]ReviewThread, error)
	// ReplyThread posts body as a reply in a thread (the body carries
	// ReplyMarker so the reply is recognisable as the factory's).
	ReplyThread(ctx context.Context, mr MRRef, threadID, body string) error
	// ResolveThread marks a thread resolved.
	ResolveThread(ctx context.Context, mr MRRef, threadID string) error
	// GetMR reads one merge request of the bound repository; ListMRs those
	// matching q, newest first (bounded: a few hundred). A filter of q the
	// host cannot express is applied by the adapter where it can read the
	// field, and named in MRList.Unapplied where it cannot.
	GetMR(ctx context.Context, iid int) (MRInfo, error)
	ListMRs(ctx context.Context, q MRQuery) (MRList, error)
	// Whoami is the account the integration acts as: its username, so the
	// factory can tell its own merge requests from others'.
	Whoami(ctx context.Context) (string, error)
	// MergeMR merges the merge request. A merge the repository host declines
	// is an
	// *ErrMergeRefused; any other error is the repository host not answering.
	MergeMR(ctx context.Context, mr MRRef, opts MergeOptions) error
	// PostReview posts a review: each note as a thread on its line of the
	// diff — one whose line is not in the diff as a thread of its own with
	// its place quoted (PlacedNote), or Skipped when the host has nowhere to
	// put it. Every part carries ReviewMarker(rev.ID, …); parts already on
	// the merge request are not posted again.
	PostReview(ctx context.Context, mr MRRef, rev Review) (ReviewPosted, error)
	// UploadAttachment hosts a file on the repository host for a merge
	// request's body to show (a screenshot): uploaded, not committed, so it
	// never lands on the branch.
	UploadAttachment(ctx context.Context, repo RepoRef, name, contentType string, data []byte) (Attachment, error)
}

// Attachment is a file a repository host or a tracker now hosts, and how a
// body written there shows it.
type Attachment struct {
	// URL is the file's absolute address.
	URL string
	// Link is what a markdown link or image in a body written there points
	// at: URL, or the host's own shorter form its renderer resolves
	// (GitLab's project-relative /uploads/…). "" means URL.
	Link string
	// Markdown shows it: an image for an image where the host renders one,
	// a link otherwise. "" means the caller builds it from Link.
	Markdown string
}

// Target is Link, else URL.
func (a Attachment) Target() string {
	if a.Link != "" {
		return a.Link
	}
	return a.URL
}
