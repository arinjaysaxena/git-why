package narrate

import (
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/evidence"
)

func sampleGraph() *evidence.Graph {
	g := evidence.NewGraph()
	day := time.Date(2025, 3, 11, 12, 0, 0, 0, time.UTC)
	c := g.Add(evidence.Node{Kind: evidence.KindCommit, SHA: "a1b2c3d4e5f6", Title: "Cap retries (#812)", Author: "Maya", Time: day, Added: []string{"x"}, Removed: []string{"y", "z"}})
	pr := g.Add(evidence.Node{Kind: evidence.KindPullRequest, Number: 812, Title: "Cap retries", Author: "maya", Merged: true, Time: day, Body: "Unbounded retries took the service down.\n\n\n\nSee #799."})
	is := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 799, Title: "Retry storms", Author: "ops", State: "closed", Labels: []string{"incident"}})
	rc := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Author: "dev-lee", Path: "retry.go", Line: 4, Body: "3 matches the LB timeout"})
	_ = g.Link(c.ID, pr.ID, evidence.EdgeIntroducedBy)
	_ = g.Link(pr.ID, is.ID, evidence.EdgeCloses)
	_ = g.Link(rc.ID, pr.ID, evidence.EdgeDiscussedIn)
	return g
}

func TestBuildPromptListsEveryNodeUnderItsStableID(t *testing.T) {
	msgs := BuildPrompt(sampleGraph(), "retry.go:4", []string{"maxAttempts := 3"})
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("messages = %+v", msgs)
	}
	user := msgs[1].Content
	for _, want := range []string{
		"Target: retry.go:4", "maxAttempts := 3",
		"[C1] commit a1b2c3d, 2025-03-11, by Maya: Cap retries (#812)", "change to these lines: -2 +1", "introduced-by [PR1]",
		"[PR1] pull request #812 (merged 2025-03-11) by maya: Cap retries", "closes [I1]",
		"[I1] issue #799 (closed) by ops: Retry storms [labels: incident]",
		"[R1] review comment by dev-lee on retry.go:4", "3 matches the LB timeout", "discussed-in [PR1]",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("prompt lacks %q:\n%s", want, user)
		}
	}
	if strings.Contains(user, "\n\n\n") {
		t.Error("runs of blank lines inside bodies should be collapsed")
	}
}

func TestSystemPromptDemandsCitationsAndSections(t *testing.T) {
	sys := BuildPrompt(evidence.NewGraph(), "x.go:1", nil)[0].Content
	for _, want := range []string{"[C1]", "ONLY", "## " + SectionWhy, "## " + SectionConstraints, "## " + SectionTried} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
	if strings.Index(sys, SectionWhy) > strings.Index(sys, SectionConstraints) || strings.Index(sys, SectionConstraints) > strings.Index(sys, SectionTried) {
		t.Error("sections must be listed in order")
	}
}

func TestBuildPromptBoundsLongBodiesAndTotalSize(t *testing.T) {
	g := evidence.NewGraph()
	for i := 0; i < 80; i++ {
		g.Add(evidence.Node{Kind: evidence.KindReviewComment, Author: "a", Path: "f.go", Body: strings.Repeat("word ", 1000)})
	}
	user := BuildPrompt(g, "f.go:1", nil)[1].Content
	if len(user) > maxEvidenceChars+2000 {
		t.Errorf("prompt is %d bytes, evidence budget is %d", len(user), maxEvidenceChars)
	}
	if !strings.Contains(user, "[…]") || !strings.Contains(user, "were left out") {
		t.Error("clipping and omission must be announced to the model")
	}
	if !strings.Contains(user, "[R1]") {
		t.Error("the first items must survive")
	}
}

func TestBuildPromptIsDeterministic(t *testing.T) {
	a := BuildPrompt(sampleGraph(), "retry.go:4", nil)[1].Content
	b := BuildPrompt(sampleGraph(), "retry.go:4", nil)[1].Content
	if a != b {
		t.Error("same graph must give the same prompt")
	}
}
