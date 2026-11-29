package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
	"github.com/arinjaysaxena/git-why/internal/target"
)

func run(t *testing.T, s *pipelinetest.Retry, f forge.Forge) *pipeline.Result {
	t.Helper()
	cfg := pipeline.Config{Git: gitx.New(s.Repo.Dir()), Owner: "acme", Repo: "app"}
	if f != nil {
		cfg.Forge = f
	}
	res, err := pipeline.Run(context.Background(), cfg, pipeline.Request{Target: target.Target{File: s.Path, Start: s.Line, End: s.Line}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunBuildsEvidenceFromHistoryAndForge(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	res := run(t, s, s.Fake)

	if res.Stop != history.StopIntroduced || !res.Online || len(res.Notices) != 0 {
		t.Fatalf("stop=%s online=%v notices=%v", res.Stop, res.Online, res.Notices)
	}
	if got := res.Code; len(got) != 1 || got[0] != "\tmaxAttempts := 3" {
		t.Fatalf("code = %q", got)
	}
	counts := res.Graph.Counts()
	want := map[evidence.Kind]int{evidence.KindCommit: 2, evidence.KindPullRequest: 2, evidence.KindIssue: 1, evidence.KindReviewComment: 1}
	for k, n := range want {
		if counts[k] != n {
			t.Errorf("%s nodes = %d, want %d (counts %v)", k, counts[k], n, counts)
		}
	}
	for _, n := range res.Graph.OfKind(evidence.KindReviewComment) {
		if n.Author != "dev-lee" {
			t.Errorf("unexpected review comment by %s: the unrelated nit must be filtered", n.Author)
		}
	}
	is := res.Graph.ByNumber(evidence.KindIssue, 799)
	if is == nil || len(res.Graph.In(is.ID, evidence.EdgeCloses)) == 0 {
		t.Fatalf("issue 799 should be closed by a pull request: %+v", is)
	}
}

func TestRunWithoutForgeIsLocalOnly(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	res := run(t, s, nil)
	if res.Online {
		t.Error("Online should be false without a forge")
	}
	c := res.Graph.Counts()
	if c[evidence.KindCommit] != 2 || c[evidence.KindPullRequest] != 0 {
		t.Errorf("counts = %v", c)
	}
	// The commit messages still reference #812, #799 and #640; they are reported as not fetched.
	if len(res.Graph.Unresolved) == 0 {
		t.Error("references found in commit messages should be listed as unresolved")
	}
}

func TestRunDegradesWhenForgeIsUnavailable(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	s.Fake.Err = fmt.Errorf("github: %w: rate limited", forge.ErrUnavailable)
	res := run(t, s, s.Fake)
	if len(res.Notices) != 1 {
		t.Fatalf("want one notice, got %v", res.Notices)
	}
	if res.Graph.Counts()[evidence.KindCommit] != 2 {
		t.Errorf("local evidence must survive: %v", res.Graph.Counts())
	}
	// After the first unavailable answer no further requests go out beyond those already in flight.
	if n := s.Fake.Calls["details"] + s.Fake.Calls["issue"]; n != 0 {
		t.Errorf("made %d follow-up requests after the forge went away", n)
	}
}

func TestRunSkipsNotFoundAndReportsOtherFailures(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	delete(s.Fake.Issues, 799)
	res := run(t, s, s.Fake)
	if len(res.Notices) != 0 {
		t.Errorf("a 404 is not worth a notice: %v", res.Notices)
	}
	if res.Graph.ByNumber(evidence.KindIssue, 799) != nil {
		t.Error("issue 799 was not fetched and must not appear")
	}

	s2 := pipelinetest.NewRetry(t)
	f := &failingIssues{Fake: s2.Fake}
	res = run(t, s2, f)
	if len(res.Notices) != 1 {
		t.Fatalf("notices = %v", res.Notices)
	}
}

type failingIssues struct{ *pipelinetest.Fake }

func (f *failingIssues) Issue(context.Context, int) (forge.Issue, error) {
	return forge.Issue{}, errors.New("boom")
}

func TestRunRejectsMissingFileAndOutOfRangeLines(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	cfg := pipeline.Config{Git: gitx.New(s.Repo.Dir())}
	for name, tgt := range map[string]target.Target{
		"missing file": {File: "nope.go", Start: 1, End: 1},
		"past the end": {File: s.Path, Start: 500, End: 500},
	} {
		if _, err := pipeline.Run(context.Background(), cfg, pipeline.Request{Target: tgt}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRunResolvesSymbolTargets(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	cfg := pipeline.Config{Git: gitx.New(s.Repo.Dir())}
	res, err := pipeline.Run(context.Background(), cfg, pipeline.Request{Target: target.Target{File: s.Path, Symbol: "Do"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Resolved.Start != 3 || res.Resolved.Symbol == "" || len(res.Code) < 5 {
		t.Errorf("resolved = %+v, code lines = %d", res.Resolved, len(res.Code))
	}
}
