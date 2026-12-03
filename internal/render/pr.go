package render

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/prdiff"
)

// regionLabel is "path:start-end" at the base revision, plus the old path when the file was renamed.
func regionLabel(r prdiff.Region) string {
	loc := r.Path
	if r.End > r.Start {
		loc += fmt.Sprintf(":%d-%d", r.Start, r.End)
	} else {
		loc += fmt.Sprintf(":%d", r.Start)
	}
	if r.NewPath != "" && r.NewPath != r.Path {
		loc += " (now " + r.NewPath + ")"
	}
	return loc
}

func churn(r prdiff.Region) string { return fmt.Sprintf("-%d +%d", r.Removed, r.Added) }

// skippedSummary groups skipped changes by reason, in a stable order.
func skippedSummary(skipped []prdiff.Skipped) []string {
	groups := map[prdiff.Reason][]string{}
	for _, s := range skipped {
		groups[s.Reason] = append(groups[s.Reason], s.Path)
	}
	reasons := make([]string, 0, len(groups))
	for r := range groups {
		reasons = append(reasons, string(r))
	}
	sort.Strings(reasons)
	var out []string
	for _, r := range reasons {
		paths := dedupe(groups[prdiff.Reason(r)])
		out = append(out, fmt.Sprintf("%s: %s", r, strings.Join(paths, ", ")))
	}
	return out
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func prTitle(res *pipeline.PRResult) string {
	if res.Diff != nil {
		return "Your " + res.Diff.Label
	}
	t := fmt.Sprintf("Pull request #%d", res.Refs.Number)
	if res.Refs.Title != "" {
		t += ": " + res.Refs.Title
	}
	return t
}

// PRRaw writes, for each region the pull request rewrites or removes, the evidence timeline of the lines it
// replaced. Output is plain text and deterministic; no model is involved.
func PRRaw(w io.Writer, res *pipeline.PRResult, width int) error {
	var b strings.Builder
	b.WriteString(prTitle(res) + "\n")
	if res.Refs.URL != "" {
		b.WriteString(res.Refs.URL + "\n")
	}
	fmt.Fprintf(&b, "Explaining %s of the code it replaced (base %s)\n", count(len(res.Regions), "region", "regions"), short(res.BaseRev))
	for i, r := range res.Regions {
		fmt.Fprintf(&b, "\n== [%d/%d] %s  %s ==\n", i+1, len(res.Regions), regionLabel(r.Region), churn(r.Region))
		if r.Result == nil {
			fmt.Fprintf(&b, "not traced: %s\n", r.Err)
			continue
		}
		b.WriteString("\n")
		if err := Raw(&b, r.Result, width); err != nil {
			return err
		}
	}
	if lines := skippedSummary(res.Skipped); len(lines) > 0 {
		b.WriteString("\nNot explained\n")
		for _, l := range lines {
			b.WriteString("  " + l + "\n")
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// PRMarkdown writes the same report as GitHub-flavoured markdown.
func PRMarkdown(w io.Writer, res *pipeline.PRResult) error {
	var b strings.Builder
	title := mdEscape(prTitle(res))
	if res.Refs.URL != "" {
		title = link(title, res.Refs.URL)
	}
	if res.Diff != nil {
		fmt.Fprintf(&b, "## Why %s change what they change\n\n", title)
	} else {
		fmt.Fprintf(&b, "## Why %s changes what it changes\n\n", title)
	}
	fmt.Fprintf(&b, "%s of replaced code explained (base `%s`).\n", count(len(res.Regions), "region", "regions"), short(res.BaseRev))
	for _, r := range res.Regions {
		b.WriteString("\n")
		if r.Result == nil {
			fmt.Fprintf(&b, "### `%s` (%s)\n\nNot traced: %s\n", regionLabel(r.Region), churn(r.Region), mdEscape(r.Err))
			continue
		}
		var sub strings.Builder
		if err := Markdown(&sub, r.Result); err != nil {
			return err
		}
		b.WriteString(sub.String())
	}
	if lines := skippedSummary(res.Skipped); len(lines) > 0 {
		b.WriteString("\n### Not explained\n\n")
		for _, l := range lines {
			b.WriteString("- " + mdEscape(l) + "\n")
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// PRDocument is the machine-readable result of a pull request analysis.
type PRDocument struct {
	SchemaVersion int           `json:"schemaVersion"`
	PullRequest   *PRInfo       `json:"pullRequest,omitempty"`
	Diff          *DiffDoc      `json:"diff,omitempty"`
	Regions       []PRRegionDoc `json:"regions"`
	Skipped       []PRSkipped   `json:"skipped"`
	Online        bool          `json:"online"`
	Notices       []string      `json:"notices"`
}

// PRInfo identifies the pull request and the revision its regions refer to.
type PRInfo struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url,omitempty"`
	Merged  bool   `json:"merged"`
	BaseRev string `json:"baseRev"`
}

// DiffDoc identifies the local changes that were explained (--diff).
type DiffDoc struct {
	Label   string `json:"label"`
	Staged  bool   `json:"staged"`
	BaseRev string `json:"baseRev"`
}

// PRRegionDoc is one traced region. Analysis is null, with Error set, when it could not be traced.
type PRRegionDoc struct {
	Path    string    `json:"path"`
	NewPath string    `json:"newPath"`
	Start   int       `json:"start"`
	End     int       `json:"end"`
	Removed int       `json:"removed"`
	Added   int       `json:"added"`
	Error   string    `json:"error,omitempty"`
	Result  *Document `json:"analysis"`
}

// PRSkipped is a change that was left out and why.
type PRSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Lines  int    `json:"lines"`
}

// NewPRDocument builds the JSON document for res.
func NewPRDocument(res *pipeline.PRResult, explain bool) PRDocument {
	d := PRDocument{
		SchemaVersion: SchemaVersion,
		Regions:       []PRRegionDoc{},
		Skipped:       []PRSkipped{},
		Online:        res.Online,
		Notices:       nonNil(res.Notices),
	}
	if res.Diff != nil {
		d.Diff = &DiffDoc{Label: res.Diff.Label, Staged: res.Diff.Staged, BaseRev: res.BaseRev}
	} else {
		d.PullRequest = &PRInfo{Number: res.Refs.Number, Title: res.Refs.Title, URL: res.Refs.URL, Merged: res.Refs.Merged, BaseRev: res.BaseRev}
	}
	for _, r := range res.Regions {
		rd := PRRegionDoc{Path: r.Region.Path, NewPath: r.Region.NewPath, Start: r.Region.Start, End: r.Region.End, Removed: r.Region.Removed, Added: r.Region.Added, Error: r.Err}
		if r.Result != nil {
			doc := NewDocument(r.Result, explain)
			rd.Result = &doc
		}
		d.Regions = append(d.Regions, rd)
	}
	for _, s := range res.Skipped {
		d.Skipped = append(d.Skipped, PRSkipped{Path: s.Path, Reason: string(s.Reason), Lines: s.Lines})
	}
	return d
}

// PRJSON writes the document as indented JSON followed by a newline.
func PRJSON(w io.Writer, res *pipeline.PRResult, explain bool) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(NewPRDocument(res, explain))
}
