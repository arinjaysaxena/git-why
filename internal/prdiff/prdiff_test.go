package prdiff

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

const sample = `diff --git a/main.go b/main.go
index 1111111..2222222 100644
--- a/main.go
+++ b/main.go
@@ -3,2 +3,3 @@ func a() {
-	old1()
-	old2()
+	new1()
+	new2()
+	new3()
@@ -10 +11,0 @@ func b() {
-	gone()
@@ -20,0 +21,2 @@ func c() {
+	ins1()
+	ins2()
diff --git a/new.txt b/new.txt
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/new.txt
@@ -0,0 +1 @@
+hello
diff --git a/old name.go b/new name.go
similarity index 90%
rename from old name.go
rename to new name.go
index 4444444..5555555 100644
--- a/old name.go
+++ b/new name.go
@@ -1 +1 @@
-x
+y
\ No newline at end of file
diff --git a/img.png b/img.png
index 6666666..7777777 100644
Binary files a/img.png and b/img.png differ
`

func TestParse(t *testing.T) {
	files, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Fatalf("files = %d, want 4: %+v", len(files), files)
	}
	m := files[0]
	if m.Path != "main.go" || m.OldPath != "main.go" || m.Status != Modified || len(m.Hunks) != 3 {
		t.Fatalf("main.go = %+v", m)
	}
	h := m.Hunks[0]
	if h.OldStart != 3 || h.OldLines != 2 || h.NewStart != 3 || h.NewLines != 3 {
		t.Errorf("hunk 0 = %+v", h)
	}
	if !reflect.DeepEqual(h.Removed, []string{"\told1()", "\told2()"}) || len(h.Added) != 3 {
		t.Errorf("hunk 0 lines = %q / %q", h.Removed, h.Added)
	}
	if h := m.Hunks[1]; h.OldStart != 10 || h.OldLines != 1 || h.NewLines != 0 {
		t.Errorf("hunk 1 = %+v", h)
	}
	if h := m.Hunks[2]; h.OldLines != 0 || h.NewStart != 21 || h.NewLines != 2 {
		t.Errorf("hunk 2 = %+v", h)
	}
	if files[1].Status != Added || files[1].Path != "new.txt" {
		t.Errorf("new file = %+v", files[1])
	}
	r := files[2]
	if r.Status != Renamed || r.OldPath != "old name.go" || r.Path != "new name.go" || len(r.Hunks) != 1 || len(r.Hunks[0].Removed) != 1 {
		t.Errorf("rename = %+v", r)
	}
	if !files[3].Binary || files[3].Path != "img.png" {
		t.Errorf("binary = %+v", files[3])
	}
}

func TestParseQuotedAndMalformed(t *testing.T) {
	files, err := Parse("diff --git \"a/caf\\303\\251.go\" \"b/caf\\303\\251.go\"\n--- \"a/caf\\303\\251.go\"\n+++ \"b/caf\\303\\251.go\"\n@@ -1 +1 @@\n-a\n+b\n")
	if err != nil || len(files) != 1 || files[0].Path != "café.go" || files[0].OldPath != "café.go" {
		t.Fatalf("quoted = %+v, %v", files, err)
	}
	for _, bad := range []string{"diff --git nonsense\n", "diff --git a/x b/x\n@@ -a +1 @@\n", "diff --git a/x b/x\n@@ bogus @@\n"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
	if files, err := Parse(""); err != nil || len(files) != 0 {
		t.Errorf("empty diff = %v, %v", files, err)
	}
}

func TestSelectRegionsAndSkips(t *testing.T) {
	files, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	regions, skipped := Select(files, Options{})
	want := []Region{
		{Path: "main.go", NewPath: "main.go", Start: 3, End: 4, Removed: 2, Added: 3},
		{Path: "main.go", NewPath: "main.go", Start: 10, End: 10, Removed: 1},
		{Path: "old name.go", NewPath: "new name.go", Start: 1, End: 1, Removed: 1, Added: 1},
	}
	if !reflect.DeepEqual(regions, want) {
		t.Errorf("regions = %+v\nwant %+v", regions, want)
	}
	reasons := map[Reason]int{}
	for _, s := range skipped {
		reasons[s.Reason]++
	}
	if reasons[ReasonNewFile] != 1 || reasons[ReasonInsertion] != 1 || reasons[ReasonBinary] != 1 || len(skipped) != 3 {
		t.Errorf("skipped = %+v", skipped)
	}
}

func TestSelectMergesNearbyHunksAndSkipsNoise(t *testing.T) {
	files := []File{
		{Path: "a.go", OldPath: "a.go", Hunks: []Hunk{
			{OldStart: 5, OldLines: 2, NewLines: 2, Removed: []string{"a", "b"}, Added: []string{"c", "d"}},
			{OldStart: 9, OldLines: 1, NewLines: 1, Removed: []string{"e"}, Added: []string{"f"}}, // gap of 2 lines: merged
			{OldStart: 40, OldLines: 1, NewLines: 1, Removed: []string{"g"}, Added: []string{"h"}},
			{OldStart: 60, OldLines: 2, NewLines: 2, Removed: []string{"  x := 1", "y"}, Added: []string{"\tx := 1", " y"}}, // whitespace only
		}},
		{Path: "go.sum", OldPath: "go.sum", Hunks: []Hunk{{OldStart: 1, OldLines: 1, NewLines: 1, Removed: []string{"a"}, Added: []string{"b"}}}},
		{Path: "web/dist/app.js", OldPath: "web/dist/app.js", Hunks: []Hunk{{OldStart: 1, OldLines: 1, NewLines: 1, Removed: []string{"a"}, Added: []string{"b"}}}},
	}
	regions, skipped := Select(files, Options{})
	if len(regions) != 2 || regions[0].Start != 5 || regions[0].End != 9 || regions[0].Removed != 3 || regions[1].Start != 40 {
		t.Errorf("regions = %+v", regions)
	}
	got := map[Reason]int{}
	for _, s := range skipped {
		got[s.Reason]++
	}
	if got[ReasonWhitespace] != 1 || got[ReasonGenerated] != 2 {
		t.Errorf("skipped = %+v", skipped)
	}
}

func TestSelectKeepsLargestRegionsInFileOrder(t *testing.T) {
	var hunks []Hunk
	for i := 0; i < 5; i++ {
		n := i + 1
		rem := make([]string, n)
		for j := range rem {
			rem[j] = "r"
		}
		hunks = append(hunks, Hunk{OldStart: 10 * (i + 1), OldLines: n, NewLines: 1, Removed: rem, Added: []string{"a"}})
	}
	regions, skipped := Select([]File{{Path: "f.go", OldPath: "f.go", Hunks: hunks}}, Options{MaxRegions: 2})
	if len(regions) != 2 || regions[0].Start != 40 || regions[1].Start != 50 {
		t.Errorf("regions = %+v", regions)
	}
	if len(skipped) != 3 || skipped[0].Reason != ReasonLimit {
		t.Errorf("skipped = %+v", skipped)
	}
}

func TestIsGenerated(t *testing.T) {
	for p, want := range map[string]bool{
		"package-lock.json": true, "web/yarn.lock": true, "go.sum": true, "vendor/x/y.go": true,
		"src/api.pb.go": true, "app.min.js": true, "ui/__snapshots__/a.snap": true, "schema_generated.go": true,
		"main.go": false, "docs/vendoring.md": false, "src/buildkit/run.go": false, "": false,
	} {
		if got := IsGenerated(p); got != want {
			t.Errorf("IsGenerated(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestBetweenAndCommitOnRealRepo(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\ntwo\nthree\nfour\nfive\nsix\n")
	r.Write("keep.txt", "keep\n")
	r.Commit("base")
	r.Branch("feature").Checkout("feature")
	r.Write("a.txt", "one\nTWO\nthree\nfour\nfive\nsix\nseven\n")
	r.Move("keep.txt", "kept.txt")
	r.Commit("feature work")
	head := r.Head()
	r.Checkout("main")
	r.Write("other.txt", "unrelated\n")
	r.Commit("mainline moves on")
	ctx := context.Background()
	g := gitx.New(r.Dir())

	files, err := Between(ctx, g, "main", head)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]File{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if len(files) != 2 || byPath["other.txt"].Path != "" {
		t.Fatalf("expected only the feature's own changes, got %+v", files)
	}
	if f := byPath["kept.txt"]; f.Status != Renamed || f.OldPath != "keep.txt" {
		t.Errorf("rename = %+v", f)
	}
	a := byPath["a.txt"]
	if len(a.Hunks) != 2 || a.Hunks[0].OldStart != 2 || a.Hunks[0].OldLines != 1 || a.Hunks[1].OldLines != 0 {
		t.Errorf("a.txt = %+v", a)
	}
	regions, _ := Select(files, Options{})
	if len(regions) != 1 || regions[0].Path != "a.txt" || regions[0].Start != 2 {
		t.Errorf("regions = %+v", regions)
	}

	r.SquashMerge("feature", "Squashed feature")
	sq, err := Commit(ctx, g, r.Head())
	if err != nil {
		t.Fatal(err)
	}
	if len(sq) != 2 { // a.txt and the keep.txt rename; other.txt was already on main
		var names []string
		for _, f := range sq {
			names = append(names, f.Path)
		}
		t.Errorf("squash commit files = %s", strings.Join(names, ","))
	}
	if _, err := Between(ctx, g, "no-such-ref", head); err == nil {
		t.Error("expected an error for an unknown base")
	}
}

func TestWorkingTreeSeparatesStagedFromUnstaged(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	base := r.Commit("base")
	r.Write("a.txt", "ONE\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	r.Git("add", "a.txt")
	r.Write("a.txt", "ONE\ntwo\nthree\nfour\nfive\nsix\nSEVEN\n")
	g := gitx.New(r.Dir())

	staged, err := WorkingTree(context.Background(), g, base, true)
	if err != nil {
		t.Fatal(err)
	}
	all, err := WorkingTree(context.Background(), g, base, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(staged) != 1 || len(staged[0].Hunks) != 1 || staged[0].Hunks[0].OldStart != 1 {
		t.Fatalf("staged = %+v", staged)
	}
	if len(all) != 1 || len(all[0].Hunks) != 2 {
		t.Fatalf("working tree = %+v", all)
	}
	none, err := WorkingTree(context.Background(), g, "HEAD", true)
	if err != nil || len(none) != 1 {
		t.Fatalf("staged against HEAD should still see the staged edit: %v %+v", err, none)
	}
}
