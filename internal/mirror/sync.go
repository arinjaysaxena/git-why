package mirror

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/forge"
)

// SyncOptions tunes Sync.
type SyncOptions struct {
	// Owner and Repo qualify cross-repository references when looking for issues; references to other repositories
	// are not mirrored.
	Owner, Repo string
	// Workers bounds concurrent forge requests (default 4).
	Workers int
	// Refresh refetches commits and pull requests that are already mirrored.
	Refresh bool
	// Now supplies the sync timestamp (default time.Now).
	Now func() time.Time
}

// SyncResult counts what a sync did.
type SyncResult struct {
	// Commits is the number of commits looked up this run; Skipped those already mirrored.
	Commits, Skipped int
	// PullRequests and Issues are the objects fetched this run.
	PullRequests, Issues int
	// Failed is the number of lookups that failed and were left for the next sync.
	Failed int
}

// Sync mirrors the pull requests behind shas, then the issues they close or mention. It is incremental: commits and
// pull requests already in the store are skipped unless Refresh is set. When the forge becomes unavailable (rate
// limit, auth, outage) the progress made so far is saved and the error is returned, so the next run resumes.
func Sync(ctx context.Context, store *Store, f forge.Forge, shas []string, opt SyncOptions) (SyncResult, error) {
	if opt.Workers < 1 {
		opt.Workers = 4
	}
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	idx, err := store.Index()
	if err != nil {
		return SyncResult{}, err
	}
	var res SyncResult
	var todo []string
	seen := map[string]bool{}
	for _, sha := range shas {
		if seen[sha] {
			continue
		}
		seen[sha] = true
		if _, done := idx[sha]; done && !opt.Refresh {
			res.Skipped++
			continue
		}
		todo = append(todo, sha)
	}

	var fatal error
	flush := func() error {
		pulls, err := store.Numbers("pulls")
		if err != nil {
			return err
		}
		issues, err := store.Numbers("issues")
		if err != nil {
			return err
		}
		if err := store.SetIndex(idx); err != nil {
			return err
		}
		return store.SetMeta(Meta{SyncedAt: now().UTC(), Commits: len(idx), PullRequests: len(pulls), Issues: len(issues)})
	}
	// fail saves what was gathered, then reports err; a failed save is reported alongside it.
	fail := func(err error) (SyncResult, error) { return res, errors.Join(err, flush()) }
	// unavailable reports whether an error means the forge cannot be used at all (stop) rather than one object failing.
	unavailable := func(err error) bool { return errors.Is(err, forge.ErrUnavailable) }

	type lookup struct {
		prs []forge.PullRequest
		ok  bool
	}
	found, err := forge.Map(ctx, opt.Workers, todo, func(ctx context.Context, sha string) (lookup, error) {
		prs, err := f.PullRequestsForCommit(ctx, sha)
		switch {
		case err == nil:
			return lookup{prs: prs, ok: true}, nil
		case forge.NotFound(err):
			return lookup{ok: true}, nil
		case unavailable(err):
			return lookup{}, err
		}
		return lookup{}, nil // a failed lookup is retried by the next sync
	})
	if err != nil && unavailable(err) {
		fatal = err
	}
	perCommit := map[string][]int{}
	var numbers []int
	haveNumber := map[int]bool{}
	for i, l := range found {
		if !l.ok {
			if fatal == nil {
				res.Failed++
			}
			continue
		}
		nums := make([]int, 0, len(l.prs))
		for _, p := range l.prs {
			nums = append(nums, p.Number)
			if !haveNumber[p.Number] {
				haveNumber[p.Number] = true
				numbers = append(numbers, p.Number)
			}
		}
		sort.Ints(nums)
		perCommit[todo[i]] = nums
	}
	sort.Ints(numbers)

	stored, err := store.Numbers("pulls")
	if err != nil {
		return res, err
	}
	known := map[int]bool{}
	for _, n := range stored {
		known[n] = true
	}
	var want []int
	for _, n := range numbers {
		if opt.Refresh || !known[n] {
			want = append(want, n)
		}
	}
	var pulls []*Pull
	if fatal == nil {
		pulls, err = forge.Map(ctx, opt.Workers, want, func(ctx context.Context, n int) (*Pull, error) {
			d, err := f.PullRequestDetails(ctx, n)
			if err != nil {
				if unavailable(err) {
					return nil, err
				}
				return nil, nil
			}
			p := &Pull{Details: d}
			if refs, err := f.PullRequestRefs(ctx, n); err == nil {
				p.Refs = &refs
			}
			return p, nil
		})
		if err != nil && unavailable(err) {
			fatal = err
		}
	}
	missing := map[int]bool{} // pull requests that could not be fetched: their commits are left for the next sync
	issueSeen := map[int]bool{}
	var issueNums []int
	for i, n := range want {
		var p *Pull
		if i < len(pulls) {
			p = pulls[i]
		}
		if p == nil {
			missing[n] = true
			if fatal == nil {
				res.Failed++
			}
			continue
		}
		if err := store.PutPull(*p); err != nil {
			return fail(err)
		}
		res.PullRequests++
		for _, n := range issueRefs(*p, opt) {
			if !issueSeen[n] {
				issueSeen[n] = true
				issueNums = append(issueNums, n)
			}
		}
	}
	for sha, nums := range perCommit {
		complete := true
		for _, n := range nums {
			if missing[n] {
				complete = false
			}
		}
		if complete {
			idx[sha] = nums
			res.Commits++
		}
	}

	if fatal == nil {
		sort.Ints(issueNums)
		var fetch []int
		for _, n := range issueNums {
			if _, isPull, _ := store.Pull(n); isPull {
				continue
			}
			if _, have, _ := store.Issue(n); have && !opt.Refresh {
				continue
			}
			fetch = append(fetch, n)
		}
		issues, err := forge.Map(ctx, opt.Workers, fetch, func(ctx context.Context, n int) (*forge.Issue, error) {
			is, err := f.Issue(ctx, n)
			if unavailable(err) {
				return nil, err
			}
			if err != nil {
				return nil, nil
			}
			return &is, nil
		})
		if err != nil && unavailable(err) {
			fatal = err
		}
		for _, is := range issues {
			if is == nil {
				if fatal == nil {
					res.Failed++
				}
				continue
			}
			if err := store.PutIssue(*is); err != nil {
				return fail(err)
			}
			res.Issues++
		}
	}
	if err := flush(); err != nil {
		return res, err
	}
	if fatal != nil {
		return res, fmt.Errorf("sync stopped early, progress was saved: %w", fatal)
	}
	return res, nil
}

// issueRefs lists the issue numbers a pull request closes or mentions in its own repository.
func issueRefs(p Pull, opt SyncOptions) []int {
	seen := map[int]bool{}
	var out []int
	add := func(n int) {
		if n > 0 && n != p.Details.Number && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, n := range p.Details.ClosingIssues {
		add(n)
	}
	texts := []string{p.Details.Title, p.Details.Body}
	for _, r := range evidence.ParseRefs(strings.Join(texts, "\n")) {
		if r.Kind != "pull" && r.Local(opt.Owner, opt.Repo) {
			add(r.Number)
		}
	}
	return out
}
