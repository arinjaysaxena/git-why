package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arinjaysaxena/git-why/internal/prdiff"
)

// DiffRequest asks for the history behind the lines that local changes replace.
type DiffRequest struct {
	// Base is the revision the changes are measured against. With Branch it is the branch you would merge into
	// (the merge base with HEAD is used); otherwise it defaults to HEAD.
	Base string
	// Branch measures from the merge base of Base and HEAD, which covers every commit of the current branch as well.
	Branch bool
	// Staged restricts the changes to the index; by default the whole working tree counts.
	Staged bool
	Depth  int
	Since  *time.Time
	// MaxRegions caps how many regions are traced; zero uses the prdiff default.
	MaxRegions int
}

// DiffInfo describes which local changes were explained.
type DiffInfo struct {
	// Base is the revision whose lines the regions refer to.
	Base string
	// Label says in words what was compared, e.g. "uncommitted changes".
	Label  string
	Staged bool
}

// RunDiff explains local changes by tracing the history of the lines they rewrite or remove, exactly as RunPR does
// for a pull request. It needs no forge, so it works offline.
func RunDiff(ctx context.Context, cfg Config, req DiffRequest) (*PRResult, error) {
	if cfg.Git == nil {
		return nil, errors.New("pipeline: no git client")
	}
	g := cfg.Git
	baseName := req.Base
	if baseName == "" {
		baseName = "HEAD"
	}
	base, err := g.RevParse(ctx, baseName)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", baseName, err)
	}
	label := "uncommitted changes"
	if req.Staged {
		label = "staged changes"
	}
	if req.Branch {
		head, err := g.RevParse(ctx, "HEAD")
		if err != nil {
			return nil, fmt.Errorf("resolve HEAD: %w", err)
		}
		if base, err = g.MergeBase(ctx, base, head); err != nil {
			return nil, fmt.Errorf("find the merge base of %s and HEAD: %w", baseName, err)
		}
		label += " and commits since " + baseName
	} else if req.Base != "" {
		label += " against " + baseName
	}
	files, err := prdiff.WorkingTree(ctx, g, base, req.Staged)
	if err != nil {
		return nil, err
	}
	out := &PRResult{Diff: &DiffInfo{Base: base, Label: label, Staged: req.Staged}, BaseRev: base, Online: cfg.Forge != nil}
	if len(files) == 0 {
		out.Notices = append(out.Notices, "no "+label+" to explain (untracked files have no history)")
		return out, nil
	}
	if err := traceRegions(ctx, cfg, out, files, req.MaxRegions, req.Depth, req.Since); err != nil {
		return nil, err
	}
	return out, nil
}
