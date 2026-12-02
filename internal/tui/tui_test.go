package tui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
)

// fixture: C1 (newer) -> PR1 -> I1, R1 on PR1; C2 (older) with no PR; I2 loose.
func fixture(t *testing.T) *evidence.Graph {
	t.Helper()
	g := evidence.NewGraph()
	day := func(d int) time.Time { return time.Date(2025, 3, d, 0, 0, 0, 0, time.UTC) }
	c1 := g.Add(evidence.Node{Kind: evidence.KindCommit, SHA: "1111111111", Title: "newer", Author: "maya", Time: day(9), Body: "cap retries", Removed: []string{"for {"}, Added: []string{"for i := 0; i < 3; i++ {"}})
	g.Add(evidence.Node{Kind: evidence.KindCommit, SHA: "2222222222", Title: "older", Author: "sam", Time: day(1), Introduced: true})
	pr := g.Add(evidence.Node{Kind: evidence.KindPullRequest, Number: 812, Title: "Cap retries", Author: "maya", Merged: true, Time: day(10)})
	is := g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 799, Title: "Retry storm", State: "closed", Body: "outage on the 9th"})
	rc := g.Add(evidence.Node{Kind: evidence.KindReviewComment, Author: "lee", Path: "retry.go", Line: 42, Body: "3 matches the LB timeout"})
	g.Add(evidence.Node{Kind: evidence.KindIssue, Number: 5, Title: "Loose"})
	for _, e := range []struct {
		a, b string
		t    evidence.EdgeType
	}{{c1.ID, pr.ID, evidence.EdgeIntroducedBy}, {pr.ID, is.ID, evidence.EdgeCloses}, {rc.ID, pr.ID, evidence.EdgeDiscussedIn}} {
		if err := g.Link(e.a, e.b, e.t); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

func ids(items []Item) string {
	var s []string
	for _, it := range items {
		s = append(s, strings.Repeat(">", it.Depth)+it.Node.ID)
	}
	return strings.Join(s, " ")
}

func TestTreeOrderAndNesting(t *testing.T) {
	got := ids(Tree(fixture(t)))
	// C1 is newer than C2; its PR, issue and review nest below it; the loose issue comes last.
	if want := "C1 >PR1 >>I1 >>R1 C2 I2"; got != want {
		t.Fatalf("tree = %q, want %q", got, want)
	}
}

func TestTreeShowsEveryNodeOnce(t *testing.T) {
	g := fixture(t)
	items := Tree(g)
	if len(items) != len(g.Nodes) {
		t.Fatalf("%d items for %d nodes", len(items), len(g.Nodes))
	}
	seen := map[string]bool{}
	for _, it := range items {
		if seen[it.Node.ID] {
			t.Fatalf("%s listed twice", it.Node.ID)
		}
		seen[it.Node.ID] = true
	}
}

func TestLinksBothDirections(t *testing.T) {
	g := fixture(t)
	var got []string
	for _, l := range Links(g, "PR1") {
		got = append(got, l.Label+":"+l.Node.ID)
	}
	joined := strings.Join(got, ",")
	for _, w := range []string{"introduced:C1", "closes:I1", "discussion:R1"} {
		if !strings.Contains(joined, w) {
			t.Errorf("links %q lack %q", joined, w)
		}
	}
}

func key(m *Model, k string) {
	var msg tea.KeyMsg
	switch k {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "tab":
		msg = tea.KeyMsg{Type: tea.KeyTab}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	m.Update(msg)
}

func TestNavigationAndFollow(t *testing.T) {
	m := New(fixture(t), "retry.go:42", nil)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	if m.Selected().ID != "C1" {
		t.Fatalf("starts on %s", m.Selected().ID)
	}
	key(m, "enter") // follow C1's only link: PR1
	if m.Selected().ID != "PR1" {
		t.Fatalf("after enter: %s", m.Selected().ID)
	}
	key(m, "esc")
	if m.Selected().ID != "C1" {
		t.Fatalf("after esc: %s", m.Selected().ID)
	}
	key(m, "esc") // empty trail is a no-op
	if m.Selected().ID != "C1" {
		t.Fatalf("esc with empty trail moved to %s", m.Selected().ID)
	}
	key(m, "G")
	if m.Selected().ID != "I2" {
		t.Fatalf("G: %s", m.Selected().ID)
	}
	key(m, "j") // clamped
	if m.Selected().ID != "I2" {
		t.Fatalf("j past end: %s", m.Selected().ID)
	}
}

func TestTabCyclesLinks(t *testing.T) {
	m := New(fixture(t), "x", nil)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m.setCursor(1) // PR1: three links
	if m.Selected().ID != "PR1" {
		t.Fatalf("on %s", m.Selected().ID)
	}
	first := m.link
	for i := 0; i < len(m.links()); i++ {
		key(m, "tab")
	}
	if m.link != first {
		t.Fatalf("tab did not wrap: %d", m.link)
	}
	key(m, "tab")
	key(m, "enter")
	if m.Selected().ID == "PR1" {
		t.Fatal("following a link did not move")
	}
}

func TestViewShowsDetailAndFitsWidth(t *testing.T) {
	m := New(fixture(t), "retry.go:42", nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	v := m.View()
	for _, want := range []string{"retry.go:42", "newer", "cap retries", "- for {", "+ for i := 0; i < 3; i++ {", "introduced by: PR1"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if n := strings.Count(v, "\n") + 1; n > 20 {
		t.Errorf("view is %d lines for a 20-line terminal", n)
	}
}

func TestEmptyGraph(t *testing.T) {
	m := New(evidence.NewGraph(), "a.go:1", nil)
	key(m, "j")
	key(m, "enter")
	if m.Selected() != nil {
		t.Fatal("selected something in an empty graph")
	}
	if !strings.Contains(m.View(), "No evidence") {
		t.Fatal("empty graph not explained")
	}
}

func TestQuitReturnsQuitCmd(t *testing.T) {
	m := New(fixture(t), "x", nil)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil {
		t.Fatal("q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("q produced %T", cmd())
	}
}

func TestRunQuitsOnInput(t *testing.T) {
	res := &pipeline.Result{Graph: fixture(t)}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := Run(ctx, res, strings.NewReader("q"), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("nothing rendered")
	}
}
