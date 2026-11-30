package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/arinjaysaxena/git-why/internal/cache"
)

// GitLab implements Forge against the GitLab REST API v4. Merge requests map
// onto pull requests and diff discussions onto review threads.
type GitLab struct {
	project string // URL-escaped "group/subgroup/project" path
	token   string
	baseURL string // REST root including /api/v4, no trailing slash
	http    *http.Client
	lim     *limiter
	cache   *cache.Cache
	host    string
}

// GitLabOptions configures a GitLab client.
type GitLabOptions struct {
	Host       string // "gitlab.com" (default) or a self-managed host
	Owner      string // namespace: user, group or group/subgroup
	Repo       string
	Token      string // personal, project or OAuth token; empty means unauthenticated
	HTTPClient *http.Client
	BaseURL    string // optional REST root override (tests)
	Cache      *cache.Cache
}

const (
	gitlabPageSize = 100
	gitlabMaxPages = 5
)

// NewGitLab builds a client for one project.
func NewGitLab(o GitLabOptions) (*GitLab, error) {
	if o.Owner == "" || o.Repo == "" {
		return nil, errors.New("gitlab: owner and repo are required")
	}
	g := &GitLab{
		project: url.PathEscape(o.Owner + "/" + o.Repo),
		token:   o.Token, http: o.HTTPClient, lim: newLimiter(), cache: o.Cache,
		host: strings.ToLower(o.Host),
	}
	if g.http == nil {
		g.http = &http.Client{Timeout: 20 * time.Second}
	}
	if g.host == "" {
		g.host = "gitlab.com"
	}
	if o.BaseURL != "" {
		g.baseURL = strings.TrimRight(o.BaseURL, "/")
	} else {
		g.baseURL = "https://" + g.host + "/api/v4"
	}
	return g, nil
}

// Authenticated reports whether a token is configured.
func (g *GitLab) Authenticated() bool { return g.token != "" }

func (g *GitLab) projectPath(parts ...string) string {
	p := "/projects/" + g.project
	for _, s := range parts {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// getPage issues one GET, revalidating with a stored ETag when a cache is set,
// and returns the next page number from X-Next-Page (0 when there is none).
func (g *GitLab) getPage(ctx context.Context, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "git-why")
	if g.token != "" {
		req.Header.Set("PRIVATE-TOKEN", g.token)
	}
	key := "gitlab:" + g.host + "/" + g.project + path
	cached, have := g.cache.Get(key)
	if have && cached.ETag != "" {
		req.Header.Set("If-None-Match", cached.ETag)
	}
	if err := g.lim.wait(ctx); err != nil {
		return 0, fmt.Errorf("gitlab: rate limit exhausted: %w", err)
	}
	resp, err := g.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("gitlab: %w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	g.lim.observe(resp.Header)
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return 0, fmt.Errorf("gitlab: read body: %w", err)
	}
	next, _ := strconv.Atoi(resp.Header.Get("X-Next-Page"))
	switch {
	case resp.StatusCode == http.StatusNotModified && have:
		data = cached.Body
		next, _ = strconv.Atoi(cached.Next)
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if etag := resp.Header.Get("ETag"); etag != "" {
			_ = g.cache.Put(key, cache.Entry{ETag: etag, Body: data, Next: resp.Header.Get("X-Next-Page")})
		}
	default:
		return 0, gitlabStatusError(resp.StatusCode, data)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return 0, fmt.Errorf("gitlab: decode response: %w", err)
	}
	return next, nil
}

func (g *GitLab) get(ctx context.Context, path string, out any) error {
	_, err := g.getPage(ctx, path, out)
	return err
}

// getAll follows X-Next-Page up to gitlabMaxPages and reports whether pages were left over.
func getAll[T any](ctx context.Context, g *GitLab, path string) (items []T, truncated bool, err error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page, n := 1, 0; ; n++ {
		var batch []T
		next, err := g.getPage(ctx, fmt.Sprintf("%s%sper_page=%d&page=%d", path, sep, gitlabPageSize, page), &batch)
		if err != nil {
			return nil, false, err
		}
		items = append(items, batch...)
		if next == 0 {
			return items, false, nil
		}
		if n+1 >= gitlabMaxPages {
			return items, true, nil
		}
		page = next
	}
}

func gitlabStatusError(status int, data []byte) error {
	ae := &APIError{Status: status, Message: gitlabMessage(data)}
	switch {
	case status == http.StatusTooManyRequests, status == http.StatusUnauthorized, status == http.StatusForbidden, status >= 500:
		return fmt.Errorf("%w: gitlab: %w", ErrUnavailable, ae)
	}
	return ae
}

func gitlabMessage(data []byte) string {
	var m struct {
		Message any    `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(data, &m) == nil {
		switch v := m.Message.(type) {
		case string:
			if v != "" {
				return v
			}
		case nil:
		default:
			if b, err := json.Marshal(v); err == nil {
				return string(b)
			}
		}
		if m.Error != "" {
			return m.Error
		}
	}
	s := strings.TrimSpace(string(data))
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

type glUser struct {
	Username string `json:"username"`
}

type glMR struct {
	IID         int        `json:"iid"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	WebURL      string     `json:"web_url"`
	State       string     `json:"state"`
	MergedAt    *time.Time `json:"merged_at"`
	Author      glUser     `json:"author"`
}

func (m glMR) convert() PullRequest {
	pr := PullRequest{Number: m.IID, Title: m.Title, Body: m.Description, URL: m.WebURL, Author: m.Author.Username}
	if m.State == "merged" || m.MergedAt != nil {
		pr.Merged = true
	}
	if m.MergedAt != nil {
		pr.MergedAt = *m.MergedAt
	}
	return pr
}

// PullRequestsForCommit lists the merge requests that contain sha.
func (g *GitLab) PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error) {
	var raw []glMR
	if err := g.get(ctx, g.projectPath("repository", "commits", sha, "merge_requests")+"?per_page=30", &raw); err != nil {
		if NotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	prs := make([]PullRequest, 0, len(raw))
	for _, m := range raw {
		prs = append(prs, m.convert())
	}
	return prs, nil
}

// PullRequestRefs fetches the base, head and merge commits of a merge request. A squashed merge request reports
// its squash commit, which is the commit that landed on the target branch.
func (g *GitLab) PullRequestRefs(ctx context.Context, number int) (PullRequestRefs, error) {
	var raw struct {
		glMR
		MergeCommitSHA  string `json:"merge_commit_sha"`
		SquashCommitSHA string `json:"squash_commit_sha"`
		SHA             string `json:"sha"`
		DiffRefs        struct {
			BaseSHA string `json:"base_sha"`
			HeadSHA string `json:"head_sha"`
		} `json:"diff_refs"`
	}
	if err := g.get(ctx, g.projectPath("merge_requests", strconv.Itoa(number)), &raw); err != nil {
		return PullRequestRefs{}, err
	}
	pr := raw.convert()
	refs := PullRequestRefs{Number: pr.Number, Title: pr.Title, URL: pr.URL, Merged: pr.Merged, BaseSHA: raw.DiffRefs.BaseSHA, HeadSHA: raw.DiffRefs.HeadSHA}
	if refs.HeadSHA == "" {
		refs.HeadSHA = raw.SHA
	}
	if pr.Merged {
		refs.MergeSHA = raw.MergeCommitSHA
		if refs.MergeSHA == "" {
			refs.MergeSHA = raw.SquashCommitSHA
		}
	}
	return refs, nil
}

// Issue fetches one issue.
func (g *GitLab) Issue(ctx context.Context, number int) (Issue, error) {
	var raw struct {
		IID         int      `json:"iid"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		State       string   `json:"state"`
		WebURL      string   `json:"web_url"`
		Labels      []string `json:"labels"`
		Author      glUser   `json:"author"`
	}
	if err := g.get(ctx, g.projectPath("issues", strconv.Itoa(number)), &raw); err != nil {
		return Issue{}, err
	}
	return Issue{Number: raw.IID, Title: raw.Title, Body: raw.Description, State: raw.State, URL: raw.WebURL, Author: raw.Author.Username, Labels: raw.Labels}, nil
}

type glPosition struct {
	NewPath   string `json:"new_path"`
	OldPath   string `json:"old_path"`
	NewLine   *int   `json:"new_line"`
	OldLine   *int   `json:"old_line"`
	LineRange *struct {
		Start struct {
			NewLine *int `json:"new_line"`
			OldLine *int `json:"old_line"`
		} `json:"start"`
	} `json:"line_range"`
}

type glNote struct {
	Body      string      `json:"body"`
	CreatedAt time.Time   `json:"created_at"`
	System    bool        `json:"system"`
	Author    glUser      `json:"author"`
	Position  *glPosition `json:"position"`
	Original  *glPosition `json:"original_position"`
	Resolved  bool        `json:"resolved"`
}

type glDiscussion struct {
	ID    string   `json:"id"`
	Notes []glNote `json:"notes"`
}

// PullRequestDetails fetches an MR with its closing issues, the general
// conversation and diff discussions. A diff discussion's current position
// becomes Line and its original position OriginalLine, so threads whose code
// has since moved are still matched against the historical line range.
func (g *GitLab) PullRequestDetails(ctx context.Context, number int) (PullRequestDetails, error) {
	var mr glMR
	if err := g.get(ctx, g.projectPath("merge_requests", strconv.Itoa(number)), &mr); err != nil {
		return PullRequestDetails{}, err
	}
	d := PullRequestDetails{PullRequest: mr.convert()}
	mrPath := g.projectPath("merge_requests", strconv.Itoa(number))

	var closes []struct {
		IID int `json:"iid"`
	}
	if err := g.get(ctx, mrPath+"/closes_issues?per_page=20", &closes); err != nil && !NotFound(err) {
		return PullRequestDetails{}, err
	}
	for _, c := range closes {
		d.ClosingIssues = append(d.ClosingIssues, c.IID)
	}

	discussions, truncated, err := getAll[glDiscussion](ctx, g, mrPath+"/discussions")
	if err != nil {
		return PullRequestDetails{}, err
	}
	d.Truncated = truncated
	for _, disc := range discussions {
		g.addDiscussion(&d, mr.WebURL, disc)
	}
	return d, nil
}

func (g *GitLab) addDiscussion(d *PullRequestDetails, mrURL string, disc glDiscussion) {
	var comments []Comment
	for _, n := range disc.Notes {
		if n.System {
			continue
		}
		comments = append(comments, Comment{Author: n.Author.Username, Body: n.Body, CreatedAt: n.CreatedAt, URL: mrURL + "#note_" + disc.ID})
	}
	if len(comments) == 0 {
		return
	}
	first := disc.Notes[0]
	if first.Position == nil && first.Original == nil {
		d.Comments = append(d.Comments, comments...)
		return
	}
	cur, orig := first.Position, first.Original
	if orig == nil {
		orig = cur
	}
	t := ReviewThread{Comments: comments, Resolved: first.Resolved}
	switch {
	case cur != nil:
		t.Path = pathOf(cur)
		t.Line, t.StartLine = lineOf(cur)
	default:
		t.Path = pathOf(orig)
		t.Outdated = true
	}
	t.OriginalLine, t.OriginalStartLine = lineOf(orig)
	if t.Path == "" {
		t.Path = pathOf(orig)
	}
	if cur != nil && orig != nil && (t.Line != t.OriginalLine || pathOf(cur) != pathOf(orig)) {
		t.Outdated = true
	}
	d.Threads = append(d.Threads, t)
}

func pathOf(p *glPosition) string {
	if p == nil {
		return ""
	}
	if p.NewPath != "" {
		return p.NewPath
	}
	return p.OldPath
}

// lineOf returns the end and start line of a position on the new side of the diff.
func lineOf(p *glPosition) (line, start int) {
	if p == nil {
		return 0, 0
	}
	line = deref(p.NewLine)
	if p.LineRange != nil {
		start = deref(p.LineRange.Start.NewLine)
		if start == line {
			start = 0
		}
	}
	return line, start
}

var _ Forge = (*GitLab)(nil)
