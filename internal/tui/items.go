// Package tui is the interactive browser for an evidence graph: a tree of the
// commits, pull requests, issues and review comments on the left, the selected
// node's full text on the right, and keys to follow the links between nodes.
package tui

import (
	"fmt"
	"sort"

	"github.com/arinjaysaxena/git-why/internal/evidence"
)

// Item is one row of the tree.
type Item struct {
	Node  *evidence.Node
	Depth int
}

// Link is a node reachable from another through one edge.
type Link struct {
	Node *evidence.Node
	// Label says how the node relates to the one it was reached from.
	Label string
}

// Tree flattens g into display order: commits newest first, each followed by
// the pull request, issues and review comments hanging off it, then any
// evidence that hangs off no listed commit. Every node appears exactly once.
func Tree(g *evidence.Graph) []Item {
	var items []Item
	shown := map[string]bool{}
	var add func(n *evidence.Node, depth int)
	add = func(n *evidence.Node, depth int) {
		if n == nil || shown[n.ID] {
			return
		}
		shown[n.ID] = true
		items = append(items, Item{Node: n, Depth: depth})
		switch n.Kind {
		case evidence.KindCommit:
			for _, pr := range g.Out(n.ID, evidence.EdgeIntroducedBy) {
				add(pr, depth+1)
			}
			for _, t := range []evidence.EdgeType{evidence.EdgeMentions, evidence.EdgeCloses} {
				for _, is := range g.Out(n.ID, t) {
					add(is, depth+1)
				}
			}
		case evidence.KindPullRequest:
			for _, t := range []evidence.EdgeType{evidence.EdgeCloses, evidence.EdgeMentions} {
				for _, is := range byNumber(g.Out(n.ID, t)) {
					add(is, depth+1)
				}
			}
			for _, rc := range g.In(n.ID, evidence.EdgeDiscussedIn) {
				add(rc, depth+1)
			}
		}
	}
	commits := g.OfKind(evidence.KindCommit)
	sort.SliceStable(commits, func(i, j int) bool { return commits[i].Time.After(commits[j].Time) })
	for _, c := range commits {
		add(c, 0)
	}
	for _, n := range g.Nodes {
		add(n, 0)
	}
	return items
}

func byNumber(in []*evidence.Node) []*evidence.Node {
	out := append([]*evidence.Node(nil), in...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// Links lists every node connected to id, in either direction, with a label
// describing the relation from id's point of view.
func Links(g *evidence.Graph, id string) []Link {
	var out []Link
	seen := map[string]bool{}
	for _, e := range g.Edges {
		var other string
		var label string
		switch {
		case e.From == id:
			other, label = e.To, outLabel(e.Type)
		case e.To == id:
			other, label = e.From, inLabel(e.Type)
		default:
			continue
		}
		key := other + "|" + label
		n := g.Node(other)
		if n == nil || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Link{Node: n, Label: label})
	}
	return out
}

func outLabel(t evidence.EdgeType) string {
	switch t {
	case evidence.EdgeIntroducedBy:
		return "introduced by"
	case evidence.EdgeDiscussedIn:
		return "discussed in"
	case evidence.EdgeCloses:
		return "closes"
	default:
		return "mentions"
	}
}

func inLabel(t evidence.EdgeType) string {
	switch t {
	case evidence.EdgeIntroducedBy:
		return "introduced"
	case evidence.EdgeDiscussedIn:
		return "discussion"
	case evidence.EdgeCloses:
		return "closed by"
	default:
		return "mentioned by"
	}
}

// Label is the one-line description of a node used in the tree and link list.
func Label(n *evidence.Node) string {
	switch n.Kind {
	case evidence.KindCommit:
		return fmt.Sprintf("%-4s %s %s", n.ID, shortSHA(n.SHA), n.Title)
	case evidence.KindPullRequest:
		return fmt.Sprintf("%-4s PR #%d %s", n.ID, n.Number, n.Title)
	case evidence.KindIssue:
		return fmt.Sprintf("%-4s Issue #%d %s", n.ID, n.Number, n.Title)
	default:
		where := n.Path
		if n.Line > 0 {
			where = fmt.Sprintf("%s:%d", n.Path, n.Line)
		}
		return fmt.Sprintf("%-4s Review @%s on %s", n.ID, n.Author, where)
	}
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
