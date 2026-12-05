package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/hotspots"
	"github.com/arinjaysaxena/git-why/internal/ignorerevs"
)

const defaultHotspotLimit = 20

// hotspotsJSON is the --hotspots --json document.
type hotspotsJSON struct {
	SchemaVersion int                `json:"schemaVersion"`
	Hotspots      []hotspots.Hotspot `json:"hotspots"`
	// Files is present only with --by-file.
	Files []hotspots.FileStat `json:"files,omitempty"`
	// Dirs is present only with --by-dir.
	Dirs []hotspots.DirStat `json:"dirs,omitempty"`
	// Exts is present only with --by-ext.
	Exts []hotspots.ExtStat `json:"exts,omitempty"`
	// Commits is present only with --by-commit.
	Commits []hotspots.CommitStat `json:"commits,omitempty"`
	// Authors is present only with --by-author.
	Authors []hotspots.AuthorStat `json:"authors,omitempty"`
	Skipped []string              `json:"skipped"`
}

// runHotspots lists the lines of the repository that were rewritten most often.
// It reads local history only, so it works offline and needs no token. With --fail-above the report is
// printed first and the returned error then tells the caller to exit with status 1.
func runHotspots(ctx context.Context, top, cwd string, out io.Writer, o *options, notice func(string, ...any)) error {
	res, err := findHotspots(ctx, top, cwd, o, notice)
	if err != nil {
		return err
	}
	gate := errors.Join(hotspotGate(res.Worst, o.FailAbove), fileGate(res.WorstFile, o.FailFileAbove), commitGate(res.WorstCommit, o.FailCommitAbove))
	if err := printHotspots(out, o, res); err != nil {
		return err
	}
	return gate
}

// hotspotGate returns an error naming the most rewritten line when it was rewritten more than limit times.
// A limit of zero disables the check. It looks at every line run found, not only at the ones listed.
func hotspotGate(worst *hotspots.Hotspot, limit int) error {
	if limit <= 0 || worst == nil || worst.Changes <= limit {
		return nil
	}
	return fmt.Errorf("--fail-above %d: %s was rewritten %s", limit, worst.Describe(), count(worst.Changes, "time", "times"))
}

// fileGate returns an error naming the file whose total rewrites exceed limit. A limit of zero disables the
// check. It looks at every churned file, not only at the ones listed.
func fileGate(worst *hotspots.FileStat, limit int) error {
	if limit <= 0 || worst == nil || worst.Rewrites <= limit {
		return nil
	}
	return fmt.Errorf("--fail-file-above %d: %s has %s in total", limit, worst.File, count(worst.Rewrites, "rewrite", "rewrites"))
}

// commitGate returns an error naming the commit that rewrote more than limit existing lines. A limit of zero
// disables the check. It looks at every commit, not only at the ones listed.
func commitGate(worst *hotspots.CommitStat, limit int) error {
	if limit <= 0 || worst == nil || worst.Lines <= limit {
		return nil
	}
	return fmt.Errorf("--fail-commit-above %d: commit %s %q rewrote %s", limit, shortSHA(worst.SHA), clip(worst.Subject, 60), count(worst.Lines, "existing line", "existing lines"))
}

// findHotspots replays the history and ranks the result.
func findHotspots(ctx context.Context, top, cwd string, o *options, notice func(string, ...any)) (hotspots.Result, error) {
	var paths []string
	for _, p := range o.Targets {
		rel, err := repoPath(top, cwd, p)
		if err != nil {
			return hotspots.Result{}, usagef("%v", err)
		}
		paths = append(paths, rel)
	}
	git := gitx.New(top)
	threads := mirrorThreads(ctx, git, o.hooks)
	hopts := hotspots.Options{Paths: paths, Since: o.SinceTime, Limit: o.Limit, MinChanges: o.MinChanges, Exclude: o.Exclude, Threads: threads, Recent: o.Sort == "recent", DirDepth: o.ByDir, ByExt: o.ByExt, ByCommit: o.ByCommit, ByAuthor: o.ByAuthor, TallyCommits: o.FailCommitAbove > 0}
	if !o.NoIgnoreRevs {
		set, err := ignorerevs.Load(ctx, git, top, o.IgnoreRevsFile)
		if err != nil {
			return hotspots.Result{}, usagef("%v", err)
		}
		if set.Len() > 0 {
			hopts.Ignore = set.Contains
			notice("not counting the commits listed in %s as rewrites", set.Source)
		}
	}
	res, err := hotspots.Find(ctx, git, hopts)
	if err != nil {
		return hotspots.Result{}, err
	}
	if len(res.Skipped) > 0 {
		notice("skipped %d file(s) whose history could not be replayed reliably: %s", len(res.Skipped), strings.Join(res.Skipped, ", "))
	}
	return res, nil
}

// printHotspots writes the report in the format the options ask for.
func printHotspots(out io.Writer, o *options, res hotspots.Result) error {
	var err error
	if o.ByFile || o.ByDir > 0 || o.ByExt || o.ByCommit || o.ByAuthor {
		res.Hotspots = nil
	}
	if o.MinLines > 0 {
		kept := res.Commits[:0:0]
		for _, c := range res.Commits {
			if c.Lines >= o.MinLines {
				kept = append(kept, c)
			}
		}
		res.Commits = kept
	}
	if o.IgnoreRevs {
		return writeIgnoreRevs(out, res.Commits)
	}
	if o.JSON {
		doc := hotspotsJSON{SchemaVersion: 1, Hotspots: res.Hotspots, Skipped: res.Skipped}
		if o.ByFile {
			doc.Files = res.Files
			if doc.Files == nil {
				doc.Files = []hotspots.FileStat{}
			}
		}
		if o.ByDir > 0 {
			doc.Dirs = res.Dirs
			if doc.Dirs == nil {
				doc.Dirs = []hotspots.DirStat{}
			}
		}
		if o.ByExt {
			doc.Exts = res.Exts
			if doc.Exts == nil {
				doc.Exts = []hotspots.ExtStat{}
			}
		}
		if o.ByCommit {
			doc.Commits = res.Commits
			if doc.Commits == nil {
				doc.Commits = []hotspots.CommitStat{}
			}
		}
		if o.ByAuthor {
			doc.Authors = res.Authors
			if doc.Authors == nil {
				doc.Authors = []hotspots.AuthorStat{}
			}
		}
		if doc.Hotspots == nil {
			doc.Hotspots = []hotspots.Hotspot{}
		}
		if doc.Skipped == nil {
			doc.Skipped = []string{}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if o.CSV {
		return csvHotspots(out, o, res)
	}
	if o.Markdown {
		if o.ByAuthor {
			return markdownAuthorStats(out, res.Authors)
		}
		if o.ByCommit {
			return markdownCommitStats(out, res.Commits)
		}
		if o.ByExt {
			return markdownExtStats(out, res.Exts)
		}
		if o.ByDir > 0 {
			return markdownDirStats(out, res.Dirs)
		}
		if o.ByFile {
			return markdownFileStats(out, res.Files)
		}
		return markdownHotspots(out, res.Hotspots)
	}
	if o.ByAuthor {
		return printAuthorStats(out, res.Authors)
	}
	if o.ByCommit {
		return printCommitStats(out, res.Commits)
	}
	if o.ByExt {
		return printExtStats(out, res.Exts)
	}
	if o.ByDir > 0 {
		return printDirStats(out, res.Dirs)
	}
	if o.ByFile {
		return printFileStats(out, res.Files)
	}
	if len(res.Hotspots) == 0 {
		_, err = fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	width := 0
	for _, h := range res.Hotspots {
		width = max(width, len(h.Describe()))
	}
	for _, h := range res.Hotspots {
		text := h.Text
		if r := []rune(text); len(r) > 72 {
			text = string(r[:71]) + "…"
		}
		note := ""
		if h.ReviewThreads > 0 {
			note = fmt.Sprintf("  [%s]", count(h.ReviewThreads, "review thread", "review threads"))
		}
		day := h.LastChanged
		if day == "" {
			day = "----------"
		}
		if _, err := fmt.Fprintf(out, "%3d×  %s  %-*s  %s%s\n", h.Changes, day, width, h.Describe(), text, note); err != nil {
			return err
		}
	}
	return nil
}

// csvHotspots prints the ranking the options select (directories, files or line runs) as CSV with a header row.
// Fields that start with a spreadsheet formula character are prefixed with a quote so opening the file in a
// spreadsheet cannot evaluate repository text as a formula.
func csvHotspots(out io.Writer, o *options, res hotspots.Result) error {
	w := csv.NewWriter(out)
	var rows [][]string
	num := strconv.Itoa
	switch {
	case o.ByAuthor:
		rows = append(rows, []string{"lines", "commits", "files", "name", "email"})
		for _, a := range res.Authors {
			rows = append(rows, []string{num(a.Lines), num(a.Commits), num(a.Files), csvSafe(a.Name), csvSafe(a.Email)})
		}
	case o.ByCommit:
		rows = append(rows, []string{"lines", "files", "date", "sha", "subject"})
		for _, c := range res.Commits {
			rows = append(rows, []string{num(c.Lines), num(c.Files), c.Date, c.SHA, csvSafe(c.Subject)})
		}
	case o.ByExt:
		rows = append(rows, []string{"rewrites", "ext", "files", "lines", "peak"})
		for _, e := range res.Exts {
			rows = append(rows, []string{num(e.Rewrites), csvSafe(e.Ext), num(e.Files), num(e.Lines), num(e.Peak)})
		}
	case o.ByDir > 0:
		rows = append(rows, []string{"rewrites", "dir", "files", "lines", "peak"})
		for _, d := range res.Dirs {
			rows = append(rows, []string{num(d.Rewrites), csvSafe(d.Dir), num(d.Files), num(d.Lines), num(d.Peak)})
		}
	case o.ByFile:
		rows = append(rows, []string{"rewrites", "file", "lines", "peak"})
		for _, f := range res.Files {
			rows = append(rows, []string{num(f.Rewrites), csvSafe(f.File), num(f.Lines), num(f.Peak)})
		}
	default:
		rows = append(rows, []string{"changes", "lastChanged", "file", "start", "end", "reviewThreads", "text"})
		for _, h := range res.Hotspots {
			rows = append(rows, []string{num(h.Changes), h.LastChanged, csvSafe(h.File), num(h.Start), num(h.End), num(h.ReviewThreads), csvSafe(h.Text)})
		}
	}
	if err := w.WriteAll(rows); err != nil {
		return err
	}
	return w.Error()
}

// csvSafe neutralises cells that a spreadsheet would read as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// mdCode renders s as an inline code span that survives backticks and table pipes.
func mdCode(s string) string {
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	s = strings.NewReplacer("|", `\|`, "\n", " ", "\r", " ").Replace(s)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

// markdownHotspots prints the hotspots as a markdown table for issues and pull requests.
func markdownHotspots(out io.Writer, hs []hotspots.Hotspot) error {
	if len(hs) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	withThreads := false
	for _, h := range hs {
		withThreads = withThreads || h.ReviewThreads > 0
	}
	var b strings.Builder
	b.WriteString("| Rewrites | Last changed | Location | Line |")
	if withThreads {
		b.WriteString(" Review threads |")
	}
	b.WriteString("\n| ---: | --- | --- | --- |")
	if withThreads {
		b.WriteString(" ---: |")
	}
	b.WriteString("\n")
	for _, h := range hs {
		text := h.Text
		if r := []rune(text); len(r) > 72 {
			text = string(r[:71]) + "…"
		}
		day := h.LastChanged
		if day == "" {
			day = "–"
		}
		fmt.Fprintf(&b, "| %d× | %s | %s | %s |", h.Changes, day, mdCode(h.Describe()), mdCode(text))
		if withThreads {
			fmt.Fprintf(&b, " %d |", h.ReviewThreads)
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// markdownFileStats prints the file ranking as a markdown table.
func markdownFileStats(out io.Writer, files []hotspots.FileStat) error {
	if len(files) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	var b strings.Builder
	b.WriteString("| Rewrites | File | Lines | Peak |\n| ---: | --- | ---: | ---: |\n")
	for _, f := range files {
		fmt.Fprintf(&b, "| %d | %s | %d | %d× |\n", f.Rewrites, mdCode(f.File), f.Lines, f.Peak)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// markdownDirStats prints the directory ranking as a markdown table.
func markdownDirStats(out io.Writer, dirs []hotspots.DirStat) error {
	if len(dirs) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	var b strings.Builder
	b.WriteString("| Rewrites | Directory | Files | Lines | Peak |\n| ---: | --- | ---: | ---: | ---: |\n")
	for _, d := range dirs {
		fmt.Fprintf(&b, "| %d | %s | %d | %d | %d× |\n", d.Rewrites, mdCode(d.Dir), d.Files, d.Lines, d.Peak)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// markdownExtStats prints the extension ranking as a markdown table.
func markdownExtStats(out io.Writer, exts []hotspots.ExtStat) error {
	if len(exts) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	var b strings.Builder
	b.WriteString("| Rewrites | Extension | Files | Lines | Peak |\n| ---: | --- | ---: | ---: | ---: |\n")
	for _, e := range exts {
		fmt.Fprintf(&b, "| %d | %s | %d | %d | %d× |\n", e.Rewrites, mdCode(e.Ext), e.Files, e.Lines, e.Peak)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// shortSHA abbreviates a commit hash for display.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// clip shortens s to at most n runes, ending with an ellipsis when it was cut.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// writeIgnoreRevs prints the commits as a file for blame.ignoreRevsFile: one full hash per line, each
// preceded by a comment naming the commit, so the output can be appended to .git-blame-ignore-revs.
func writeIgnoreRevs(out io.Writer, commits []hotspots.CommitStat) error {
	if len(commits) == 0 {
		_, err := fmt.Fprintln(out, "# No commit rewrote enough existing lines.")
		return err
	}
	var b strings.Builder
	for _, c := range commits {
		day := c.Date
		if day == "" {
			day = "unknown date"
		}
		fmt.Fprintf(&b, "# %s %s (%s in %s)\n%s\n", day, strings.NewReplacer("\r", " ", "\n", " ").Replace(c.Subject), count(c.Lines, "line", "lines"), count(c.Files, "file", "files"), c.SHA)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// printCommitStats lists the commits that rewrote the most lines, one per line.
func printCommitStats(out io.Writer, commits []hotspots.CommitStat) error {
	if len(commits) == 0 {
		_, err := fmt.Fprintln(out, "No commit has rewritten existing lines.")
		return err
	}
	for _, c := range commits {
		day := c.Date
		if day == "" {
			day = "----------"
		}
		if _, err := fmt.Fprintf(out, "%6d  %s  %s  %s  (%s)\n", c.Lines, day, shortSHA(c.SHA), clip(c.Subject, 72), count(c.Files, "file", "files")); err != nil {
			return err
		}
	}
	return nil
}

// markdownCommitStats prints the commit ranking as a markdown table.
func markdownCommitStats(out io.Writer, commits []hotspots.CommitStat) error {
	if len(commits) == 0 {
		_, err := fmt.Fprintln(out, "No commit has rewritten existing lines.")
		return err
	}
	var b strings.Builder
	b.WriteString("| Lines rewritten | Files | Date | Commit | Subject |\n| ---: | ---: | --- | --- | --- |\n")
	for _, c := range commits {
		day := c.Date
		if day == "" {
			day = "–"
		}
		fmt.Fprintf(&b, "| %d | %d | %s | %s | %s |\n", c.Lines, c.Files, day, mdCode(shortSHA(c.SHA)), strings.NewReplacer("|", `\|`, "\n", " ").Replace(clip(c.Subject, 72)))
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// authorLabel shows an author as `Name <email>`, or just the name when git has no email for them.
func authorLabel(a hotspots.AuthorStat) string {
	if a.Email == "" {
		return a.Name
	}
	return a.Name + " <" + a.Email + ">"
}

// printAuthorStats lists the authors who rewrote the most existing lines, one per line.
func printAuthorStats(out io.Writer, authors []hotspots.AuthorStat) error {
	if len(authors) == 0 {
		_, err := fmt.Fprintln(out, "No commit has rewritten existing lines.")
		return err
	}
	for _, a := range authors {
		if _, err := fmt.Fprintf(out, "%6d  %s  (%s, %s)\n", a.Lines, authorLabel(a), count(a.Commits, "commit", "commits"), count(a.Files, "file", "files")); err != nil {
			return err
		}
	}
	return nil
}

// markdownAuthorStats prints the author ranking as a markdown table.
func markdownAuthorStats(out io.Writer, authors []hotspots.AuthorStat) error {
	if len(authors) == 0 {
		_, err := fmt.Fprintln(out, "No commit has rewritten existing lines.")
		return err
	}
	var b strings.Builder
	b.WriteString("| Lines rewritten | Commits | Files | Author |\n| ---: | ---: | ---: | --- |\n")
	for _, a := range authors {
		fmt.Fprintf(&b, "| %d | %d | %d | %s |\n", a.Lines, a.Commits, a.Files, mdCode(authorLabel(a)))
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// printExtStats lists the most rewritten file extensions, one per line.
func printExtStats(out io.Writer, exts []hotspots.ExtStat) error {
	if len(exts) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	width := 0
	for _, e := range exts {
		width = max(width, len(e.Ext))
	}
	for _, e := range exts {
		if _, err := fmt.Fprintf(out, "%5d  %-*s  %s, %s, peak %d×\n", e.Rewrites, width, e.Ext, count(e.Files, "file", "files"), count(e.Lines, "line", "lines"), e.Peak); err != nil {
			return err
		}
	}
	return nil
}

// printDirStats lists the most rewritten directories, one per line.
func printDirStats(out io.Writer, dirs []hotspots.DirStat) error {
	if len(dirs) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	width := 0
	for _, d := range dirs {
		width = max(width, len(d.Dir))
	}
	for _, d := range dirs {
		if _, err := fmt.Fprintf(out, "%5d  %-*s  %s, %s, peak %d×\n", d.Rewrites, width, d.Dir, count(d.Files, "file", "files"), count(d.Lines, "line", "lines"), d.Peak); err != nil {
			return err
		}
	}
	return nil
}

// printFileStats lists the most rewritten files, one per line.
func printFileStats(out io.Writer, files []hotspots.FileStat) error {
	if len(files) == 0 {
		_, err := fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	width := 0
	for _, f := range files {
		width = max(width, len(f.File))
	}
	for _, f := range files {
		if _, err := fmt.Fprintf(out, "%5d  %-*s  %s, peak %d×\n", f.Rewrites, width, f.File, count(f.Lines, "line", "lines"), f.Peak); err != nil {
			return err
		}
	}
	return nil
}

// mirrorThreads returns the review threads of the offline mirror, if one was synced, as hotspot weights.
func mirrorThreads(ctx context.Context, g *gitx.Client, hooks *forgeHooks) []hotspots.Thread {
	var getenv func(string) string
	if hooks != nil {
		getenv = hooks.getenv
	}
	om, err := openMirrorStore(ctx, g, getenv)
	if err != nil {
		return nil
	}
	if _, ok, err := om.store.Meta(); err != nil || !ok {
		return nil
	}
	stored, err := om.store.ReviewThreads()
	if err != nil {
		return nil
	}
	out := make([]hotspots.Thread, len(stored))
	for i, t := range stored {
		out[i] = hotspots.Thread{File: t.Path, Start: t.Start, End: t.End}
	}
	return out
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
