package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/arinjaysaxena/git-why/internal/narrate"
)

// Build metadata, set with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "none"
)

const defaultDepth = 8

// usageError marks mistakes in how the command was invoked (exit status 2).
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{msg: fmt.Sprintf(format, a...)} }

// options holds every flag of the root command.
type options struct {
	Fn       string
	Raw      bool
	JSON     bool
	Markdown bool
	// CSV, with --hotspots, prints the ranking as comma-separated values for spreadsheets and scripts.
	CSV   bool
	Hover bool
	Depth int
	// DepthSet reports that --depth was given explicitly, which disables the lower default without a token.
	DepthSet  bool
	Since     string
	NoNetwork bool
	Explain   bool
	// PR is the pull request (merge request) number to explain; zero when unset.
	PR int
	// Diff explains local changes (see DiffBase, Staged) instead of a target.
	Diff bool
	// Staged limits --diff to the index.
	Staged bool
	// DiffBase is the revision --diff compares against; with Branch the merge base with HEAD is used.
	DiffBase string
	// Branch makes --diff include the commits of the current branch since DiffBase.
	Branch bool
	// TUI opens the interactive evidence browser instead of printing.
	TUI bool
	// Hotspots lists the most rewritten lines instead of explaining a target.
	Hotspots bool
	// Limit caps the number of hotspots listed.
	Limit int
	// MinChanges is the smallest rewrite count --hotspots reports.
	MinChanges int
	// Sort orders --hotspots lines: "changes" (default) or "recent".
	Sort string
	// ByFile makes --hotspots rank files by total rewrites instead of listing line runs.
	ByFile bool
	// ByDir, above zero, makes --hotspots rank directories (cut to this many path segments) by total rewrites.
	ByDir int
	// ByExt makes --hotspots rank file extensions by total rewrites.
	ByExt bool
	// ByCommit makes --hotspots rank the commits that rewrote the most existing lines.
	ByCommit bool
	// ByAuthor makes --hotspots rank authors by the lines they rewrote.
	ByAuthor bool
	// IgnoreRevs, with --by-commit, prints the ranking in ignore-revs file format instead of a table.
	IgnoreRevs bool
	// MinLines, with --by-commit, leaves out commits that rewrote fewer lines than this.
	MinLines int
	// FailAbove, above zero, makes --hotspots exit with status 1 when a line was rewritten more often than this.
	FailAbove int
	// FailCommitAbove, above zero, makes --hotspots exit with status 1 when one commit rewrote more existing lines than this.
	FailCommitAbove int
	// FailFileAbove, above zero, makes --hotspots exit with status 1 when a file's total rewrites exceed this.
	FailFileAbove int
	// Exclude lists pathspec patterns --hotspots leaves out.
	Exclude []string
	// IgnoreRevsFile names a list of commits to leave out of the history; empty means the repository default.
	IgnoreRevsFile string
	// NoIgnoreRevs disables the ignore list entirely.
	NoIgnoreRevs bool
	NoCache      bool
	ModelName    string
	BaseURL      string

	// SinceTime is Since parsed; zero when unset.
	SinceTime time.Time
	// Targets are the positional arguments.
	Targets []string
	// Err receives notices; set by the command.
	Err io.Writer
	// hooks overrides token discovery and API endpoints (tests).
	hooks *forgeHooks
	// tuiIn replaces standard input for --tui (tests).
	tuiIn io.Reader
	// Model overrides the narration endpoint taken from the environment (tests).
	Model *narrate.Config
}

// validate checks flag combinations and parses derived values.
func (o *options) validate() error {
	formats := 0
	for _, on := range []bool{o.Raw, o.JSON, o.Markdown, o.Hover} {
		if on {
			formats++
		}
	}
	if formats > 1 {
		return usagef("--raw, --json, --markdown and --hover cannot be combined")
	}
	if o.CSV {
		switch {
		case !o.Hotspots:
			return usagef("--csv only applies to --hotspots")
		case o.JSON || o.Markdown:
			return usagef("--csv cannot be combined with --json or --markdown")
		}
	}
	if o.NoIgnoreRevs && o.IgnoreRevsFile != "" {
		return usagef("--ignore-revs-file and --no-ignore-revs cannot be combined")
	}
	if !o.Diff && (o.Staged || o.DiffBase != "" || o.Branch) {
		return usagef("--staged, --base and --branch only apply to --diff")
	}
	if o.Diff {
		switch {
		case o.PR > 0 || o.Hotspots || len(o.Targets) > 0 || o.Fn != "":
			return usagef("--diff explains your local changes and cannot be combined with a target, --fn, --pr or --hotspots")
		case o.Hover || o.TUI:
			return usagef("--diff cannot be combined with --hover or --tui")
		case o.Staged && o.Branch:
			return usagef("--staged and --branch cannot be combined: the index does not include the branch's commits")
		case o.Branch && o.DiffBase == "":
			return usagef("--branch needs --base <rev>, the branch you would merge into")
		}
	}
	if o.TUI {
		switch {
		case o.Raw || o.JSON || o.Markdown || o.Hover:
			return usagef("--tui is interactive and cannot be combined with --raw, --json, --markdown or --hover")
		case o.Hotspots || o.PR > 0:
			return usagef("--tui browses the evidence of one target and cannot be combined with --hotspots or --pr")
		}
	}
	if o.Sort != "" && o.Sort != "changes" && o.Sort != "recent" {
		return usagef("--sort must be changes or recent, got %q", o.Sort)
	}
	if !o.Hotspots && (o.Sort == "recent" || o.ByFile || o.ByDir != 0 || o.ByExt || o.ByCommit || o.ByAuthor || o.IgnoreRevs || o.MinLines != 0 || o.FailAbove != 0 || o.FailFileAbove != 0 || o.FailCommitAbove != 0 || o.MinChanges > 2 || len(o.Exclude) > 0) {
		return usagef("--by-file, --by-dir, --by-ext, --by-commit, --by-author, --ignore-revs, --min-lines, --fail-above, --fail-file-above, --fail-commit-above, --min-changes, --sort and --exclude only apply to --hotspots")
	}
	if o.Hotspots {
		switch {
		case o.MinChanges != 0 && o.MinChanges < 2:
			return usagef("--min-changes must be at least 2, got %d", o.MinChanges)
		case o.FailAbove < 0:
			return usagef("--fail-above must be at least 1, got %d", o.FailAbove)
		case o.FailFileAbove < 0:
			return usagef("--fail-file-above must be at least 1, got %d", o.FailFileAbove)
		case o.FailCommitAbove < 0:
			return usagef("--fail-commit-above must be at least 1, got %d", o.FailCommitAbove)
		case o.ByDir < 0:
			return usagef("--by-dir must be at least 1, got %d", o.ByDir)
		case o.ByAuthor && (o.ByFile || o.ByDir > 0 || o.ByExt || o.ByCommit):
			return usagef("--by-author ranks authors; it cannot be combined with --by-file, --by-dir, --by-ext or --by-commit")
		case o.ByAuthor && o.Sort == "recent":
			return usagef("--sort recent orders lines; --by-author ranks authors by the lines they rewrote")
		case o.ByCommit && (o.ByFile || o.ByDir > 0 || o.ByExt):
			return usagef("--by-commit ranks commits; it cannot be combined with --by-file, --by-dir or --by-ext")
		case (o.IgnoreRevs || o.MinLines != 0) && !o.ByCommit:
			return usagef("--ignore-revs and --min-lines refine --by-commit; add --by-commit")
		case o.MinLines < 0:
			return usagef("--min-lines must be at least 1, got %d", o.MinLines)
		case o.IgnoreRevs && (o.JSON || o.Markdown || o.CSV):
			return usagef("--ignore-revs prints a file in ignore-revs format and cannot be combined with --json, --markdown or --csv")
		case o.ByCommit && o.Sort == "recent":
			return usagef("--sort recent orders lines; --by-commit ranks commits by the lines they rewrote")
		case o.ByExt && (o.ByFile || o.ByDir > 0):
			return usagef("--by-ext, --by-file and --by-dir are different rankings; pick one")
		case o.ByExt && o.Sort == "recent":
			return usagef("--sort recent orders lines; --by-ext ranks extensions by total rewrites")
		case o.ByDir > 0 && o.ByFile:
			return usagef("--by-dir and --by-file are different rankings; pick one")
		case o.ByDir > 0 && o.Sort == "recent":
			return usagef("--sort recent orders lines; --by-dir ranks directories by total rewrites")
		case o.ByFile && o.Sort == "recent":
			return usagef("--sort recent orders lines; --by-file ranks files by total rewrites")
		case o.PR > 0 || o.Fn != "":
			return usagef("--hotspots scans the whole repository and cannot be combined with --pr or --fn")
		case o.Raw || o.Hover:
			return usagef("--hotspots prints a plain list; only --json, --markdown and --csv are available as other formats")
		case o.Limit < 1:
			return usagef("--limit must be at least 1, got %d", o.Limit)
		}
		for _, pat := range o.Exclude {
			if strings.TrimSpace(pat) == "" {
				return usagef("--exclude needs a non-empty pattern")
			}
		}
		if o.Since != "" {
			t, err := parseSince(o.Since, time.Now())
			if err != nil {
				return usagef("--since: %v", err)
			}
			o.SinceTime = t
		}
		return nil
	}
	if o.PR < 0 {
		return usagef("--pr must be a positive number, got %d", o.PR)
	}
	if o.PR > 0 {
		switch {
		case o.Hover:
			return usagef("--hover describes one target and cannot be combined with --pr")
		case len(o.Targets) > 0 || o.Fn != "":
			return usagef("--pr explains a whole pull request and cannot be combined with a target or --fn")
		case o.NoNetwork:
			return usagef("--pr needs the forge to find the pull request's commits and cannot be combined with --no-network")
		}
	}
	if o.Depth < 1 {
		return usagef("--depth must be at least 1, got %d", o.Depth)
	}
	if o.Since != "" {
		t, err := parseSince(o.Since, time.Now())
		if err != nil {
			return usagef("--since: %v", err)
		}
		o.SinceTime = t
	}
	if o.PR > 0 || o.Diff {
		return nil
	}
	if len(o.Targets) == 0 {
		return usagef("missing target: use <file>:<line>, <file>:<start>-<end>, <file>#<Symbol> or <file> --fn <name>")
	}
	if len(o.Targets) > 1 {
		return usagef("expected one target, got %d", len(o.Targets))
	}
	return nil
}

// relativeSince matches an age such as 90d, 6w, 3m or 2y.
var relativeSince = regexp.MustCompile(`^([0-9]+)([dwmy])$`)

// parseSince accepts RFC 3339 timestamps, plain YYYY-MM-DD dates and ages relative to now: Nd days, Nw weeks,
// Nm calendar months and Ny calendar years ("6m" is six months ago).
func parseSince(s string, now time.Time) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	if m := relativeSince.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s))); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n > 10000 {
			return time.Time{}, fmt.Errorf("cannot parse %q: the age is too large", s)
		}
		switch m[2] {
		case "d":
			return now.AddDate(0, 0, -n), nil
		case "w":
			return now.AddDate(0, 0, -7*n), nil
		case "m":
			return now.AddDate(0, -n, 0), nil
		default:
			return now.AddDate(-n, 0, 0), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse %q: use YYYY-MM-DD, RFC 3339 or an age such as 90d, 6w, 3m or 2y", s)
}

// analyzeFunc runs one analysis. It is a variable so tests can intercept it.
type analyzeFunc func(out io.Writer, o *options) error

func newRootCmd(stdout, stderr io.Writer, analyze analyzeFunc) *cobra.Command {
	o := &options{}
	cmd := &cobra.Command{
		Use:   "git-why <file>:<line>[-<end>] | <file>#<Symbol> | <file> --fn <name> | --pr <number> | --diff | --hotspots [path...]",
		Short: "Explain why a line of code looks the way it does",
		Long: "git-why reconstructs the decision history behind a line or function: the commits that\n" +
			"shaped it, the pull requests and issues behind them, and the review discussion.\n" +
			"Every statement in the write-up cites its source.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Targets = args
			o.Err = cmd.ErrOrStderr()
			o.DepthSet = cmd.Flags().Changed("depth")
			if err := o.validate(); err != nil {
				return err
			}
			return analyze(cmd.OutOrStdout(), o)
		},
	}
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.AddCommand(newCacheCmd(), newMirrorCmd(), newLSPCmd())
	cmd.SetVersionTemplate("git-why {{.Version}} (" + commit + ")\n")

	f := cmd.Flags()
	f.StringVar(&o.Fn, "fn", "", "analyze the function, method or type with this name")
	f.BoolVar(&o.Raw, "raw", false, "print the evidence timeline only, without a model")
	f.BoolVar(&o.Markdown, "markdown", false, "print the evidence timeline as markdown, without a model")
	f.BoolVar(&o.CSV, "csv", false, "with --hotspots, print the ranking as CSV (header row included)")
	f.BoolVar(&o.Hover, "hover", false, "print a compact markdown card (origin, last change, issues, top review remarks) for editor hovers")
	f.BoolVar(&o.JSON, "json", false, "print the evidence graph as JSON")
	f.IntVar(&o.Depth, "depth", defaultDepth, "maximum number of commits to walk")
	f.StringVar(&o.Since, "since", "", "ignore history older than this date (YYYY-MM-DD) or age (90d, 6w, 3m, 2y)")
	f.StringVar(&o.IgnoreRevsFile, "ignore-revs-file", "", "leave out the commits listed in this file (git blame format); default: blame.ignoreRevsFile or .git-blame-ignore-revs")
	f.BoolVar(&o.NoIgnoreRevs, "no-ignore-revs", false, "do not leave out commits listed in an ignore-revs file")
	f.BoolVar(&o.NoNetwork, "no-network", false, "use local git history only")
	f.BoolVar(&o.NoCache, "no-cache", false, "do not read or write the on-disk response cache")
	f.StringVar(&o.ModelName, "model", "", "model name for the write-up (overrides GIT_WHY_MODEL)")
	f.StringVar(&o.BaseURL, "base-url", "", "OpenAI-compatible base URL (overrides GIT_WHY_BASE_URL)")
	f.IntVar(&o.PR, "pr", 0, "explain every non-trivial change of this pull request (merge request) from the history of the code it replaced")
	f.BoolVar(&o.Diff, "diff", false, "explain your uncommitted changes from the history of the lines they replace (works offline)")
	f.BoolVar(&o.Staged, "staged", false, "with --diff, only the staged changes")
	f.StringVar(&o.DiffBase, "base", "", "with --diff, compare against this revision instead of HEAD")
	f.BoolVar(&o.Branch, "branch", false, "with --diff --base <rev>, also cover the commits of this branch since it left <rev>")
	f.BoolVar(&o.Hotspots, "hotspots", false, "list the lines rewritten most often in the repository (local history only; arguments restrict it to paths)")
	f.IntVar(&o.Limit, "limit", defaultHotspotLimit, "maximum number of lines listed by --hotspots")
	f.IntVar(&o.MinChanges, "min-changes", 2, "smallest number of revisions a line needs to be listed by --hotspots (at least 2)")
	f.StringArrayVar(&o.Exclude, "exclude", nil, "with --hotspots, leave out files matching this git pathspec pattern, e.g. vendor or '*.lock' (repeatable)")
	f.StringVar(&o.Sort, "sort", "changes", "with --hotspots, order lines by rewrite count (changes) or by when they were last rewritten (recent)")
	f.BoolVar(&o.ByFile, "by-file", false, "with --hotspots, rank files by total rewrites instead of listing runs of lines")
	f.IntVar(&o.ByDir, "by-dir", 0, "with --hotspots, rank directories (cut to N path segments) by total rewrites, e.g. --by-dir 2")
	f.BoolVar(&o.ByExt, "by-ext", false, "with --hotspots, rank file extensions (.go, .ts, ...) by total rewrites")
	f.BoolVar(&o.ByCommit, "by-commit", false, "with --hotspots, rank the commits that rewrote the most existing lines (candidates for an ignore-revs file)")
	f.BoolVar(&o.ByAuthor, "by-author", false, "with --hotspots, rank authors by how many existing lines their commits rewrote")
	f.BoolVar(&o.IgnoreRevs, "ignore-revs", false, "with --by-commit, print the commits in ignore-revs file format, ready to append to .git-blame-ignore-revs")
	f.IntVar(&o.MinLines, "min-lines", 0, "with --by-commit, leave out commits that rewrote fewer than N lines")
	f.IntVar(&o.FailAbove, "fail-above", 0, "with --hotspots, exit with status 1 (after printing) when any line was rewritten more than N times, e.g. in CI")
	f.IntVar(&o.FailCommitAbove, "fail-commit-above", 0, "with --hotspots, exit with status 1 (after printing) when one commit rewrote more than N existing lines, e.g. to catch bulk reformatting in CI")
	f.IntVar(&o.FailFileAbove, "fail-file-above", 0, "with --hotspots, exit with status 1 (after printing) when any file's total rewrites exceed N, e.g. in CI")
	f.BoolVar(&o.TUI, "tui", false, "browse the evidence graph interactively (commits, pull requests, issues, review comments)")
	f.BoolVar(&o.Explain, "explain", false, "show relevance scores (debugging)")
	return cmd
}

// run executes the CLI with the given arguments against the real environment.
func run(args []string) error {
	cmd := newRootCmd(os.Stdout, os.Stderr, analyze)
	cmd.SetArgs(args)
	return cmd.Execute()
}
