package hotspots

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/arinjaysaxena/git-why/internal/gitx"
)

// Options controls a hotspot search.
type Options struct {
	// Paths restricts the search to these pathspecs; empty means the whole repository.
	Paths []string
	// Since ignores revisions made before this time; zero counts all history.
	Since time.Time
	// Limit is the maximum number of hotspots returned; values below 1 mean 20.
	Limit int
	// Threads are review threads to count against each hotspot (see Thread).
	Threads []Thread
	// Exclude drops files matching these git pathspec patterns (for example
	// "vendor", "*.lock" or "docs/generated/*"); a plain directory name excludes
	// everything below it.
	Exclude []string
	// MinChanges is the smallest revision count worth reporting; below 2 means 2.
	MinChanges int
	// Ignore, when set, names commits (by full SHA) that add no revision to the
	// lines they touch, such as bulk reformatting.
	Ignore func(sha string) bool
	// Recent orders the line runs by the date they were last rewritten, newest first, instead of by
	// revision count. Revision count, review threads and position then break ties. It does not affect
	// the file ranking.
	Recent bool
	// DirDepth, when above zero, also totals the file ranking per directory, cut to this many path
	// segments (Result.Dirs). Files at the top level are grouped under ".".
	DirDepth int
	// ByExt also totals the file ranking per file extension (Result.Exts).
	ByExt bool
	// ByCommit also ranks the commits that rewrote the most lines (Result.Commits).
	ByCommit bool
	// TallyCommits finds the commit that rewrote the most lines (Result.WorstCommit) without ranking them all;
	// ByCommit and ByAuthor imply it.
	TallyCommits bool
	// ByAuthor also ranks the authors of the rewriting commits (Result.Authors).
	ByAuthor bool
}

// Hotspot is a run of adjacent lines that share a revision count.
type Hotspot struct {
	File    string `json:"file"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Changes int    `json:"changes"`
	// Text is the first non-blank line of the run, trimmed.
	Text string `json:"text"`
	// LastChanged is the UTC date (YYYY-MM-DD) of the newest commit that rewrote any line of the run.
	LastChanged string `json:"lastChanged,omitempty"`
	// ReviewThreads is how many of Options.Threads sit on these lines. Zero (and omitted from JSON) without threads.
	ReviewThreads int `json:"reviewThreads,omitempty"`
}

// FileStat summarises the churn of one file.
type FileStat struct {
	File string `json:"file"`
	// Lines is how many meaningful lines were rewritten at least MinChanges times.
	Lines int `json:"lines"`
	// Rewrites is the total number of rewrites over all meaningful lines of the file.
	Rewrites int `json:"rewrites"`
	// Peak is the highest revision count of any meaningful line.
	Peak int `json:"peak"`
}

// DirStat summarises the churn of the files under one directory.
type DirStat struct {
	// Dir is the directory cut to the requested depth, with forward slashes; "." holds top-level files.
	Dir string `json:"dir"`
	// Files is how many files under Dir have at least one line rewritten MinChanges times.
	Files int `json:"files"`
	// Lines, Rewrites and Peak total or maximise the FileStat values of those files.
	Lines    int `json:"lines"`
	Rewrites int `json:"rewrites"`
	Peak     int `json:"peak"`
}

// GroupByDir totals files per directory of at most depth segments (a file's own name never counts as a
// segment, so a/b/c.go at depth 1 is "a" and at depth 5 is "a/b"). The result is ranked like the file
// ranking: by rewrites, then peak, then name.
func GroupByDir(files []FileStat, depth int) []DirStat {
	if depth < 1 {
		depth = 1
	}
	byDir := map[string]*DirStat{}
	for _, f := range files {
		parts := strings.Split(f.File, "/")
		parts = parts[:len(parts)-1]
		if len(parts) > depth {
			parts = parts[:depth]
		}
		dir := "."
		if len(parts) > 0 {
			dir = strings.Join(parts, "/")
		}
		d := byDir[dir]
		if d == nil {
			d = &DirStat{Dir: dir}
			byDir[dir] = d
		}
		d.Files++
		d.Lines += f.Lines
		d.Rewrites += f.Rewrites
		d.Peak = max(d.Peak, f.Peak)
	}
	out := make([]DirStat, 0, len(byDir))
	for _, d := range byDir {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Rewrites != b.Rewrites {
			return a.Rewrites > b.Rewrites
		}
		if a.Peak != b.Peak {
			return a.Peak > b.Peak
		}
		return a.Dir < b.Dir
	})
	return out
}

// ExtStat summarises the churn of every file with one extension.
type ExtStat struct {
	// Ext is the lower-case extension including the dot (".go"); "(none)" holds files without one, such as
	// Makefile or .gitignore.
	Ext   string `json:"ext"`
	Files int    `json:"files"`
	// Lines, Rewrites and Peak total or maximise the FileStat values of those files.
	Lines    int `json:"lines"`
	Rewrites int `json:"rewrites"`
	Peak     int `json:"peak"`
}

// NoExt is the ExtStat.Ext of files that have no extension.
const NoExt = "(none)"

// extOf returns the lower-case extension of a slash-separated path. A leading dot of the base name is part of
// the name (".gitignore" has no extension) and so is a trailing one ("a." has none).
func extOf(file string) string {
	base := file[strings.LastIndex(file, "/")+1:]
	i := strings.LastIndex(base, ".")
	if i <= 0 || i == len(base)-1 {
		return NoExt
	}
	return strings.ToLower(base[i:])
}

// GroupByExt totals files per extension, ranked like the file ranking: by rewrites, then peak, then name.
func GroupByExt(files []FileStat) []ExtStat {
	byExt := map[string]*ExtStat{}
	for _, f := range files {
		ext := extOf(f.File)
		e := byExt[ext]
		if e == nil {
			e = &ExtStat{Ext: ext}
			byExt[ext] = e
		}
		e.Files++
		e.Lines += f.Lines
		e.Rewrites += f.Rewrites
		e.Peak = max(e.Peak, f.Peak)
	}
	out := make([]ExtStat, 0, len(byExt))
	for _, e := range byExt {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Rewrites != b.Rewrites {
			return a.Rewrites > b.Rewrites
		}
		if a.Peak != b.Peak {
			return a.Peak > b.Peak
		}
		return a.Ext < b.Ext
	})
	return out
}

// CommitStat summarises how much existing code one commit rewrote.
type CommitStat struct {
	// SHA is the full commit hash.
	SHA string `json:"sha"`
	// Date is the UTC commit date (YYYY-MM-DD), empty when unknown.
	Date string `json:"date,omitempty"`
	// Subject is the first line of the commit message.
	Subject string `json:"subject,omitempty"`
	// Lines is how many lines the commit wrote in place of existing lines; Files is how many files that touched.
	Lines int `json:"lines"`
	Files int `json:"files"`
}

// rankCommits orders commit tallies by lines rewritten, then files, then hash.
func rankCommits(lines map[string]int, files map[string]map[string]struct{}) []CommitStat {
	out := make([]CommitStat, 0, len(lines))
	for sha, n := range lines {
		out = append(out, CommitStat{SHA: sha, Lines: n, Files: len(files[sha])})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Lines != b.Lines {
			return a.Lines > b.Lines
		}
		if a.Files != b.Files {
			return a.Files > b.Files
		}
		return a.SHA < b.SHA
	})
	return out
}

// describeCommits fills Date and Subject of the given commits from one `git log --no-walk` call.
func describeCommits(ctx context.Context, git *gitx.Client, cs []CommitStat) error {
	if len(cs) == 0 {
		return nil
	}
	args := []string{"log", "--no-walk=unsorted", "--format=%H%x00%ct%x00%s"}
	for _, c := range cs {
		args = append(args, c.SHA)
	}
	out, err := git.Run(ctx, args...)
	if err != nil {
		return err
	}
	bySHA := map[string]int{}
	for i, c := range cs {
		bySHA[c.SHA] = i
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\x00", 3)
		if len(parts) != 3 {
			continue
		}
		i, ok := bySHA[parts[0]]
		if !ok {
			continue
		}
		if ts, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			cs[i].Date = formatDay(ts)
		}
		cs[i].Subject = parts[2]
	}
	return nil
}

// AuthorStat summarises how much existing code one author rewrote.
type AuthorStat struct {
	// Name and Email identify the author as git shows them (after .mailmap); authors are told apart by
	// lower-cased email, falling back to the lower-cased name when there is none.
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	// Lines is how many lines the author wrote in place of existing lines, across Commits commits and Files files.
	Lines   int `json:"lines"`
	Commits int `json:"commits"`
	Files   int `json:"files"`
}

// authorKey is the identity under which an author's commits are totalled.
func authorKey(name, email string) string {
	if email != "" {
		return strings.ToLower(email)
	}
	return strings.ToLower(name)
}

// commitAuthors maps every first-parent commit of HEAD to its author (honouring .mailmap), in one git call.
func commitAuthors(ctx context.Context, git *gitx.Client) (map[string][2]string, error) {
	out, err := git.Run(ctx, "log", "--first-parent", "--format=%H%x00%aN%x00%aE", "HEAD")
	if err != nil {
		return nil, err
	}
	authors := map[string][2]string{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\x00", 3)
		if len(parts) == 3 {
			authors[parts[0]] = [2]string{parts[1], parts[2]}
		}
	}
	return authors, nil
}

// rankAuthors totals the per-commit tallies by author and orders them by lines rewritten, then commits, files and
// name. Commits whose author is unknown are left out. When one identity appears under several names, the name of
// the commit that rewrote the most lines is shown.
func rankAuthors(lines map[string]int, files map[string]map[string]struct{}, authors map[string][2]string) []AuthorStat {
	type acc struct {
		stat    AuthorStat
		files   map[string]struct{}
		bestFor int
	}
	byKey := map[string]*acc{}
	shas := make([]string, 0, len(lines))
	for sha := range lines {
		shas = append(shas, sha)
	}
	sort.Strings(shas) // a deterministic display name when an identity has several
	for _, sha := range shas {
		who, ok := authors[sha]
		if !ok {
			continue
		}
		k := authorKey(who[0], who[1])
		a := byKey[k]
		if a == nil {
			a = &acc{files: map[string]struct{}{}}
			a.stat.Name, a.stat.Email = who[0], who[1]
			byKey[k] = a
		}
		if lines[sha] > a.bestFor {
			a.bestFor = lines[sha]
			a.stat.Name, a.stat.Email = who[0], who[1]
		}
		a.stat.Lines += lines[sha]
		a.stat.Commits++
		for f := range files[sha] {
			a.files[f] = struct{}{}
		}
	}
	out := make([]AuthorStat, 0, len(byKey))
	for _, a := range byKey {
		a.stat.Files = len(a.files)
		out = append(out, a.stat)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Lines != b.Lines {
			return a.Lines > b.Lines
		}
		if a.Commits != b.Commits {
			return a.Commits > b.Commits
		}
		if a.Files != b.Files {
			return a.Files > b.Files
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Email < b.Email
	})
	return out
}

// Thread is a review thread anchored on lines Start to End (1-based, inclusive) of File.
type Thread struct {
	File       string
	Start, End int
}

// countThreads returns how many threads overlap h.
func countThreads(h Hotspot, threads []Thread) int {
	n := 0
	for _, t := range threads {
		if t.File == h.File && t.Start <= h.End && t.End >= h.Start {
			n++
		}
	}
	return n
}

// Result is the outcome of a search.
type Result struct {
	Hotspots []Hotspot
	// Files ranks every churned file by total rewrites, most first, limited like Hotspots.
	Files []FileStat
	// Worst is the run with the most revisions of all runs found, before Limit and ordering by recency are
	// applied; nil when there is none.
	Worst *Hotspot
	// WorstFile is the file with the most total rewrites of all churned files, before Limit is applied; nil when
	// there is none.
	WorstFile *FileStat
	// Dirs ranks directories by total rewrites when Options.DirDepth is set, limited like Hotspots.
	Dirs []DirStat
	// Exts ranks file extensions by total rewrites when Options.ByExt is set, limited like Hotspots.
	Exts []ExtStat
	// Commits ranks commits by the lines they rewrote when Options.ByCommit is set, limited like Hotspots.
	Commits []CommitStat
	// WorstCommit is the commit that rewrote the most existing lines, before Limit is applied; nil when none did or
	// when no commit tally was requested.
	WorstCommit *CommitStat
	// Authors ranks authors by the lines they rewrote when Options.ByAuthor is set, limited like Hotspots.
	Authors []AuthorStat
	// Skipped lists files whose replayed line count disagreed with HEAD
	// (unusual encodings or line endings) and so could not be trusted.
	Skipped []string
}

const logFormat = "--format=%x00commit %H %ct"

// Find replays the first-parent history of HEAD and returns the lines that
// were rewritten most often, most-changed first.
func Find(ctx context.Context, git *gitx.Client, o Options) (Result, error) {
	if o.Limit < 1 {
		o.Limit = 20
	}
	if o.MinChanges < 2 {
		o.MinChanges = 2
	}
	args := []string{
		"-c", "core.quotepath=off", "log", "--first-parent", "-m", "--reverse",
		"--patch", "--unified=0", "--find-renames", "--no-color", "--no-ext-diff", "--no-textconv",
		logFormat, "HEAD", "--",
	}
	args = append(args, o.Paths...)
	for _, pat := range o.Exclude {
		if strings.TrimSpace(pat) == "" {
			return Result{}, fmt.Errorf("hotspots: empty exclude pattern")
		}
		args = append(args, ":(exclude)"+pat)
	}
	out, err := git.Run(ctx, args...)
	if err != nil {
		return Result{}, err
	}
	ropts := ReplayOptions{Since: o.Since, Ignore: o.Ignore}
	commitLines := map[string]int{}
	commitFiles := map[string]map[string]struct{}{}
	if o.ByCommit || o.ByAuthor || o.TallyCommits {
		ropts.Rewrites = func(sha, file string, n int) {
			commitLines[sha] += n
			if commitFiles[sha] == nil {
				commitFiles[sha] = map[string]struct{}{}
			}
			commitFiles[sha][file] = struct{}{}
		}
	}
	counts, stamps, err := ReplayWith(strings.NewReader(out), ropts)
	if err != nil {
		return Result{}, err
	}

	files := make([]string, 0, len(counts))
	for f := range counts {
		files = append(files, f)
	}
	sort.Strings(files)

	var res Result
	for _, f := range files {
		lines := counts[f]
		if peak(lines) < o.MinChanges {
			continue
		}
		body, err := git.ShowFile(ctx, "HEAD", f)
		if err != nil {
			continue // not in HEAD (deleted by a later commit outside the first-parent view)
		}
		text := splitLines(body)
		if len(text) != len(lines) {
			res.Skipped = append(res.Skipped, f)
			continue
		}
		res.Hotspots = append(res.Hotspots, runs(f, lines, text, stamps[f], o.MinChanges)...)
		if st := fileStat(f, lines, text, o.MinChanges); st.Lines > 0 {
			res.Files = append(res.Files, st)
		}
	}
	sort.SliceStable(res.Files, func(i, j int) bool {
		a, b := res.Files[i], res.Files[j]
		if a.Rewrites != b.Rewrites {
			return a.Rewrites > b.Rewrites
		}
		if a.Peak != b.Peak {
			return a.Peak > b.Peak
		}
		return a.File < b.File
	})
	if len(res.Files) > 0 {
		worst := res.Files[0] // Files is already ranked, so the first entry has the most rewrites
		res.WorstFile = &worst
	}
	if o.DirDepth > 0 {
		res.Dirs = GroupByDir(res.Files, o.DirDepth)
		if len(res.Dirs) > o.Limit {
			res.Dirs = res.Dirs[:o.Limit]
		}
	}
	if o.ByExt {
		res.Exts = GroupByExt(res.Files)
		if len(res.Exts) > o.Limit {
			res.Exts = res.Exts[:o.Limit]
		}
	}
	if o.TallyCommits || o.ByCommit {
		if all := rankCommits(commitLines, commitFiles); len(all) > 0 {
			worst := all[:1]
			if err := describeCommits(ctx, git, worst); err != nil {
				return Result{}, err
			}
			res.WorstCommit = &worst[0]
		}
	}
	if o.ByAuthor {
		authors, err := commitAuthors(ctx, git)
		if err != nil {
			return Result{}, err
		}
		res.Authors = rankAuthors(commitLines, commitFiles, authors)
		if len(res.Authors) > o.Limit {
			res.Authors = res.Authors[:o.Limit]
		}
	}
	if o.ByCommit {
		res.Commits = rankCommits(commitLines, commitFiles)
		if len(res.Commits) > o.Limit {
			res.Commits = res.Commits[:o.Limit]
		}
		if err := describeCommits(ctx, git, res.Commits); err != nil {
			return Result{}, err
		}
	}
	if len(res.Files) > o.Limit {
		res.Files = res.Files[:o.Limit]
	}
	if len(o.Threads) > 0 {
		for i := range res.Hotspots {
			res.Hotspots[i].ReviewThreads = countThreads(res.Hotspots[i], o.Threads)
		}
	}
	sort.SliceStable(res.Hotspots, func(i, j int) bool {
		a, b := res.Hotspots[i], res.Hotspots[j]
		if o.Recent && a.LastChanged != b.LastChanged {
			// ISO dates compare chronologically; an unknown date sorts after every known one.
			if a.LastChanged == "" || b.LastChanged == "" {
				return b.LastChanged == ""
			}
			return a.LastChanged > b.LastChanged
		}
		if a.Changes != b.Changes {
			return a.Changes > b.Changes
		}
		if a.ReviewThreads != b.ReviewThreads {
			return a.ReviewThreads > b.ReviewThreads
		}
		if la, lb := a.End-a.Start, b.End-b.Start; la != lb {
			return la > lb
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Start < b.Start
	})
	if len(res.Hotspots) > 0 {
		worst := res.Hotspots[0]
		for _, h := range res.Hotspots[1:] {
			if h.Changes > worst.Changes {
				worst = h
			}
		}
		res.Worst = &worst
	}
	if len(res.Hotspots) > o.Limit {
		res.Hotspots = res.Hotspots[:o.Limit]
	}
	return res, nil
}

// fileStat totals the churn of the meaningful lines of one file. A line's
// rewrites are its revision count minus one: the first revision is its creation.
func fileStat(file string, counts []int, text []string, floor int) FileStat {
	st := FileStat{File: file}
	for i, c := range counts {
		if c < floor || trivial(text[i]) {
			continue
		}
		st.Lines++
		st.Rewrites += c - 1
		st.Peak = max(st.Peak, c)
	}
	return st
}

func peak(lines []int) int {
	m := 0
	for _, v := range lines {
		m = max(m, v)
	}
	return m
}

func splitLines(body string) []string {
	if body == "" {
		return nil
	}
	body = strings.TrimSuffix(body, "\n")
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\r"), "\n")
}

// runs groups adjacent lines with equal counts, skipping lines that carry no
// meaning on their own (blank lines and lone braces or punctuation).
// stamps holds each line's last-rewrite time and may be shorter than counts.
func runs(file string, counts []int, text []string, stamps []int64, floor int) []Hotspot {
	var out []Hotspot
	var cur *Hotspot
	var newest int64
	flush := func() {
		if cur != nil {
			cur.LastChanged = formatDay(newest)
			out = append(out, *cur)
			cur = nil
		}
	}
	for i, c := range counts {
		if c < floor || trivial(text[i]) {
			flush()
			continue
		}
		var ts int64
		if i < len(stamps) {
			ts = stamps[i]
		}
		if cur != nil && cur.Changes == c && cur.End == i {
			cur.End = i + 1
			newest = max(newest, ts)
			continue
		}
		flush()
		newest = ts
		cur = &Hotspot{File: file, Start: i + 1, End: i + 1, Changes: c, Text: strings.TrimSpace(text[i])}
	}
	flush()
	return out
}

// formatDay renders Unix seconds as a UTC date, or "" for an unknown time.
func formatDay(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).UTC().Format("2006-01-02")
}

func trivial(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// Describe formats a hotspot as "file:start-end".
func (h Hotspot) Describe() string {
	if h.Start == h.End {
		return fmt.Sprintf("%s:%d", h.File, h.Start)
	}
	return fmt.Sprintf("%s:%d-%d", h.File, h.Start, h.End)
}
