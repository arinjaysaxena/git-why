// Package pipelinetest builds the repository and forge fixtures shared by the
// pipeline, renderer and command tests.
package pipelinetest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

// Fake is an in-memory forge. Setting Err makes every call fail with it.
type Fake struct {
	PRs     map[string][]forge.PullRequest
	Details map[int]forge.PullRequestDetails
	Issues  map[int]forge.Issue
	Refs    map[int]forge.PullRequestRefs
	Err     error

	// Calls counts forge requests by method name; read it only after the analysis returned.
	Calls map[string]int

	mu sync.Mutex
}

func (f *Fake) call(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Calls == nil {
		f.Calls = map[string]int{}
	}
	f.Calls[name]++
	return f.Err
}

// PullRequestsForCommit implements forge.Forge.
func (f *Fake) PullRequestsForCommit(_ context.Context, sha string) ([]forge.PullRequest, error) {
	return f.PRs[sha], f.call("prs")
}

// PullRequestDetails implements forge.Forge.
func (f *Fake) PullRequestDetails(_ context.Context, n int) (forge.PullRequestDetails, error) {
	if err := f.call("details"); err != nil {
		return forge.PullRequestDetails{}, err
	}
	d, ok := f.Details[n]
	if !ok {
		return forge.PullRequestDetails{}, &forge.APIError{Status: 404, Message: "not found"}
	}
	return d, nil
}

// PullRequestRefs implements forge.Forge.
func (f *Fake) PullRequestRefs(_ context.Context, n int) (forge.PullRequestRefs, error) {
	if err := f.call("refs"); err != nil {
		return forge.PullRequestRefs{}, err
	}
	r, ok := f.Refs[n]
	if !ok {
		return forge.PullRequestRefs{}, &forge.APIError{Status: 404, Message: "not found"}
	}
	return r, nil
}

// Issue implements forge.Forge.
func (f *Fake) Issue(_ context.Context, n int) (forge.Issue, error) {
	if err := f.call("issue"); err != nil {
		return forge.Issue{}, err
	}
	is, ok := f.Issues[n]
	if !ok {
		return forge.Issue{}, &forge.APIError{Status: 404, Message: "not found"}
	}
	return is, nil
}

// Retry is the scenario from the design document: a retry cap introduced by
// one pull request, fixing an incident issue, on top of an earlier backoff PR.
type Retry struct {
	Repo *testrepo.Repo
	Fake *Fake
	// Path is the file inside the repository; Line is the line carrying the cap.
	Path string
	Line int
	// SHAs are the commits oldest first: backoff, cap.
	SHAs []string
}

// NewRetry builds the scenario.
func NewRetry(t testing.TB) *Retry {
	t.Helper()
	r := testrepo.New(t)
	const path = "internal/retry/backoff.go"
	body := func(attempts string) string {
		return strings.Join([]string{
			"package retry", "", "func Do(fn func() error) error {", "\tmaxAttempts := " + attempts,
			"\tvar err error", "\tfor i := 0; i < maxAttempts; i++ {", "\t\tif err = fn(); err == nil {", "\t\t\treturn nil", "\t\t}", "\t}", "\treturn err", "}", "",
		}, "\n")
	}
	backoff := r.Write(path, body("10")).CommitAs("Sam Lee", "sam@example.com", "Add exponential backoff (#640)\n\nRetry with jitter.")
	capSHA := r.Write(path, body("3")).CommitAs("Maya Roy", "maya@example.com", "Cap retries to avoid thundering herd (#812)\n\nFixes #799")

	day := func(d int) time.Time { return time.Date(2024, 1, d, 18, 0, 0, 0, time.UTC) }
	f := &Fake{
		PRs: map[string][]forge.PullRequest{
			backoff: {{Number: 640, Title: "Add exponential backoff", Author: "sam", Merged: true, MergedAt: day(2)}},
			capSHA:  {{Number: 812, Title: "Cap retries", Author: "maya", Merged: true, MergedAt: day(3)}},
		},
		Details: map[int]forge.PullRequestDetails{
			640: {PullRequest: forge.PullRequest{Number: 640, Title: "Add exponential backoff", Body: "Retry with jitter.", Author: "sam", Merged: true, MergedAt: day(2)}},
			812: {
				PullRequest:   forge.PullRequest{Number: 812, Title: "Cap retries", Body: "Unbounded retries amplified load during the outage in #799.", Author: "maya", Merged: true, MergedAt: day(3)},
				ClosingIssues: []int{799},
				Threads: []forge.ReviewThread{
					{Path: path, Line: 4, OriginalLine: 4, Comments: []forge.Comment{
						{Author: "dev-lee", Body: "3 is arbitrary but matches the load balancer's 10s timeout window", URL: "https://example.test/812#r1", CreatedAt: day(2)},
					}},
					{Path: path, Line: 11, OriginalLine: 11, Comments: []forge.Comment{{Author: "someone", Body: "unrelated nit", URL: "https://example.test/812#r2", CreatedAt: day(2)}}},
				},
			},
		},
		Issues: map[int]forge.Issue{
			799: {Number: 799, Title: "Retry storms during the March 9 outage", Body: "The auth service fell over.", Author: "ops", State: "closed", Labels: []string{"incident"}},
		},
	}
	return &Retry{Repo: r, Fake: f, Path: path, Line: 4, SHAs: []string{backoff, capSHA}}
}

// Describe is a short label for failure messages.
func (r *Retry) Describe() string { return fmt.Sprintf("%s:%d", r.Path, r.Line) }
