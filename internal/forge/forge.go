// Package forge defines the interface git-why uses to look up pull requests,
// issues and review discussion on a code host, plus a GitHub implementation.
package forge

import (
	"context"
	"errors"
	"time"
)

// ErrUnavailable marks failures after which the caller should degrade to
// local-only evidence (rate limited, unauthorised, network down).
var ErrUnavailable = errors.New("forge unavailable")

// PullRequest is the subset of a pull request relevant to a decision history.
type PullRequest struct {
	Number   int
	Title    string
	Body     string
	Author   string
	URL      string
	MergedAt time.Time
	Merged   bool
}

// Issue is a GitHub issue (or the issue-shaped view of a pull request).
type Issue struct {
	Number int
	Title  string
	Body   string
	Author string
	URL    string
	State  string
	Labels []string
}

// PullRequestRefs names the commits that delimit a pull request.
type PullRequestRefs struct {
	Number int
	Title  string
	URL    string
	Merged bool
	// BaseSHA and HeadSHA are the tips the pull request compares; HeadSHA may be absent from a local clone
	// (fork, deleted branch, squash merge).
	BaseSHA, HeadSHA string
	// MergeSHA is the merge or squash commit on the target branch; empty until the pull request is merged.
	MergeSHA string
}

// Forge looks up code-host metadata for a single repository.
type Forge interface {
	// PullRequestsForCommit returns the pull requests that contain a commit.
	PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error)
	// PullRequestDetails fetches a PR with closing issues, comments and review threads.
	PullRequestDetails(ctx context.Context, number int) (PullRequestDetails, error)
	// PullRequestRefs returns the base, head and merge commits of one pull request.
	PullRequestRefs(ctx context.Context, number int) (PullRequestRefs, error)
	// Issue fetches one issue by number.
	Issue(ctx context.Context, number int) (Issue, error)
}
