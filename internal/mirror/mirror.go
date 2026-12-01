package mirror

import (
	"context"
	"fmt"
	"sort"

	"github.com/arinjaysaxena/git-why/internal/forge"
)

// Mirror serves a store through forge.Forge. Anything the store does not hold answers with a 404 APIError, which the
// pipeline treats as "no such object" and skips silently, so a partial mirror degrades to local history for the rest.
type Mirror struct {
	store *Store
	index map[string][]int
}

// New loads the commit index of store.
func New(store *Store) (*Mirror, error) {
	idx, err := store.Index()
	if err != nil {
		return nil, err
	}
	return &Mirror{store: store, index: idx}, nil
}

var _ forge.Forge = (*Mirror)(nil)

func miss(what string) error {
	return &forge.APIError{Status: 404, Message: what + " is not in the offline mirror"}
}

// PullRequestsForCommit implements forge.Forge. A commit that was never synced is a miss; one that was synced and
// belongs to no pull request yields an empty list.
func (m *Mirror) PullRequestsForCommit(_ context.Context, sha string) ([]forge.PullRequest, error) {
	numbers, ok := m.index[sha]
	if !ok {
		return nil, miss("commit " + sha)
	}
	out := make([]forge.PullRequest, 0, len(numbers))
	for _, n := range numbers {
		p, found, err := m.store.Pull(n)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, p.Details.PullRequest)
		}
	}
	return out, nil
}

// PullRequestDetails implements forge.Forge.
func (m *Mirror) PullRequestDetails(_ context.Context, number int) (forge.PullRequestDetails, error) {
	p, ok, err := m.store.Pull(number)
	if err != nil {
		return forge.PullRequestDetails{}, err
	}
	if !ok {
		return forge.PullRequestDetails{}, miss(fmt.Sprintf("pull request #%d", number))
	}
	return p.Details, nil
}

// PullRequestRefs implements forge.Forge.
func (m *Mirror) PullRequestRefs(_ context.Context, number int) (forge.PullRequestRefs, error) {
	p, ok, err := m.store.Pull(number)
	if err != nil {
		return forge.PullRequestRefs{}, err
	}
	if !ok || p.Refs == nil {
		return forge.PullRequestRefs{}, miss(fmt.Sprintf("the commits of pull request #%d", number))
	}
	return *p.Refs, nil
}

// Issue implements forge.Forge.
func (m *Mirror) Issue(_ context.Context, number int) (forge.Issue, error) {
	is, ok, err := m.store.Issue(number)
	if err != nil {
		return forge.Issue{}, err
	}
	if !ok {
		return forge.Issue{}, miss(fmt.Sprintf("issue #%d", number))
	}
	return is, nil
}

// Commits lists the synced commit SHAs, sorted.
func (m *Mirror) Commits() []string {
	out := make([]string, 0, len(m.index))
	for sha := range m.index {
		out = append(out, sha)
	}
	sort.Strings(out)
	return out
}
