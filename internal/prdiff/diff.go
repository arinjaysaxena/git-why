package prdiff

import (
	"context"
	"fmt"

	"github.com/arinjaysaxena/git-why/internal/gitx"
)

// Between returns the per-file diff from the merge base of base and head to head, with renames detected. That is
// the change a pull request proposes, whatever happened on the base branch since it was opened.
func Between(ctx context.Context, g *gitx.Client, base, head string) ([]File, error) {
	return diff(ctx, g, nil, base+"..."+head)
}

// Commit returns the diff a single commit (typically a squash or merge commit) introduced relative to its first parent.
func Commit(ctx context.Context, g *gitx.Client, sha string) ([]File, error) {
	return diff(ctx, g, nil, sha+"^1", sha)
}

// WorkingTree returns what the working tree (or, with staged, the index) changes relative to base. Untracked files
// are not part of it: they have no history to explain.
func WorkingTree(ctx context.Context, g *gitx.Client, base string, staged bool) ([]File, error) {
	if staged {
		return diff(ctx, g, []string{"--cached"}, base)
	}
	return diff(ctx, g, nil, base)
}

func diff(ctx context.Context, g *gitx.Client, flags []string, revs ...string) ([]File, error) {
	args := append([]string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "-U0", "-M"}, flags...)
	args = append(args, "--end-of-options")
	args = append(args, revs...)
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
