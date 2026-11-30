package prdiff

import (
	"context"
	"fmt"

	"github.com/arinjaysaxena/git-why/internal/gitx"
)

// Between returns the per-file diff from the merge base of base and head to head, with renames detected. That is
// the change a pull request proposes, whatever happened on the base branch since it was opened.
func Between(ctx context.Context, g *gitx.Client, base, head string) ([]File, error) {
	return diff(ctx, g, base+"..."+head)
}

// Commit returns the diff a single commit (typically a squash or merge commit) introduced relative to its first parent.
func Commit(ctx context.Context, g *gitx.Client, sha string) ([]File, error) {
	return diff(ctx, g, sha+"^1", sha)
}

func diff(ctx context.Context, g *gitx.Client, revs ...string) ([]File, error) {
	args := append([]string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "-U0", "-M", "--end-of-options"}, revs...)
	out, err := g.Run(ctx, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	files, err := Parse(out)
	if err != nil {
		return nil, fmt.Errorf("parse diff of %v: %w", revs, err)
	}
	return files, nil
}
