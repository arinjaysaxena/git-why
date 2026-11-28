package rank

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/forge"
)

var now = time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)

func years(n float64) time.Time { return now.Add(-time.Duration(n * 365 * 24 * float64(time.Hour))) }

func partNamed(t *testing.T, s *Score, name string) Part {
	t.Helper()
	for _, p := range s.Parts {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("%s has no %q part: %+v", s.ID, name, s.Parts)
	return Part{}
}

func hasPart(s *Score, name string) bool {
	for _, p := range s.Parts {
		if p.Name == name {
			return true
		}
	}
	return false
}

func link(t *testing.T, g *evidence.Graph, from, to string, typ evidence.EdgeType) {
	t.Helper()
	if err := g.Link(from, to, typ); err != nil {
		t.Fatal(err)
	}
}

func TestKeywordsSplitIdentifiersAndDropNoise(t *testing.T) {
	got := Keywords([]string{"maxAttempts := 3", "if err != nil { return retry_limit }"})
	want := []string{"attempts", "maxattempts", "retry", "retry_limit", "limit"}
	for _, w := range want {
		found := false
		for _, g := range got {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Errorf("Keywords missing %q: %v", w, got)
		}
	}
	for _, noise := range []string{"return", "nil", "err", "max"} {
		for _, g := range got {
			if g == noise {
				t.Errorf("Keywords kept noise word %q", noise)
			}
		}
	}
	if !reflect.DeepEqual(got, sorted(got)) {
		t.Errorf("Keywords not sorted: %v", got)
	}
}

func sorted(in []string) []string {
	out := append([]string(nil), in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestCommitScoring(t *testing.T) {
	g := evidence.NewGraph()
	intro := g.Add(evidence.Node{Kind: evidence.KindCommit, Title: "Cap attempts", Time: years(0), LineOverlap: 1, Introduced: true})
	mid := g.Add(evidence.Node{Kind: evidence.KindCommit, Title: "tidy", Time: years(2), LineOverlap: 0.5})
	moved := g.Add(evidence.Node{Kind: evidence.KindCommit, Title: "Move file", Time: years(0), Renamed: true})
	r := Compute(g, Options{Now: now, Range: forge.Range{Start: 1, End: 1}, Code: []string{"maxAttempts := 3"}})

	s := r.Scores[intro.ID]
	if got := partNamed(t, s, "overlap").Value; got != 3 {
		t.Errorf("overlap = %v, want 3", got)
	}
	if got := partNamed(t, s, "introduced").Value; got != WeightIntroduced {
		t.Errorf("introduced = %v", got)
	}
	if got := partNamed(t, s, "recency").Value; got != 1 {
		t.Errorf("recency of a brand-new commit = %v, want 1", got)
	}
	if hits := partNamed(t, s, "keywords"); hits.Value != WeightKeyword || !strings.Contains(hits.Note, "attempts") {
		t.Errorf("keywords part = %+v", hits)
	}
	// Two years is exactly one half-life.
	if got := partNamed(t, r.Scores[mid.ID], "recency").Value; got < 0.499 || got > 0.501 {
		t.Errorf("recency after one half-life = %v, want 0.5", got)
	}
	if got := partNamed(t, r.Scores[mid.ID], "overlap").Value; got != 1.5 {
		t.Errorf("half overlap = %v, want 1.5", got)
	}
	if !hasPart(r.Scores[moved.ID], "rename-only") || r.Scores[moved.ID].Total >= r.Scores[mid.ID].Total {
		t.Errorf("rename-only commit should be penalised: %+v", r.Scores[moved.ID])
	}
	if r.Scores[intro.ID].Total <= r.Scores[mid.ID].Total {
		t.Error("introducing commit should outrank a partial overlap")
	}
}

func TestReviewCommentAnchoring(t *testing.T) {
	g := evidence.NewGraph()
	exact := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Body: "keep this cap, the balancer times out", Line: 42, Time: years(0)})
	drifted := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Body: "keep this cap, the balancer times out", Line: 30, Outdated: true, Time: years(0)})
	lgtm := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Body: "lgtm!", Line: 42, Time: years(0)})
	r := Compute(g, Options{Now: now, Range: forge.Range{Start: 40, End: 44}})

	if !hasPart(r.Scores[exact.ID], "exact-anchor") || hasPart(r.Scores[exact.ID], "near-anchor") {
		t.Errorf("exact comment parts: %+v", r.Scores[exact.ID].Parts)
	}
	if !hasPart(r.Scores[drifted.ID], "near-anchor") || hasPart(r.Scores[drifted.ID], "exact-anchor") {
		t.Errorf("drifted comment parts: %+v", r.Scores[drifted.ID].Parts)
	}
	if r.Scores[exact.ID].Total <= r.Scores[drifted.ID].Total {
		t.Error("exact anchor should outrank a drifted anchor")
	}
	if !hasPart(r.Scores[lgtm.ID], "trivial") || r.Scores[lgtm.ID].Total >= r.Scores[exact.ID].Total {
		t.Errorf("trivial comment should be penalised: %+v", r.Scores[lgtm.ID])
	}
}

func TestPullRequestsAndIssuesInheritFromLinkedNodes(t *testing.T) {
	g := evidence.NewGraph()
	c := g.Add(evidence.Node{Kind: evidence.KindCommit, Title: "x", LineOverlap: 1, Introduced: true, Time: years(0)})
	pr := g.Add(evidence.Node{Kind: evidence.KindPullRequest, Number: 1, Title: "x", Merged: true})
	closes := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 2, Title: "x"})
	mentions := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 3, Title: "x"})
	orphan := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 4, Title: "x"})
	link(t, g, c.ID, pr.ID, evidence.EdgeIntroducedBy)
	link(t, g, pr.ID, closes.ID, evidence.EdgeCloses)
	link(t, g, pr.ID, mentions.ID, evidence.EdgeMentions)
	r := Compute(g, Options{Now: now, Range: forge.Range{Start: 1, End: 1}})

	inh := partNamed(t, r.Scores[pr.ID], "inherited")
	if want := round(PrInheritance * r.Scores[c.ID].Total); inh.Value != want || inh.Note != "from "+c.ID {
		t.Errorf("PR inherited = %+v, want %v from %s", inh, want, c.ID)
	}
	if r.Scores[closes.ID].Total <= r.Scores[mentions.ID].Total || r.Scores[mentions.ID].Total <= 0 {
		t.Errorf("closing issue %v should outrank mentioned issue %v", r.Scores[closes.ID].Total, r.Scores[mentions.ID].Total)
	}
	if r.Scores[orphan.ID].Total != 0 {
		t.Errorf("unlinked issue scored %v", r.Scores[orphan.ID].Total)
	}
}

func TestMaintainerBonus(t *testing.T) {
	g := evidence.NewGraph()
	a := g.Add(evidence.Node{Kind: evidence.KindPullRequest, Number: 1, Maintainer: true, Author: "maya"})
	b := g.Add(evidence.Node{Kind: evidence.KindPullRequest, Number: 2})
	r := Compute(g, Options{Now: now})
	if r.Scores[a.ID].Total-r.Scores[b.ID].Total != WeightMaintainer {
		t.Errorf("maintainer delta = %v", r.Scores[a.ID].Total-r.Scores[b.ID].Total)
	}
}

func TestOrderedIsBestFirstAndStable(t *testing.T) {
	g := evidence.NewGraph()
	g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 1})
	g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 2})
	g.Add(evidence.Node{Kind: evidence.KindCommit, Introduced: true, LineOverlap: 1, Time: years(0)})
	r := Compute(g, Options{Now: now, Range: forge.Range{Start: 1, End: 1}})
	var ids []string
	for _, s := range r.Ordered() {
		ids = append(ids, s.ID)
	}
	if want := []string{"C1", "I1", "I2"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("Ordered = %v, want %v", ids, want)
	}
}
