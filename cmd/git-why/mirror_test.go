package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/pipeline/pipelinetest"
)

// mirrorRepo is the retry scenario with an origin remote, and an isolated mirror/cache directory.
func mirrorRepo(t *testing.T) *pipelinetest.Retry {
	t.Helper()
	t.Setenv("GIT_WHY_CACHE", t.TempDir())
	s := pipelinetest.NewRetry(t)
	s.Repo.AddRemote("origin", "https://github.com/acme/widgets.git")
	return s
}

func fakeHooks(f forge.Forge) *forgeHooks {
	return &forgeHooks{
		getenv: func(string) string { return "" },
		run:    func(context.Context, string, ...string) (string, error) { return "", errors.New("no gh") },
		forge:  f,
	}
}

func syncMirror(t *testing.T, s *pipelinetest.Retry, f forge.Forge, o mirrorSyncOptions) (string, error) {
	t.Helper()
	var so, se bytes.Buffer
	o.hooks = fakeHooks(f)
	if o.Limit == 0 {
		o.Limit = defaultMirrorCommits
	}
	err := runMirrorSync(context.Background(), s.Repo.Dir(), &so, &se, &o)
	return so.String(), err
}

func TestMirrorSyncThenOfflineAnalysisUsesIt(t *testing.T) {
	s := mirrorRepo(t)
	out, err := syncMirror(t, s, s.Fake, mirrorSyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"acme/widgets", "looked up 2 commits", "fetched 2 pull requests and 1 issue"} {
		if !strings.Contains(out, want) {
			t.Errorf("sync output lacks %q:\n%s", want, out)
		}
	}

	// Offline now: the fake forge is not consulted, the mirror answers.
	var so, se bytes.Buffer
	o := options{Raw: true, NoNetwork: true, Depth: defaultDepth, Targets: []string{s.Path + ":4"}, Err: &se}
	if err := analyzeIn(context.Background(), s.Repo.Dir(), &so, &o); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#812", "Cap retries", "Retry storms during the March 9 outage", "matches the load balancer's 10s timeout window"} {
		if !strings.Contains(so.String(), want) {
			t.Errorf("offline output lacks %q:\n%s", want, so.String())
		}
	}
	if !strings.Contains(se.String(), "using the offline mirror synced") || !strings.Contains(se.String(), "2 pull requests, 1 issues") {
		t.Errorf("expected a notice naming the mirror, got %q", se.String())
	}
}

func TestOfflineAnalysisWithoutAMirrorStaysLocal(t *testing.T) {
	s := mirrorRepo(t)
	var so, se bytes.Buffer
	o := options{Raw: true, NoNetwork: true, Depth: defaultDepth, Targets: []string{s.Path + ":4"}, Err: &se}
	if err := analyzeIn(context.Background(), s.Repo.Dir(), &so, &o); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(se.String(), "mirror") || strings.Contains(so.String(), "Retry storms") {
		t.Errorf("no mirror exists, yet: stderr=%q stdout=%q", se.String(), so.String())
	}
}

func TestMirrorSyncResumesAfterTheForgeGoesDown(t *testing.T) {
	s := mirrorRepo(t)
	down := &pipelinetest.Fake{Err: errors.Join(forge.ErrUnavailable, errors.New("rate limited"))}
	_, err := syncMirror(t, s, down, mirrorSyncOptions{})
	if err == nil || !strings.Contains(err.Error(), "run the command again to resume") {
		t.Fatalf("err = %v, want a resume hint", err)
	}
	out, err := syncMirror(t, s, s.Fake, mirrorSyncOptions{})
	if err != nil || !strings.Contains(out, "looked up 2 commits") {
		t.Fatalf("resume: %q, %v", out, err)
	}
	out, err = syncMirror(t, s, s.Fake, mirrorSyncOptions{})
	if err != nil || !strings.Contains(out, "looked up 0 commits (2 already mirrored)") {
		t.Fatalf("idempotent re-run: %q, %v", out, err)
	}
}

func TestMirrorSyncLimitsTheCommitsWalked(t *testing.T) {
	s := mirrorRepo(t)
	out, err := syncMirror(t, s, s.Fake, mirrorSyncOptions{Limit: 1})
	if err != nil || !strings.Contains(out, "looked up 1 commit ") {
		t.Fatalf("%q, %v", out, err)
	}
}

func TestMirrorSyncNeedsARecognisableRemote(t *testing.T) {
	t.Setenv("GIT_WHY_CACHE", t.TempDir())
	s := pipelinetest.NewRetry(t) // no origin
	_, err := syncMirror(t, s, s.Fake, mirrorSyncOptions{})
	if err == nil || !strings.Contains(err.Error(), "origin remote") {
		t.Fatalf("err = %v", err)
	}
}

func TestMirrorSyncWarnsWithoutAToken(t *testing.T) {
	s := mirrorRepo(t)
	h := fakeHooks(nil) // no injected forge: a real GitHub client with no token
	h.baseURL = "http://127.0.0.1:1"
	var so, se bytes.Buffer
	o := mirrorSyncOptions{Limit: 5, hooks: h}
	_ = runMirrorSync(context.Background(), s.Repo.Dir(), &so, &se, &o)
	if !strings.Contains(se.String(), "no GitHub token") {
		t.Errorf("stderr = %q", se.String())
	}
}

func TestMirrorStatsAndClear(t *testing.T) {
	s := mirrorRepo(t)
	var out bytes.Buffer
	if err := runMirrorStats(context.Background(), s.Repo.Dir(), &out, fakeHooks(nil)); err != nil || !strings.Contains(out.String(), "no mirror for acme/widgets yet") {
		t.Fatalf("empty stats: %q, %v", out.String(), err)
	}
	if _, err := syncMirror(t, s, s.Fake, mirrorSyncOptions{}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runMirrorStats(context.Background(), s.Repo.Dir(), &out, fakeHooks(nil)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"repository:    acme/widgets", "commits:       2", "pull requests: 2", "issues:        1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stats lack %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runMirrorClear(context.Background(), s.Repo.Dir(), &out, fakeHooks(nil)); err != nil || !strings.Contains(out.String(), "removed 5 files") {
		t.Fatalf("clear: %q, %v", out.String(), err)
	}
	out.Reset()
	_ = runMirrorStats(context.Background(), s.Repo.Dir(), &out, fakeHooks(nil))
	if !strings.Contains(out.String(), "no mirror") {
		t.Errorf("after clear: %q", out.String())
	}
}

func TestMirrorCommandArguments(t *testing.T) {
	if _, err := execute(t, nil, "mirror", "bogus"); err == nil || !strings.Contains(err.Error(), "unknown mirror command") {
		t.Errorf("err = %v", err)
	}
	if _, err := execute(t, nil, "mirror", "sync", "--limit", "0"); err == nil || !strings.Contains(err.Error(), "--limit") {
		t.Errorf("err = %v", err)
	}
	if _, err := execute(t, nil, "mirror", "stats", "extra"); err == nil {
		t.Error("stats must reject extra arguments")
	}
}
