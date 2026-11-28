package evidence

import "testing"

func TestSubgraphKeepsIDsEdgesAndUnresolved(t *testing.T) {
	g := NewGraph()
	c := g.Add(Node{Kind: KindCommit, Title: "c"})
	pr := g.Add(Node{Kind: KindPullRequest, Number: 7})
	is := g.Add(Node{Kind: KindIssue, Number: 9})
	for _, e := range []Edge{{c.ID, pr.ID, EdgeIntroducedBy}, {pr.ID, is.ID, EdgeCloses}} {
		if err := g.Link(e.From, e.To, e.Type); err != nil {
			t.Fatal(err)
		}
	}
	g.Unresolved = []Ref{{Number: 3}}

	sub := g.Subgraph(func(n *Node) bool { return n.Kind != KindPullRequest })
	if len(sub.Nodes) != 2 || sub.Node("C1") == nil || sub.Node("I1") == nil || sub.Node("PR1") != nil {
		t.Fatalf("nodes = %+v", sub.Nodes)
	}
	if len(sub.Edges) != 0 {
		t.Errorf("edges touching a dropped node survived: %+v", sub.Edges)
	}
	if len(sub.Unresolved) != 1 || sub.Unresolved[0].Number != 3 {
		t.Errorf("unresolved = %+v", sub.Unresolved)
	}

	// Copies are independent of the original.
	sub.Node("C1").Title = "changed"
	if g.Node("C1").Title != "c" {
		t.Error("Subgraph shares nodes with the original")
	}
	// New nodes in the subgraph continue the original numbering per kind.
	if added := sub.Add(Node{Kind: KindCommit}); added.ID != "C2" {
		t.Errorf("next commit ID = %s, want C2", added.ID)
	}

	full := g.Subgraph(func(*Node) bool { return true })
	if len(full.Nodes) != 3 || len(full.Edges) != 2 {
		t.Errorf("full subgraph = %d nodes %d edges", len(full.Nodes), len(full.Edges))
	}
}
