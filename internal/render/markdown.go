package render

import (
	"fmt"
	"io"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
)

// Markdown writes the same evidence timeline as Raw as GitHub-flavoured markdown, ready to paste into a pull
// request, an issue or a design document. Commits, pull requests and issues link to their pages when the URL is
// known; review comments are block quotes. No model is involved and the output is deterministic.
func Markdown(w io.Writer, res *pipeline.Result) error {
	g := res.Graph
	var b strings.Builder
	fmt.Fprintf(&b, "### Why `%s`\n\n", Location(res))
	if len(res.Code) > 0 {
		b.WriteString("```\n")
		for _, ln := range res.Code {
			b.WriteString(strings.TrimRight(ln, "\r\n") + "\n")
		}
		b.WriteString("```\n\n")
	}
	fmt.Fprintf(&b, "Decision history (%s)\n", summary(g.Counts()))

	shown := map[string]bool{}
	for _, cn := range g.OfKind(evidence.KindCommit) {
		b.WriteString("\n")
		mdCommit(&b, g, cn, shown)
	}
	var loose []*evidence.Node
	for _, kind := range []evidence.Kind{evidence.KindPullRequest, evidence.KindIssue} {
		for _, n := range g.OfKind(kind) {
			if !shown[n.ID] {
				loose = append(loose, n)
			}
		}
	}
	for _, n := range loose {
		if !shown[n.ID] {
			b.WriteString("\n")
			mdNode(&b, g, n, shown, "")
		}
	}
	if notes := mdFooter(res); notes != "" {
		b.WriteString("\n" + notes)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// mdEscape keeps titles and authors from being read as markdown or as @-mentions that notify people.
func mdEscape(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;").Replace(s)
}

// mdUser renders a login without notifying that user.
func mdUser(login string) string {
	if login == "" {
		return "unknown"
	}
	return "`@" + strings.ReplaceAll(login, "`", "") + "`"
}

// mdName renders a commit author's display name, which is not a GitHub login and must not look like a mention.
func mdName(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "`", ""))
	if name == "" {
		return "unknown"
	}
	return "`" + name + "`"
}

func link(text, url string) string {
	if url == "" {
		return text
	}
	return fmt.Sprintf("[%s](%s)", text, url)
}

func mdCommit(b *strings.Builder, g *evidence.Graph, cn *evidence.Node, shown map[string]bool) {
	shown[cn.ID] = true
	var tags []string
	if cn.Introduced {
		tags = append(tags, "introduced here")
	}
	if cn.Renamed {
		tags = append(tags, "file moved")
	}
	fmt.Fprintf(b, "- **%s** %s `%s` %s by %s%s\n", date(cn), cn.ID, short(cn.SHA), mdEscape(cn.Title), mdName(cn.Author), tagSuffix(tags))
	mdBody(b, cn.Body, "  ")
	for _, pr := range g.Out(cn.ID, evidence.EdgeIntroducedBy) {
		mdNode(b, g, pr, shown, "  ")
	}
	for _, m := range g.Out(cn.ID, evidence.EdgeMentions) {
		if m.Kind == evidence.KindIssue {
			mdNode(b, g, m, shown, "  ")
		}
	}
	for _, m := range g.Out(cn.ID, evidence.EdgeCloses) {
		mdNode(b, g, m, shown, "  ")
	}
}

func mdNode(b *strings.Builder, g *evidence.Graph, n *evidence.Node, shown map[string]bool, pad string) {
	if shown[n.ID] {
		if n.Kind == evidence.KindPullRequest {
			fmt.Fprintf(b, "%s- %s PR #%d (shown above)\n", pad, n.ID, n.Number)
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
		fmt.Fprintf(b, "%s- %s %s %s by %s, %s\n", pad, n.ID, link(fmt.Sprintf("PR #%d", n.Number), n.URL), mdEscape(n.Title), mdUser(n.Author), state)
		mdBody(b, n.Body, pad+"  ")
		for _, is := range sortedByNumber(g.Out(n.ID, evidence.EdgeCloses)) {
			mdNode(b, g, is, shown, pad+"  ")
		}
		for _, is := range sortedByNumber(g.Out(n.ID, evidence.EdgeMentions)) {
			if is.Kind == evidence.KindIssue || is.Kind == evidence.KindPullRequest {
				mdNode(b, g, is, shown, pad+"  ")
			}
		}
		for _, rc := range g.In(n.ID, evidence.EdgeDiscussedIn) {
			mdNode(b, g, rc, shown, pad+"  ")
		}
	case evidence.KindIssue:
		fmt.Fprintf(b, "%s- %s %s %s by %s, %s\n", pad, n.ID, link(fmt.Sprintf("Issue #%d", n.Number), n.URL), mdEscape(n.Title), mdUser(n.Author), n.State)
		mdBody(b, n.Body, pad+"  ")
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
		fmt.Fprintf(b, "%s- %s review by %s on `%s`%s:\n", pad, n.ID, mdUser(n.Author), where, note)
		fmt.Fprintf(b, "%s  > %s\n", pad, mdEscape(truncate(n.Body, maxQuote)))
	}
}

// mdBody writes up to maxBodyLines lines of a commit or pull request description as a block quote.
func mdBody(b *strings.Builder, body, pad string) {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")), "\n")
	n := 0
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if n == maxBodyLines {
			b.WriteString(pad + "> …\n")
			return
		}
		b.WriteString(pad + "> " + mdEscape(ln) + "\n")
		n++
	}
}

func mdFooter(res *pipeline.Result) string {
	var b strings.Builder
	switch res.Stop {
	case history.StopDepth:
		b.WriteString("_Older history exists beyond the walked commits; raise `--depth` to see it._\n")
	case history.StopSince:
		b.WriteString("_History before the `--since` date was not walked._\n")
	case history.StopEmpty:
		b.WriteString("_No commit touched these lines at this revision._\n")
	}
	if u := res.Graph.Unresolved; len(u) > 0 {
		refs := make([]string, 0, len(u))
		for _, r := range u {
			refs = append(refs, "`"+strings.ReplaceAll(r.Raw, "`", "")+"`")
		}
		b.WriteString("_Referenced but not fetched: " + strings.Join(refs, ", ") + "._\n")
	}
	return b.String()
}
