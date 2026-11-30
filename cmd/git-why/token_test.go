package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

// manyCommits builds a repository where one line was edited in eight commits and origin points at GitHub.
func manyCommits(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.AddRemote("origin", "https://github.com/acme/widgets.git")
	for i := 1; i <= 8; i++ {
		r.Write("w.go", fmt.Sprintf("package w\n\nconst limit = %d\n", i))
		r.Commit(fmt.Sprintf("set limit %d", i))
	}
	return r
}

// emptyGitHub answers every REST call with "no pull requests" and counts the requests and their credentials.
func emptyGitHub(t *testing.T) (hooks func(env map[string]string) *forgeHooks, requests *atomic.Int32, authorized *atomic.Int32) {
	t.Helper()
	requests, authorized = new(atomic.Int32), new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" {
			authorized.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return func(env map[string]string) *forgeHooks {
		return &forgeHooks{
			getenv:     func(k string) string { return env[k] },
			run:        func(context.Context, string, ...string) (string, error) { return "", errors.New("gh not installed") },
			baseURL:    srv.URL,
			graphqlURL: srv.URL + "/graphql",
		}
	}, requests, authorized
}

type doc struct {
	Online  bool     `json:"online"`
	Notices []string `json:"notices"`
	Graph   struct {
		Nodes []struct{ Kind string } `json:"nodes"`
	} `json:"graph"`
}

func commitCount(d doc) int {
	n := 0
	for _, node := range d.Graph.Nodes {
		if node.Kind == "commit" {
			n++
		}
	}
	return n
}

func analyzeOnline(t *testing.T, r *testrepo.Repo, o options) (doc, string) {
	t.Helper()
	o.JSON, o.NoCache, o.Targets = true, true, []string{"w.go:3"}
	if o.Depth == 0 {
		o.Depth = defaultDepth
	}
	var out strings.Builder
	var errOut strings.Builder
	o.Err = &errOut
	if err := analyzeIn(context.Background(), r.Dir(), &out, &o); err != nil {
		t.Fatal(err)
	}
	var d doc
	if err := json.Unmarshal([]byte(out.String()), &d); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	return d, errOut.String()
}

func TestWithoutATokenTheWalkIsShallowAndTheNoticeSaysSo(t *testing.T) {
	r := manyCommits(t)
	hooks, requests, authorized := emptyGitHub(t)
	d, errOut := analyzeOnline(t, r, options{hooks: hooks(nil)})
	if !d.Online {
		t.Error("an unauthenticated forge is still online")
	}
	if got := commitCount(d); got != unauthenticatedDepth {
		t.Errorf("walked %d commits, want the %d newest", got, unauthenticatedDepth)
	}
	for _, want := range []string{"no GitHub token found", "GITHUB_TOKEN", "3 newest commits", "--depth"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("notice lacks %q:\n%s", want, errOut)
		}
	}
	if requests.Load() == 0 {
		t.Error("expected anonymous REST lookups")
	}
	if authorized.Load() != 0 {
		t.Errorf("%d requests carried credentials", authorized.Load())
	}
}

func TestAnExplicitDepthOverridesTheShallowDefault(t *testing.T) {
	r := manyCommits(t)
	hooks, _, _ := emptyGitHub(t)
	d, errOut := analyzeOnline(t, r, options{hooks: hooks(nil), Depth: 6, DepthSet: true})
	if got := commitCount(d); got != 6 {
		t.Errorf("walked %d commits, want 6", got)
	}
	if !strings.Contains(errOut, "no GitHub token found") || strings.Contains(errOut, "newest commits") {
		t.Errorf("notice should warn about the missing token without claiming a lower depth:\n%s", errOut)
	}
}

func TestWithATokenTheFullDepthIsUsedAndRequestsAreAuthenticated(t *testing.T) {
	r := manyCommits(t)
	hooks, _, authorized := emptyGitHub(t)
	d, errOut := analyzeOnline(t, r, options{hooks: hooks(map[string]string{"GITHUB_TOKEN": "t0ken"})})
	if got := commitCount(d); got != defaultDepth {
		t.Errorf("walked %d commits, want %d", got, defaultDepth)
	}
	if strings.Contains(errOut, "no GitHub token") {
		t.Errorf("unexpected token notice:\n%s", errOut)
	}
	if authorized.Load() == 0 {
		t.Error("requests should carry the token")
	}
}

func TestNoNetworkNeverContactsTheForge(t *testing.T) {
	r := manyCommits(t)
	hooks, requests, _ := emptyGitHub(t)
	d, errOut := analyzeOnline(t, r, options{hooks: hooks(map[string]string{"GITHUB_TOKEN": "t0ken"}), NoNetwork: true})
	if d.Online || requests.Load() != 0 {
		t.Errorf("online=%v requests=%d", d.Online, requests.Load())
	}
	if got := commitCount(d); got != defaultDepth {
		t.Errorf("walked %d commits, want %d", got, defaultDepth)
	}
	if strings.Contains(errOut, "token") {
		t.Errorf("--no-network must not talk about tokens:\n%s", errOut)
	}
}

func TestNoOriginRemoteStaysLocalWithANotice(t *testing.T) {
	r := testrepo.New(t)
	r.Write("w.go", "package w\n\nconst limit = 1\n")
	r.Commit("add")
	d, errOut := analyzeOnline(t, r, options{})
	if d.Online || !strings.Contains(errOut, "no origin remote; using local history only") {
		t.Errorf("online=%v notices:\n%s", d.Online, errOut)
	}
}

// gitlabServer answers the merge-request lookup for one commit and counts credentials.
func gitlabServer(t *testing.T) (hooks func(env map[string]string) *forgeHooks, paths *[]string, tokens *atomic.Int32) {
	t.Helper()
	var mu sync.Mutex
	paths, tokens = new([]string), new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*paths = append(*paths, r.URL.EscapedPath())
		mu.Unlock()
		if r.Header.Get("PRIVATE-TOKEN") != "" {
			tokens.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return func(env map[string]string) *forgeHooks {
		return &forgeHooks{
			getenv:  func(k string) string { return env[k] },
			run:     func(context.Context, string, ...string) (string, error) { return "", errors.New("no CLI") },
			baseURL: srv.URL,
		}
	}, paths, tokens
}

func gitlabRepo(t *testing.T, remote string) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.AddRemote("origin", remote)
	for i := 1; i <= 2; i++ {
		r.Write("w.go", fmt.Sprintf("package w\n\nconst limit = %d\n", i))
		r.Commit(fmt.Sprintf("set limit %d", i))
	}
	return r
}

func TestGitLabRemoteUsesTheGitLabForgeAndToken(t *testing.T) {
	r := gitlabRepo(t, "git@gitlab.com:team/sub/widgets.git")
	hooks, paths, tokens := gitlabServer(t)
	d, errOut := analyzeOnline(t, r, options{hooks: hooks(map[string]string{"GITLAB_TOKEN": "glpat-x"})})
	if !d.Online {
		t.Error("expected an online analysis")
	}
	if strings.Contains(errOut, "no GitLab token") || strings.Contains(errOut, "no GitHub token") {
		t.Errorf("unexpected token notice:\n%s", errOut)
	}
	if len(*paths) == 0 || !strings.HasPrefix((*paths)[0], "/projects/team%2Fsub%2Fwidgets/repository/commits/") {
		t.Fatalf("paths = %v", *paths)
	}
	if int(tokens.Load()) != len(*paths) {
		t.Errorf("%d of %d requests carried the token", tokens.Load(), len(*paths))
	}
}

func TestGitLabWithoutATokenSaysHowToAuthenticate(t *testing.T) {
	r := gitlabRepo(t, "https://gitlab.example.org/team/widgets.git")
	hooks, _, tokens := gitlabServer(t)
	_, errOut := analyzeOnline(t, r, options{hooks: hooks(nil)})
	if !strings.Contains(errOut, "no GitLab token found (set GITLAB_TOKEN)") {
		t.Errorf("notice missing:\n%s", errOut)
	}
	if strings.Contains(errOut, "GitHub") || tokens.Load() != 0 {
		t.Errorf("GitHub wording leaked or credentials sent (%d):\n%s", tokens.Load(), errOut)
	}
}

func TestForgeOverrideSelectsGitLabForCustomHosts(t *testing.T) {
	r := gitlabRepo(t, "https://code.example.org/team/widgets.git")
	hooks, paths, _ := gitlabServer(t)
	analyzeOnline(t, r, options{hooks: hooks(map[string]string{"GIT_WHY_FORGE": "gitlab", "GITLAB_TOKEN": "t"})})
	if len(*paths) == 0 || !strings.HasPrefix((*paths)[0], "/projects/team%2Fwidgets/") {
		t.Fatalf("paths = %v", *paths)
	}
}

func TestInvalidForgeOverrideStaysLocalWithANotice(t *testing.T) {
	r := gitlabRepo(t, "https://gitlab.com/team/widgets.git")
	hooks, paths, _ := gitlabServer(t)
	d, errOut := analyzeOnline(t, r, options{hooks: hooks(map[string]string{"GIT_WHY_FORGE": "bitbucket"})})
	if d.Online || len(*paths) != 0 {
		t.Errorf("online=%v requests=%v", d.Online, *paths)
	}
	if !strings.Contains(errOut, "GIT_WHY_FORGE must be github or gitlab") {
		t.Errorf("notice missing:\n%s", errOut)
	}
}
