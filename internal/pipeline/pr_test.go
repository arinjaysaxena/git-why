package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
	"github.com/arinjaysaxena/git-why/internal/prdiff"
)

// prScenario adds a feature branch that raises the retry cap, adds a file and touches a lockfile, on top of the
// retry scenario. The fake knows the pull request as #900.
func prScenario(t *testing.T) (*pipelinetest.Retry, forge.PullRequestRefs) {
	t.Helper()
	s := pipelinetest.NewRetry(t)
	r := s.Repo
	r.Write("go.sum", "x\n")
	r.Commit("Add checksums")
	base := r.Head()
	r.Branch("feature").Checkout("feature")
	r.Write(s.Path, strings.Replace(r.Read(s.Path), "maxAttempts := 3", "maxAttempts := 5", 1))
	r.Write("go.sum", "y\n")
	r.Write("internal/retry/new.go", "package retry\n")
	r.Commit("Raise the retry cap")
	head := r.Head()
	r.Checkout("main")
	refs := forge.PullRequestRefs{Number: 900, Title: "Raise the retry cap", URL: "https://example.test/pull/900", BaseSHA: base, HeadSHA: head}
	s.Fake.Refs = map[int]forge.PullRequestRefs{900: refs}
	return s, refs
}

func TestRunPRExplainsTheReplacedLines(t *testing.T) {
	s, refs := prScenario(t)
	res, err := RunPR(context.Background(), Config{Git: gitx.New(s.Repo.Dir()), Forge: s.Fake}, PRRequest{Number: 900, Depth: 8})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Regions) != 1 {
		t.Fatalf("regions = %+v", res.Regions)
	}
	r := res.Regions[0]
	if r.Region.Path != s.Path || r.Region.Start != 4 || r.Result == nil {
		t.Fatalf("region = %+v", r)
	}
	if refs.BaseSHA != res.BaseRev {
		t.Errorf("base = %s, want the merge base %s", res.BaseRev, refs.BaseSHA)
	}
	var subjects []string
	for _, n := range r.Result.Graph.Nodes {
		subjects = append(subjects, n.Title)
	}
	joined := strings.Join(subjects, "|")
	if !strings.Contains(joined, "Cap retries") {
		t.Errorf("history of the replaced line should name the cap PR, got %q", joined)
	}
	reasons := map[prdiff.Reason]bool{}
	for _, sk := range res.Skipped {
		reasons[sk.Reason] = true
	}
	if !reasons[prdiff.ReasonGenerated] || !reasons[prdiff.ReasonNewFile] {
		t.Errorf("skipped = %+v", res.Skipped)
	}
	if !res.Online {
		t.Error("PR analysis is always online")
	}
}

func TestRunPRFallsBackToTheMergeCommitWhenTheHeadIsMissing(t *testing.T) {
	s, refs := prScenario(t)
	s.Repo.SquashMerge("feature", "Raise the retry cap (#900)")
	refs.HeadSHA = strings.Repeat("0", 40) // a fork branch that was never fetched
	refs.Merged = true
	refs.MergeSHA = s.Repo.Head()
	s.Fake.Refs[900] = refs
	res, err := RunPR(context.Background(), Config{Git: gitx.New(s.Repo.Dir()), Forge: s.Fake}, PRRequest{Number: 900, Depth: 8})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Regions) != 1 || res.Regions[0].Result == nil {
		t.Fatalf("regions = %+v", res.Regions)
	}
	if len(res.Notices) != 1 || !strings.Contains(res.Notices[0], "merge commit") {
		t.Errorf("notices = %q", res.Notices)
	}
}

func TestRunPRErrors(t *testing.T) {
	s, refs := prScenario(t)
	cfg := Config{Git: gitx.New(s.Repo.Dir()), Forge: s.Fake}
	ctx := context.Background()

	if _, err := RunPR(ctx, Config{Git: cfg.Git}, PRRequest{Number: 900}); err == nil || !strings.Contains(err.Error(), "forge") {
		t.Errorf("no forge: %v", err)
	}
	if _, err := RunPR(ctx, cfg, PRRequest{Number: 404}); err == nil || !forge.NotFound(errors.Unwrap(err)) && !strings.Contains(err.Error(), "#404") {
		t.Errorf("unknown PR: %v", err)
	}
	refs.HeadSHA = strings.Repeat("1", 40)
	s.Fake.Refs[900] = refs
	_, err := RunPR(ctx, cfg, PRRequest{Number: 900})
	if !errors.Is(err, ErrPRUnavailable) || !strings.Contains(err.Error(), "pull/900/head") {
		t.Errorf("unfetched PR: %v", err)
	}
	s.Fake.Err = errors.New("boom")
	if _, err := RunPR(ctx, cfg, PRRequest{Number: 900}); err == nil {
		t.Error("forge failure should fail the run")
	}
}
