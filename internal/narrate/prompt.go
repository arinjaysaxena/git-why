package narrate

import (
	"fmt"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/evidence"
)

// Section headings the model must use, in order.
const (
	SectionWhy         = "Why it looks like this"
	SectionConstraints = "Constraints still in force"
	SectionTried       = "Tried before"
)

const (
	// maxNodeChars bounds one evidence item so a pasted log cannot swamp the prompt.
	maxNodeChars = 1200
	// maxEvidenceChars bounds the whole evidence block; lowest-ranked nodes are listed last and cut first.
	maxEvidenceChars = 24000
)

const systemPrompt = `You explain why a piece of code looks the way it does, using ONLY the numbered evidence you are given.

Rules:
- Every sentence must end with one or more citations of evidence ids in square brackets, such as [C1] or [PR2][I1]. Cite only ids that appear in the evidence.
- Do not state anything the evidence does not support. If the evidence does not say why, write one sentence saying so and cite the closest item.
- Be concise: plain sentences, no preamble, no closing remarks.
- Use exactly these three sections, as markdown headings in this order:
## ` + SectionWhy + `
## ` + SectionConstraints + `
## ` + SectionTried + `
- Under "` + SectionConstraints + `" list constraints that the evidence says still apply; under "` + SectionTried + `" list approaches the evidence says were replaced or rejected. When a section has nothing to report, write one cited sentence saying the evidence shows none.
- Each bullet or sentence stands alone and carries its own citations.`

// BuildPrompt renders the target and the ranked evidence into chat messages.
// Evidence keeps the graph's ids so citations in the answer can be checked
// against the graph. Nodes appear in graph order (commits newest first, then
// pull requests, issues and comments).
func BuildPrompt(g *evidence.Graph, location string, code []string) []Message {
	var b strings.Builder
	fmt.Fprintf(&b, "Target: %s\n\nCode:\n```\n%s\n```\n\nEvidence:\n", location, strings.Join(code, "\n"))
	used := 0
	dropped := 0
	for _, n := range ordered(g) {
		entry := describe(g, n) + "\n"
		if used+len(entry) > maxEvidenceChars {
			dropped++
			continue
		}
		used += len(entry)
		b.WriteString(entry)
	}
	if dropped > 0 {
		fmt.Fprintf(&b, "(%d further low-priority items were left out to fit the context.)\n", dropped)
	}
	b.WriteString("\nWrite the explanation now.")
	return []Message{{Role: "system", Content: systemPrompt}, {Role: "user", Content: b.String()}}
}

// ordered lists nodes with commits first, then PRs, issues and review comments.
func ordered(g *evidence.Graph) []*evidence.Node {
	var out []*evidence.Node
	for _, k := range []evidence.Kind{evidence.KindCommit, evidence.KindPullRequest, evidence.KindIssue, evidence.KindReviewComment} {
		out = append(out, g.OfKind(k)...)
	}
	return out
}

func describe(g *evidence.Graph, n *evidence.Node) string {
	var head string
	switch n.Kind {
	case evidence.KindCommit:
		sha := n.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		flags := ""
		if n.Introduced {
			flags = " (introduced these lines)"
		}
		head = fmt.Sprintf("commit %s%s, %s, by %s: %s", sha, flags, n.Time.UTC().Format("2006-01-02"), n.Author, n.Title)
		if len(n.Removed) > 0 || len(n.Added) > 0 {
			head += fmt.Sprintf("\n  change to these lines: -%d +%d", len(n.Removed), len(n.Added))
		}
	case evidence.KindPullRequest:
		state := "open"
		if n.Merged {
			state = "merged " + n.Time.UTC().Format("2006-01-02")
		}
		head = fmt.Sprintf("pull request #%d (%s) by %s: %s", n.Number, state, n.Author, n.Title)
	case evidence.KindIssue:
		head = fmt.Sprintf("issue #%d (%s) by %s: %s", n.Number, n.State, n.Author, n.Title)
		if len(n.Labels) > 0 {
			head += " [labels: " + strings.Join(n.Labels, ", ") + "]"
		}
	case evidence.KindReviewComment:
		where := n.Path
		if n.Line > 0 {
			where = fmt.Sprintf("%s:%d", n.Path, n.Line)
		}
		head = fmt.Sprintf("review comment by %s on %s", n.Author, where)
	}
	var links []string
	for _, e := range g.Edges {
		if e.From != n.ID {
			continue
		}
		links = append(links, fmt.Sprintf("%s [%s]", e.Type, e.To))
	}
	out := fmt.Sprintf("[%s] %s", n.ID, head)
	if len(links) > 0 {
		out += "\n  links: " + strings.Join(links, ", ")
	}
	if body := clip(n.Body, maxNodeChars); body != "" {
		out += "\n  " + strings.ReplaceAll(body, "\n", "\n  ")
	}
	return out
}

// clip collapses runs of blank lines and cuts s to n runes.
func clip(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + " […]"
	}
	return s
}
