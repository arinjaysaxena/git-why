package rank

import (
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/forge"
)

func fixture(t *testing.T) *evidence.Graph {
	t.Helper()
	g := evidence.NewGraph()
	intro := g.Add(evidence.Node{Kind: evidence.KindCommit, SHA: "a1b2c3d4e5", Title: "Cap attempts", Introduced: true, LineOverlap: 1, Time: years(0)})
	noise := g.Add(evidence.Node{Kind: evidence.KindCommit, SHA: "b2c3d4e5f6", Title: "whitespace", Time: years(8)})
	pr := g.Add(evidence.Node{Kind: evidence.KindPullRequest, Number: 812, Title: "Cap retries", Merged: true})
	cm := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Author: "dev-lee", Body: "3 matches the balancer timeout window", Line: 42, Time: years(0)})
	lgtm := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Author: "x", Body: "lgtm", Line: 42, Time: years(0)})
	issue := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 799, Title: "Retry storms"})
	stray := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 5, Title: "Unrelated"})
	link(t, g, intro.ID, pr.ID, evidence.EdgeIntroducedBy)
	link(t, g, cm.ID, pr.ID, evidence.EdgeDiscussedIn)
	link(t, g, lgtm.ID, pr.ID, evidence.EdgeDiscussedIn)
	link(t, g, pr.ID, issue.ID, evidence.EdgeCloses)
	link(t, g, noise.ID, stray.ID, evidence.EdgeMentions)
	return g
}

func ids(g *evidence.Graph) []string {
	var out []string
	for _, n := range g.Nodes {
		out = append(out, n.ID)
	}
	return out
}

func TestPruneKeepsFocusedEvidenceWithStableIDs(t *testing.T) {
	g := fixture(t)
	opts := Options{Now: now, Range: forge.Range{Start: 40, End: 44}}
	r := Compute(g, opts)
	pruned := Prune(g, r, opts)

	if got, want := strings.Join(ids(pruned), " "), "C1 PR1 R1 I1"; got != want {
		t.Fatalf("kept %q, want %q\n%s", got, want, Explain(g, r))
	}
	// IDs of survivors are the original ones, and edges between survivors remain.
	if pruned.Node("PR1").Number != 812 || len(pruned.In("PR1", evidence.EdgeIntroducedBy)) != 1 {
		t.Error("pruned graph lost the PR or its edge")
	}
	if len(pruned.Edges) != 3 {
		t.Errorf("edges = %+v", pruned.Edges)
	}
	if len(g.Nodes) != 7 {
		t.Error("Prune mutated the input graph")
	}
	for id, s := range r.Scores {
		kept := pruned.Node(id) != nil
		if s.Kept != kept {
			t.Errorf("%s Kept=%v but present=%v", id, s.Kept, kept)
		}
		if !kept && s.Reason == "" {
			t.Errorf("%s dropped without a reason", id)
		}
		if kept && s.Reason != "" {
			t.Errorf("%s kept with reason %q", id, s.Reason)
		}
	}
}

func TestPruneAlwaysKeepsTheIntroducingCommit(t *testing.T) {
	g := evidence.NewGraph()
	g.Add(evidence.Node{Kind: evidence.KindCommit, Title: "ancient", Introduced: true, Time: years(30)})
	r := Compute(g, Options{Now: now})
	if got := Prune(g, r, Options{Now: now, MinScore: 100}); len(got.Nodes) != 1 {
		t.Fatalf("introducing commit was pruned: %v", ids(got))
	}
}

func TestPruneCapsEachKind(t *testing.T) {
	g := evidence.NewGraph()
	for i := 0; i < 5; i++ {
		g.Add(evidence.Node{Kind: evidence.KindCommit, LineOverlap: 1, Time: years(float64(i))})
	}
	opts := Options{Now: now, Range: forge.Range{Start: 1, End: 1}, Max: map[evidence.Kind]int{evidence.KindCommit: 2}}
	r := Compute(g, opts)
	pruned := Prune(g, r, opts)
	if got, want := strings.Join(ids(pruned), " "), "C1 C2"; got != want {
		t.Fatalf("kept %q, want the two most recent (%q)", got, want)
	}
	if !strings.Contains(r.Scores["C5"].Reason, "beyond the 2 highest-ranked commits") {
		t.Errorf("reason = %q", r.Scores["C5"].Reason)
	}
}

func TestPruneDropsIssuesNothingLinksTo(t *testing.T) {
	g := evidence.NewGraph()
	c := g.Add(evidence.Node{Kind: evidence.KindCommit, LineOverlap: 1, Introduced: true, Time: years(0)})
	weak := g.Add(evidence.Node{Kind: evidence.KindCommit, Title: "old", Time: years(10)})
	is := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 9, Title: "linked only from a pruned commit", Body: "retry storm limit attempts"})
	link(t, g, weak.ID, is.ID, evidence.EdgeMentions)
	_ = c
	opts := Options{Now: now, Range: forge.Range{Start: 1, End: 1}, Code: []string{"retryStorm := attempts + limit"}, MinScore: 0.1}
	r := Compute(g, opts)
	pruned := Prune(g, r, opts)
	if pruned.Node(is.ID) != nil {
		t.Fatalf("issue survived without a surviving referrer: %v", ids(pruned))
	}
	if r.Scores[is.ID].Reason != "nothing that survived links to it" {
		t.Errorf("reason = %q", r.Scores[is.ID].Reason)
	}
}

func TestPruneNegativeMinKeepsEverything(t *testing.T) {
	g := fixture(t)
	opts := Options{Now: now, Range: forge.Range{Start: 40, End: 44}, MinScore: -10}
	r := Compute(g, opts)
	if got := Prune(g, r, opts); len(got.Nodes) != 7 {
		t.Fatalf("kept %v", ids(got))
	}
}

func TestExplainListsBreakdownAndDropReasons(t *testing.T) {
	g := fixture(t)
	opts := Options{Now: now, Range: forge.Range{Start: 40, End: 44}}
	r := Compute(g, opts)
	Prune(g, r, opts)
	out := Explain(g, r)
	for _, want := range []string{"C1", "a1b2c3d Cap attempts", "introduced", "exact-anchor", "#812 Cap retries", "dropped: score", "inherited"} {
		if !strings.Contains(out, want) {
			t.Errorf("Explain output missing %q:\n%s", want, out)
		}
	}
	// Best first: the introducing commit leads the table.
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[1], "C1") {
		t.Errorf("first row = %q", lines[1])
	}
}
