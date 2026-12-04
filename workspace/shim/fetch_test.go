package main

// fetch: a missing repository is cloned with its history, a present one
// brought to the remote's head, all at once; the credential reaches the
// repository host as a header and nothing on disk ever holds it.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// remoteRepo is a repository to clone from, by file:// URL.
func remoteRepo(t *testing.T) (string, func(msg string)) {
	t.Helper()
	dir := gitRepo(t)
	commit := func(msg string) {
		os.WriteFile(filepath.Join(dir, "ci.yml"), []byte(msg+"\n"), 0o644)
		gitIn(t, dir, "commit", "-qam", msg)
	}
	return "file://" + dir, commit
}

// gitIn runs git in dir and answers its output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	gitPath, _ := exec.LookPath("git")
	cmd := exec.Command(gitPath, append([]string{"-C", dir, "-c", "user.email=a@b", "-c", "user.name=a"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

// keepsOrigin fails t when the clone at dir has another remote than origin,
// or origin names another URL than url.
func keepsOrigin(t *testing.T, dir, url string) {
	t.Helper()
	if out := gitIn(t, dir, "remote"); out != "origin\n" {
		t.Errorf("%s has remotes %q, want origin", dir, out)
	}
	if out := gitIn(t, dir, "remote", "get-url", "origin"); out != url+"\n" {
		t.Errorf("%s origin = %q, want %s", dir, out, url)
	}
}

func TestFetchClonesThenFollows(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	urlA, commitA := remoteRepo(t)
	urlB, _ := remoteRepo(t)
	root := t.TempDir()
	a, b := filepath.Join(root, "acme-0abc", "api"), filepath.Join(root, "acme-0abc", "web")
	req := fetchRequest{Repos: []fetchRepo{{Dir: a, URL: urlA}, {Dir: b, URL: urlB}}}
	res, err := fetchAll(context.Background(), gitPath, []string{"file"}, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if !r.OK || !r.Cloned || r.Head == "" {
			t.Errorf("first fetch = %+v", r)
		}
	}
	if res[0].Dir != a || res[1].Dir != b {
		t.Errorf("answers out of order: %+v", res)
	}
	// The whole history came, on the default branch, origin naming the URL.
	out, _ := exec.Command(gitPath, "-C", a, "log", "--format=%s").Output()
	if string(out) != "run task check\nadd the test job\n" {
		t.Errorf("history = %q", out)
	}
	keepsOrigin(t, a, urlA)
	if got := gitIn(t, a, "symbolic-ref", "--short", "HEAD"); got != "main\n" {
		t.Errorf("checked out %q, want main", got)
	}
	remoteA := strings.TrimPrefix(urlA, "file://")
	gitIn(t, remoteA, "branch", "old")
	gitIn(t, remoteA, "tag", "v1")
	res, _ = fetchAll(context.Background(), gitPath, []string{"file"}, req)
	if !res[0].OK {
		t.Fatalf("fetch of a branch and a tag = %+v", res[0])
	}
	if got := gitIn(t, a, "for-each-ref", "--format=%(refname)", "refs/remotes", "refs/tags"); got != "refs/remotes/origin/main\nrefs/remotes/origin/old\nrefs/tags/v1\n" {
		t.Errorf("refs = %q", got)
	}
	// Upstream adds a commit, a branch and a tag and deletes a branch; the
	// next fetch follows all four.
	head := res[0].Head
	commitA("a third commit")
	gitIn(t, remoteA, "branch", "feature")
	gitIn(t, remoteA, "tag", "v2")
	gitIn(t, remoteA, "branch", "-D", "old")
	// A local edit is thrown away: the checkout follows upstream, hard.
	os.WriteFile(filepath.Join(a, "stray.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(a, "ci.yml"), []byte("edited locally\n"), 0o644)
	res, err = fetchAll(context.Background(), gitPath, []string{"file"}, req)
	if err != nil || !res[0].OK || res[0].Cloned || res[0].Head == head {
		t.Fatalf("second fetch = %+v, %v", res, err)
	}
	if data, _ := os.ReadFile(filepath.Join(a, "ci.yml")); string(data) != "a third commit\n" {
		t.Errorf("ci.yml after the fetch = %q", data)
	}
	if got := gitIn(t, a, "for-each-ref", "--format=%(refname)", "refs/remotes", "refs/tags"); got != "refs/remotes/origin/feature\nrefs/remotes/origin/main\nrefs/tags/v1\nrefs/tags/v2\n" {
		t.Errorf("refs after upstream moved = %q", got)
	}
	keepsOrigin(t, a, urlA)
	// A half-made clone is started over.
	os.RemoveAll(filepath.Join(b, ".git"))
	if res, _ := fetchAll(context.Background(), gitPath, []string{"file"}, req); !res[1].OK || !res[1].Cloned {
		t.Errorf("refetch of a broken folder = %+v", res[1])
	}
}

// A folder cloned the old way, one branch and no tags, its origin since
// pointed elsewhere, is brought back to the repository's URL on its next
// fetch, and takes every branch.
func TestFetchFollowsAnOldClone(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	url, commit := remoteRepo(t)
	dir := filepath.Join(t.TempDir(), "w", "r")
	cmd := exec.Command(gitPath, "clone", "--quiet", "--single-branch", "--no-tags", "--", url, dir)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	gitIn(t, dir, "remote", "set-url", "origin", "file:///nowhere")
	commit("upstream moved")
	gitIn(t, strings.TrimPrefix(url, "file://"), "branch", "feature")
	res, err := fetchAll(context.Background(), gitPath, []string{"file"}, fetchRequest{Repos: []fetchRepo{{Dir: dir, URL: url, Branch: "main"}}})
	if err != nil || !res[0].OK || res[0].Cloned {
		t.Fatalf("fetch of an old clone = %+v, %v", res, err)
	}
	keepsOrigin(t, dir, url)
	if got := gitIn(t, dir, "log", "-n", "1", "--format=%s"); got != "upstream moved\n" {
		t.Errorf("head after the fetch = %q", got)
	}
	if got := gitIn(t, dir, "for-each-ref", "--format=%(refname)", "refs/remotes"); !strings.Contains(got, "refs/remotes/origin/feature\nrefs/remotes/origin/main\n") {
		t.Errorf("branches after the fetch = %q", got)
	}
}

// With no branch named, the remote's HEAD is the one checked out; a branch
// named is checked out whatever the remote's HEAD; a branch upstream lacks
// is that repository's error.
func TestFetchBranchDefaultsToRemoteHead(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	url, _ := remoteRepo(t)
	remote := strings.TrimPrefix(url, "file://")
	gitIn(t, remote, "branch", "develop", "HEAD~1")
	gitIn(t, remote, "symbolic-ref", "HEAD", "refs/heads/develop")
	root := t.TempDir()
	head, named, missing := filepath.Join(root, "w", "head"), filepath.Join(root, "w", "named"), filepath.Join(root, "w", "missing")
	res, err := fetchAll(context.Background(), gitPath, []string{"file"}, fetchRequest{Repos: []fetchRepo{
		{Dir: head, URL: url},
		{Dir: named, URL: url, Branch: "main"},
		{Dir: missing, URL: url, Branch: "nope"},
	}})
	if err != nil || !res[0].OK || !res[1].OK {
		t.Fatalf("fetch = %+v, %v", res, err)
	}
	if got := gitIn(t, head, "symbolic-ref", "--short", "HEAD"); got != "develop\n" {
		t.Errorf("with no branch, checked out %q, want the remote's HEAD", got)
	}
	if got := gitIn(t, named, "symbolic-ref", "--short", "HEAD"); got != "main\n" {
		t.Errorf("with main named, checked out %q", got)
	}
	if res[2].OK || !strings.Contains(res[2].Error, `"nope"`) {
		t.Errorf("a branch upstream lacks = %+v", res[2])
	}
	detached, _ := remoteRepo(t)
	gitIn(t, strings.TrimPrefix(detached, "file://"), "checkout", "-q", "--detach")
	res, _ = fetchAll(context.Background(), gitPath, []string{"file"}, fetchRequest{Repos: []fetchRepo{
		{Dir: filepath.Join(root, "w", "detached"), URL: detached},
		{Dir: filepath.Join(root, "w", "bad"), URL: url, Branch: "a..b"},
	}})
	if res[0].OK || !strings.Contains(res[0].Error, "no default branch") {
		t.Errorf("a remote with a detached HEAD = %+v", res[0])
	}
	if res[1].OK || !strings.Contains(res[1].Error, "not a branch name") {
		t.Errorf("a branch that is no ref name = %+v", res[1])
	}
	if _, err := fetchAll(context.Background(), gitPath, []string{"file"}, fetchRequest{Repos: []fetchRepo{{Dir: "/w/r", URL: url, Branch: "--upload-pack=x"}}}); err == nil {
		t.Error("a branch that is an option was taken")
	}
}

func TestFetchRefusesWhatIsNotAllowed(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	url, _ := remoteRepo(t)
	dir := filepath.Join(t.TempDir(), "w", "r")
	// file:// is not a transport unless it is listed.
	res, err := fetchAll(context.Background(), gitPath, []string{"https"}, fetchRequest{Repos: []fetchRepo{{Dir: dir, URL: url}}})
	if err != nil || res[0].OK {
		t.Errorf("a file:// fetch with only https allowed = %+v, %v", res, err)
	}
	for name, r := range map[string]fetchRequest{
		"relative folder": {Repos: []fetchRepo{{Dir: "w/r", URL: url}}},
		"unclean folder":  {Repos: []fetchRepo{{Dir: "/w/../r", URL: url}}},
		"named twice":     {Repos: []fetchRepo{{Dir: "/w/r", URL: url}, {Dir: "/w/r", URL: url}}},
		"no url":          {Repos: []fetchRepo{{Dir: "/w/r"}}},
		"an option":       {Repos: []fetchRepo{{Dir: "/w/r", URL: "--upload-pack=touch /tmp/x"}}},
	} {
		if _, err := fetchAll(context.Background(), gitPath, []string{"https"}, r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The credential rides a header to the repository host and nowhere else:
// not the remote URL, not the clone's config, not an error.
func TestFetchCredentialIsAHeaderOnly(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	const pass = "s3cret-token-value"
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		http.Error(w, "no repository here, but "+pass+" was sent", http.StatusNotFound)
	}))
	defer srv.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "w", "r")
	res, err := fetchAll(context.Background(), gitPath, []string{"http"},
		fetchRequest{Repos: []fetchRepo{{Dir: dir, URL: srv.URL + "/o/r.git", User: "bot", Pass: pass}}})
	if err != nil || res[0].OK {
		t.Fatalf("fetch from a host with no repository = %+v, %v", res, err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("bot:"+pass))
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || seen[0] != want {
		t.Errorf("the host saw %q, want the credential as a header", seen)
	}
	if strings.Contains(res[0].Error, pass) {
		t.Errorf("the error names the credential: %s", res[0].Error)
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if data, _ := os.ReadFile(p); strings.Contains(string(data), pass) || strings.Contains(string(data), want) {
				t.Errorf("%s holds the credential", p)
			}
		}
		return nil
	})
}

func TestFetchCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	url, _ := remoteRepo(t)
	dir := filepath.Join(t.TempDir(), "w", "r")
	gitPath, _ := exec.LookPath("git")
	body, _ := json.Marshal(fetchRequest{Repos: []fetchRepo{{Dir: dir, URL: url}}})
	r := shim(t, string(body), "fetch", "--protocols", "file", "--git", gitPath)
	var got fetchResult
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &got) != nil || !got.OK {
		t.Errorf("fetch = %+v", r)
	}
	if r := shim(t, "{nope", "fetch"); r.code != 2 {
		t.Errorf("a bad request = %+v", r)
	}
	if r := shim(t, `{"repos":[{"dir":"`+dir+`","url":"file:///nowhere"}]}`, "fetch", "--protocols", "file", "--git", gitPath); r.code != 1 || !strings.Contains(r.stdout, `"ok":false`) {
		t.Errorf("a failed fetch = %+v", r)
	}
}

func TestIdleWaitsForItsStop(t *testing.T) {
	cmd := shimCmd(t, "idle")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("idle returned on its own: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("idle on TERM = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("idle outlived its TERM")
	}
}

// Each repository's credential goes to its own host only: a fetch mixing
// hosts never hands one host's token to another.
func TestFetchCredentialStaysWithItsHost(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	var mu sync.Mutex
	seen := map[string][]string{}
	host := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen[name] = append(seen[name], r.Header.Get("Authorization"))
			mu.Unlock()
			http.NotFound(w, r)
		}))
	}
	a, b := host("a"), host("b")
	defer a.Close()
	defer b.Close()
	root := t.TempDir()
	_, err = fetchAll(context.Background(), gitPath, []string{"http"}, fetchRequest{Repos: []fetchRepo{
		{Dir: filepath.Join(root, "w", "a"), URL: a.URL + "/a.git", User: "x", Pass: "token-of-a"},
		{Dir: filepath.Join(root, "w", "b"), URL: b.URL + "/b.git"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, h := range seen["b"] {
		if h != "" {
			t.Errorf("host b was sent %q", h)
		}
	}
	if len(seen["a"]) == 0 || seen["a"][0] == "" {
		t.Errorf("host a got no credential: %v", seen["a"])
	}
	if _, err := fetchEnv(fetchRepo{Dir: "/w/r", URL: "not a url", Pass: "p"}); err == nil {
		t.Error("a credential for a URL with no host was taken")
	}
}
