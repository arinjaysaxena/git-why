package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

func hotspotRepo(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("svc/limits.txt", "name\nmax = 1\n").Commit("one")
	r.Write("svc/limits.txt", "name\nmax = 2\n").Commit("two")
	r.Write("svc/limits.txt", "name\nmax = 3\n").Commit("three")
	r.Write("misc.txt", "a\nb\n").Commit("misc")
	r.Write("misc.txt", "a\nc\n").Commit("misc2")
	return r
}

func TestHotspotsPlainOutput(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("output:\n%s", out)
	}
	if !strings.Contains(lines[0], "2024-01-04") { // "three" is the 3rd commit of the test history, one day each after 2024-01-01
		t.Errorf("first line lacks the last-change date: %q", lines[0])
	}
	if !strings.Contains(lines[0], "3×") || !strings.Contains(lines[0], "svc/limits.txt:2") || !strings.HasSuffix(lines[0], "max = 3") {
		t.Errorf("first line: %q", lines[0])
	}
	if !strings.Contains(lines[1], "2×") || !strings.Contains(lines[1], "misc.txt:2") {
		t.Errorf("second line: %q", lines[1])
	}
}

func TestHotspotsPathAndLimitAndJSON(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, JSON: true, Targets: []string{"misc.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	var doc hotspotsJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.SchemaVersion != 1 || len(doc.Hotspots) != 1 || doc.Hotspots[0].File != "misc.txt" || doc.Hotspots[0].Changes != 2 || doc.Hotspots[0].LastChanged != "2024-01-06" || doc.Skipped == nil {
		t.Fatalf("doc = %+v", doc)
	}
}

func TestHotspotsEmptyHistory(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "x\n").Commit("one")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 5})
	if err != nil || !strings.Contains(out, "No line has been rewritten") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, Limit: 5, JSON: true})
	if err != nil || !strings.Contains(out, `"hotspots": []`) {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestHotspotsFlagValidation(t *testing.T) {
	for _, args := range [][]string{
		{"--hotspots", "--pr", "3"},
		{"--hotspots", "--fn", "x"},
		{"--hotspots", "--raw"},
		{"--hotspots", "--hover"},
		{"--hotspots", "--limit", "0"},
		{"--hotspots", "--min-changes", "1"},
		{"--by-file", "x.go:1"},
		{"--min-changes", "5", "x.go:1"},
		{"--hotspots", "--since", "yesterday"},
		{"--exclude", "vendor", "x.go:1"},
		{"--hotspots", "--exclude", ""},
		{"--hotspots", "--sort", "newest"},
		{"--hotspots", "--by-file", "--sort", "recent"},
		{"--hotspots", "--by-dir", "-1"},
		{"--hotspots", "--by-dir", "1", "--by-file"},
		{"--hotspots", "--by-dir", "1", "--sort", "recent"},
		{"--hotspots", "--by-ext", "--by-file"},
		{"--hotspots", "--by-ext", "--by-dir", "1"},
		{"--hotspots", "--by-ext", "--sort", "recent"},
		{"--by-ext", "x.go:1"},
		{"--by-dir", "1", "x.go:1"},
		{"--hotspots", "--fail-above", "-2"},
		{"--hotspots", "--fail-file-above", "-1"},
		{"--fail-file-above", "3", "x.go:1"},
		{"--hotspots", "--fail-commit-above", "-1"},
		{"--fail-commit-above", "3", "x.go:1"},
		{"--fail-above", "3", "x.go:1"},
		{"--sort", "recent", "x.go:1"},
	} {
		var so, se bytes.Buffer
		cmd := newRootCmd(&so, &se, func(_ io.Writer, _ *options) error { return nil })
		cmd.SetArgs(args)
		err := cmd.Execute()
		var ue *usageError
		if !errors.As(err, &ue) {
			t.Errorf("%v: err = %v, want usage error", args, err)
		}
	}
	var so, se bytes.Buffer
	called := false
	cmd := newRootCmd(&so, &se, func(_ io.Writer, o *options) error { called = o.Hotspots && o.Limit == 20; return nil })
	cmd.SetArgs([]string{"--hotspots"})
	if err := cmd.Execute(); err != nil || !called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestHotspotsOutsideRepoPath(t *testing.T) {
	r := hotspotRepo(t)
	_, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 5, Targets: []string{"../elsewhere"}})
	var ue *usageError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want usage error", err)
	}
}

func TestHotspotsCountReviewThreadsFromTheMirror(t *testing.T) {
	s := mirrorRepo(t)
	// Rewrite the capped line once more so it qualifies as a hotspot.
	s.Repo.Write(s.Path, strings.Replace(mustRead(t, s.Repo.Dir(), s.Path), "maxAttempts := 3", "maxAttempts := 5", 1)).Commit("raise cap")

	plain, _, err := runIn(t, s.Repo.Dir(), options{Hotspots: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "review thread") {
		t.Fatalf("no mirror yet, but output mentions threads:\n%s", plain)
	}
	if _, err := syncMirror(t, s, s.Fake, mirrorSyncOptions{}); err != nil {
		t.Fatal(err)
	}
	out, _, err := runIn(t, s.Repo.Dir(), options{Hotspots: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "maxAttempts := 5  [1 review thread]") {
		t.Errorf("output lacks the thread count:\n%s", out)
	}
	js, _, err := runIn(t, s.Repo.Dir(), options{Hotspots: true, Limit: 10, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(js, `"reviewThreads": 1`) {
		t.Errorf("json lacks reviewThreads:\n%s", js)
	}
}

func mustRead(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHotspotsByFile(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByFile: true})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("output:\n%s", out)
	}
	// max = 3 was revised three times: two rewrites. misc.txt's "c" was revised twice: one.
	if !strings.Contains(lines[0], "svc/limits.txt") || !strings.HasPrefix(strings.TrimSpace(lines[0]), "2") || !strings.Contains(lines[0], "1 line, peak 3×") {
		t.Errorf("first line: %q", lines[0])
	}
	if !strings.Contains(lines[1], "misc.txt") || !strings.HasPrefix(strings.TrimSpace(lines[1]), "1") {
		t.Errorf("second line: %q", lines[1])
	}
}

func TestHotspotsByFileJSON(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, ByFile: true, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var doc hotspotsJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(doc.Hotspots) != 0 || len(doc.Files) != 1 || doc.Files[0].File != "svc/limits.txt" || doc.Files[0].Rewrites != 2 || doc.Files[0].Peak != 3 {
		t.Fatalf("doc = %+v", doc)
	}
	if !strings.Contains(out, `"hotspots": []`) {
		t.Errorf("hotspots must stay an empty array:\n%s", out)
	}
}

func TestHotspotsMinChanges(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, MinChanges: 3})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "misc.txt") || !strings.Contains(out, "svc/limits.txt:2") {
		t.Errorf("output:\n%s", out)
	}
}

func TestHotspotsExclude(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, Exclude: []string{"svc"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "svc/") || !strings.Contains(out, "misc.txt:2") {
		t.Fatalf("output:\n%s", out)
	}
	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, Exclude: []string{"svc", "*.txt"}})
	if err != nil || !strings.Contains(out, "No line has been rewritten") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestHotspotsMarkdown(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "| Rewrites | Last changed | Location | Line |\n" +
		"| ---: | --- | --- | --- |\n" +
		"| 3× | 2024-01-04 | `svc/limits.txt:2` | `max = 3` |\n" +
		"| 2× | 2024-01-06 | `misc.txt:2` | `c` |\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, Markdown: true, ByFile: true})
	if err != nil {
		t.Fatal(err)
	}
	want = "| Rewrites | File | Lines | Peak |\n| ---: | --- | ---: | ---: |\n" +
		"| 2 | `svc/limits.txt` | 1 | 3× |\n| 1 | `misc.txt` | 1 | 2× |\n"
	if out != want {
		t.Fatalf("by file got:\n%s\nwant:\n%s", out, want)
	}
}

func TestHotspotsMarkdownEmpty(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "x\n").Commit("one")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 5, Markdown: true})
	if err != nil || !strings.Contains(out, "No line has been rewritten") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestMdCode(t *testing.T) {
	tests := map[string]string{
		"plain":      "`plain`",
		"a | b":      "`a \\| b`",
		"x := `raw`": "`` x := `raw` ``",
		"`edge":      "`` `edge ``",
		"two\nlines": "`two lines`",
	}
	for in, want := range tests {
		if got := mdCode(in); got != want {
			t.Errorf("mdCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHotspotsSkipCommitsFromIgnoreRevsFile(t *testing.T) {
	r := testrepo.New(t)
	r.Write("f.txt", "name\nmax = 1\n").Commit("one")
	r.Write("f.txt", "name\nmax = 2\n").Commit("two")
	fmtSHA := r.Write("f.txt", "name\n  max = 2\n").Commit("reformat")
	r.Write(".git-blame-ignore-revs", "# formatting\n"+fmtSHA+"\n").Commit("ignore list")

	out, errOut, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2×") || strings.Contains(out, "3×") {
		t.Errorf("the reformat should not count:\n%s", out)
	}
	if !strings.Contains(errOut, "not counting the commits listed in .git-blame-ignore-revs") {
		t.Errorf("notice missing: %q", errOut)
	}

	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, NoIgnoreRevs: true})
	if err != nil || !strings.Contains(out, "3×") {
		t.Errorf("--no-ignore-revs must count every commit: %v\n%s", err, out)
	}
}

func TestHotspotsSortRecentPutsTheNewestRewriteFirst(t *testing.T) {
	r := hotspotRepo(t)
	first := func(opts options) string {
		t.Helper()
		out, _, err := runIn(t, r.Dir(), opts)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) < 2 {
			t.Fatalf("want at least two hotspots, got %q", out)
		}
		return lines[0]
	}
	byCount := first(options{Hotspots: true, Limit: 10})
	if !strings.Contains(byCount, "svc/limits.txt") {
		t.Errorf("default order should start with the most rewritten line: %q", byCount)
	}
	recent := first(options{Hotspots: true, Limit: 10, Sort: "recent"})
	if !strings.Contains(recent, "misc.txt") {
		t.Errorf("--sort recent should start with the newest rewrite: %q", recent)
	}
}

func dirRepo(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("svc/api/a.txt", "x\ny = 1\n").Write("svc/db/b.txt", "x\nz = 1\n").Write("top.txt", "x\nw = 1\n").Commit("one")
	r.Write("svc/api/a.txt", "x\ny = 2\n").Write("svc/db/b.txt", "x\nz = 2\n").Write("top.txt", "x\nw = 2\n").Commit("two")
	r.Write("svc/api/a.txt", "x\ny = 3\n").Commit("three")
	return r
}

func TestHotspotsByDirGroupsAtTheRequestedDepth(t *testing.T) {
	r := dirRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByDir: 1})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("output:\n%s", out)
	}
	// svc: a.txt 2 rewrites + b.txt 1 = 3 over 2 files; the top-level file is "." with 1.
	if !strings.Contains(lines[0], "svc") || !strings.HasPrefix(strings.TrimSpace(lines[0]), "3") || !strings.Contains(lines[0], "2 files, 2 lines, peak 3×") {
		t.Errorf("first line: %q", lines[0])
	}
	if !strings.Contains(lines[1], ".") || !strings.Contains(lines[1], "1 file, 1 line, peak 2×") {
		t.Errorf("second line: %q", lines[1])
	}
	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByDir: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "svc/api") || !strings.Contains(out, "svc/db") {
		t.Errorf("depth 2 output:\n%s", out)
	}
}

func TestHotspotsByDirLimitAppliesAfterGrouping(t *testing.T) {
	r := dirRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, ByDir: 1, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var doc hotspotsJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(doc.Hotspots) != 0 || len(doc.Files) != 0 || len(doc.Dirs) != 1 || doc.Dirs[0].Dir != "svc" || doc.Dirs[0].Rewrites != 3 || doc.Dirs[0].Files != 2 {
		t.Fatalf("doc = %+v", doc)
	}
	if !strings.Contains(out, `"hotspots": []`) {
		t.Errorf("hotspots must stay an empty array:\n%s", out)
	}
}

func TestHotspotsByDirMarkdown(t *testing.T) {
	r := dirRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByDir: 1, Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "| Rewrites | Directory | Files | Lines | Peak |\n| ---: | --- | ---: | ---: | ---: |\n| 3 | `svc` | 2 | 2 | 3× |\n| 1 | `.` | 1 | 1 | 2× |\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestHotspotsByDirEmptyHistory(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a/x.txt", "one\n").Commit("only")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByDir: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "No line has been rewritten more than once.") {
		t.Errorf("output: %q", out)
	}
}

func TestHotspotsFailAbovePrintsThenFails(t *testing.T) {
	r := hotspotRepo(t) // max = 3 was revised three times
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailAbove: 2})
	if err == nil || !strings.Contains(err.Error(), "--fail-above 2: svc/limits.txt:2 was rewritten 3 times") {
		t.Fatalf("err = %v", err)
	}
	var ue *usageError
	if errors.As(err, &ue) {
		t.Errorf("a failed gate is not a usage error")
	}
	if !strings.Contains(out, "svc/limits.txt:2") {
		t.Errorf("the report must still be printed:\n%s", out)
	}
	if _, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailAbove: 3}); err != nil {
		t.Errorf("3 rewrites do not exceed a limit of 3: %v", err)
	}
}

func TestHotspotsFailAboveSeesRunsOutsideTheLimitedList(t *testing.T) {
	r := hotspotRepo(t)
	// Newest-first with a limit of one lists misc.txt, but the worst run is in svc/limits.txt.
	_, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, Sort: "recent", FailAbove: 2})
	if err == nil || !strings.Contains(err.Error(), "svc/limits.txt:2") {
		t.Fatalf("err = %v", err)
	}
}

func TestHotspotsFailAboveWithByFileAndJSON(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByFile: true, JSON: true, FailAbove: 1})
	if err == nil {
		t.Fatal("expected the gate to fail")
	}
	var doc hotspotsJSON
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("the document must stay valid JSON: %v\n%s", jerr, out)
	}
}

func csvRows(t *testing.T, out string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatalf("invalid CSV: %v\n%s", err, out)
	}
	return rows
}

func TestHotspotsCSVLines(t *testing.T) {
	r := hotspotRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	rows := csvRows(t, out)
	if len(rows) != 3 {
		t.Fatalf("rows: %v", rows)
	}
	if strings.Join(rows[0], ",") != "changes,lastChanged,file,start,end,reviewThreads,text" {
		t.Errorf("header: %v", rows[0])
	}
	if rows[1][0] != "3" || rows[1][2] != "svc/limits.txt" || rows[1][1] != "2024-01-04" || rows[1][6] != "max = 3" {
		t.Errorf("first row: %v", rows[1])
	}
}

func TestHotspotsCSVByFileAndByDir(t *testing.T) {
	r := dirRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByFile: true, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	rows := csvRows(t, out)
	if strings.Join(rows[0], ",") != "rewrites,file,lines,peak" || len(rows) < 2 {
		t.Errorf("by-file rows: %v", rows)
	}
	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByDir: 1, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "rewrites,dir,files,lines,peak\n3,svc,2,2,3\n1,.,1,1,2\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestHotspotsCSVEmptyHistoryHasOnlyTheHeader(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "x\n").Commit("one")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	if out != "changes,lastChanged,file,start,end,reviewThreads,text\n" {
		t.Errorf("got %q", out)
	}
}

func TestHotspotsCSVQuotesAndNeutralisesFormulas(t *testing.T) {
	r := testrepo.New(t)
	r.Write("f.txt", "=SUM(A1)\n").Commit("one")
	r.Write("f.txt", "=SUM(A2), \"q\"\n").Commit("two")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	rows := csvRows(t, out)
	if len(rows) != 2 || rows[1][6] != `'=SUM(A2), "q"` {
		t.Errorf("rows: %q", rows)
	}
}

func TestHotspotsCSVFlagCombinations(t *testing.T) {
	for _, args := range [][]string{
		{"--hotspots", "--csv", "--json"},
		{"--hotspots", "--csv", "--markdown"},
		{"--csv", "x.go:1"},
	} {
		var so, se bytes.Buffer
		cmd := newRootCmd(&so, &se, func(_ io.Writer, _ *options) error { return nil })
		cmd.SetArgs(args)
		var ue *usageError
		if err := cmd.Execute(); !errors.As(err, &ue) {
			t.Errorf("%v: err = %v, want usage error", args, err)
		}
	}
	var so, se bytes.Buffer
	cmd := newRootCmd(&so, &se, func(_ io.Writer, o *options) error { return nil })
	cmd.SetArgs([]string{"--hotspots", "--csv", "--by-file"})
	if err := cmd.Execute(); err != nil {
		t.Errorf("--hotspots --csv --by-file: %v", err)
	}
}

func extRepo(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("a.go", "x\nfunc a() { 1 }\n").Write("b.GO", "x\nfunc b() { 1 }\n").Write("doc.md", "x\nnotes 1\n").Commit("one")
	r.Write("a.go", "x\nfunc a() { 2 }\n").Write("b.GO", "x\nfunc b() { 2 }\n").Write("doc.md", "x\nnotes 2\n").Commit("two")
	r.Write("a.go", "x\nfunc a() { 3 }\n").Commit("three")
	return r
}

func TestHotspotsByExtGroupsFilesCaseInsensitively(t *testing.T) {
	r := extRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByExt: true})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("output:\n%s", out)
	}
	// .go: a.go 2 rewrites + b.GO 1; .md: 1.
	if !strings.HasPrefix(strings.TrimSpace(lines[0]), "3") || !strings.Contains(lines[0], ".go") || !strings.Contains(lines[0], "2 files, 2 lines, peak 3×") {
		t.Errorf("first line: %q", lines[0])
	}
	if !strings.Contains(lines[1], ".md") || !strings.Contains(lines[1], "1 file, 1 line, peak 2×") {
		t.Errorf("second line: %q", lines[1])
	}
}

func TestHotspotsByExtFormats(t *testing.T) {
	r := extRepo(t)
	js, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, ByExt: true, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var doc hotspotsJSON
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatalf("%v\n%s", err, js)
	}
	if len(doc.Exts) != 1 || doc.Exts[0].Ext != ".go" || doc.Exts[0].Rewrites != 3 || len(doc.Hotspots) != 0 || len(doc.Files) != 0 || len(doc.Dirs) != 0 {
		t.Fatalf("doc = %+v", doc)
	}
	if !strings.Contains(js, `"hotspots": []`) {
		t.Errorf("hotspots must stay an empty array:\n%s", js)
	}
	md, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByExt: true, Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(md, "| Rewrites | Extension | Files | Lines | Peak |\n") || !strings.Contains(md, "| 3 | `.go` | 2 | 2 | 3× |") {
		t.Errorf("markdown:\n%s", md)
	}
	csvOut, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByExt: true, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(csvOut, "rewrites,ext,files,lines,peak\n3,.go,2,2,3\n") {
		t.Errorf("csv:\n%s", csvOut)
	}
}

func TestHotspotsFailFileAboveGatesOnTotalRewritesPerFile(t *testing.T) {
	r := extRepo(t) // a.go: 2 rewrites in total, b.GO: 1, doc.md: 1
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailFileAbove: 1})
	if err == nil || !strings.Contains(err.Error(), "--fail-file-above 1: a.go has 2 rewrites in total") {
		t.Fatalf("err = %v", err)
	}
	var ue *usageError
	if errors.As(err, &ue) {
		t.Errorf("a failed gate is not a usage error")
	}
	if !strings.Contains(out, "a.go") {
		t.Errorf("the report must still be printed:\n%s", out)
	}
	if _, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailFileAbove: 2}); err != nil {
		t.Errorf("2 rewrites do not exceed a limit of 2: %v", err)
	}
}

func TestHotspotsFailFileAboveSeesFilesOutsideTheLimitedList(t *testing.T) {
	r := extRepo(t)
	// --limit 1 --by-ext lists a single extension, yet the gate considers every file.
	_, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, ByExt: true, FailFileAbove: 1})
	if err == nil || !strings.Contains(err.Error(), "a.go") {
		t.Fatalf("err = %v", err)
	}
}

func TestHotspotsBothGatesReportTogether(t *testing.T) {
	r := hotspotRepo(t)
	_, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailAbove: 1, FailFileAbove: 1})
	if err == nil || !strings.Contains(err.Error(), "--fail-above 1") || !strings.Contains(err.Error(), "--fail-file-above 1") {
		t.Fatalf("err = %v", err)
	}
}

func commitRepo(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("a.txt", "one\ntwo\nthree\n").Commit("add a")
	r.Write("b.txt", "x\ny\n").Commit("add b")
	r.Write("a.txt", "ONE\nTWO\nthree\n").Write("b.txt", "X\ny\n").Commit("reformat | everything")
	r.Write("a.txt", "ONE\nTWO\nTHREE\n").Commit("=shout three")
	return r
}

func TestHotspotsByCommitPlain(t *testing.T) {
	r := commitRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("output:\n%s", out)
	}
	if !strings.Contains(lines[0], "3") || !strings.Contains(lines[0], "reformat | everything") || !strings.Contains(lines[0], "2 files") || !strings.Contains(lines[0], "2024-01-04") {
		t.Errorf("first line: %q", lines[0])
	}
	if !strings.Contains(lines[1], "=shout three") || !strings.Contains(lines[1], "1 file)") {
		t.Errorf("second line: %q", lines[1])
	}
}

func TestHotspotsByCommitJSONMarkdownCSV(t *testing.T) {
	r := commitRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, Limit: 10, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var doc hotspotsJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(doc.Commits) != 2 || doc.Commits[0].Lines != 3 || len(doc.Commits[0].SHA) != 40 || len(doc.Hotspots) != 0 {
		t.Fatalf("doc = %+v", doc)
	}

	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, Limit: 10, Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "| Lines rewritten |") || !strings.Contains(out, `reformat \| everything`) {
		t.Errorf("markdown:\n%s", out)
	}

	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, Limit: 10, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0][0] != "lines" || rows[1][0] != "3" || rows[2][4] != "'=shout three" {
		t.Errorf("rows = %q", rows)
	}
}

func TestHotspotsByCommitEmptyAndConflicts(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\n").Commit("only")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, Limit: 10})
	if err != nil || !strings.Contains(out, "No commit has rewritten") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	for _, o := range []options{
		{Hotspots: true, ByCommit: true, ByFile: true},
		{Hotspots: true, ByCommit: true, ByExt: true},
		{Hotspots: true, ByCommit: true, ByDir: 1},
		{Hotspots: true, ByCommit: true, Sort: "recent"},
		{ByCommit: true, Targets: []string{"a.txt:1"}},
	} {
		o.Limit = 10
		if err := o.validate(); err == nil {
			t.Errorf("%+v: expected a usage error", o)
		}
	}
}

func TestHotspotsByCommitIgnoreRevsFormat(t *testing.T) {
	r := commitRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, IgnoreRevs: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		t.Fatalf("output:\n%s", out)
	}
	if lines[0] != "# 2024-01-04 reformat | everything (3 lines in 2 files)" || len(lines[1]) != 40 {
		t.Errorf("first entry: %q / %q", lines[0], lines[1])
	}
	if !strings.HasPrefix(lines[2], "# 2024-01-05 =shout three (1 line in 1 file)") || len(lines[3]) != 40 {
		t.Errorf("second entry: %q / %q", lines[2], lines[3])
	}
	// The output must be accepted by the loader that reads blame.ignoreRevsFile.
	path := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, IgnoreRevsFile: path}); err != nil {
		t.Fatalf("round trip through --ignore-revs-file: %v", err)
	}
}

func TestHotspotsMinLines(t *testing.T) {
	r := commitRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, MinLines: 2, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.Contains(out, "reformat") {
		t.Fatalf("output:\n%s", out)
	}
	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, ByCommit: true, IgnoreRevs: true, MinLines: 99, Limit: 10})
	if err != nil || !strings.HasPrefix(out, "# No commit") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	for _, o := range []options{
		{Hotspots: true, IgnoreRevs: true},
		{Hotspots: true, MinLines: 3},
		{Hotspots: true, ByCommit: true, MinLines: -1},
		{Hotspots: true, ByCommit: true, IgnoreRevs: true, JSON: true},
	} {
		o.Limit = 10
		if err := o.validate(); err == nil {
			t.Errorf("%+v: expected a usage error", o)
		}
	}
}

func authorRepo(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("a.txt", "one\ntwo\nthree\n").CommitAs("Ann", "ann@example.com", "add a")
	r.Write("a.txt", "ONE\nTWO\nthree\n").CommitAs("Bob | Builder", "bob@example.com", "reformat")
	r.Write("a.txt", "ONE\nTWO\nTHREE\n").CommitAs("=Cy", "cy@example.com", "shout")
	return r
}

func TestHotspotsByAuthorPlain(t *testing.T) {
	r := authorRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByAuthor: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "Bob | Builder <bob@example.com>") || !strings.Contains(lines[0], "2") || !strings.Contains(lines[0], "1 commit, 1 file") {
		t.Fatalf("output:\n%s", out)
	}
	if !strings.Contains(lines[1], "=Cy <cy@example.com>") {
		t.Errorf("second line: %q", lines[1])
	}
}

func TestHotspotsByAuthorJSONMarkdownCSV(t *testing.T) {
	r := authorRepo(t)
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByAuthor: true, Limit: 1, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var doc hotspotsJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(doc.Authors) != 1 || doc.Authors[0].Email != "bob@example.com" || doc.Authors[0].Lines != 2 || len(doc.Hotspots) != 0 {
		t.Fatalf("doc = %+v", doc)
	}

	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, ByAuthor: true, Limit: 10, Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "| Lines rewritten | Commits | Files | Author |") || !strings.Contains(out, `Bob \| Builder`) {
		t.Errorf("markdown:\n%s", out)
	}

	out, _, err = runIn(t, r.Dir(), options{Hotspots: true, ByAuthor: true, Limit: 10, CSV: true})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0][0] != "lines" || rows[1][3] != "Bob | Builder" || rows[2][3] != "'=Cy" {
		t.Errorf("rows = %q", rows)
	}
}

func TestHotspotsByAuthorEmptyAndConflicts(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\n").Commit("only")
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, ByAuthor: true, Limit: 10})
	if err != nil || !strings.Contains(out, "No commit has rewritten") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	for _, o := range []options{
		{Hotspots: true, ByAuthor: true, ByFile: true},
		{Hotspots: true, ByAuthor: true, ByExt: true},
		{Hotspots: true, ByAuthor: true, ByDir: 1},
		{Hotspots: true, ByAuthor: true, ByCommit: true},
		{Hotspots: true, ByAuthor: true, Sort: "recent"},
		{ByAuthor: true, Targets: []string{"a.txt:1"}},
	} {
		o.Limit = 10
		if err := o.validate(); err == nil {
			t.Errorf("%+v: expected a usage error", o)
		}
	}
}

func TestHotspotsFailCommitAboveGatesOnTheBiggestRewrite(t *testing.T) {
	r := commitRepo(t) // the biggest commit rewrote 3 lines in 2 files
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailCommitAbove: 2})
	if err == nil || !strings.Contains(err.Error(), "--fail-commit-above 2: commit ") || !strings.Contains(err.Error(), `"reformat | everything" rewrote 3 existing lines`) {
		t.Fatalf("err = %v", err)
	}
	var ue *usageError
	if errors.As(err, &ue) {
		t.Errorf("a failed gate is not a usage error")
	}
	if out == "" {
		t.Errorf("the report must still be printed")
	}
	if _, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailCommitAbove: 3}); err != nil {
		t.Errorf("3 lines do not exceed a limit of 3: %v", err)
	}
}

func TestHotspotsFailCommitAboveSeesCommitsOutsideTheLimitedList(t *testing.T) {
	r := commitRepo(t)
	// --by-file --limit 1 lists one file, and --by-commit --limit 1 would list one commit; the gate checks all of them.
	_, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 1, ByFile: true, FailCommitAbove: 1})
	if err == nil || !strings.Contains(err.Error(), "rewrote 3 existing lines") {
		t.Fatalf("err = %v", err)
	}
	out, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, ByCommit: true, FailCommitAbove: 2})
	if err == nil || !strings.Contains(out, "reformat | everything") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestHotspotsFailCommitAboveWithoutRewritesPasses(t *testing.T) {
	r := testrepo.New(t)
	r.Write("a.txt", "one\n").Commit("only")
	if _, _, err := runIn(t, r.Dir(), options{Hotspots: true, Limit: 10, FailCommitAbove: 1}); err != nil {
		t.Fatal(err)
	}
}
