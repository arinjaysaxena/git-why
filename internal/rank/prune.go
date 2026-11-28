package rank

import (
	"fmt"
	"sort"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/evidence"
)

// Prune drops low-value nodes and returns the focused graph. Node IDs are
// preserved. The ranking's Kept and Reason fields record every decision.
//
// A node survives when it scores at least MinScore and is within the per-kind
// cap, with three structural rules on top:
//   - the commit that introduced the lines is always kept;
//   - a pull request that a surviving commit or review comment points at is kept,
//     so no evidence loses its context;
//   - an issue survives only through its own score, and is dropped if nothing
//     that survived links to it.
func Prune(g *evidence.Graph, r *Ranking, opts Options) *evidence.Graph {
	minScore := opts.MinScore
	if minScore == 0 {
		minScore = DefaultMinScore
	}
	keep := map[string]bool{}
	for _, kind := range []evidence.Kind{evidence.KindCommit, evidence.KindReviewComment, evidence.KindPullRequest, evidence.KindIssue} {
		limit := DefaultMax[kind]
		if v, ok := opts.Max[kind]; ok && v > 0 {
			limit = v
		}
		nodes := g.OfKind(kind)
		sort.SliceStable(nodes, func(i, j int) bool { return r.Scores[nodes[i].ID].Total > r.Scores[nodes[j].ID].Total })
		kept := 0
		for _, n := range nodes {
			s := r.Scores[n.ID]
			switch {
			case n.Kind == evidence.KindCommit && n.Introduced:
				keep[n.ID] = true
				kept++
			case s.Total < minScore:
				s.Reason = fmt.Sprintf("score %.2f below minimum %.2f", s.Total, minScore)
			case kept >= limit:
				s.Reason = fmt.Sprintf("beyond the %d highest-ranked %ss", limit, strings.ReplaceAll(string(kind), "_", " "))
			default:
				keep[n.ID] = true
				kept++
			}
		}
		if kind == evidence.KindReviewComment {
			// Surviving comments and commits pull their pull requests in before PRs are judged.
			for id := range keep {
				for _, pr := range g.Out(id, evidence.EdgeDiscussedIn) {
					keep[pr.ID] = true
				}
				for _, pr := range g.Out(id, evidence.EdgeIntroducedBy) {
					keep[pr.ID] = true
				}
			}
		}
	}
	// Issues need a surviving referrer.
	for _, is := range g.OfKind(evidence.KindIssue) {
		if !keep[is.ID] {
			continue
		}
		linked := false
		for _, e := range g.Edges {
			if e.To == is.ID && keep[e.From] {
				linked = true
				break
			}
		}
		if !linked {
			delete(keep, is.ID)
			r.Scores[is.ID].Reason = "nothing that survived links to it"
		}
	}
	for id, s := range r.Scores {
		s.Kept = keep[id]
		if s.Kept {
			s.Reason = ""
		} else if s.Reason == "" {
			s.Reason = "its pull request was pruned"
		}
	}
	return g.Subgraph(func(n *evidence.Node) bool { return keep[n.ID] })
}

// Explain renders the ranking as a table for `--explain`: best first, every
// contribution listed, with the pruning decision for each node.
func Explain(g *evidence.Graph, r *Ranking) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-5s %7s  %-4s %s\n", "ID", "SCORE", "KEPT", "BREAKDOWN")
	for _, s := range r.Ordered() {
		kept := "yes"
		if !s.Kept {
			kept = "no"
		}
		fmt.Fprintf(&b, "%-5s %7.2f  %-4s %s\n", s.ID, s.Total, kept, label(g.Node(s.ID)))
		for _, p := range s.Parts {
			note := ""
			if p.Note != "" {
				note = "  (" + p.Note + ")"
			}
			fmt.Fprintf(&b, "%14s%-13s %+.2f%s\n", "", p.Name, p.Value, note)
		}
		if s.Reason != "" {
			fmt.Fprintf(&b, "%14sdropped: %s\n", "", s.Reason)
		}
	}
	return b.String()
}

func label(n *evidence.Node) string {
	if n == nil {
		return ""
	}
	var text string
	switch n.Kind {
	case evidence.KindCommit:
		sha := n.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		text = sha + " " + n.Title
	case evidence.KindPullRequest, evidence.KindIssue:
		text = fmt.Sprintf("#%d %s", n.Number, n.Title)
	default:
		text = n.Author + ": " + strings.Join(strings.Fields(n.Body), " ")
	}
	if r := []rune(text); len(r) > 60 {
		text = string(r[:59]) + "…"
	}
	return text
}
