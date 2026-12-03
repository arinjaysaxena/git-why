package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/cache"
	"github.com/arinjaysaxena/git-why/internal/narrate"
	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
)

func runIn(t *testing.T, dir string, o options) (out, errOut string, err error) {
	t.Helper()
	var so, se bytes.Buffer
	o.Err = &se
	o.NoNetwork = true
	if os.Getenv("GIT_WHY_CACHE") == "" {
		t.Setenv("GIT_WHY_CACHE", t.TempDir()) // never write into the developer's real cache
	}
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

// modelServer answers every chat request with the given streamed text.
func modelServer(t *testing.T, answer string) *narrate.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		payload, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": answer}}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", payload)
	}))
	t.Cleanup(srv.Close)
	return &narrate.Config{BaseURL: srv.URL + "/v1", Model: "fake"}
}

func TestAnalyzeNarratesWithOnlyCitedSentences(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	answer := "## Why it looks like this\nThe cap was added to stop retry storms [C1]. Everyone agrees it is sensible.\n" +
		"## Constraints still in force\n- Nothing is claimed here [C7].\n## Tried before\nUnbounded retries came first [C2].\n"
	out, errOut, err := runIn(t, s.Repo.Dir(), options{Targets: []string{s.Path + ":4"}, Model: modelServer(t, answer)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The cap was added to stop retry storms [C1].", "Unbounded retries came first [C2].", "Sources: C1 ", "· C2 ", "_No cited evidence._"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{"Everyone agrees", "C7", "Decision history (2 commits"} {
		if banned == "Decision history (2 commits" {
			if !strings.Contains(out, banned) {
				t.Errorf("header missing:\n%s", out)
			}
			continue
		}
		if strings.Contains(out, banned) {
			t.Errorf("output must not contain %q:\n%s", banned, out)
		}
	}
	if !strings.Contains(errOut, "dropped 2 sentence(s)") {
		t.Errorf("stderr should report dropped sentences: %q", errOut)
	}
}

func TestAnalyzeFallsBackToRawWhenNoModelAnswers(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()
	out, errOut, err := runIn(t, s.Repo.Dir(), options{Targets: []string{s.Path + ":4"}, Model: &narrate.Config{BaseURL: url + "/v1", Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Cap retries to avoid thundering herd") || !strings.Contains(out, "Sources:") {
		t.Errorf("raw timeline expected:\n%s", out)
	}
	if !strings.Contains(errOut, "showing the raw evidence timeline") {
		t.Errorf("fallback must be announced: %q", errOut)
	}
}

func TestAnalyzeFallsBackToRawWhenNothingIsCited(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, errOut, err := runIn(t, s.Repo.Dir(), options{Targets: []string{s.Path + ":4"}, Model: modelServer(t, "It just is. Trust me.")})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Trust me") || !strings.Contains(out, "Add exponential backoff") {
		t.Errorf("uncited text must never be shown; raw timeline expected:\n%s", out)
	}
	if !strings.Contains(errOut, "cited no evidence") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestModelFlagsOverrideConfiguration(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		w.Header().Set("Content-Type", "text/event-stream")
		payload, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": "The cap stops retry storms [C1]."}}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", payload)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GIT_WHY_BASE_URL", "http://127.0.0.1:1/unused")
	t.Setenv("GIT_WHY_MODEL", "from-env")
	out, _, err := runIn(t, s.Repo.Dir(), options{Targets: []string{s.Path + ":4"}, BaseURL: srv.URL + "/v1", ModelName: "from-flag"})
	if err != nil {
		t.Fatal(err)
	}
	if gotModel != "from-flag" {
		t.Errorf("model sent = %q, want from-flag", gotModel)
	}
	if !strings.Contains(out, "retry storms [C1]") {
		t.Errorf("narration missing:\n%s", out)
	}
}

func TestAnalyzeMarkdownNeedsNoModelAndStaysQuiet(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, errOut, err := runIn(t, s.Repo.Dir(), options{Markdown: true, Targets: []string{s.Path + ":4"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### Why `internal/retry/backoff.go:4`", "maxAttempts := 3", "Cap retries to avoid thundering herd", "introduced here"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if errOut != "" {
		t.Errorf("markdown must not try to reach a model or print notices offline, got %q", errOut)
	}
}

func TestAnalyzeHoverIsACompactCardAndStaysQuiet(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, errOut, err := runIn(t, s.Repo.Dir(), options{Hover: true, Targets: []string{s.Path + ":4"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"**Why** `internal/retry/backoff.go:4`", "- Introduced in commit", "Add exponential backoff", "- Last changed in commit", "Cap retries to avoid thundering herd"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "```") {
		t.Errorf("a hover card carries no code block:\n%s", out)
	}
	if errOut != "" {
		t.Errorf("hover must not try to reach a model or print notices offline, got %q", errOut)
	}
}

func historyEntries(t *testing.T, dir string) int {
	t.Helper()
	st, err := cache.Open(dir).Stats()
	if err != nil {
		t.Fatal(err)
	}
	return st.Scopes["local/history/v1"]
}

func TestAnalyzeCachesTheHistoryWalkUnlessDisabled(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	dir := t.TempDir()
	t.Setenv("GIT_WHY_CACHE", dir)
	target := []string{s.Path + ":4"}

	cold, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, NoCache: true, Targets: target})
	if err != nil {
		t.Fatal(err)
	}
	if n := historyEntries(t, dir); n != 0 {
		t.Fatalf("--no-cache wrote %d history entries", n)
	}
	first, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, Targets: target})
	if err != nil {
		t.Fatal(err)
	}
	if n := historyEntries(t, dir); n != 1 {
		t.Fatalf("history entries after a cached run = %d, want 1", n)
	}
	second, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, Targets: target})
	if err != nil {
		t.Fatal(err)
	}
	if first != cold || second != cold {
		t.Fatalf("cached output differs from uncached\ncold:\n%s\nwarm:\n%s", cold, second)
	}
}

func TestTUIRunsOnTargetAndQuits(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	out, _, err := runIn(t, s.Repo.Dir(), options{TUI: true, tuiIn: strings.NewReader("q"), Targets: []string{s.Path + ":4"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "internal/retry/backoff.go:4") {
		t.Errorf("screen lacks the target:\n%q", out)
	}
}

func TestTUIRejectsPipedTerminal(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	_, _, err := runIn(t, s.Repo.Dir(), options{TUI: true, Targets: []string{s.Path + ":4"}})
	var ue *usageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "interactive terminal") {
		t.Fatalf("err = %v", err)
	}
}

func TestTUIFlagConflicts(t *testing.T) {
	for _, o := range []options{
		{TUI: true, JSON: true, Depth: 8, Targets: []string{"a:1"}},
		{TUI: true, Raw: true, Depth: 8, Targets: []string{"a:1"}},
		{TUI: true, Hotspots: true, Limit: 5, Depth: 8},
		{TUI: true, PR: 3, Depth: 8},
	} {
		o := o
		var ue *usageError
		if err := o.validate(); !errors.As(err, &ue) {
			t.Errorf("options %+v: err = %v", o, err)
		}
	}
}

func TestAnalyzeLeavesOutCommitsFromTheIgnoreRevsFile(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	capSHA := s.SHAs[1]
	s.Repo.Write(".git-blame-ignore-revs", "# reformat\n"+capSHA+" # cap retries\n")

	out, errOut, err := runIn(t, s.Repo.Dir(), options{Raw: true, Targets: []string{s.Path + ":4"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Cap retries to avoid thundering herd") || !strings.Contains(out, "maxAttempts := 3") {
		t.Errorf("ignored commit still listed:\n%s", out)
	}
	if !strings.Contains(errOut, "left out 1 commit listed in .git-blame-ignore-revs") {
		t.Errorf("no notice about the ignored commit: %q", errOut)
	}

	out, errOut, err = runIn(t, s.Repo.Dir(), options{Raw: true, NoIgnoreRevs: true, Targets: []string{s.Path + ":4"}})
	if err != nil || !strings.Contains(out, "Cap retries to avoid thundering herd") || errOut != "" {
		t.Errorf("--no-ignore-revs should keep every commit: err=%v errOut=%q\n%s", err, errOut, out)
	}
}

func TestAnalyzeIgnoreRevsFileFlag(t *testing.T) {
	s := pipelinetest.NewRetry(t)
	s.Repo.Write("elsewhere.txt", s.SHAs[1][:12]+"\n")

	out, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, IgnoreRevsFile: "elsewhere.txt", Targets: []string{s.Path + ":4"}})
	if err != nil || strings.Contains(out, "Cap retries") {
		t.Errorf("abbreviated name in --ignore-revs-file not honoured: err=%v\n%s", err, out)
	}
	if _, _, err := runIn(t, s.Repo.Dir(), options{Raw: true, IgnoreRevsFile: "nope.txt", Targets: []string{s.Path + ":4"}}); err == nil {
		t.Error("a missing --ignore-revs-file must fail")
	}
	o := options{NoIgnoreRevs: true, IgnoreRevsFile: "x"}
	if err := o.validate(); err == nil {
		t.Error("--ignore-revs-file with --no-ignore-revs should be a usage error")
	}
}
