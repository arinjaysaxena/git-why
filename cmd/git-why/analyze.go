package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/arinjaysaxena/git-why/internal/cache"
	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/ignorerevs"
	"github.com/arinjaysaxena/git-why/internal/narrate"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/rank"
	"github.com/arinjaysaxena/git-why/internal/render"
	"github.com/arinjaysaxena/git-why/internal/target"
	"github.com/arinjaysaxena/git-why/internal/tui"
)

// analyze explains the target named on the command line in the current repository.
func analyze(out io.Writer, o *options) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	return analyzeIn(ctx, cwd, out, o)
}

// analyzeIn is analyze with an explicit working directory, so tests can point it at a temp repository.
func analyzeIn(ctx context.Context, cwd string, out io.Writer, o *options) error {
	errOut := o.Err
	if errOut == nil {
		errOut = io.Discard
	}
	notice := func(format string, a ...any) { _, _ = fmt.Fprintf(errOut, "git-why: notice: "+format+"\n", a...) }

	probe := gitx.New(cwd)
	top, err := probe.TopLevel(ctx)
	if err != nil {
		return fmt.Errorf("%s is not inside a git repository", cwd)
	}
	if o.Hotspots {
		return runHotspots(ctx, top, cwd, out, o, notice)
	}
	var tgt target.Target
	if o.PR == 0 && !o.Diff {
		if tgt, err = target.Parse(o.Targets[0], o.Fn); err != nil {
			return usagef("%v", err)
		}
		if tgt.File, err = repoPath(top, cwd, tgt.File); err != nil {
			return usagef("%v", err)
		}
	}

	cfg := pipeline.Config{Git: gitx.New(top), Now: time.Now()}
	if !o.NoCache {
		// History of a fixed commit never changes, so this cache is safe offline too.
		if dir, err := cache.DefaultDir(); err == nil {
			cfg.Cache = cache.Open(dir)
		}
	}
	depth := o.Depth
	if o.NoNetwork {
		if m := openMirrorForge(ctx, cfg.Git, o.hooks); m != nil {
			cfg.Forge, cfg.Owner, cfg.Repo = m.forge, m.owner, m.repo
			notice("using the offline mirror synced %s (%d pull requests, %d issues); run `git why mirror sync` to refresh it", m.meta.SyncedAt.Local().Format("2006-01-02 15:04"), m.meta.PullRequests, m.meta.Issues)
		}
	} else {
		opened := openForge(ctx, cfg.Git, !o.NoCache, o.hooks)
		if opened.forge != nil {
			cfg.Forge, cfg.Owner, cfg.Repo = opened.forge, opened.owner, opened.repo
			if !opened.authenticated && !o.DepthSet && depth > unauthenticatedDepth {
				depth = unauthenticatedDepth
				notice("%s; review threads are unavailable and rate limits are low, so only the %d newest commits are walked; pass --depth to change that", opened.missingToken(), depth)
			} else if !opened.authenticated {
				notice("%s; review threads are unavailable and rate limits are low", opened.missingToken())
			}
		} else if opened.why != "" {
			notice("%s; using local history only", opened.why)
		}
	}
	if o.PR > 0 {
		return analyzePR(ctx, cfg, out, o, depth, notice)
	}
	if o.Diff {
		return analyzeDiff(ctx, cfg, out, o, depth, notice)
	}
	req := pipeline.Request{Target: tgt, Depth: depth}
	if !o.SinceTime.IsZero() {
		req.Since = &o.SinceTime
	}
	if !o.NoIgnoreRevs {
		req.Ignore, err = ignorerevs.Load(ctx, cfg.Git, top, o.IgnoreRevsFile)
		if err != nil {
			return usagef("%v", err)
		}
	}
	res, err := pipeline.Run(ctx, cfg, req)
	if err != nil {
		return err
	}
	for _, n := range res.Notices {
		notice("%s", n)
	}

	switch {
	case o.TUI:
		return browse(ctx, out, res, o)
	case o.JSON:
		return render.JSON(out, res, o.Explain)
	case o.Hover:
		return render.Hover(out, res)
	case o.Markdown:
		if err := render.Markdown(out, res); err != nil {
			return err
		}
		return explainTo(out, res, o)
	default:
		if !o.Raw {
			done, err := narrateTo(ctx, out, res, o, notice)
			if err != nil {
				return err
			}
			if done {
				return explainTo(out, res, o)
			}
		}
		if err := render.Raw(out, res, terminalWidth()); err != nil {
			return err
		}
		return explainTo(out, res, o)
	}
}

// explainTo appends the ranking table when --explain is set.
func explainTo(out io.Writer, res *pipeline.Result, o *options) error {
	if !o.Explain {
		return nil
	}
	_, err := fmt.Fprintf(out, "\nRanking\n%s", rank.Explain(res.Full, res.Ranking))
	return err
}

// narrateTo asks the configured model for a write-up and prints it once every
// sentence has been checked against the evidence. It reports false, after
// explaining why through notice, when the caller should show the raw timeline
// instead: nothing to narrate, no reachable model, or nothing grounded left.
func narrateTo(ctx context.Context, out io.Writer, res *pipeline.Result, o *options, notice func(string, ...any)) (bool, error) {
	if len(res.Graph.Nodes) == 0 {
		return false, nil
	}
	cfg := narrate.ConfigFromEnv(nil)
	if o.Model != nil {
		cfg = *o.Model
	}
	if o.ModelName != "" {
		cfg.Model = o.ModelName
	}
	if o.BaseURL != "" {
		cfg.BaseURL = o.BaseURL
	}
	ctx, cancel := context.WithTimeout(ctx, narrate.Timeout)
	defer cancel()
	notice("asking %s at %s to write the history (every sentence is checked against the evidence)", cfg.Model, cfg.BaseURL)
	msgs := narrate.BuildPrompt(res.Graph, render.Location(res), res.Code)
	answer, err := narrate.NewClient(cfg).Stream(ctx, msgs, nil)
	if err != nil {
		if errors.Is(err, narrate.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			notice("no model answered (%v); showing the raw evidence timeline", err)
			return false, nil
		}
		return false, err
	}
	checked := narrate.Check(answer, func(id string) bool { return res.Graph.Node(id) != nil }, narrate.Drop)
	if len(checked.Dropped) > 0 {
		notice("dropped %d sentence(s) that cited no evidence", len(checked.Dropped))
	}
	if checked.Kept == 0 {
		notice("the model's answer cited no evidence; showing the raw evidence timeline")
		return false, nil
	}
	return true, render.Narrated(out, res, checked.Text, checked.Cited, terminalWidth())
}

// repoPath converts a path given relative to cwd (or absolute) into a slash-separated path relative to the repository root.
func repoPath(top, cwd, file string) (string, error) {
	abs := file
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, filepath.FromSlash(file))
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(resolved, filepath.Base(abs))
	}
	root := top
	if resolved, err := filepath.EvalSymlinks(top); err == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the repository at %s", file, top)
	}
	return path.Clean(filepath.ToSlash(rel)), nil
}

// unauthenticatedDepth is how many commits are walked when no token is available, to stay inside the anonymous
// rate limit (60 requests per hour); an explicit --depth wins.
const unauthenticatedDepth = 3

// forgeHooks replaces the process environment, the gh binary and the API endpoints; tests set it.
type forgeHooks struct {
	getenv     func(string) string
	run        func(ctx context.Context, name string, args ...string) (string, error)
	baseURL    string
	graphqlURL string
	// forge replaces the HTTP client entirely.
	forge forge.Forge
}

// openedForge is the result of openForge. forge is nil, with a reason in why, when the analysis has to stay local.
type openedForge struct {
	forge         forge.Forge
	owner, repo   string
	authenticated bool
	kind          forge.Kind
	why           string
}

// missingToken is the notice text explaining how to authenticate with the detected forge.
func (o openedForge) missingToken() string {
	if o.kind == forge.KindGitLab {
		return "no GitLab token found (set GITLAB_TOKEN)"
	}
	return "no GitHub token found (set GITHUB_TOKEN or run `gh auth login`)"
}

// remoteIdentity is the code host, owner and repository the origin remote points at.
type remoteIdentity struct {
	host, owner, repo string
	kind              forge.Kind
}

// identifyRemote reads and classifies the origin remote. Its error text is the reason shown in "using local history only".
func identifyRemote(ctx context.Context, g *gitx.Client, getenv func(string) string) (remoteIdentity, error) {
	raw, err := g.RemoteURL(ctx, "origin")
	if err != nil {
		return remoteIdentity{}, errors.New("no origin remote")
	}
	remote, err := gitx.ParseRemote(raw)
	if err != nil {
		return remoteIdentity{}, fmt.Errorf("origin remote not understood (%w)", err)
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	kind, err := forge.DetectKind(remote.Host, getenv("GIT_WHY_FORGE"))
	if err != nil {
		return remoteIdentity{}, err
	}
	return remoteIdentity{host: remote.Host, owner: remote.Owner, repo: remote.Repo, kind: kind}, nil
}

// openForge builds the GitHub or GitLab client for the origin remote.
func openForge(ctx context.Context, g *gitx.Client, useCache bool, hooks *forgeHooks) openedForge {
	var getenv func(string) string
	var runCmd func(context.Context, string, ...string) (string, error)
	baseURL, graphqlURL := "", ""
	if hooks != nil {
		getenv, runCmd = hooks.getenv, hooks.run
		baseURL, graphqlURL = hooks.baseURL, hooks.graphqlURL
	}
	id, err := identifyRemote(ctx, g, getenv)
	if err != nil {
		return openedForge{why: err.Error()}
	}
	remote, kind := id, id.kind
	if hooks != nil && hooks.forge != nil {
		return openedForge{forge: hooks.forge, owner: remote.owner, repo: remote.repo, authenticated: true, kind: kind}
	}
	var store *cache.Cache
	if useCache {
		if dir, err := cache.DefaultDir(); err == nil {
			store = cache.Open(dir)
		}
	}
	if kind == forge.KindGitLab {
		token := forge.DiscoverGitLabToken(getenv)
		f, err := forge.NewGitLab(forge.GitLabOptions{Host: remote.host, Owner: remote.owner, Repo: remote.repo, Token: token, BaseURL: baseURL, Cache: store})
		if err != nil {
			return openedForge{why: err.Error()}
		}
		return openedForge{forge: f, owner: remote.owner, repo: remote.repo, authenticated: token != "", kind: kind}
	}
	opts := forge.Options{Host: remote.host, Owner: remote.owner, Repo: remote.repo, BaseURL: baseURL, GraphQLURL: graphqlURL, Cache: store}
	opts.Token, _ = forge.DiscoverToken(ctx, remote.host, getenv, runCmd)
	f, err := forge.NewGitHub(opts)
	if err != nil {
		return openedForge{why: err.Error()}
	}
	return openedForge{forge: f, owner: remote.owner, repo: remote.repo, authenticated: opts.Token != "", kind: kind}
}

// terminalWidth reads COLUMNS when it is set to something sensible.
func terminalWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n >= 40 {
		return n
	}
	return render.DefaultWidth
}

// analyzePR explains a pull request from the history of the lines it replaced. There is no model write-up for a
// whole pull request: the output is the deterministic evidence timeline of every region, or its JSON or markdown form.
func analyzePR(ctx context.Context, cfg pipeline.Config, out io.Writer, o *options, depth int, notice func(string, ...any)) error {
	if cfg.Forge == nil {
		return fmt.Errorf("--pr needs a GitHub or GitLab origin remote to look up pull request #%d", o.PR)
	}
	req := pipeline.PRRequest{Number: o.PR, Depth: depth}
	if !o.SinceTime.IsZero() {
		req.Since = &o.SinceTime
	}
	res, err := pipeline.RunPR(ctx, cfg, req)
	if err != nil {
		return err
	}
	return printRegions(out, res, o, notice)
}

// analyzeDiff explains the lines local changes replace. Like --pr it prints the deterministic timeline of every
// region, or its JSON or markdown form; it works without a forge.
func analyzeDiff(ctx context.Context, cfg pipeline.Config, out io.Writer, o *options, depth int, notice func(string, ...any)) error {
	req := pipeline.DiffRequest{Base: o.DiffBase, Branch: o.Branch, Staged: o.Staged, Depth: depth}
	if !o.SinceTime.IsZero() {
		req.Since = &o.SinceTime
	}
	res, err := pipeline.RunDiff(ctx, cfg, req)
	if err != nil {
		return err
	}
	return printRegions(out, res, o, notice)
}

// printRegions renders a result made of regions (a pull request or local changes).
func printRegions(out io.Writer, res *pipeline.PRResult, o *options, notice func(string, ...any)) error {
	for _, n := range res.Notices {
		notice("%s", n)
	}
	switch {
	case o.JSON:
		return render.PRJSON(out, res, o.Explain)
	case o.Markdown:
		return render.PRMarkdown(out, res)
	default:
		return render.PRRaw(out, res, terminalWidth())
	}
}

// browse opens the interactive evidence browser. It needs a terminal on both ends, because it takes over the screen.
func browse(ctx context.Context, out io.Writer, res *pipeline.Result, o *options) error {
	in := o.tuiIn
	if in == nil {
		if !isTerminal(os.Stdin) {
			return usagef("--tui needs an interactive terminal; use --raw or --json when piping")
		}
		if f, ok := out.(*os.File); !ok || !isTerminal(f) {
			return usagef("--tui needs an interactive terminal; use --raw or --json when piping")
		}
		in = os.Stdin
	}
	return tui.Run(ctx, res, in, out)
}

// isTerminal reports whether f is a character device (a terminal) rather than a pipe or file.
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
