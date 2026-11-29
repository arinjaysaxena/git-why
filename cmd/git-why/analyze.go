package main

import (
	"context"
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
		f, owner, repo, why := openForge(ctx, cfg.Git, notice)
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
			notice("no narration model is configured yet; showing the raw evidence timeline")
		}
		if err := render.Raw(out, res, terminalWidth()); err != nil {
			return err
		}
		if o.Explain {
			_, err = fmt.Fprintf(out, "\nRanking\n%s", rank.Explain(res.Full, res.Ranking))
		}
		return err
	}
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
func openForge(ctx context.Context, g *gitx.Client, notice func(string, ...any)) (forge.Forge, string, string, string) {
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
	if dir, err := cache.DefaultDir(); err == nil {
		opts.Cache = cache.Open(dir)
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
