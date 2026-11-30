package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/prdiff"
)

func untraced() *pipeline.PRResult {
	return &pipeline.PRResult{
		Refs:    forge.PullRequestRefs{Number: 7, Title: "Fix <b>retry</b>", URL: "https://example.test/7"},
		BaseRev: "0123456789abcdef",
		Regions: []pipeline.PRRegion{{Region: prdiff.Region{Path: "old.go", NewPath: "new.go", Start: 3, End: 9, Removed: 4, Added: 2}, Err: "file missing at base"}},
		Skipped: []prdiff.Skipped{
			{Path: "go.sum", Reason: prdiff.ReasonGenerated, Lines: 2},
			{Path: "a.go", Reason: prdiff.ReasonNewFile},
			{Path: "b.go", Reason: prdiff.ReasonNewFile},
			{Path: "b.go", Reason: prdiff.ReasonNewFile},
		},
		Online: true,
	}
}

func TestPRRawReportsUntracedRegionsAndSkips(t *testing.T) {
	var b bytes.Buffer
	if err := PRRaw(&b, untraced(), 100); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"Pull request #7: Fix <b>retry</b>", "1 region of the code it replaced (base 0123456)", "old.go:3-9 (now new.go)  -4 +2", "not traced: file missing at base",
		"Not explained", "lockfile, generated or vendored file: go.sum", "new file, no earlier history: a.go, b.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPRMarkdownEscapesTitleAndListsSkips(t *testing.T) {
	var b bytes.Buffer
	if err := PRMarkdown(&b, untraced()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Contains(out, "<b>") {
		t.Errorf("title markup must be escaped:\n%s", out)
	}
	for _, want := range []string{"](https://example.test/7)", "### `old.go:3-9 (now new.go)` (-4 +2)", "Not traced: file missing at base", "### Not explained", "- new file, no earlier history: a.go, b.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown lacks %q:\n%s", want, out)
		}
	}
}

func TestPRJSONIsStableForUntracedRegions(t *testing.T) {
	var b bytes.Buffer
	if err := PRJSON(&b, untraced(), false); err != nil {
		t.Fatal(err)
	}
	var d struct {
		SchemaVersion int `json:"schemaVersion"`
		Regions       []struct {
			Error    string          `json:"error"`
			Analysis json.RawMessage `json:"analysis"`
		}
		Skipped []struct {
			Reason string
			Lines  int
		}
		Notices []string
	}
	if err := json.Unmarshal(b.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.SchemaVersion != 1 || len(d.Regions) != 1 || d.Regions[0].Error == "" || string(d.Regions[0].Analysis) != "null" || len(d.Skipped) != 4 || d.Notices == nil {
		t.Errorf("document = %+v\n%s", d, b.String())
	}
}
