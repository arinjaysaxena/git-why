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

func TestApplyHunk(t *testing.T) {
	tests := []struct {
		name       string
		in         []int
		a, b, d, w int
		want       []int
	}{
		{"insert after line one", []int{1, 1}, 2, 0, 2, 1, []int{1, 1, 1, 1}},
		{"insert at top", []int{1, 1}, 1, 0, 1, 1, []int{1, 1, 1}},
		{"replace keeps max plus one", []int{1, 3, 1}, 2, 1, 1, 1, []int{1, 4, 1}},
		{"delete line two", []int{1, 2, 3}, 1, 1, 0, 1, []int{1, 3}},
		{"grow", []int{2}, 1, 1, 3, 1, []int{3, 3, 3}},
		{"outside window adds nothing", []int{2}, 1, 1, 1, 0, []int{2}},
		{"pads short slice", nil, 4, 0, 1, 1, []int{0, 0, 0, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := applyHunk(append([]int(nil), tt.in...), tt.a, tt.b, tt.d, tt.w)
			if !equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParseHunkHeader(t *testing.T) {
	a, b, c, d, err := parseHunkHeader("@@ -12,3 +14 @@ func x()")
	if err != nil || a != 12 || b != 3 || c != 14 || d != 1 {
		t.Fatalf("got %d %d %d %d %v", a, b, c, d, err)
	}
	for _, bad := range []string{"@@ nonsense", "@@ -x +1 @@", "@@ -1 +1,y @@"} {
		if _, _, _, _, err := parseHunkHeader(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
}

func TestReplayIgnoresHunkBodyThatLooksLikeHeaders(t *testing.T) {
	patch := "\x00commit aaa 100\n" +
		"diff --git a/f b/f\nnew file mode 100644\n--- /dev/null\n+++ b/f\n@@ -0,0 +1,2 @@\n+x\n+y\n" +
		"\x00commit bbb 200\n" +
		"diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n--- a/f looks like a header\n+++ b/f also\n"
	got, err := Replay(strings.NewReader(patch), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !equal(got["f"], []int{2, 1}) {
		t.Fatalf("got %v", got["f"])
	}
}

func TestReplayRenameAndDelete(t *testing.T) {
	patch := "\x00commit a 1\ndiff --git a/o b/o\nnew file mode 100644\n--- /dev/null\n+++ b/o\n@@ -0,0 +1 @@\n+x\n" +
		"\x00commit b 2\ndiff --git a/o b/n\nsimilarity index 100%\nrename from o\nrename to n\n" +
		"\x00commit c 3\ndiff --git a/n b/n\n--- a/n\n+++ b/n\n@@ -1 +1 @@\n-x\n+y\n" +
		"\x00commit d 4\ndiff --git a/gone b/gone\ndeleted file mode 100644\n--- a/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-z\n"
	got, err := Replay(strings.NewReader(patch), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["o"]; ok {
		t.Error("old path should be gone after the rename")
	}
	if !equal(got["n"], []int{2}) {
		t.Fatalf("got %v", got["n"])
	}
}

func TestFindRealHistory(t *testing.T) {
	r := testrepo.New(t)
	r.Write("app.txt", "alpha\nretries = 1\nomega\n").Commit("one")
	r.Write("app.txt", "alpha\nretries = 2\nomega\n").Commit("two")
	r.Write("app.txt", "intro\nalpha\nretries = 3\nomega\n").Commit("three")
	r.Move("app.txt", "cfg/app.txt").Commit("move")
	r.Write("cfg/app.txt", "intro\nalpha\nretries = 5\nomega\n").Commit("four")
	r.Write("other.txt", "once\n").Commit("other")

	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hotspots) != 1 {
		t.Fatalf("hotspots = %+v", res.Hotspots)
	}
	h := res.Hotspots[0]
	if h.File != "cfg/app.txt" || h.Start != 3 || h.End != 3 || h.Changes != 4 || h.Text != "retries = 5" {
		t.Fatalf("hotspot = %+v", h)
	}
	if h.Describe() != "cfg/app.txt:3" {
		t.Errorf("Describe = %q", h.Describe())
	}
}

func TestFindSinceAndPaths(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "v1\n").Commit("a1")
	r.Write("a.txt", "v2\n").Commit("a2")
	r.Write("a.txt", "v3\n").Commit("a3")
	r.Write("b.txt", "v1\n").Commit("b1")
	r.Write("b.txt", "v2\n").Commit("b2")
	git := gitx.New(r.Dir())

	res, err := Find(context.Background(), git, Options{Paths: []string{"b.txt"}})
	if err != nil || len(res.Hotspots) != 1 || res.Hotspots[0].File != "b.txt" {
		t.Fatalf("paths: %+v %v", res, err)
	}

	// testrepo advances one day per commit starting 2024-01-01; since the 4th day only b.txt changes twice.
	res, err = Find(context.Background(), git, Options{Since: time.Date(2024, 1, 4, 0, 0, 0, 0, time.UTC), MinChanges: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hotspots) != 1 || res.Hotspots[0].File != "b.txt" || res.Hotspots[0].Changes != 2 {
		t.Fatalf("since: %+v", res.Hotspots)
	}
}

func TestFindFollowsMainlineOverMerges(t *testing.T) {
	r := testrepo.New(t)
	r.Write("f.txt", "keep\nshared\n").Commit("base")
	r.Branch("topic")
	r.Write("f.txt", "keep\nshared topic\n").Commit("topic edit")
	r.Checkout("main")
	r.Write("f.txt", "head\nkeep\nshared\n").Commit("main edit")
	r.Merge("topic", "merge topic")

	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{MinChanges: 2, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 0 {
		t.Fatalf("skipped = %v", res.Skipped)
	}
	for _, h := range res.Hotspots {
		if h.Text != "shared topic" && h.Text != "shared" {
			t.Errorf("unexpected hotspot %+v", h)
		}
	}
}

func TestTrivialLinesAreSkipped(t *testing.T) {
	r := testrepo.New(t)
	r.Write("f.go", "func a() {\n}\n").Commit("1")
	r.Write("f.go", "func b() {\n}\n// c\n").Commit("2")
	r.Write("f.go", "func c() {\n}\n// c\n").Commit("3")
	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hotspots) != 1 || res.Hotspots[0].Text != "func c() {" {
		t.Fatalf("hotspots = %+v", res.Hotspots)
	}
}

func TestCountThreadsOverlap(t *testing.T) {
	h := Hotspot{File: "a.go", Start: 5, End: 8}
	tests := []struct {
		name    string
		threads []Thread
		want    int
	}{
		{"none", nil, 0},
		{"inside", []Thread{{"a.go", 6, 6}}, 1},
		{"touches the first line", []Thread{{"a.go", 3, 5}}, 1},
		{"touches the last line", []Thread{{"a.go", 8, 12}}, 1},
		{"just before", []Thread{{"a.go", 1, 4}}, 0},
		{"just after", []Thread{{"a.go", 9, 9}}, 0},
		{"other file", []Thread{{"b.go", 6, 6}}, 0},
		{"two threads", []Thread{{"a.go", 5, 5}, {"a.go", 7, 7}, {"a.go", 20, 20}}, 2},
	}
	for _, tt := range tests {
		if got := countThreads(h, tt.threads); got != tt.want {
			t.Errorf("%s: got %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestFindWeighsReviewThreadsAndBreaksTies(t *testing.T) {
	r := testrepo.New(t)
	// Both files have one line rewritten twice; a.txt sorts first on the file name alone.
	r.Write("a.txt", "alpha 1\n").Commit("a1")
	r.Write("a.txt", "alpha 2\n").Commit("a2")
	r.Write("b.txt", "beta 1\n").Commit("b1")
	r.Write("b.txt", "beta 2\n").Commit("b2")
	git := gitx.New(r.Dir())

	plain, err := Find(context.Background(), git, Options{})
	if err != nil || len(plain.Hotspots) != 2 || plain.Hotspots[0].File != "a.txt" || plain.Hotspots[0].ReviewThreads != 0 {
		t.Fatalf("plain = %+v %v", plain.Hotspots, err)
	}
	res, err := Find(context.Background(), git, Options{Threads: []Thread{{"b.txt", 1, 1}, {"b.txt", 1, 1}, {"a.txt", 9, 9}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hotspots) != 2 || res.Hotspots[0].File != "b.txt" || res.Hotspots[0].ReviewThreads != 2 || res.Hotspots[1].ReviewThreads != 0 {
		t.Fatalf("weighted = %+v", res.Hotspots)
	}
}

func TestFindChangesOutrankReviewThreads(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "v1\n").Commit("a1")
	r.Write("a.txt", "v2\n").Commit("a2")
	r.Write("a.txt", "v3\n").Commit("a3")
	r.Write("b.txt", "v1\n").Commit("b1")
	r.Write("b.txt", "v2\n").Commit("b2")
	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{Threads: []Thread{{"b.txt", 1, 1}}})
	if err != nil || res.Hotspots[0].File != "a.txt" {
		t.Fatalf("%+v %v", res.Hotspots, err)
	}
}

func TestFileStatTotalsMeaningfulLines(t *testing.T) {
	counts := []int{1, 4, 3, 2, 5}
	text := []string{"a", "b", "c", "}", "d"}
	got := fileStat("f.go", counts, text, 2)
	// "}" is trivial; b, c, d contribute (4-1)+(3-1)+(5-1) = 9 over 3 lines.
	want := FileStat{File: "f.go", Lines: 3, Rewrites: 9, Peak: 5}
	if got != want {
		t.Errorf("fileStat = %+v, want %+v", got, want)
	}
	if got := fileStat("f.go", counts, text, 4); got.Lines != 2 || got.Rewrites != 7 {
		t.Errorf("floor 4: %+v", got)
	}
}

func TestFindReportsWhenARunWasLastRewritten(t *testing.T) {
	r := testrepo.New(t)
	r.Write("app.txt", "alpha\nbeta\n").Commit("one")                       // 2024-01-02
	r.Write("app.txt", "alpha2\nbeta\n").Commit("two")                      // 2024-01-03
	r.Write("app.txt", "alpha2\nbeta2\n").Commit("three")                   // 2024-01-04
	r.Move("app.txt", "cfg/app.txt").Commit("move")                         // 2024-01-05, no hunks
	r.Write("cfg/app.txt", "alpha3\nbeta2\nextra\n").Commit("four")         // 2024-01-06
	r.Write("cfg/app.txt", "alpha3\nbeta2\nextra\nmore\n").Commit("append") // 2024-01-07

	res, err := Find(context.Background(), gitx.New(r.Dir()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, h := range res.Hotspots {
		got[h.Text] = h.LastChanged
	}
	// alpha3 was rewritten on the 6th; beta2 has two revisions and was last touched on the 4th.
	want := map[string]string{"alpha3": "2024-01-06", "beta2": "2024-01-04"}
	if len(got) != len(want) {
		t.Fatalf("hotspots = %+v", res.Hotspots)
	}
	for text, day := range want {
		if got[text] != day {
			t.Errorf("%s last changed %q, want %q", text, got[text], day)
		}
	}
}

func TestRunsTakeTheNewestStampOfARun(t *testing.T) {
	counts := []int{3, 3, 3, 0}
	text := []string{"a", "b", "c", "d"}
	stamps := []int64{86400, 3 * 86400, 2 * 86400} // shorter than counts: missing entries are unknown
	got := runs("f", counts, text, stamps, 2)
	if len(got) != 1 || got[0].Start != 1 || got[0].End != 3 || got[0].LastChanged != "1970-01-04" {
		t.Fatalf("runs = %+v", got)
	}
	if got := runs("f", []int{2}, []string{"x"}, nil, 2); got[0].LastChanged != "" {
		t.Errorf("unknown time must stay empty, got %q", got[0].LastChanged)
	}
}

func TestReplayStampedFollowsRenamesAndDeletes(t *testing.T) {
	patch := "\x00commit aaa 100\ndiff --git a/x b/x\nnew file mode 100644\n--- /dev/null\n+++ b/x\n@@ -0,0 +1,2 @@\n+p\n+q\n" +
		"\x00commit bbb 200\ndiff --git a/x b/y\nsimilarity index 100%\nrename from x\nrename to y\n" +
		"\x00commit ccc 300\ndiff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -2 +2 @@\n-q\n+Q\n"
	_, stamps, err := ReplayStamped(strings.NewReader(patch), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stamps["x"]; ok {
		t.Error("stamps for the old name must be dropped")
	}
	if got := stamps["y"]; len(got) != 2 || got[0] != 100 || got[1] != 300 {
		t.Errorf("stamps[y] = %v", got)
	}
}

func TestFindExclude(t *testing.T) {
	r := testrepo.New(t)
	for _, v := range []string{"1", "2", "3"} {
		r.Write("src/app.txt", "name\nlevel = "+v+"\n")
		r.Write("vendor/lib/dep.txt", "name\nlevel = "+v+"\n")
		r.Write("deps.lock", "name\nlevel = "+v+"\n")
		r.Commit("rev " + v)
	}
	ctx := context.Background()
	all, err := Find(ctx, gitx.New(r.Dir()), Options{})
	if err != nil || len(all.Hotspots) != 3 {
		t.Fatalf("baseline: %+v %v", all.Hotspots, err)
	}
	res, err := Find(ctx, gitx.New(r.Dir()), Options{Exclude: []string{"vendor", "*.lock"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hotspots) != 1 || res.Hotspots[0].File != "src/app.txt" {
		t.Fatalf("hotspots = %+v", res.Hotspots)
	}
	if len(res.Files) != 0 && res.Files[0].File != "src/app.txt" {
		t.Fatalf("files = %+v", res.Files)
	}
	// Excludes combine with explicit paths.
	res, err = Find(ctx, gitx.New(r.Dir()), Options{Paths: []string{"vendor", "src"}, Exclude: []string{"vendor/lib"}})
	if err != nil || len(res.Hotspots) != 1 || res.Hotspots[0].File != "src/app.txt" {
		t.Fatalf("paths+exclude: %+v %v", res.Hotspots, err)
	}
	if _, err := Find(ctx, gitx.New(r.Dir()), Options{Exclude: []string{" "}}); err == nil {
		t.Fatal("empty pattern accepted")
	}
}

func TestReplayWithIgnoredCommitsAddNoRevisionOrTimestamp(t *testing.T) {
	patch := "\x00commit " + strings.Repeat("a", 40) + " 100\ndiff --git a/x b/x\nnew file mode 100644\n--- /dev/null\n+++ b/x\n@@ -0,0 +1,2 @@\n+p\n+q\n" +
		"\x00commit " + strings.Repeat("b", 40) + " 200\ndiff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n-p\n-q\n+ p\n+ q\n" +
		"\x00commit " + strings.Repeat("c", 40) + " 300\ndiff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -2 +2 @@\n- q\n+ Q\n"
	ignoreB := func(sha string) bool { return sha[0] == 'b' }

	counts, stamps, err := ReplayWith(strings.NewReader(patch), ReplayOptions{Ignore: ignoreB})
	if err != nil {
		t.Fatal(err)
	}
	if got := counts["x"]; len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("counts = %v, want [1 2]: the reformat must not count", got)
	}
	if got := stamps["x"]; len(got) != 2 || got[0] != 100 || got[1] != 300 {
		t.Errorf("stamps = %v, want [100 300]: the reformat must not become the last change", got)
	}

	counts, _, err = ReplayWith(strings.NewReader(patch), ReplayOptions{})
	if err != nil || counts["x"][0] != 2 || counts["x"][1] != 3 {
		t.Errorf("without Ignore counts = %v (%v), want [2 3]", counts["x"], err)
	}
}

func TestFindIgnoresReformattingCommit(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "name\nlevel = 1\n")
	r.Commit("add")
	r.Write("a.txt", "name\nlevel = 2\n")
	r.Commit("tune")
	r.Write("a.txt", "name\n  level = 2\n")
	reformat := r.Commit("reformat")
	r.Write("a.txt", "name\n  level = 3\n")
	r.Commit("tune again")

	ctx := context.Background()
	plain, err := Find(ctx, gitx.New(r.Dir()), Options{})
	if err != nil || len(plain.Hotspots) != 1 || plain.Hotspots[0].Changes != 4 {
		t.Fatalf("plain: %+v %v", plain.Hotspots, err)
	}
	res, err := Find(ctx, gitx.New(r.Dir()), Options{Ignore: func(sha string) bool { return sha == reformat }})
	if err != nil || len(res.Hotspots) != 1 || res.Hotspots[0].Changes != 3 {
		t.Fatalf("ignoring the reformat: %+v %v", res.Hotspots, err)
	}
}

func TestFindRecentOrdersByLastRewriteAndKeepsUnknownDatesLast(t *testing.T) {
	r := testrepo.New(t)
	r.Write("old.txt", "a\nb\n").Commit("old one")
	r.Write("old.txt", "a\nb2\n").Commit("old two")
	r.Write("old.txt", "a\nb3\n").Commit("old three")
	r.Write("new.txt", "x\ny\n").Commit("new one")
	r.Write("new.txt", "x\ny2\n").Commit("new two")

	byCount, err := Find(context.Background(), gitx.New(r.Dir()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(byCount.Hotspots) != 2 || byCount.Hotspots[0].File != "old.txt" {
		t.Fatalf("by count: %+v", byCount.Hotspots)
	}
	recent, err := Find(context.Background(), gitx.New(r.Dir()), Options{Recent: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(recent.Hotspots) != 2 || recent.Hotspots[0].File != "new.txt" || recent.Hotspots[1].File != "old.txt" {
		t.Fatalf("recent: %+v", recent.Hotspots)
	}
	if recent.Hotspots[0].LastChanged <= recent.Hotspots[1].LastChanged {
		t.Errorf("dates not descending: %q then %q", recent.Hotspots[0].LastChanged, recent.Hotspots[1].LastChanged)
	}
}

func TestGroupByDir(t *testing.T) {
	files := []FileStat{
		{File: "a/b/c.go", Lines: 2, Rewrites: 5, Peak: 4},
		{File: "a/b/d.go", Lines: 1, Rewrites: 1, Peak: 2},
		{File: "a/e.go", Lines: 1, Rewrites: 3, Peak: 3},
		{File: "top.go", Lines: 1, Rewrites: 9, Peak: 6},
		{File: "z/x.go", Lines: 1, Rewrites: 6, Peak: 2},
	}
	got := GroupByDir(files, 1)
	want := []DirStat{
		{Dir: ".", Files: 1, Lines: 1, Rewrites: 9, Peak: 6},
		{Dir: "a", Files: 3, Lines: 4, Rewrites: 9, Peak: 4},
		{Dir: "z", Files: 1, Lines: 1, Rewrites: 6, Peak: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("depth 1:\n got %+v\nwant %+v", got, want)
	}
	deep := GroupByDir(files, 9)
	if deep[1].Dir != "a/b" || deep[1].Rewrites != 6 || deep[3].Dir != "a" || deep[3].Files != 1 {
		t.Fatalf("depth 9: %+v", deep)
	}
	if got := GroupByDir(files, 0); !reflect.DeepEqual(got, want) {
		t.Errorf("depth 0 should behave like 1: %+v", got)
	}
	if len(GroupByDir(nil, 1)) != 0 {
		t.Error("no files, no directories")
	}
}

func TestExtOf(t *testing.T) {
	for file, want := range map[string]string{
		"main.go":            ".go",
		"a/b/App.TSX":        ".tsx",
		"archive.tar.gz":     ".gz",
		"Makefile":           NoExt,
		".gitignore":         NoExt,
		"dir.d/Makefile":     NoExt,
		"trailing.":          NoExt,
		"src/.config/x.yaml": ".yaml",
	} {
		if got := extOf(file); got != want {
			t.Errorf("extOf(%q) = %q, want %q", file, got, want)
		}
	}
}

func TestGroupByExt(t *testing.T) {
	files := []FileStat{
		{File: "a/b.go", Lines: 2, Rewrites: 5, Peak: 4},
		{File: "c.GO", Lines: 1, Rewrites: 3, Peak: 3},
		{File: "web/app.ts", Lines: 1, Rewrites: 8, Peak: 2},
		{File: "Makefile", Lines: 1, Rewrites: 1, Peak: 2},
	}
	got := GroupByExt(files)
	want := []ExtStat{
		{Ext: ".go", Files: 2, Lines: 3, Rewrites: 8, Peak: 4},
		{Ext: ".ts", Files: 1, Lines: 1, Rewrites: 8, Peak: 2},
		{Ext: NoExt, Files: 1, Lines: 1, Rewrites: 1, Peak: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if len(GroupByExt(nil)) != 0 {
		t.Error("no files, no extensions")
	}
}
