package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
)

func runIn(t *testing.T, dir string, o options) (out, errOut string, err error) {
	t.Helper()
	var so, se bytes.Buffer
	o.Err = &se
	o.NoNetwork = true
	if o.Depth == 0 {
		o.Depth = defaultDepth
	}
	err = analyzeIn(context.Background(), dir, &so, &o)
	return so.String(), se.String(), err
}

func TestAnalyzeRawTimeline(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, errOut, err := runIn(t, s.Repo.Dir(), options{Raw: true, Targets: []string{s.Path + ":4"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"internal/retry/backoff.go:4", "maxAttempts := 3", "Decision history (2 commits", "Cap retries to avoid thundering herd", "introduced here"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if errOut != "" {
		t.Errorf("--raw with --no-network should be silent, got %q", errOut)
	}
}

func TestAnalyzeJSONIsValidAndVersioned(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, _, err := runIn(t, s.Repo.Dir(), options{JSON: true, Targets: []string{s.Path + "#Do"}})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SchemaVersion int  `json:"schemaVersion"`
		Online        bool `json:"online"`
		Target        struct {
			Start, End int
			Symbol     string
		} `json:"target"`
		Graph struct {
			Nodes []struct{ Kind string } `json:"nodes"`
		} `json:"graph"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if doc.SchemaVersion != 1 || doc.Online || doc.Target.Start != 3 || doc.Target.Symbol == "" || len(doc.Graph.Nodes) == 0 {
		t.Errorf("unexpected document: %+v", doc)
	}
}

func TestAnalyzeResolvesPathsRelativeToWorkingDirectory(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	sub := filepath.Join(s.Repo.Dir(), "internal", "retry")
	out, _, err := runIn(t, sub, options{Raw: true, Targets: []string{"backoff.go:4"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "internal/retry/backoff.go:4") {
		t.Errorf("path should be repository-relative:\n%s", out)
	}
	if _, _, err := runIn(t, sub, options{Raw: true, Targets: []string{"../../../elsewhere.go:1"}}); err == nil || !strings.Contains(err.Error(), "outside the repository") {
		t.Errorf("want outside-repository error, got %v", err)
	}
}

func TestAnalyzeOutsideRepositoryFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := runIn(t, dir, options{Raw: true, Targets: []string{"a.go:1"}})
	if err == nil || !strings.Contains(err.Error(), "not inside a git repository") {
		t.Errorf("got %v", err)
	}
}

func TestAnalyzeExplainAppendsRankingTable(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, Explain: true, Targets: []string{s.Path + ":4"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Ranking\nID") || !strings.Contains(out, "BREAKDOWN") {
		t.Errorf("missing ranking table:\n%s", out)
	}
}

func TestAnalyzeBadTargetIsAUsageError(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	_, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, Targets: []string{s.Path + ":5-2"}})
	var ue *usageError
	if !errors.As(err, &ue) {
		t.Errorf("want usageError, got %T %v", err, err)
	}
}
