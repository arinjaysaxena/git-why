package mirror_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/mirror"
	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
)

var fixedNow = func() time.Time { return time.Date(2025, 4, 2, 9, 30, 0, 0, time.UTC) }

func sync(t *testing.T, st *mirror.Store, f forge.Forge, shas []string, opt mirror.SyncOptions) (mirror.SyncResult, error) {
	t.Helper()
	opt.Now = fixedNow
	return mirror.Sync(context.Background(), st, f, shas, opt)
}

func TestSyncMirrorsPullRequestsAndIssues(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	st := mirror.Open(t.TempDir())
	res, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{Owner: "o", Repo: "r"})
	if err != nil {
		t.Fatal(err)
	}
	want := mirror.SyncResult{Commits: 2, PullRequests: 2, Issues: 1}
	if res != want {
		t.Fatalf("result = %+v, want %+v", res, want)
	}
	meta, ok, err := st.Meta()
	if err != nil || !ok {
		t.Fatalf("meta: %v %v", ok, err)
	}
	if meta.Commits != 2 || meta.PullRequests != 2 || meta.Issues != 1 || !meta.SyncedAt.Equal(fixedNow()) {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestMirrorServesWhatTheForgeServed(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	st := mirror.Open(t.TempDir())
	if _, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := mirror.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, sha := range sc.SHAs {
		got, err := m.PullRequestsForCommit(ctx, sha)
		want := sc.Fake.PRs[sha]
		// The mirror answers with the stored details, which carry the body the commit lookup lacks.
		if err != nil || len(got) != 1 || got[0].Number != want[0].Number || got[0].Title != want[0].Title || !got[0].MergedAt.Equal(want[0].MergedAt) {
			t.Errorf("PullRequestsForCommit(%s) = %+v, %v", sha, got, err)
		}
	}
	d, err := m.PullRequestDetails(ctx, 812)
	if err != nil || !reflect.DeepEqual(d, sc.Fake.Details[812]) {
		t.Errorf("details = %+v, %v", d, err)
	}
	is, err := m.Issue(ctx, 799)
	if err != nil || !reflect.DeepEqual(is, sc.Fake.Issues[799]) {
		t.Errorf("issue = %+v, %v", is, err)
	}
}

func TestMirrorMissesAreNotFoundErrors(t *testing.T) {
	m, err := mirror.New(mirror.Open(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, e1 := m.PullRequestsForCommit(ctx, "abc")
	_, e2 := m.PullRequestDetails(ctx, 1)
	_, e3 := m.Issue(ctx, 1)
	_, e4 := m.PullRequestRefs(ctx, 1)
	for i, err := range []error{e1, e2, e3, e4} {
		if !forge.NotFound(err) {
			t.Errorf("miss %d = %v, want a not-found error", i, err)
		}
		if errors.Is(err, forge.ErrUnavailable) {
			t.Errorf("miss %d must not read as the forge being down", i)
		}
	}
}

func TestSyncedCommitWithoutPullRequestsIsAnEmptyHitNotAMiss(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	st := mirror.Open(t.TempDir())
	if _, err := sync(t, st, sc.Fake, []string{"deadbeef"}, mirror.SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	m, _ := mirror.New(st)
	got, err := m.PullRequestsForCommit(context.Background(), "deadbeef")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, %v; want an empty list", got, err)
	}
}

func TestSyncIsIncremental(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	st := mirror.Open(t.TempDir())
	if _, err := sync(t, st, sc.Fake, sc.SHAs[:1], mirror.SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	before := sc.Fake.Calls["prs"]
	res, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Commits != 1 || res.PullRequests != 1 {
		t.Fatalf("second sync = %+v", res)
	}
	if got := sc.Fake.Calls["prs"] - before; got != 1 {
		t.Fatalf("looked up %d commits, want only the new one", got)
	}
	again, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{})
	if err != nil || again.Skipped != 2 || again.Commits != 0 || again.PullRequests != 0 {
		t.Fatalf("third sync = %+v, %v", again, err)
	}
	refreshed, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{Refresh: true})
	if err != nil || refreshed.Commits != 2 || refreshed.PullRequests != 2 {
		t.Fatalf("refresh = %+v, %v", refreshed, err)
	}
}

func TestSyncSavesProgressWhenTheForgeBecomesUnavailable(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	st := mirror.Open(t.TempDir())
	down := &pipelinetest.Fake{Err: errors.Join(forge.ErrUnavailable, errors.New("rate limited"))}
	_, err := sync(t, st, down, sc.SHAs, mirror.SyncOptions{})
	if !errors.Is(err, forge.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	idx, err := st.Index()
	if err != nil || len(idx) != 0 {
		t.Fatalf("index after total outage = %v, %v", idx, err)
	}
	// The next run, with the forge back, completes the job.
	res, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{})
	if err != nil || res.Commits != 2 {
		t.Fatalf("recovery = %+v, %v", res, err)
	}
}

func TestSyncLeavesCommitsUnindexedWhenTheirPullRequestFailed(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	delete(sc.Fake.Details, 812) // the forge answers 404 for the details of #812
	st := mirror.Open(t.TempDir())
	res, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != 1 || res.Failed != 1 {
		t.Fatalf("result = %+v", res)
	}
	idx, _ := st.Index()
	if _, ok := idx[sc.SHAs[1]]; ok {
		t.Fatal("a commit whose pull request could not be fetched must be retried by the next sync")
	}
}

func TestStoreRejectsCorruptFilesWithAHint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "commits.json"), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := mirror.Open(dir).Index()
	if err == nil || !contains(err.Error(), "mirror clear") {
		t.Fatalf("err = %v, want a corruption hint", err)
	}
}

func TestStoreIgnoresAnIncompatibleVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"version": 99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := mirror.Open(dir).Meta(); ok || err != nil {
		t.Fatalf("ok=%v err=%v, want an empty store", ok, err)
	}
}

func TestClearRemovesEverything(t *testing.T) {
	sc := pipelinetest.NewRetry(t)
	dir := filepath.Join(t.TempDir(), "m")
	st := mirror.Open(dir)
	if _, err := sync(t, st, sc.Fake, sc.SHAs, mirror.SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	n, err := st.Clear()
	if err != nil || n != 5 { // meta, commits, two pulls, one issue
		t.Fatalf("Clear = %d, %v", n, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("store directory still exists: %v", err)
	}
	if n, err := st.Clear(); err != nil || n != 0 {
		t.Fatalf("clearing an empty store = %d, %v", n, err)
	}
}

func TestDirForSeparatesRepositoriesAndSanitisesNames(t *testing.T) {
	a := mirror.DirFor("/base", forge.KindGitHub, "Acme", "tool")
	b := mirror.DirFor("/base", forge.KindGitLab, "Acme", "tool")
	if a == b {
		t.Fatal("different forges must not share a directory")
	}
	c := mirror.DirFor("/base", forge.KindGitHub, "../evil", "a/b")
	if want := filepath.Join("/base", "mirror", "github", ".._evil", "a_b"); c != want {
		t.Fatalf("DirFor = %q, want %q", c, want)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestReviewThreadsKeepsOnlyCurrentAnchors(t *testing.T) {
	s := mirror.Open(t.TempDir())
	put := func(n int, threads ...forge.ReviewThread) {
		t.Helper()
		if err := s.PutPull(mirror.Pull{Details: forge.PullRequestDetails{PullRequest: forge.PullRequest{Number: n}, Threads: threads}}); err != nil {
			t.Fatal(err)
		}
	}
	put(7,
		forge.ReviewThread{Path: "a.go", Line: 10},
		forge.ReviewThread{Path: "a.go", Line: 20, StartLine: 15},
		forge.ReviewThread{Path: "a.go", Line: 30, StartLine: 40}, // inverted range falls back to the line
		forge.ReviewThread{Path: "a.go", Line: 5, Outdated: true},
		forge.ReviewThread{Path: "a.go", Line: 0, OriginalLine: 9},
		forge.ReviewThread{Path: "", Line: 3},
	)
	put(2, forge.ReviewThread{Path: "b.go", Line: 1})
	got, err := s.ReviewThreads()
	if err != nil {
		t.Fatal(err)
	}
	want := []mirror.ReviewThread{
		{Pull: 2, Path: "b.go", Start: 1, End: 1},
		{Pull: 7, Path: "a.go", Start: 10, End: 10},
		{Pull: 7, Path: "a.go", Start: 15, End: 20},
		{Pull: 7, Path: "a.go", Start: 30, End: 30},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("thread %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestReviewThreadsEmptyStore(t *testing.T) {
	got, err := mirror.Open(t.TempDir()).ReviewThreads()
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}
