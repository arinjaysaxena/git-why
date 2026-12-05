package hotspots

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

func TestReplayRewritesCallback(t *testing.T) {
	patch := "\x00commit aaa 100\n" +
		"diff --git a/f b/f\nnew file mode 100644\n--- /dev/null\n+++ b/f\n@@ -0,0 +1,3 @@\n+a\n+b\n+c\n" +
		"\x00commit bbb 200\n" +
		"diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,2 +1,3 @@\n-a\n-b\n+x\n+y\n+z\n" + // rewrite: 3 lines written
		"@@ -5,0 +6 @@\n+added only\n" + // pure addition: not a rewrite
		"\x00commit ccc 300\n" +
		"diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -3 +0,0 @@\n-c\n" // pure deletion: not a rewrite
	type call struct {
		sha, file string
		n         int
	}
	var got []call
	_, _, err := ReplayWith(strings.NewReader(patch), ReplayOptions{Rewrites: func(sha, file string, n int) {
		got = append(got, call{sha, file, n})
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := []call{{"bbb", "f", 3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestReplayRewritesSkipsIgnoredAndOldCommits(t *testing.T) {
	patch := "\x00commit aaa 100\n" +
		"diff --git a/f b/f\nnew file mode 100644\n--- /dev/null\n+++ b/f\n@@ -0,0 +1 @@\n+a\n" +
		"\x00commit bbb 200\n" +
		"diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-a\n+b\n" +
		"\x00commit ccc 300\n" +
		"diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-b\n+c\n"
	var shas []string
	_, _, err := ReplayWith(strings.NewReader(patch), ReplayOptions{
		Since:    time.Unix(250, 0),
		Ignore:   func(sha string) bool { return sha == "ccc" },
		Rewrites: func(sha, _ string, _ int) { shas = append(shas, sha) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(shas) != 0 {
		t.Fatalf("old and ignored commits must not be reported, got %v", shas)
	}
}

func TestFindByCommit(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\ntwo\nthree\nfour\n").Commit("add a")
	r.Write("b.txt", "x\ny\n").Commit("add b")
	big := r.Write("a.txt", "ONE\nTWO\nTHREE\nfour\n").Write("b.txt", "X\ny\n").Commit("reformat everything")
	small := r.Write("a.txt", "ONE\nTWO\nTHREE\nFOUR\n").Commit("shout four")
	r.Write("c.txt", "brand new\n").Commit("pure addition")

	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{ByCommit: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Commits) != 2 {
		t.Fatalf("commits = %+v", res.Commits)
	}
	first, second := res.Commits[0], res.Commits[1]
	if first.SHA != big || first.Lines != 4 || first.Files != 2 || first.Subject != "reformat everything" || first.Date == "" {
		t.Errorf("first = %+v", first)
	}
	if second.SHA != small || second.Lines != 1 || second.Files != 1 || second.Subject != "shout four" {
		t.Errorf("second = %+v", second)
	}
}

func TestFindByCommitLimitAndDefaultOff(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "1\n").Commit("a")
	r.Write("a.txt", "2\n").Commit("b")
	r.Write("a.txt", "3\n").Commit("c")
	git := gitx.New(r.Dir())

	res, err := Find(context.Background(), git, Options{ByCommit: true, Limit: 1})
	if err != nil || len(res.Commits) != 1 {
		t.Fatalf("limit: %+v %v", res.Commits, err)
	}
	res, err = Find(context.Background(), git, Options{})
	if err != nil || res.Commits != nil {
		t.Fatalf("default: %+v %v", res.Commits, err)
	}
}

func TestRankCommitsTieBreak(t *testing.T) {
	got := rankCommits(
		map[string]int{"b": 2, "a": 2, "c": 2},
		map[string]map[string]struct{}{"c": {"x": {}, "y": {}}, "a": {"x": {}}, "b": {"x": {}}},
	)
	order := got[0].SHA + got[1].SHA + got[2].SHA
	if order != "cab" {
		t.Fatalf("order = %s, want cab", order)
	}
}

func TestFindWorstCommitIsIndependentOfLimitAndRanking(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "1\n2\n3\n").Commit("add")
	big := r.Write("a.txt", "x\ny\nz\n").Commit("rewrite all")
	r.Write("a.txt", "x\ny\nq\n").Commit("rewrite one")
	git := gitx.New(r.Dir())

	res, err := Find(context.Background(), git, Options{TallyCommits: true, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.WorstCommit == nil || res.WorstCommit.SHA != big || res.WorstCommit.Lines != 3 || res.WorstCommit.Subject != "rewrite all" {
		t.Fatalf("worst = %+v", res.WorstCommit)
	}
	if res.Commits != nil {
		t.Errorf("commits must not be ranked without ByCommit: %+v", res.Commits)
	}
	res, err = Find(context.Background(), git, Options{Limit: 1})
	if err != nil || res.WorstCommit != nil {
		t.Fatalf("default: %+v %v", res.WorstCommit, err)
	}
	res, err = Find(context.Background(), git, Options{ByCommit: true, Limit: 1})
	if err != nil || res.WorstCommit == nil || res.WorstCommit.SHA != big {
		t.Fatalf("by commit: %+v %v", res.WorstCommit, err)
	}
}
