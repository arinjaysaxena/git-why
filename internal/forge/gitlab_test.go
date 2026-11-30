package forge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/cache"
)

func newGitLab(t *testing.T, h http.Handler, token string) *GitLab {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	g, err := NewGitLab(GitLabOptions{Owner: "grp/sub", Repo: "proj", Token: token, BaseURL: srv.URL + "/api/v4"})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNewGitLabValidates(t *testing.T) {
	if _, err := NewGitLab(GitLabOptions{Owner: "o"}); err == nil {
		t.Fatal("expected error for missing repo")
	}
	g, err := NewGitLab(GitLabOptions{Host: "GitLab.Example.com", Owner: "o", Repo: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if g.baseURL != "https://gitlab.example.com/api/v4" || g.Authenticated() {
		t.Fatalf("baseURL=%q auth=%v", g.baseURL, g.Authenticated())
	}
}

func TestGitLabPullRequestsForCommit(t *testing.T) {
	g := newGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.EscapedPath(); got != "/api/v4/projects/grp%2Fsub%2Fproj/repository/commits/abc/merge_requests" {
			t.Errorf("path = %s", got)
		}
		if r.Header.Get("PRIVATE-TOKEN") != "tok" {
			t.Errorf("token header = %q", r.Header.Get("PRIVATE-TOKEN"))
		}
		_, _ = w.Write([]byte(`[
		 {"iid":7,"title":"Cap retries","description":"Closes #3","web_url":"https://gl/mr/7","state":"merged","merged_at":"2025-03-11T10:00:00Z","author":{"username":"maya"}},
		 {"iid":8,"title":"WIP","description":"","web_url":"https://gl/mr/8","state":"opened","merged_at":null,"author":{"username":"sam"}}]`))
	}), "tok")
	prs, err := g.PullRequestsForCommit(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 2 || prs[0].Number != 7 || !prs[0].Merged || prs[0].Author != "maya" || prs[0].Body != "Closes #3" || prs[0].MergedAt.Year() != 2025 {
		t.Fatalf("prs = %+v", prs)
	}
	if prs[1].Merged {
		t.Errorf("open MR reported merged")
	}
}

func TestGitLabUnknownCommitAndErrors(t *testing.T) {
	status := 404
	g := newGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"404 Commit Not Found"}`))
	}), "")
	if prs, err := g.PullRequestsForCommit(context.Background(), "dead"); err != nil || len(prs) != 0 {
		t.Fatalf("prs=%v err=%v", prs, err)
	}
	for _, s := range []int{401, 403, 429, 502} {
		status = s
		_, err := g.PullRequestsForCommit(context.Background(), "dead")
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("status %d: err = %v, want ErrUnavailable", s, err)
		}
	}
}

func TestGitLabIssue(t *testing.T) {
	g := newGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/issues/3") {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"iid":3,"title":"Retry storm","description":"loops forever","state":"closed","web_url":"https://gl/i/3","labels":["bug","p1"],"author":{"username":"lee"}}`))
	}), "")
	is, err := g.Issue(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if is.Number != 3 || is.Author != "lee" || is.State != "closed" || len(is.Labels) != 2 || is.Body != "loops forever" {
		t.Fatalf("issue = %+v", is)
	}
}

const discussionsPage1 = `[
 {"id":"d1","notes":[{"body":"mentioned in commit abc","system":true,"author":{"username":"bot"}}]},
 {"id":"d2","notes":[{"body":"General: please add a test","system":false,"author":{"username":"lee"},"created_at":"2025-03-01T00:00:00Z"}]},
 {"id":"d3","notes":[
   {"body":"Why 5 retries?","system":false,"author":{"username":"lee"},"created_at":"2025-03-02T00:00:00Z","resolved":true,
    "position":{"new_path":"svc/client.go","old_path":"svc/client.go","new_line":42,"line_range":{"start":{"new_line":40}}},
    "original_position":{"new_path":"svc/client.go","old_path":"svc/client.go","new_line":10}},
   {"body":"Backoff caps it","system":false,"author":{"username":"maya"},"created_at":"2025-03-03T00:00:00Z"}]}
]`

const discussionsPage2 = `[
 {"id":"d4","notes":[{"body":"outdated remark","system":false,"author":{"username":"lee"},
   "original_position":{"new_path":"old/name.go","old_path":"old/name.go","new_line":7}}]}
]`

func TestGitLabPullRequestDetails(t *testing.T) {
	g := newGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.EscapedPath()
		base := "/api/v4/projects/grp%2Fsub%2Fproj/merge_requests/7"
		switch {
		case p == base:
			_, _ = w.Write([]byte(`{"iid":7,"title":"Cap retries","description":"body","web_url":"https://gl/mr/7","state":"merged","merged_at":"2025-03-11T10:00:00Z","author":{"username":"maya"}}`))
		case p == base+"/closes_issues":
			_, _ = w.Write([]byte(`[{"iid":3},{"iid":4}]`))
		case p == base+"/discussions" && r.URL.Query().Get("page") == "1":
			w.Header().Set("X-Next-Page", "2")
			_, _ = w.Write([]byte(discussionsPage1))
		case p == base+"/discussions" && r.URL.Query().Get("page") == "2":
			_, _ = w.Write([]byte(discussionsPage2))
		default:
			t.Errorf("unexpected request %s?%s", p, r.URL.RawQuery)
			w.WriteHeader(404)
		}
	}), "tok")
	d, err := g.PullRequestDetails(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if d.Number != 7 || !d.Merged || d.Author != "maya" || len(d.ClosingIssues) != 2 || d.ClosingIssues[1] != 4 {
		t.Fatalf("details = %+v", d.PullRequest)
	}
	if len(d.Comments) != 1 || d.Comments[0].Body != "General: please add a test" {
		t.Fatalf("comments = %+v (system notes must be dropped)", d.Comments)
	}
	if len(d.Threads) != 2 || d.Truncated {
		t.Fatalf("threads = %+v truncated=%v", d.Threads, d.Truncated)
	}
	th := d.Threads[0]
	if th.Path != "svc/client.go" || th.Line != 42 || th.StartLine != 40 || th.OriginalLine != 10 || !th.Resolved || !th.Outdated || len(th.Comments) != 2 {
		t.Errorf("thread0 = %+v", th)
	}
	gone := d.Threads[1]
	if gone.Path != "old/name.go" || gone.Line != 0 || gone.OriginalLine != 7 || !gone.Outdated {
		t.Errorf("thread1 = %+v", gone)
	}
	// Threads feed the shared range filter: the historical line matches, the drifted current one does not need to.
	got := FilterThreads(d.Threads, []string{"svc/client.go"}, Range{}, Range{9, 12})
	if len(got) != 1 || got[0].Comments[0].Body != "Why 5 retries?" {
		t.Errorf("filtered = %+v", got)
	}
}

func TestGitLabDiscussionPaginationIsBounded(t *testing.T) {
	var calls atomic.Int32
	g := newGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/discussions"):
			calls.Add(1)
			w.Header().Set("X-Next-Page", "99")
			_, _ = w.Write([]byte(`[]`))
		case strings.HasSuffix(r.URL.Path, "/closes_issues"):
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`{"iid":1,"title":"t","state":"opened","author":{"username":"a"}}`))
		}
	}), "")
	d, err := g.PullRequestDetails(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Truncated || int(calls.Load()) != gitlabMaxPages {
		t.Fatalf("truncated=%v calls=%d", d.Truncated, calls.Load())
	}
}

func TestGitLabETagRevalidation(t *testing.T) {
	var full, revalidated atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			revalidated.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		full.Add(1)
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(`{"iid":3,"title":"Retry storm","state":"opened","author":{"username":"lee"}}`))
	}))
	t.Cleanup(srv.Close)
	c := cache.Open(t.TempDir())
	g, err := NewGitLab(GitLabOptions{Owner: "o", Repo: "r", BaseURL: srv.URL, Cache: c})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		is, err := g.Issue(context.Background(), 3)
		if err != nil || is.Title != "Retry storm" {
			t.Fatalf("round %d: %+v %v", i, is, err)
		}
	}
	if full.Load() != 1 || revalidated.Load() != 1 {
		t.Fatalf("full=%d revalidated=%d", full.Load(), revalidated.Load())
	}
}

func TestGitLabMessageShapes(t *testing.T) {
	cases := map[string]string{
		`{"message":"404 Not found"}`:  "404 Not found",
		`{"message":{"base":["bad"]}}`: `{"base":["bad"]}`,
		`{"error":"invalid_token"}`:    "invalid_token",
		`<html>oops</html>`:            "<html>oops</html>",
	}
	for in, want := range cases {
		if got := gitlabMessage([]byte(in)); got != want {
			t.Errorf("gitlabMessage(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestLimiterReadsGitLabHeaders(t *testing.T) {
	l := newLimiter()
	h := http.Header{}
	h.Set("RateLimit-Remaining", "0")
	h.Set("RateLimit-Reset", "4102444800") // far future: waiting would exceed maxWait
	l.observe(h)
	if err := l.wait(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("wait err = %v, want ErrUnavailable", err)
	}
}
