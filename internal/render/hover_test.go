package render_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/render"
)

func hover(t *testing.T, online bool) string {
	t.Helper()
	res, shas := result(t, online)
	var b bytes.Buffer
	if err := render.Hover(&b, res); err != nil {
		t.Fatal(err)
	}
	return normalise(b.String(), shas)
}

func TestHoverGolden(t *testing.T) {
	golden(t, "hover_online.golden", hover(t, true))
	golden(t, "hover_local.golden", hover(t, false))
}

func TestHoverIsCompact(t *testing.T) {
	for _, online := range []bool{true, false} {
		out := hover(t, online)
		if n := strings.Count(out, "\n"); n > 14 {
			t.Errorf("online=%v: hover card has %d lines, want a compact card:\n%s", online, n, out)
		}
		if !strings.HasPrefix(out, "**Why** `") {
			t.Errorf("online=%v: unexpected start:\n%s", online, out)
		}
	}
}

func TestHoverEscapesMarkupAndMentions(t *testing.T) {
	res, _ := result(t, true)
	for _, n := range res.Graph.Nodes {
		n.Title = "Fix *bold* [link](http://x) <b>tag</b>"
		n.Author = "someone"
		n.Body = "see *this* now"
	}
	var b bytes.Buffer
	if err := render.Hover(&b, res); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"*bold*", "[link](", "<b>", " @someone"} {
		if strings.Contains(b.String(), bad) {
			t.Errorf("hover contains raw %q:\n%s", bad, b.String())
		}
	}
}

func TestHoverWithoutHistory(t *testing.T) {
	res, _ := result(t, false)
	res.Graph.Nodes, res.Graph.Edges = nil, nil
	var b bytes.Buffer
	if err := render.Hover(&b, res); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "No commit touched these lines") {
		t.Errorf("expected the empty-history note:\n%s", b.String())
	}
}
