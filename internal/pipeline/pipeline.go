// Package pipeline runs one analysis end to end: resolve the target, walk its
// history, look up pull requests, issues and review threads, build the
// evidence graph and rank it. It performs I/O only through the git client and
// the forge it is given, so tests drive it with temp repositories and fakes.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/arinjaysaxena/git-why/internal/cache"
	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/ignorerevs"
	"github.com/arinjaysaxena/git-why/internal/rank"
	"github.com/arinjaysaxena/git-why/internal/target"
)

const (
	defaultWorkers = 4
	// maxIssueRounds bounds how often references found in fetched issues are followed.
	maxIssueRounds = 3
)

// Config wires the pipeline to a repository and, optionally, a forge.
type Config struct {
	Git *gitx.Client
	// Forge is nil for local-only analysis.
	Forge forge.Forge
	// Owner and Repo identify the repository on the forge; they decide which references are local.
	Owner, Repo string
	// Now is the reference time for recency scoring; zero means time.Now().
	Now time.Time
	// Workers bounds concurrent forge requests (default 4).
	Workers int
	// Cache, when set, remembers finished history walks between runs (see history.Walker).
	Cache *cache.Cache
}

// Request describes one analysis.
type Request struct {
	Target target.Target
	Rev    string
	Depth  int
	Since  *time.Time
	// Ignore lists commits (bulk reformatting, mass renames) to leave out of the history.
	Ignore *ignorerevs.Set
}

// Result is everything an output format needs.
type Result struct {
	Resolved history.Resolved
	Rev      string
	Stop     history.StopReason
	// Code holds the target lines at Rev.
	Code []string
	// Full is the whole graph; Graph is the pruned, ranked view output uses.
	Full    *evidence.Graph
	Graph   *evidence.Graph
	Ranking *rank.Ranking
	// Notices are degradations the user should know about (forge unavailable, lookups skipped).
	Notices []string
	// Online reports whether a forge was consulted.
	Online bool
}

// Run executes req.
func Run(ctx context.Context, cfg Config, req Request) (*Result, error) {
	if cfg.Git == nil {
		return nil, errors.New("pipeline: no git client")
	}
	rev := req.Rev
	if rev == "" {
		rev = "HEAD"
	}
	w := &history.Walker{Git: cfg.Git, Cache: cfg.Cache}
	walk, resolved, err := w.WalkTarget(ctx, history.TargetQuery{Target: req.Target, Rev: rev, Depth: req.Depth, Since: req.Since})
	if err != nil {
		return nil, err
	}
	var ignored int
	walk.Commits, ignored = dropIgnored(walk.Commits, req.Ignore)
	content, err := cfg.Git.ShowFile(ctx, rev, resolved.Path)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", resolved.Path, rev, err)
	}
	res := &Result{Resolved: resolved, Rev: rev, Stop: walk.Stop, Code: sliceLines(content, resolved.Start, resolved.End), Online: cfg.Forge != nil}

	if ignored > 0 {
		res.Notices = append(res.Notices, fmt.Sprintf("left out %s listed in %s", plural(ignored, "commit", "commits"), req.Ignore.Source))
	}

	in := evidence.Input{
		Owner: cfg.Owner, Repo: cfg.Repo, Commits: walk.Commits, Paths: walk.Paths(),
		Range:   forge.Range{Start: resolved.Start, End: resolved.End},
		PRs:     map[string][]forge.PullRequest{},
		Details: map[int]forge.PullRequestDetails{},
		Issues:  map[int]forge.Issue{},
	}
	if cfg.Forge != nil {
		f := &fetcher{cfg: cfg, workers: cfg.Workers}
		if f.workers < 1 {
			f.workers = defaultWorkers
		}
		f.fill(ctx, &in)
		res.Notices = append(res.Notices, f.notices()...)
	}
	res.Full, err = evidence.Build(in)
	if err != nil {
		return nil, err
	}
	opts := rank.Options{Now: cfg.Now, Range: in.Range, Code: res.Code}
	res.Ranking = rank.Compute(res.Full, opts)
	res.Graph = rank.Prune(res.Full, res.Ranking, opts)
	return res, nil
}

// sliceLines returns lines start..end (1-based, inclusive) of content.
func sliceLines(content string, start, end int) []string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	if start < 1 || start > len(lines) {
		return nil
	}
	return lines[start-1 : min(end, len(lines))]
}

// fetcher gathers forge data and records what could not be fetched. Any
// unavailability (rate limit, network, missing token) stops further requests
// and leaves a single notice; individual 404s are skipped silently.
type fetcher struct {
	cfg     Config
	workers int

	mu          sync.Mutex
	unavailable error
	failures    int
	lastFailure error
}

func (f *fetcher) down() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unavailable != nil
}

// record classifies err; it returns true when the caller may continue with other requests.
func (f *fetcher) record(err error) {
	if err == nil || forge.NotFound(err) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if errors.Is(err, forge.ErrUnavailable) {
		if f.unavailable == nil {
			f.unavailable = err
		}
		return
	}
	f.failures++
	f.lastFailure = err
}

func (f *fetcher) notices() []string {
	var out []string
	if f.unavailable != nil {
		out = append(out, fmt.Sprintf("GitHub data is unavailable (%v); showing what was gathered before that and local history", f.unavailable))
	}
	if f.failures > 0 {
		out = append(out, fmt.Sprintf("%d GitHub lookup(s) failed and were skipped (last: %v)", f.failures, f.lastFailure))
	}
	return out
}

func (f *fetcher) fill(ctx context.Context, in *evidence.Input) {
	shas := make([]string, 0, len(in.Commits))
	for _, c := range in.Commits {
		shas = append(shas, c.SHA)
	}
	prs, _ := forge.Map(ctx, f.workers, shas, func(ctx context.Context, sha string) ([]forge.PullRequest, error) {
		if f.down() {
			return nil, nil
		}
		list, err := f.cfg.Forge.PullRequestsForCommit(ctx, sha)
		f.record(err)
		return list, nil
	})
	var numbers []int
	seen := map[int]bool{}
	for i, list := range prs {
		if len(list) > 0 {
			in.PRs[shas[i]] = list
		}
		for _, p := range list {
			if !seen[p.Number] {
				seen[p.Number] = true
				numbers = append(numbers, p.Number)
			}
		}
	}
	sort.Ints(numbers)
	details, _ := forge.Map(ctx, f.workers, numbers, func(ctx context.Context, n int) (forge.PullRequestDetails, error) {
		if f.down() {
			return forge.PullRequestDetails{}, nil
		}
		d, err := f.cfg.Forge.PullRequestDetails(ctx, n)
		f.record(err)
		return d, nil
	})
	for i, d := range details {
		if d.Number != 0 {
			in.Details[numbers[i]] = d
		}
	}

	tried := map[int]bool{}
	for round := 0; round < maxIssueRounds && !f.down(); round++ {
		var want []int
		for _, n := range evidence.IssueCandidates(*in) {
			if !tried[n] {
				tried[n] = true
				want = append(want, n)
			}
		}
		if len(want) == 0 {
			return
		}
		issues, _ := forge.Map(ctx, f.workers, want, func(ctx context.Context, n int) (forge.Issue, error) {
			if f.down() {
				return forge.Issue{}, nil
			}
			is, err := f.cfg.Forge.Issue(ctx, n)
			f.record(err)
			return is, nil
		})
		for i, is := range issues {
			if is.Number != 0 {
				in.Issues[want[i]] = is
			}
		}
	}
}

// dropIgnored removes the commits named by set and reports how many it removed.
func dropIgnored(commits []history.Commit, set *ignorerevs.Set) ([]history.Commit, int) {
	if set.Len() == 0 {
		return commits, 0
	}
	kept := make([]history.Commit, 0, len(commits))
	for _, c := range commits {
		if !set.Contains(c.SHA) {
			kept = append(kept, c)
		}
	}
	return kept, len(commits) - len(kept)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
