//go:build e2e

package main

// Opt-in end-to-end tests against real public repositories. They need network
// access, a git binary and, for the forge cases, a GitHub token. Run them with
// `make e2e`. Clones are cached under GIT_WHY_E2E_DIR (default: the OS temp
// directory) so repeated runs only fetch once.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/forge"
)

// fixtureRepo pins a public repository at an immutable tag so the history the
// assertions rely on can never change underneath them.
type fixtureRepo struct {
	Name string
	URL  string
	Ref  string
}

var cobraRepo = fixtureRepo{Name: "cobra", URL: "https://github.com/spf13/cobra", Ref: "v1.8.0"}

// checkout returns a working tree of the repository at its pinned ref.
func (r fixtureRepo) checkout(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	base := os.Getenv("GIT_WHY_E2E_DIR")
	if base == "" {
		base = filepath.Join(os.TempDir(), "git-why-e2e")
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, r.Name)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		cmd := exec.Command("git", "clone", "--quiet", "--filter=blob:none", r.URL, dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("cannot clone %s (offline?): %v\n%s", r.URL, err, out)
		}
	}
	git("checkout", "--quiet", "--force", r.Ref)
	return dir
}

// e2eDoc is the subset of the --json document the assertions read.
type e2eDoc struct {
	Online  bool     `json:"online"`
	Notices []string `json:"notices"`
	Graph   struct {
		Nodes []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			SHA    string `json:"sha"`
			Number int    `json:"number"`
		} `json:"nodes"`
	} `json:"graph"`
}

func (d e2eDoc) hasCommit(prefix string) bool {
	for _, n := range d.Graph.Nodes {
		if n.Kind == "commit" && strings.HasPrefix(n.SHA, prefix) {
			return true
		}
	}
	return false
}

func (d e2eDoc) has(kind string, number int) bool {
	for _, n := range d.Graph.Nodes {
		if n.Kind == kind && n.Number == number {
			return true
		}
	}
	return false
}

func analyzeJSON(t *testing.T, dir string, o options) e2eDoc {
	t.Helper()
	var out, errOut bytes.Buffer
	o.JSON = true
	o.Err = &errOut
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := analyzeIn(ctx, dir, &out, &o); err != nil {
		t.Fatalf("analyze: %v\nstderr: %s", err, errOut.String())
	}
	var doc e2eDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	return doc
}

func requireToken(t *testing.T) {
	t.Helper()
	if tok, _ := forge.DiscoverToken(context.Background(), "github.com", nil, nil); tok == "" {
		t.Skip("no GitHub token (set GITHUB_TOKEN or run `gh auth login`)")
	}
}

// ExecuteC's error-prefix customisation landed in a squash-merged pull request;
// the local walk must find the commit even with the network switched off.
func TestE2ECobraLocalHistory(t *testing.T) {
	dir := cobraRepo.checkout(t)
	doc := analyzeJSON(t, dir, options{Targets: []string{"command.go"}, Fn: "ExecuteC", Depth: 4, NoNetwork: true})
	if doc.Online {
		t.Error("--no-network must report online=false")
	}
	if !doc.hasCommit("0c72800") {
		t.Errorf("expected commit 0c72800 (customizable error message prefix) in the graph: %+v", doc.Graph.Nodes)
	}
}

// With a token the forge maps the squash commit back to its pull request.
func TestE2ECobraFindsPullRequest(t *testing.T) {
	requireToken(t)
	dir := cobraRepo.checkout(t)
	doc := analyzeJSON(t, dir, options{Targets: []string{"command.go"}, Fn: "ExecuteC", Depth: 4})
	if !doc.Online {
		t.Fatalf("expected a forge-backed run, notices: %v", doc.Notices)
	}
	for _, n := range doc.Notices {
		if strings.Contains(n, "unavailable") {
			t.Fatalf("GitHub data was unavailable: %s", n)
		}
	}
	if !doc.has("pr", 2023) {
		t.Errorf("expected pull request #2023 in the graph: %+v", doc.Graph.Nodes)
	}
}
