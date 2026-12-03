package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

// diffRepo has a limit raised in a commit with a reason, then edited again in the working tree.
func diffRepo(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("w.go", "package w\n\nconst limit = 1\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	r.Commit("set limit 1")
	r.Write("w.go", "package w\n\nconst limit = 2\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	r.Commit("raise limit to 2 for the batch job")
	return r
}

func analyzeDiffIn(t *testing.T, r *testrepo.Repo, o options) (stdout, stderr string, err error) {
	t.Helper()
	o.Diff, o.NoCache, o.NoNetwork = true, true, true
	if o.Depth == 0 {
		o.Depth = defaultDepth
	}
	var out, errOut bytes.Buffer
	o.Err = &errOut
	err = analyzeIn(context.Background(), r.Dir(), &out, &o)
	return out.String(), errOut.String(), err
}

func TestDiffExplainsUncommittedChanges(t *testing.T) {
	r := diffRepo(t)
	r.Write("w.go", "package w\n\nconst limit = 9\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	out, _, err := analyzeDiffIn(t, r, options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Your uncommitted changes", "1 region", "w.go:3", "-1 +1", "const limit = 2", "raise limit to 2 for the batch job"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestDiffStagedIgnoresUnstagedEdits(t *testing.T) {
	r := diffRepo(t)
	r.Write("w.go", "package w\n\nconst limit = 3\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	r.Git("add", "w.go")
	r.Write("w.go", "package w\n\nconst limit = 3\n\n// a\n// b\n// c\n// d\n\nfunc f() { _ = limit }\n")
	staged, _, err := analyzeDiffIn(t, r, options{Staged: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(staged, "Your staged changes") || !strings.Contains(staged, "1 region") || strings.Contains(staged, "w.go:10") {
		t.Errorf("staged output should explain only the limit edit:\n%s", staged)
	}
	all, _, err := analyzeDiffIn(t, r, options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "2 regions") {
		t.Errorf("the working tree has two edited places:\n%s", all)
	}
}

func TestDiffBranchCoversCommitsSinceTheBase(t *testing.T) {
	r := diffRepo(t)
	r.Branch("feature").Checkout("feature")
	r.Write("w.go", "package w\n\nconst limit = 7\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	r.Commit("limit 7")
	if out, _, err := analyzeDiffIn(t, r, options{}); err != nil || !strings.Contains(out, "no uncommitted changes to explain") && !strings.Contains(out, "0 regions") {
		t.Fatalf("a clean tree explains nothing, got err=%v\n%s", err, out)
	}
	out, _, err := analyzeDiffIn(t, r, options{DiffBase: "main", Branch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "commits since main") {
		t.Errorf("label should mention the base:\n%s", out)
	}
	// main has not moved, so the merge base is main itself and the branch commit is part of the change.
	r.Checkout("main")
	r.Write("other.go", "package w\n")
	r.Commit("unrelated main commit")
	r.Checkout("feature")
	out, _, err = analyzeDiffIn(t, r, options{DiffBase: "main", Branch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 region") || !strings.Contains(out, "w.go:3") || strings.Contains(out, "other.go") {
		t.Errorf("only the branch's own change should be explained:\n%s", out)
	}
}

func TestDiffWithNothingToExplainSaysSoAndKeepsJSONValid(t *testing.T) {
	r := diffRepo(t)
	out, errOut, err := analyzeDiffIn(t, r, options{JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		SchemaVersion int `json:"schemaVersion"`
		PullRequest   *struct{}
		Diff          struct {
			Label   string
			Staged  bool
			BaseRev string
		}
		Regions []any
		Notices []string
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if d.SchemaVersion != 1 || d.PullRequest != nil || d.Diff.Label != "uncommitted changes" || len(d.Diff.BaseRev) != 40 || len(d.Regions) != 0 || len(d.Notices) != 1 {
		t.Errorf("document = %+v", d)
	}
	if !strings.Contains(errOut, "no uncommitted changes to explain") {
		t.Errorf("stderr lacks the notice: %q", errOut)
	}
}

func TestDiffSkipsInsertionsAndUntrackedFiles(t *testing.T) {
	r := diffRepo(t)
	r.Write("w.go", "package w\n\nconst limit = 2\n\nconst extra = 1\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	r.Write("untracked.go", "package w\n")
	out, _, err := analyzeDiffIn(t, r, options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "0 regions") || !strings.Contains(out, "pure insertion") || strings.Contains(out, "untracked.go") {
		t.Errorf("output = %s", out)
	}
}

func TestDiffMarkdown(t *testing.T) {
	r := diffRepo(t)
	r.Write("w.go", "package w\n\nconst limit = 9\n\n// a\n// b\n// c\n// d\n\nfunc f() {}\n")
	out, _, err := analyzeDiffIn(t, r, options{Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "## Why Your uncommitted changes change what they change") || !strings.Contains(out, "raise limit to 2") {
		t.Errorf("markdown = %s", out)
	}
}

func TestDiffUsage(t *testing.T) {
	for name, o := range map[string]options{
		"staged without diff": {Staged: true},
		"base without diff":   {DiffBase: "main"},
		"with a target":       {Diff: true, Targets: []string{"w.go:3"}},
		"with --fn":           {Diff: true, Fn: "f"},
		"with --pr":           {Diff: true, PR: 3},
		"with --hotspots":     {Diff: true, Hotspots: true, Limit: 5},
		"with --hover":        {Diff: true, Hover: true},
		"with --tui":          {Diff: true, TUI: true},
		"staged and branch":   {Diff: true, Staged: true, Branch: true, DiffBase: "main"},
		"branch without base": {Diff: true, Branch: true},
	} {
		o.Depth = defaultDepth
		err := o.validate()
		if ue := new(usageError); !errors.As(err, &ue) {
			t.Errorf("%s: want a usage error, got %v", name, err)
		}
	}
	ok := options{Diff: true, DiffBase: "main", Branch: true, Depth: defaultDepth}
	if err := ok.validate(); err != nil {
		t.Errorf("valid combination rejected: %v", err)
	}
}

func TestDiffRejectsUnknownBase(t *testing.T) {
	r := diffRepo(t)
	_, _, err := analyzeDiffIn(t, r, options{DiffBase: "no-such-branch"})
	if err == nil || !strings.Contains(err.Error(), "resolve no-such-branch") {
		t.Fatalf("err = %v", err)
	}
}
