// Package prdiff reads the diff of a pull request and decides which changed
// regions are worth explaining: the old-side lines that the pull request
// rewrites or removes, minus lockfiles, generated files and whitespace churn.
package prdiff

import (
	"fmt"
	"strconv"
	"strings"
)

// Status is how a file changed.
type Status int

const (
	Modified Status = iota
	Added
	Deleted
	Renamed
)

func (s Status) String() string {
	switch s {
	case Added:
		return "added"
	case Deleted:
		return "deleted"
	case Renamed:
		return "renamed"
	default:
		return "modified"
	}
}

// Hunk is one diff hunk of a file. Line numbers are 1-based; a zero length
// means the hunk touches no lines on that side (a pure insertion or deletion).
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	Added, Removed     []string // line contents without the +/- marker
}

// File is the diff of one path.
type File struct {
	// Path is the path after the change; OldPath the path before it (equal unless Renamed).
	Path, OldPath string
	Status        Status
	Binary        bool
	Hunks         []Hunk
}

// Parse reads the output of `git diff --no-color -U0 -M` (no textconv).
func Parse(diff string) ([]File, error) {
	var files []File
	var cur *File
	var hunk *Hunk
	inHunk := false
	for _, ln := range strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(ln, "diff --git "):
			old, nw, ok := splitGitHeader(strings.TrimPrefix(ln, "diff --git "))
			if !ok {
				return nil, fmt.Errorf("prdiff: malformed header %q", ln)
			}
			files = append(files, File{Path: nw, OldPath: old})
			cur, hunk, inHunk = &files[len(files)-1], nil, false
		case cur == nil:
			// preamble
		case strings.HasPrefix(ln, "@@"):
			h, err := parseHunkHeader(ln)
			if err != nil {
				return nil, err
			}
			cur.Hunks = append(cur.Hunks, h)
			hunk, inHunk = &cur.Hunks[len(cur.Hunks)-1], true
		case inHunk && strings.HasPrefix(ln, "+"):
			hunk.Added = append(hunk.Added, ln[1:])
		case inHunk && strings.HasPrefix(ln, "-"):
			hunk.Removed = append(hunk.Removed, ln[1:])
		case inHunk:
			// "\ No newline at end of file" and blank separators
		case strings.HasPrefix(ln, "new file mode"):
			cur.Status = Added
		case strings.HasPrefix(ln, "deleted file mode"):
			cur.Status = Deleted
		case strings.HasPrefix(ln, "rename from "):
			cur.Status, cur.OldPath = Renamed, unquote(strings.TrimPrefix(ln, "rename from "))
		case strings.HasPrefix(ln, "rename to "):
			cur.Status, cur.Path = Renamed, unquote(strings.TrimPrefix(ln, "rename to "))
		case strings.HasPrefix(ln, "Binary files ") || strings.HasPrefix(ln, "GIT binary patch"):
			cur.Binary = true
		}
	}
	return files, nil
}

// splitGitHeader splits `a/old b/new` (either side possibly quoted).
func splitGitHeader(s string) (old, nw string, ok bool) {
	if strings.HasPrefix(s, `"`) {
		end := closingQuote(s)
		if end < 0 {
			return "", "", false
		}
		old, rest := unquote(s[:end+1]), strings.TrimSpace(s[end+1:])
		return stripPrefix(old), stripPrefix(unquote(rest)), rest != ""
	}
	// Without quotes both sides are identical unless renamed; paths with " b/" are ambiguous, so take the midpoint
	// when the two halves match and the last " b/" otherwise.
	if half := (len(s) - 1) / 2; len(s)%2 == 1 && s[half] == ' ' && s[:half] == "a/"+strings.TrimPrefix(s[half+1:], "b/") {
		return s[2:half], s[half+3:], true
	}
	i := strings.LastIndex(s, " b/")
	if i < 0 || !strings.HasPrefix(s, "a/") {
		return "", "", false
	}
	return s[2:i], s[i+3:], true
}

func closingQuote(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

func stripPrefix(p string) string {
	if len(p) > 2 && (p[:2] == "a/" || p[:2] == "b/") {
		return p[2:]
	}
	return p
}

// unquote undoes git's C-style quoting of unusual path names.
func unquote(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return s[1 : len(s)-1]
}

// parseHunkHeader parses "@@ -4,1 +4,2 @@ context"; a missing length means 1.
func parseHunkHeader(ln string) (Hunk, error) {
	f := strings.Fields(ln)
	if len(f) < 3 || f[0] != "@@" || !strings.HasPrefix(f[1], "-") || !strings.HasPrefix(f[2], "+") {
		return Hunk{}, fmt.Errorf("prdiff: malformed hunk header %q", ln)
	}
	os, ol, err := parseSpan(f[1][1:])
	if err != nil {
		return Hunk{}, fmt.Errorf("prdiff: hunk header %q: %w", ln, err)
	}
	ns, nl, err := parseSpan(f[2][1:])
	if err != nil {
		return Hunk{}, fmt.Errorf("prdiff: hunk header %q: %w", ln, err)
	}
	return Hunk{OldStart: os, OldLines: ol, NewStart: ns, NewLines: nl}, nil
}

func parseSpan(s string) (start, n int, err error) {
	a, b, hasLen := strings.Cut(s, ",")
	if start, err = strconv.Atoi(a); err != nil {
		return 0, 0, err
	}
	n = 1
	if hasLen {
		if n, err = strconv.Atoi(b); err != nil {
			return 0, 0, err
		}
	}
	return start, n, nil
}
