// Package hotspots finds the lines of a repository that were rewritten most
// often. It replays the first-parent history as a stream of zero-context
// patches while keeping a revision counter per line, so a line's count is the
// number of commits that produced the chain of versions ending in today's text.
package hotspots

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Counts maps each tracked path to the revision count of every line of the
// file as it stands after the last replayed commit.
type Counts map[string][]int

// commitMark prefixes the header line git prints for each commit; the NUL
// byte cannot appear in a patch, so it never collides with file content.
const commitMark = "\x00commit "

// Replay reads `git log -p -U0` output produced with the format
// "%x00commit %H %ct" and applies every patch to a fresh Counts. Commits older
// than since add no revision (their lines still exist and keep position), so
// the counts describe churn inside the window only. A zero since counts all.
func Replay(r io.Reader, since time.Time) (Counts, error) {
	counts, _, err := ReplayStamped(r, since)
	return counts, err
}

// Stamps maps each tracked path to the commit time (Unix seconds) of the last
// commit that rewrote every line, parallel to Counts.
type Stamps map[string][]int64

// ReplayStamped is Replay that also records when each line was last rewritten.
func ReplayStamped(r io.Reader, since time.Time) (Counts, Stamps, error) {
	return ReplayWith(r, ReplayOptions{Since: since})
}

// ReplayOptions tune ReplayWith.
type ReplayOptions struct {
	// Since adds no revision for commits older than this; zero counts all.
	Since time.Time
	// Ignore, when set, is asked for each commit's full SHA. Commits it accepts
	// (bulk reformatting, mass renames) still move lines around but add no
	// revision and do not become a line's last-changed time.
	Ignore func(sha string) bool
	// Rewrites, when set, is called for every hunk that replaces existing lines (not for pure additions or
	// deletions) in a commit that counts: sha, the file's path and the number of lines the hunk wrote.
	Rewrites func(sha, file string, lines int)
}

// ReplayWith is ReplayStamped with options.
func ReplayWith(r io.Reader, opt ReplayOptions) (Counts, Stamps, error) {
	since := opt.Since
	counts := Counts{}
	stamps := Stamps{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	var (
		weight       = 1
		commitTime   int64
		commitSHA    string
		ignored      bool
		oldPath      string
		newPath      string
		renameFrom   string
		isNew, isDel bool
		oldLeft      int
		newLeft      int
	)
	for sc.Scan() {
		line := sc.Text()
		if oldLeft > 0 || newLeft > 0 {
			switch {
			case strings.HasPrefix(line, "-"):
				oldLeft--
			case strings.HasPrefix(line, "+"):
				newLeft--
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, commitMark):
			f := strings.Fields(strings.TrimPrefix(line, commitMark))
			if len(f) != 2 {
				return nil, nil, fmt.Errorf("malformed commit header %q", line)
			}
			ts, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("malformed commit time in %q: %w", line, err)
			}
			commitTime = ts
			commitSHA = f[0]
			weight = 1
			if !since.IsZero() && time.Unix(ts, 0).Before(since) {
				weight = 0
			}
			ignored = opt.Ignore != nil && opt.Ignore(f[0])
			if ignored {
				weight = 0
			}
			oldPath, newPath, isNew, isDel = "", "", false, false
		case strings.HasPrefix(line, "diff --git "):
			oldPath, newPath, isNew, isDel = "", "", false, false
		case strings.HasPrefix(line, "rename from "):
			renameFrom = strings.TrimPrefix(line, "rename from ")
		case strings.HasPrefix(line, "rename to "):
			to := strings.TrimPrefix(line, "rename to ")
			if c, ok := counts[renameFrom]; ok && renameFrom != "" {
				counts[to] = c
				delete(counts, renameFrom)
				stamps[to] = stamps[renameFrom]
				delete(stamps, renameFrom)
			}
			renameFrom = ""
		case strings.HasPrefix(line, "new file mode"):
			isNew = true
		case strings.HasPrefix(line, "deleted file mode"):
			isDel = true
		case strings.HasPrefix(line, "--- "):
			oldPath = stripSide(strings.TrimPrefix(line, "--- "), "a/")
		case strings.HasPrefix(line, "+++ "):
			newPath = stripSide(strings.TrimPrefix(line, "+++ "), "b/")
			if isDel && oldPath != "" {
				delete(counts, oldPath)
				delete(stamps, oldPath)
			}
			if isNew && newPath != "" {
				counts[newPath] = nil
				stamps[newPath] = nil
			}
		case strings.HasPrefix(line, "@@ "):
			path := newPath
			if path == "" {
				path = oldPath
			}
			if path == "" || isDel {
				continue
			}
			_, b, c, d, err := parseHunkHeader(line)
			if err != nil {
				return nil, nil, err
			}
			if opt.Rewrites != nil && weight > 0 && b > 0 && d > 0 {
				opt.Rewrites(commitSHA, path, d)
			}
			counts[path] = applyHunk(counts[path], c, b, d, weight)
			if ignored {
				stamps[path] = applyStampKeeping(stamps[path], c, b, d)
			} else {
				stamps[path] = applyStamp(stamps[path], c, b, d, commitTime)
			}
			oldLeft, newLeft = b, d
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, fmt.Errorf("reading history: %w", err)
	}
	return counts, stamps, nil
}

// stripSide removes the a/ or b/ prefix git adds; "/dev/null" and quoted
// (unusual) names yield "" so they are never tracked.
func stripSide(s, prefix string) string {
	if strings.HasPrefix(s, "\"") || s == "/dev/null" {
		return ""
	}
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimPrefix(s, prefix)
}

// parseHunkHeader reads "@@ -a[,b] +c[,d] @@" and returns a, b, c, d.
func parseHunkHeader(line string) (a, b, c, d int, err error) {
	rest := strings.TrimPrefix(line, "@@ ")
	end := strings.Index(rest, " @@")
	if end < 0 {
		return 0, 0, 0, 0, fmt.Errorf("malformed hunk header %q", line)
	}
	parts := strings.Fields(rest[:end])
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "-") || !strings.HasPrefix(parts[1], "+") {
		return 0, 0, 0, 0, fmt.Errorf("malformed hunk header %q", line)
	}
	if a, b, err = parseRange(parts[0][1:]); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("hunk header %q: %w", line, err)
	}
	if c, d, err = parseRange(parts[1][1:]); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("hunk header %q: %w", line, err)
	}
	return a, b, c, d, nil
}

func parseRange(s string) (start, n int, err error) {
	n = 1
	startS, nS, ok := strings.Cut(s, ",")
	if start, err = strconv.Atoi(startS); err != nil {
		return 0, 0, err
	}
	if ok {
		if n, err = strconv.Atoi(nS); err != nil {
			return 0, 0, err
		}
	}
	return start, n, nil
}

// applyHunk replaces b old lines with d new lines. c is the hunk's start in
// new-file coordinates, which equals the current slice index of the old lines
// because earlier hunks of the same file are already applied. New lines
// inherit the highest count among the lines they replace plus weight.
func applyHunk(lines []int, c, b, d, weight int) []int {
	idx := c - 1
	if d == 0 {
		idx = c // pure deletion: c is the line before the removed ones
	}
	if idx < 0 {
		idx = 0
	}
	for len(lines) < idx+b {
		lines = append(lines, 0)
	}
	base := 0
	for _, v := range lines[idx : idx+b] {
		base = max(base, v)
	}
	if b == d { // same size: overwrite in place, no reallocation
		for i := idx; i < idx+d; i++ {
			lines[i] = base + weight
		}
		return lines
	}
	repl := make([]int, d)
	for i := range repl {
		repl[i] = base + weight
	}
	return slices.Replace(lines, idx, idx+b, repl...)
}

// applyStamp mirrors applyHunk for the last-rewrite times: the d new lines all
// carry the time of the commit that wrote them.
func applyStamp(stamps []int64, c, b, d int, ts int64) []int64 {
	idx := c - 1
	if d == 0 {
		idx = c
	}
	if idx < 0 {
		idx = 0
	}
	for len(stamps) < idx+b {
		stamps = append(stamps, 0)
	}
	repl := make([]int64, d)
	for i := range repl {
		repl[i] = ts
	}
	return slices.Replace(stamps, idx, idx+b, repl...)
}

// applyStampKeeping is applyStamp for an ignored commit: the d new lines keep
// the newest time among the b lines they replace (zero when none existed).
func applyStampKeeping(stamps []int64, c, b, d int) []int64 {
	idx := c - 1
	if d == 0 {
		idx = c
	}
	if idx < 0 {
		idx = 0
	}
	for len(stamps) < idx+b {
		stamps = append(stamps, 0)
	}
	var newest int64
	for _, v := range stamps[idx : idx+b] {
		newest = max(newest, v)
	}
	repl := make([]int64, d)
	for i := range repl {
		repl[i] = newest
	}
	return slices.Replace(stamps, idx, idx+b, repl...)
}
