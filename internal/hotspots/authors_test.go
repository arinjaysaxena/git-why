package hotspots

import (
	"context"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

func TestFindByAuthor(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\ntwo\nthree\nfour\n").CommitAs("Ann", "ann@example.com", "add a")
	r.Write("b.txt", "x\ny\n").CommitAs("Ann", "ann@example.com", "add b")
	r.Write("a.txt", "ONE\nTWO\nthree\nfour\n").Write("b.txt", "X\ny\n").CommitAs("Bob", "bob@example.com", "bob rewrites 3")
	r.Write("a.txt", "ONE\nTWO\nTHREE\nFOUR\n").CommitAs("ANN", "Ann@Example.com", "ann rewrites 2")
	r.Write("c.txt", "brand new\n").CommitAs("Cy", "cy@example.com", "pure addition")

	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{ByAuthor: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Authors) != 2 {
		t.Fatalf("authors = %+v", res.Authors)
	}
	bob, ann := res.Authors[0], res.Authors[1]
	if bob.Name != "Bob" || bob.Email != "bob@example.com" || bob.Lines != 3 || bob.Commits != 1 || bob.Files != 2 {
		t.Errorf("bob = %+v", bob)
	}
	if ann.Lines != 2 || ann.Commits != 1 || ann.Files != 1 {
		t.Errorf("ann = %+v", ann)
	}
}

func TestFindByAuthorMergesIdentitiesAndHonoursLimit(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "1\n2\n3\n").CommitAs("Ann", "ann@example.com", "add")
	r.Write("a.txt", "x\n2\n3\n").CommitAs("Ann", "ann@example.com", "one")
	r.Write("a.txt", "x\ny\nz\n").CommitAs("Ann B.", "ANN@example.com", "two")
	r.Write("a.txt", "q\ny\nz\n").CommitAs("Dee", "dee@example.com", "three")

	git := gitx.New(r.Dir())
	res, err := Find(context.Background(), git, Options{ByAuthor: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Authors) != 2 || res.Authors[0].Email != "ANN@example.com" || res.Authors[0].Name != "Ann B." || res.Authors[0].Lines != 3 || res.Authors[0].Commits != 2 {
		t.Fatalf("merged = %+v", res.Authors)
	}
	res, err = Find(context.Background(), git, Options{ByAuthor: true, Limit: 1})
	if err != nil || len(res.Authors) != 1 {
		t.Fatalf("limit: %+v %v", res.Authors, err)
	}
	res, err = Find(context.Background(), git, Options{})
	if err != nil || res.Authors != nil {
		t.Fatalf("default: %+v %v", res.Authors, err)
	}
}

func TestRankAuthorsTieBreaksAndUnknownAuthors(t *testing.T) {
	got := rankAuthors(
		map[string]int{"a": 2, "b": 2, "c": 2, "d": 9},
		map[string]map[string]struct{}{"a": {"x": {}}, "b": {"x": {}}, "c": {"x": {}}},
		map[string][2]string{"a": {"Zed", ""}, "b": {"Amy", ""}, "c": {"Amy", ""}},
	)
	if len(got) != 2 { // "d" has no known author
		t.Fatalf("got %+v", got)
	}
	if got[0].Name != "Amy" || got[0].Lines != 4 || got[0].Commits != 2 || got[1].Name != "Zed" {
		t.Fatalf("got %+v", got)
	}
	if authorKey("Amy", "") != "amy" || authorKey("Amy", "A@B.c") != "a@b.c" {
		t.Fatal("authorKey")
	}
}
