// Package checkout holds the git steps a run's checkout is set up with: the
// branch step, which puts the checkout on the run's branch, and the
// credential-store line for its repository host.
//
// Two places need them. The provisioners (the Docker and Kubernetes hosts)
// run the branch step right after the clone and before the devcontainer is
// built from the checkout, so the build reads the files the run works on: a
// run fixing the devcontainer builds with its fix, a run on a merge request
// builds with the merge request's. Bootstrap runs the same step again inside
// the workspace, where it re-enters the branch the provisioner created (and
// creates it for the extra checkouts, which only bootstrap clones). One
// implementation, so the two cannot drift apart.
package checkout

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"apothecary/internal/platform/shell"
)

// BranchScript enters a checkout's branch; run inside the checkout. The
// branch is re-entered when it exists — locally (a restart, a rebuild) or
// on the remote (a rerun of a pushed branch, a merge request's own branch:
// `git switch` takes the remote's up when exactly one remote holds it) —
// else created: from the merge request's fetched head when the run was
// created on one (fetch is the ref its repository host keeps for it, the
// only way to a fork's head), else forked from origin/<source>.
//
// A branch forked from the source tracks itself, origin/<branch>, never the
// source: it is made with --no-track, and its upstream is written whether it
// was just made or re-entered, so a checkout made when the branch still
// tracked its source is corrected at its next branch step. git takes an
// upstream the remote does not hold yet, so a plain `git push` creates the
// branch and `git pull` fails rather than reach for the source. The fetched
// form gets none: its branch is the merge request's, not one origin holds
// under the run's name.
func BranchScript(branch, source, fetch string) string {
	b := shell.Quote(branch)
	if fetch != "" {
		return fmt.Sprintf("git switch %s 2>/dev/null || { git fetch origin %s && git switch -c %s FETCH_HEAD; }",
			b, shell.Quote(fetch), b)
	}
	// `a || b && c` is `(a || b) && c` in sh: the config runs on both paths.
	return fmt.Sprintf("git switch %s 2>/dev/null || git switch --no-track -c %s %s && git config %s origin && git config %s %s",
		b, b, shell.Quote("origin/"+source),
		shell.Quote("branch."+branch+".remote"), shell.Quote("branch."+branch+".merge"), shell.Quote("refs/heads/"+branch))
}

// PushConfig pins what a plain `git push` does in a checkout, repository-
// local so an image's or a user's global push.default (upstream, matching)
// cannot widen it: the current branch, to its own name. A branch with no
// upstream yet (one made by hand) gets its own name set up on its first
// plain push
const PushConfig = "git config push.default simple && git config push.autoSetupRemote true"

// CredentialLine builds the git credential-store entry for the repository
// host of repoURL: `scheme://user:pass@host`, both parts URL-escaped as the
// store format wants. An empty user is GitLab's token user, "oauth2".
func CredentialLine(repoURL, user, pass string) (string, error) {
	u, err := url.Parse(repoURL)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("cannot parse the repository URL")
	}
	if user == "" {
		user = "oauth2"
	}
	return fmt.Sprintf("%s://%s:%s@%s", u.Scheme, url.QueryEscape(user), url.QueryEscape(pass), u.Host), nil
}

// CheckBranch refuses user-supplied branch names git check-ref-format
// would: the run would otherwise die much later, at bootstrap's git switch.
func CheckBranch(s string) error {
	if strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.Contains(s, "//") {
		return errors.New(`"/" cannot lead, trail or repeat`)
	}
	if strings.Contains(s, "..") || strings.Contains(s, "@{") {
		return errors.New(`".." and "@{" are not allowed`)
	}
	for seg := range strings.SplitSeq(s, "/") {
		if strings.HasPrefix(seg, ".") {
			return errors.New(`path segments cannot start with "."`)
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return errors.New(`path segments cannot end with "." or ".lock"`)
		}
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f || strings.ContainsRune(`~^:?*[\`, r) {
			return fmt.Errorf("character %q is not allowed", r)
		}
	}
	return nil
}
