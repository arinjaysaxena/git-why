package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/arinjaysaxena/git-why/internal/cache"
	"github.com/arinjaysaxena/git-why/internal/forge"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/mirror"
)

const defaultMirrorCommits = 1000

// mirrorSyncOptions are the flags of `git why mirror sync`.
type mirrorSyncOptions struct {
	Limit   int
	Refresh bool
	// hooks overrides token discovery and the forge (tests).
	hooks *forgeHooks
}

// openedMirror is a store opened for the current repository's origin.
type openedMirror struct {
	store       *mirror.Store
	owner, repo string
	kind        forge.Kind
}

func (m openedMirror) label() string { return m.owner + "/" + m.repo }

func openMirrorStore(ctx context.Context, g *gitx.Client, getenv func(string) string) (openedMirror, error) {
	id, err := identifyRemote(ctx, g, getenv)
	if err != nil {
		return openedMirror{}, fmt.Errorf("the mirror is kept per repository and needs a recognisable origin remote: %w", err)
	}
	base, err := cache.DefaultDir()
	if err != nil {
		return openedMirror{}, err
	}
	return openedMirror{store: mirror.Open(mirror.DirFor(base, id.kind, id.owner, id.repo)), owner: id.owner, repo: id.repo, kind: id.kind}, nil
}

// mirrorForge is the mirror of the current repository as a forge, with the metadata shown in the notice.
type mirrorForge struct {
	forge       forge.Forge
	owner, repo string
	meta        mirror.Meta
}

// openMirrorForge returns the offline mirror of the current repository, or nil when there is none (or it cannot be read).
func openMirrorForge(ctx context.Context, g *gitx.Client, hooks *forgeHooks) *mirrorForge {
	var getenv func(string) string
	if hooks != nil {
		getenv = hooks.getenv
	}
	om, err := openMirrorStore(ctx, g, getenv)
	if err != nil {
		return nil
	}
	meta, ok, err := om.store.Meta()
	if err != nil || !ok {
		return nil
	}
	m, err := mirror.New(om.store)
	if err != nil {
		return nil
	}
	return &mirrorForge{forge: m, owner: om.owner, repo: om.repo, meta: meta}
}

// newMirrorCmd builds `git why mirror sync|stats|clear`.
func newMirrorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mirror",
		Short: "Keep a local copy of pull requests and issues for fully offline use",
		Long: "`git why mirror sync` downloads the pull requests, review threads and issues behind the repository's\n" +
			"recent commits. Afterwards `git why --no-network` answers from that copy instead of local git alone.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usagef("unknown mirror command %q (use sync, stats or clear)", args[0])
			}
			return cmd.Help()
		},
	}
	so := &mirrorSyncOptions{}
	syncCmd := &cobra.Command{
		Use:   "sync",
		Short: "Download pull requests and issues behind the newest commits (incremental)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if so.Limit < 1 {
				return usagef("--limit must be at least 1, got %d", so.Limit)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			return runMirrorSync(ctx, cwd, cmd.OutOrStdout(), cmd.ErrOrStderr(), so)
		},
	}
	syncCmd.Flags().IntVar(&so.Limit, "limit", defaultMirrorCommits, "number of newest commits to mirror")
	syncCmd.Flags().BoolVar(&so.Refresh, "refresh", false, "fetch again what is already mirrored")
	cmd.AddCommand(syncCmd,
		&cobra.Command{
			Use:   "stats",
			Short: "Show what the mirror of this repository holds",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				cwd, err := os.Getwd()
				if err != nil {
					return err
				}
				return runMirrorStats(cmd.Context(), cwd, cmd.OutOrStdout(), nil)
			},
		},
		&cobra.Command{
			Use:   "clear",
			Short: "Delete the mirror of this repository",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				cwd, err := os.Getwd()
				if err != nil {
					return err
				}
				return runMirrorClear(cmd.Context(), cwd, cmd.OutOrStdout(), nil)
			},
		},
	)
	return cmd
}

func repoClient(ctx context.Context, cwd string) (*gitx.Client, error) {
	top, err := gitx.New(cwd).TopLevel(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s is not inside a git repository", cwd)
	}
	return gitx.New(top), nil
}

// runMirrorSync fills the mirror of the repository at cwd from its forge.
func runMirrorSync(ctx context.Context, cwd string, out, errOut io.Writer, o *mirrorSyncOptions) error {
	g, err := repoClient(ctx, cwd)
	if err != nil {
		return err
	}
	var getenv func(string) string
	if o.hooks != nil {
		getenv = o.hooks.getenv
	}
	om, err := openMirrorStore(ctx, g, getenv)
	if err != nil {
		return err
	}
	opened := openForge(ctx, g, true, o.hooks)
	if opened.forge == nil {
		return fmt.Errorf("cannot sync: %s", opened.why)
	}
	if !opened.authenticated {
		_, _ = fmt.Fprintf(errOut, "git-why: notice: %s; anonymous rate limits are low, so the sync may stop early and can be resumed\n", opened.missingToken())
	}
	text, err := g.Run(ctx, "rev-list", fmt.Sprintf("--max-count=%d", o.Limit), "HEAD", "--")
	if err != nil {
		return fmt.Errorf("list commits: %w", err)
	}
	shas := strings.Fields(text)
	res, serr := mirror.Sync(ctx, om.store, opened.forge, shas, mirror.SyncOptions{Owner: om.owner, Repo: om.repo, Refresh: o.Refresh})
	_, _ = fmt.Fprintf(out, "%s: looked up %d %s (%d already mirrored), fetched %d pull %s and %d %s into %s\n",
		om.label(), res.Commits, plural(res.Commits, "commit", "commits"), res.Skipped,
		res.PullRequests, plural(res.PullRequests, "request", "requests"), res.Issues, plural(res.Issues, "issue", "issues"), om.store.Dir())
	if res.Failed > 0 {
		_, _ = fmt.Fprintf(errOut, "git-why: notice: %d lookup(s) failed and will be retried by the next sync\n", res.Failed)
	}
	if serr != nil {
		if errors.Is(serr, forge.ErrUnavailable) {
			return fmt.Errorf("%w (run the command again to resume)", serr)
		}
		return serr
	}
	return nil
}

func runMirrorStats(ctx context.Context, cwd string, out io.Writer, hooks *forgeHooks) error {
	g, err := repoClient(ctx, cwd)
	if err != nil {
		return err
	}
	var getenv func(string) string
	if hooks != nil {
		getenv = hooks.getenv
	}
	om, err := openMirrorStore(ctx, g, getenv)
	if err != nil {
		return err
	}
	meta, ok, err := om.store.Meta()
	if err != nil {
		return err
	}
	if !ok {
		_, err = fmt.Fprintf(out, "no mirror for %s yet; run `git why mirror sync`\n", om.label())
		return err
	}
	_, err = fmt.Fprintf(out, "mirror:        %s\nrepository:    %s\nsynced:        %s\ncommits:       %d\npull requests: %d\nissues:        %d\n",
		om.store.Dir(), om.label(), meta.SyncedAt.Local().Format(time.RFC3339), meta.Commits, meta.PullRequests, meta.Issues)
	return err
}

func runMirrorClear(ctx context.Context, cwd string, out io.Writer, hooks *forgeHooks) error {
	g, err := repoClient(ctx, cwd)
	if err != nil {
		return err
	}
	var getenv func(string) string
	if hooks != nil {
		getenv = hooks.getenv
	}
	om, err := openMirrorStore(ctx, g, getenv)
	if err != nil {
		return err
	}
	n, err := om.store.Clear()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "removed %d %s of the %s mirror\n", n, plural(n, "file", "files"), om.label())
	return err
}
