package render

import (
	"fmt"
	"io"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
)

// Narrated writes a citation-checked write-up under the same header as the raw
// timeline, followed by a Sources line that resolves every cited id.
func Narrated(w io.Writer, res *pipeline.Result, text string, cited []string, width int) error {
	if width < 40 {
		width = DefaultWidth
	}
	first := ""
	if len(res.Code) > 0 {
		first = strings.TrimSpace(res.Code[0])
	}
	var b strings.Builder
	loc := Location(res)
	fmt.Fprintf(&b, "%s   %s\n", loc, truncate(first, width-len(loc)-3))
	fmt.Fprintf(&b, "Decision history (%s)\n\n", summary(res.Graph.Counts()))
	b.WriteString(strings.TrimRight(text, "\n") + "\n")
	if src := sources(res.Graph, cited); src != "" {
		b.WriteString("\nSources: " + src + "\n")
	}
	switch res.Stop {
	case "depth":
		b.WriteString("Older history exists beyond the walked commits; raise --depth to see it.\n")
	case "since":
		b.WriteString("History before the --since date was not walked.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// sources renders each cited id as a human-readable reference, e.g. "C1 a1b2c3d · PR1 #812".
func sources(g *evidence.Graph, cited []string) string {
	var parts []string
	for _, id := range cited {
		n := g.Node(id)
		if n == nil {
			continue
		}
		switch n.Kind {
		case evidence.KindCommit:
			parts = append(parts, fmt.Sprintf("%s %s", id, short(n.SHA)))
		case evidence.KindPullRequest:
			parts = append(parts, fmt.Sprintf("%s PR #%d", id, n.Number))
		case evidence.KindIssue:
			parts = append(parts, fmt.Sprintf("%s issue #%d", id, n.Number))
		case evidence.KindReviewComment:
			parts = append(parts, fmt.Sprintf("%s review by @%s", id, n.Author))
		}
	}
	return strings.Join(parts, " · ")
}
