package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/prdiff"
	"github.com/arinjaysaxena/git-why/internal/target"
)

// PRRequest asks for the history behind every non-trivial change of one pull request.
type PRRequest struct {
	Number int
	// Depth and Since bound the walk of each region, as in Request.
	Depth int
	Since *time.Time
	// MaxRegions caps how many regions are traced; zero uses the prdiff default.
	MaxRegions int
}

// PRRegion is one rewritten or removed block of old lines and what its history says.
type PRRegion struct {
	Region prdiff.Region
	// Result is nil when the region could not be traced; Err then says why.
	Result *Result
	Err    string
}

// PRResult is everything an output format needs for a pull request.
type PRResult struct {
	Refs forge.PullRequestRefs
	// Diff is set instead of Refs when local changes were explained (RunDiff).
	Diff *DiffInfo
	// BaseRev is the commit whose lines the regions refer to: the merge base of the pull request.
	BaseRev string
	Regions []PRRegion
	Skipped []prdiff.Skipped
	Notices []string
	Online  bool
}

// ErrPRUnavailable is returned when the pull request's commits are not in the local repository.
var ErrPRUnavailable = errors.New("pull request commits are not in this repository")

// RunPR explains a pull request by tracing the history of the old-side lines it changes. A pull request is
// explained from what it replaced, so the base revision is the root of every trace.
func RunPR(ctx context.Context, cfg Config, req PRRequest) (*PRResult, error) {
	if cfg.Git == nil {
		return nil, errors.New("pipeline: no git client")
	}
	if cfg.Forge == nil {
		return nil, errors.New("pull request lookup needs a forge: it cannot run with --no-network or without a supported origin remote")
	}
	refs, err := cfg.Forge.PullRequestRefs(ctx, req.Number)
	if err != nil {
		return nil, fmt.Errorf("pull request #%d: %w", req.Number, err)
	}
	out := &PRResult{Refs: refs, Online: true}
	files, base, notice, err := changedFiles(ctx, cfg, refs)
	if err != nil {
		return nil, err
	}
	if notice != "" {
		out.Notices = append(out.Notices, notice)
	}
	out.BaseRev = base
	if err := traceRegions(ctx, cfg, out, files, req.MaxRegions, req.Depth, req.Since); err != nil {
		return nil, err
	}
	return out, nil
}

// traceRegions selects the regions of files worth explaining and traces each one from out.BaseRev.
func traceRegions(ctx context.Context, cfg Config, out *PRResult, files []prdiff.File, maxRegions, depth int, since *time.Time) error {
	regions, skipped := prdiff.Select(files, prdiff.Options{MaxRegions: maxRegions})
	out.Skipped = skipped
	seen := map[string]bool{}
	for _, n := range out.Notices {
		seen[n] = true
	}
	for _, r := range regions {
		res, err := Run(ctx, cfg, Request{Target: target.Target{File: r.Path, Start: r.Start, End: r.End}, Rev: out.BaseRev, Depth: depth, Since: since})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			out.Regions = append(out.Regions, PRRegion{Region: r, Err: err.Error()})
			continue
		}
		for _, n := range res.Notices {
			if !seen[n] {
				seen[n] = true
				out.Notices = append(out.Notices, n)
			}
		}
		out.Regions = append(out.Regions, PRRegion{Region: r, Result: res})
	}
	return nil
}

// changedFiles diffs the pull request locally. It prefers base...head; when the head is not in the clone (a
// squash-merged fork, a deleted branch) it falls back to the merge commit that landed on the target branch.
func changedFiles(ctx context.Context, cfg Config, refs forge.PullRequestRefs) (files []prdiff.File, baseRev, notice string, err error) {
	g := cfg.Git
	head, headErr := resolve(ctx, g, refs.HeadSHA)
	base, baseErr := resolve(ctx, g, refs.BaseSHA)
	if headErr == nil && baseErr == nil {
		mb, err := g.MergeBase(ctx, base, head)
		if err != nil {
			return nil, "", "", fmt.Errorf("find the merge base of pull request #%d: %w", refs.Number, err)
		}
		files, err = prdiff.Between(ctx, g, base, head)
		return files, mb, "", err
	}
	if refs.MergeSHA != "" {
		if merge, err := resolve(ctx, g, refs.MergeSHA); err == nil {
			parent, err := g.RevParse(ctx, merge+"^1")
			if err != nil {
				return nil, "", "", fmt.Errorf("merge commit %s of pull request #%d has no parent: %w", short(merge), refs.Number, err)
			}
			files, err = prdiff.Commit(ctx, g, merge)
			return files, parent, fmt.Sprintf("the head of pull request #%d is not in this clone; explaining its merge commit %s instead", refs.Number, short(merge)), err
		}
	}
	return nil, "", "", fmt.Errorf("%w: fetch it first (GitHub: git fetch origin pull/%d/head; GitLab: git fetch origin merge-requests/%d/head)", ErrPRUnavailable, refs.Number, refs.Number)
}

func resolve(ctx context.Context, g interface {
	RevParse(context.Context, string) (string, error)
}, rev string) (string, error) {
	if rev == "" {
		return "", errors.New("empty revision")
	}
	return g.RevParse(ctx, rev)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
