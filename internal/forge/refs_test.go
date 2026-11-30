package forge

import (
	"context"
	"net/http"
	"testing"
)

func TestGitHubPullRequestRefs(t *testing.T) {
	g := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls/12":
			_, _ = w.Write([]byte(`{"number":12,"title":"Cap retries","html_url":"https://x/12","merged_at":"2025-03-11T10:00:00Z","merge_commit_sha":"mmm","base":{"sha":"bbb"},"head":{"sha":"hhh"}}`))
		case "/repos/o/r/pulls/13":
			// An open pull request reports a speculative test-merge commit; it must not be taken for a merge.
			_, _ = w.Write([]byte(`{"number":13,"title":"WIP","html_url":"https://x/13","merged_at":null,"merge_commit_sha":"speculative","base":{"sha":"b2"},"head":{"sha":"h2"}}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
		}
	}), "")
	ctx := context.Background()
	got, err := g.PullRequestRefs(ctx, 12)
	if err != nil {
		t.Fatal(err)
	}
	want := PullRequestRefs{Number: 12, Title: "Cap retries", URL: "https://x/12", Merged: true, BaseSHA: "bbb", HeadSHA: "hhh", MergeSHA: "mmm"}
	if got != want {
		t.Errorf("refs = %+v, want %+v", got, want)
	}
	open, err := g.PullRequestRefs(ctx, 13)
	if err != nil || open.Merged || open.MergeSHA != "" || open.HeadSHA != "h2" {
		t.Errorf("open refs = %+v, %v", open, err)
	}
	if _, err := g.PullRequestRefs(ctx, 99); !NotFound(err) {
		t.Errorf("unknown PR error = %v", err)
	}
}

func TestGitLabPullRequestRefs(t *testing.T) {
	g := newGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/grp%2Fsub%2Fproj/merge_requests/7":
			_, _ = w.Write([]byte(`{"iid":7,"title":"Cap retries","web_url":"https://gl/mr/7","state":"merged","merged_at":"2025-03-11T10:00:00Z","merge_commit_sha":null,"squash_commit_sha":"sq1","sha":"head1","diff_refs":{"base_sha":"base1","head_sha":"head1"}}`))
		case "/api/v4/projects/grp%2Fsub%2Fproj/merge_requests/8":
			_, _ = w.Write([]byte(`{"iid":8,"title":"WIP","web_url":"https://gl/mr/8","state":"opened","merged_at":null,"merge_commit_sha":null,"sha":"head2","diff_refs":{"base_sha":"","head_sha":""}}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"404 Not found"}`))
		}
	}), "")
	ctx := context.Background()
	got, err := g.PullRequestRefs(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	want := PullRequestRefs{Number: 7, Title: "Cap retries", URL: "https://gl/mr/7", Merged: true, BaseSHA: "base1", HeadSHA: "head1", MergeSHA: "sq1"}
	if got != want {
		t.Errorf("refs = %+v, want %+v", got, want)
	}
	open, err := g.PullRequestRefs(ctx, 8)
	if err != nil || open.Merged || open.HeadSHA != "head2" || open.MergeSHA != "" {
		t.Errorf("open refs = %+v, %v", open, err)
	}
	if _, err := g.PullRequestRefs(ctx, 99); !NotFound(err) {
		t.Errorf("unknown MR error = %v", err)
	}
}
