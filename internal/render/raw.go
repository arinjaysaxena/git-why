// Package render turns an analysis result into terminal text, JSON or markdown.
package render

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
)

const (
	// DefaultWidth is the wrap width when the caller does not know the terminal.
	DefaultWidth = 100
	indent       = "            " // aligns detail lines under the commit subject
	maxBodyLines = 6
	maxQuote     = 280
)

// Raw writes the evidence timeline: the commits that shaped the lines, newest
// first, each with the pull request, issues and review comments behind it.
// Output is plain text and deterministic; no model is involved.
func Raw(w io.Writer, res *pipeline.Result, width int) error {
	if width < 40 {
		width = DefaultWidth
	}
	var b strings.Builder
	g := res.Graph
	first := ""
	if len(res.Code) > 0 {
		first = strings.TrimSpace(res.Code[0])
	}
	fmt.Fprintf(&b, "%s   %s\n", Location(res), truncate(first, width-len(Location(res))-3))
	c := g.Counts()
	fmt.Fprintf(&b, "Decision history (%s)\n", summary(c))

	shown := map[string]bool{}
	for _, cn := range g.OfKind(evidence.KindCommit) {
		b.WriteString("\n")
		writeCommit(&b, g, cn, shown, width)
	}
	// Evidence that survived pruning but hangs off no listed commit (a pull request found through a mention).
	var loose []*evidence.Node
	for _, kind := range []evidence.Kind{evidence.KindPullRequest, evidence.KindIssue} {
		for _, n := range g.OfKind(kind) {
			if !shown[n.ID] {
				loose = append(loose, n)
			}
		}
	}
	for _, n := range loose {
		if shown[n.ID] {
			continue
		}
		b.WriteString("\n")
		writeNode(&b, g, n, shown, width, "")
	}

	if foot := footer(res); foot != "" {
		b.WriteString("\n" + foot)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// Location renders "path:start-end" for a result.
func Location(res *pipeline.Result) string {
	r := res.Resolved
	if r.Start == r.End {
		return fmt.Sprintf("%s:%d", r.Path, r.Start)
	}
	return fmt.Sprintf("%s:%d-%d", r.Path, r.Start, r.End)
}

func summary(c map[evidence.Kind]int) string {
	parts := []string{
		count(c[evidence.KindCommit], "commit", "commits"),
		count(c[evidence.KindPullRequest], "PR", "PRs"),
		count(c[evidence.KindIssue], "issue", "issues"),
		count(c[evidence.KindReviewComment], "review comment", "review comments"),
	}
	return strings.Join(parts, " · ")
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func writeCommit(b *strings.Builder, g *evidence.Graph, cn *evidence.Node, shown map[string]bool, width int) {
	shown[cn.ID] = true
	var tags []string
	if cn.Introduced {
		tags = append(tags, "introduced here")
	}
	if cn.Renamed {
		tags = append(tags, "file moved")
	}
	line := fmt.Sprintf("%s  %-4s %s  %q  (%s%s)", date(cn), cn.ID, short(cn.SHA), cn.Title, "@"+cn.Author, tagSuffix(tags))
	b.WriteString(line + "\n")
	writeBody(b, cn.Body, width)
	for _, pr := range g.Out(cn.ID, evidence.EdgeIntroducedBy) {
		writeNode(b, g, pr, shown, width, indent)
	}
	for _, m := range g.Out(cn.ID, evidence.EdgeMentions) {
		if m.Kind == evidence.KindIssue {
			writeNode(b, g, m, shown, width, indent)
		}
	}
	for _, m := range g.Out(cn.ID, evidence.EdgeCloses) {
		writeNode(b, g, m, shown, width, indent)
	}
}

func tagSuffix(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	return ", " + strings.Join(tags, ", ")
}

// writeNode prints a pull request, issue or comment with the evidence hanging off it.
func writeNode(b *strings.Builder, g *evidence.Graph, n *evidence.Node, shown map[string]bool, width int, pad string) {
	if shown[n.ID] {
		if n.Kind == evidence.KindPullRequest {
			fmt.Fprintf(b, "%s%s PR #%d (shown above)\n", pad, n.ID, n.Number)
		}
		return
	}
	shown[n.ID] = true
	switch n.Kind {
	case evidence.KindPullRequest:
		state := "open"
		if n.Merged {
			state = "merged " + n.Time.UTC().Format("2006-01-02")
		}
		fmt.Fprintf(b, "%s%s PR #%d %q (@%s, %s)\n", pad, n.ID, n.Number, n.Title, n.Author, state)
		writeIndentedBody(b, n.Body, width, pad+"  ")
		for _, is := range sortedByNumber(g.Out(n.ID, evidence.EdgeCloses)) {
			writeNode(b, g, is, shown, width, pad+"  ")
		}
		for _, is := range sortedByNumber(g.Out(n.ID, evidence.EdgeMentions)) {
			if is.Kind == evidence.KindIssue || is.Kind == evidence.KindPullRequest {
				writeNode(b, g, is, shown, width, pad+"  ")
			}
		}
		for _, rc := range g.In(n.ID, evidence.EdgeDiscussedIn) {
			writeNode(b, g, rc, shown, width, pad+"  ")
		}
	case evidence.KindIssue:
		fmt.Fprintf(b, "%s%s Issue #%d %q (@%s, %s)\n", pad, n.ID, n.Number, n.Title, n.Author, n.State)
		writeIndentedBody(b, n.Body, width, pad+"  ")
	case evidence.KindReviewComment:
		where := n.Path
		if n.Line > 0 {
			where = fmt.Sprintf("%s:%d", n.Path, n.Line)
		}
		note := ""
		switch {
		case n.Outdated:
			note = ", outdated"
		case n.Resolved:
			note = ", resolved"
		}
		fmt.Fprintf(b, "%s%s Review @%s on %s%s: %s\n", pad, n.ID, n.Author, where, note, quote(n.Body))
	}
}

func sortedByNumber(in []*evidence.Node) []*evidence.Node {
	out := append([]*evidence.Node(nil), in...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

func writeBody(b *strings.Builder, body string, width int) { writeIndentedBody(b, body, width, indent) }

// writeIndentedBody prints up to maxBodyLines wrapped lines of body.
func writeIndentedBody(b *strings.Builder, body string, width int, pad string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	lines := Wrap(strings.Join(strings.Fields(body), " "), width-utf8.RuneCountInString(pad))
	for i, ln := range lines {
		if i == maxBodyLines {
			b.WriteString(pad + "…\n")
			break
		}
		b.WriteString(pad + ln + "\n")
	}
}

func quote(s string) string {
	return fmt.Sprintf("%q", truncate(strings.Join(strings.Fields(s), " "), maxQuote))
}

// Wrap breaks text into lines of at most width runes at spaces; words longer than width stay whole.
func Wrap(text string, width int) []string {
	if width < 10 {
		width = 10
	}
	var lines []string
	cur := ""
	for _, word := range strings.Fields(text) {
		switch {
		case cur == "":
			cur = word
		case utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(word) <= width:
			cur += " " + word
		default:
			lines = append(lines, cur)
			cur = word
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func truncate(s string, n int) string {
	if n < 4 {
		n = 4
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func date(n *evidence.Node) string { return n.Time.UTC().Format("2006-01-02") }

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// footer lists the sources and why the history ends where it does.
func footer(res *pipeline.Result) string {
	g := res.Graph
	var b strings.Builder
	var shas, prs, issues []string
	for _, n := range g.OfKind(evidence.KindCommit) {
		shas = append(shas, short(n.SHA))
	}
	for _, n := range g.OfKind(evidence.KindPullRequest) {
		prs = append(prs, fmt.Sprintf("#%d", n.Number))
	}
	for _, n := range g.OfKind(evidence.KindIssue) {
		issues = append(issues, fmt.Sprintf("#%d", n.Number))
	}
	var src []string
	if len(shas) > 0 {
		src = append(src, strings.Join(shas, " "))
	}
	if len(prs) > 0 {
		src = append(src, "PR "+strings.Join(prs, " "))
	}
	if len(issues) > 0 {
		src = append(src, "issue "+strings.Join(issues, " "))
	}
	if len(src) > 0 {
		b.WriteString("Sources: " + strings.Join(src, " · ") + "\n")
	}
	switch res.Stop {
	case history.StopDepth:
		b.WriteString("Older history exists beyond the walked commits; raise --depth to see it.\n")
	case history.StopSince:
		b.WriteString("History before the --since date was not walked.\n")
	case history.StopEmpty:
		b.WriteString("No commit touched these lines at this revision.\n")
	}
	if len(g.Unresolved) > 0 {
		refs := make([]string, 0, len(g.Unresolved))
		for _, r := range g.Unresolved {
			refs = append(refs, r.Raw)
		}
		b.WriteString("Referenced but not fetched: " + strings.Join(refs, ", ") + "\n")
	}
	return b.String()
}
