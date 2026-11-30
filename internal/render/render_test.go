package render_test

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
	"github.com/arinjaysaxena/git-why/internal/render"
	"github.com/arinjaysaxena/git-why/internal/target"
)

var update = flag.Bool("update", false, "rewrite golden files")

// result runs the retry scenario with a fixed clock so ranking and output are reproducible.
func result(t *testing.T, online bool) (*pipeline.Result, []string) {
	t.Helper()
	s := pipelinetest.NewRetry(t)
	cfg := pipeline.Config{Git: gitx.New(s.Repo.Dir()), Owner: "acme", Repo: "app", Now: time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)}
	if online {
		cfg.Forge = s.Fake
	}
	res, err := pipeline.Run(context.Background(), cfg, pipeline.Request{Target: target.Target{File: s.Path, Start: s.Line, End: s.Line}})
	if err != nil {
		t.Fatal(err)
	}
	return res, s.SHAs
}

// normalise replaces commit hashes, which depend on the git version and environment, with stable placeholders.
func normalise(s string, shas []string) string {
	for i, sha := range shas {
		label := "SHA" + string(rune('A'+i))
		s = strings.ReplaceAll(s, sha, label+strings.Repeat("0", 40-len(label)))
		s = strings.ReplaceAll(s, sha[:7], label+"....")
	}
	return s
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Errorf("%s differs from golden file (run with -update to accept):\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func TestRawGolden(t *testing.T) {
	res, shas := result(t, true)
	var b bytes.Buffer
	if err := render.Raw(&b, res, 80); err != nil {
		t.Fatal(err)
	}
	golden(t, "raw_online.golden", normalise(b.String(), shas))
}

func TestRawLocalOnlyGolden(t *testing.T) {
	res, shas := result(t, false)
	var b bytes.Buffer
	if err := render.Raw(&b, res, 80); err != nil {
		t.Fatal(err)
	}
	golden(t, "raw_local.golden", normalise(b.String(), shas))
}

func TestMarkdownGolden(t *testing.T) {
	for name, online := range map[string]bool{"markdown_online.golden": true, "markdown_local.golden": false} {
		res, shas := result(t, online)
		var b bytes.Buffer
		if err := render.Markdown(&b, res); err != nil {
			t.Fatal(err)
		}
		golden(t, name, normalise(b.String(), shas))
	}
}

func TestMarkdownDoesNotNotifyOrInjectMarkup(t *testing.T) {
	res, _ := result(t, true)
	for _, n := range res.Graph.Nodes {
		switch n.Kind {
		case evidence.KindPullRequest:
			n.Title = "Fix *bold* [link](http://x) <b>tag</b> _under_"
			n.Author = "someone"
		case evidence.KindCommit:
			n.Author = "Some One"
		}
	}
	var b bytes.Buffer
	if err := render.Markdown(&b, res); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, bad := range []string{"*bold*", "[link](", "<b>", " @someone"} {
		if strings.Contains(out, bad) {
			t.Errorf("output contains raw %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "`@someone`") || !strings.Contains(out, "`Some One`") || !strings.Contains(out, "\\*bold\\*") {
		t.Errorf("expected escaped markup and a code-quoted login:\n%s", out)
	}
}

func TestJSONGolden(t *testing.T) {
	res, shas := result(t, true)
	var b bytes.Buffer
	if err := render.JSON(&b, res, false); err != nil {
		t.Fatal(err)
	}
	golden(t, "json_online.golden", normalise(b.String(), shas))
}

func TestJSONExplainGolden(t *testing.T) {
	res, shas := result(t, true)
	var b bytes.Buffer
	if err := render.JSON(&b, res, true); err != nil {
		t.Fatal(err)
	}
	golden(t, "json_explain.golden", normalise(b.String(), shas))
}

func TestJSONNeverEmitsNullCollections(t *testing.T) {
	res, _ := result(t, false)
	res.Graph.Nodes, res.Graph.Edges, res.Notices, res.Code = nil, nil, nil, nil
	var b bytes.Buffer
	if err := render.JSON(&b, res, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "null") {
		t.Errorf("document contains null:\n%s", b.String())
	}
}

func TestWrap(t *testing.T) {
	cases := []struct {
		in    string
		width int
		want  []string
	}{
		{"one two three four", 9, []string{"one two", "three four"}},
		{"averyveryverylongword short", 12, []string{"averyveryverylongword", "short"}},
		{"", 20, nil},
		{"é é é é", 10, []string{"é é é é"}},
	}
	for _, c := range cases {
		got := render.Wrap(c.in, c.width)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("Wrap(%q, %d) = %q, want %q", c.in, c.width, got, c.want)
		}
	}
}
