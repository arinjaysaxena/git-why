package render

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
)

const (
	hoverMaxIssues   = 2
	hoverMaxComments = 2
	hoverQuote       = 160
)

// Hover writes a compact markdown card meant for an editor hover or a status popup: where the lines came from, who
// changed them last, the issues behind them and the most relevant review remarks. It is a handful of lines whatever
// the size of the history; Markdown and Raw give the whole timeline. Output is deterministic and needs no model.
func Hover(w io.Writer, res *pipeline.Result) error {
	g := res.Graph
	var b strings.Builder
	fmt.Fprintf(&b, "**Why** `%s`\n", Location(res))

	commits := g.OfKind(evidence.KindCommit)
	if len(commits) == 0 {
		b.WriteString("\n_No commit touched these lines at this revision._\n")
		_, err := io.WriteString(w, b.String())
		return err
	}
	// The walk lists commits newest first; the introducing commit is marked, and the oldest walked commit stands in for it
	// when the walk stopped early.
	latest := commits[0]
	origin := commits[len(commits)-1]
	for _, c := range commits {
		if c.Introduced {
			origin = c
		}
	}

	b.WriteString("\n")
	if origin.Introduced {
		b.WriteString("- Introduced " + hoverChange(g, origin) + "\n")
	} else {
		b.WriteString("- Oldest change walked " + hoverChange(g, origin) + "\n")
	}
	if latest != origin {
		b.WriteString("- Last changed " + hoverChange(g, latest) + "\n")
	}

	issues := hoverIssues(g, commits)
	for i, is := range issues {
		if i == hoverMaxIssues {
			fmt.Fprintf(&b, "- … and %d more issue(s)\n", len(issues)-hoverMaxIssues)
			break
		}
		fmt.Fprintf(&b, "- %s %s (%s)\n", link(fmt.Sprintf("Issue #%d", is.Number), is.URL), mdEscape(is.Title), is.State)
	}

	for _, rc := range hoverComments(res) {
		where := rc.Path
		if rc.Line > 0 {
			where = fmt.Sprintf("%s:%d", rc.Path, rc.Line)
		}
		fmt.Fprintf(&b, "\n> %s\n> — %s on `%s`\n", mdEscape(truncate(rc.Body, hoverQuote)), mdUser(rc.Author), where)
	}

	fmt.Fprintf(&b, "\n_%s_", summary(res.Full.Counts()))
	switch res.Stop {
	case history.StopDepth:
		b.WriteString(" · _older history beyond `--depth`_")
	case history.StopSince:
		b.WriteString(" · _history before `--since` not walked_")
	}
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// hoverChange describes a commit as "by PR #n title (author, date)" when a pull request brought it in, otherwise as
// "in commit abc1234 title (author, date)".
func hoverChange(g *evidence.Graph, c *evidence.Node) string {
	if prs := g.Out(c.ID, evidence.EdgeIntroducedBy); len(prs) > 0 {
		pr := prs[0]
		return fmt.Sprintf("by %s %s (%s, %s)", link(fmt.Sprintf("PR #%d", pr.Number), pr.URL), mdEscape(pr.Title), mdUser(pr.Author), date(c))
	}
	return fmt.Sprintf("in commit `%s` %s (%s, %s)", short(c.SHA), mdEscape(c.Title), mdName(c.Author), date(c))
}

// hoverIssues lists the issues the walked commits and their pull requests close, in issue-number order.
func hoverIssues(g *evidence.Graph, commits []*evidence.Node) []*evidence.Node {
	seen := map[string]bool{}
	var out []*evidence.Node
	add := func(ns []*evidence.Node) {
		for _, n := range ns {
			if n.Kind == evidence.KindIssue && !seen[n.ID] {
				seen[n.ID] = true
				out = append(out, n)
			}
		}
	}
	for _, c := range commits {
		add(g.Out(c.ID, evidence.EdgeCloses))
		for _, pr := range g.Out(c.ID, evidence.EdgeIntroducedBy) {
			add(g.Out(pr.ID, evidence.EdgeCloses))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// hoverComments picks the review comments worth a hover: current ones before outdated ones, then by relevance.
func hoverComments(res *pipeline.Result) []*evidence.Node {
	var all []*evidence.Node
	for _, n := range res.Graph.OfKind(evidence.KindReviewComment) {
		if strings.TrimSpace(n.Body) != "" {
			all = append(all, n)
		}
	}
	score := func(n *evidence.Node) float64 {
		if res.Ranking != nil {
			if s := res.Ranking.Scores[n.ID]; s != nil {
				return s.Total
			}
		}
		return 0
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Outdated != all[j].Outdated {
			return !all[i].Outdated
		}
		return score(all[i]) > score(all[j])
	})
	if len(all) > hoverMaxComments {
		all = all[:hoverMaxComments]
	}
	return all
}
