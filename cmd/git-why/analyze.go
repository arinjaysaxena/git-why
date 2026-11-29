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
	"github.com/arinjaysaxena/git-why/internal/narrate"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/rank"
	"github.com/arinjaysaxena/git-why/internal/render"
	"github.com/arinjaysaxena/git-why/internal/target"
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
	tgt, err := target.Parse(o.Targets[0], o.Fn)
	if err != nil {
		return usagef("%v", err)
	}
	if tgt.File, err = repoPath(top, cwd, tgt.File); err != nil {
		return usagef("%v", err)
	}

	cfg := pipeline.Config{Git: gitx.New(top), Now: time.Now()}
	if !o.NoNetwork {
		f, owner, repo, why := openForge(ctx, cfg.Git, !o.NoCache, notice)
		if f != nil {
			cfg.Forge, cfg.Owner, cfg.Repo = f, owner, repo
		} else if why != "" {
			notice("%s; using local history only", why)
		}
	}
	req := pipeline.Request{Target: tgt, Depth: o.Depth}
	if !o.SinceTime.IsZero() {
		req.Since = &o.SinceTime
	}
	res, err := pipeline.Run(ctx, cfg, req)
	if err != nil {
		return err
	}
	for _, n := range res.Notices {
		notice("%s", n)
	}

	switch {
	case o.JSON:
		return render.JSON(out, res, o.Explain)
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

// openForge builds the GitHub client for the origin remote. It returns a nil
// forge and a reason when the analysis has to stay local.
func openForge(ctx context.Context, g *gitx.Client, useCache bool, notice func(string, ...any)) (forge.Forge, string, string, string) {
	raw, err := g.RemoteURL(ctx, "origin")
	if err != nil {
		return nil, "", "", "no origin remote"
	}
	remote, err := gitx.ParseRemote(raw)
	if err != nil {
		return nil, "", "", fmt.Sprintf("origin remote not understood (%v)", err)
	}
	token, _ := forge.DiscoverToken(ctx, remote.Host, nil, nil)
	if token == "" {
		notice("no GitHub token found (set GITHUB_TOKEN or run `gh auth login`); review threads need one and rate limits are low")
	}
	opts := forge.Options{Host: remote.Host, Owner: remote.Owner, Repo: remote.Repo, Token: token}
	if useCache {
		if dir, err := cache.DefaultDir(); err == nil {
			opts.Cache = cache.Open(dir)
		}
	}
	f, err := forge.NewGitHub(opts)
	if err != nil {
		return nil, "", "", err.Error()
	}
	return f, remote.Owner, remote.Repo, ""
}

// terminalWidth reads COLUMNS when it is set to something sensible.
func terminalWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n >= 40 {
		return n
	}
	return render.DefaultWidth
}
