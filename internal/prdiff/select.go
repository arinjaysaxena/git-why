package prdiff

import (
	"path"
	"strings"
)

// Region is a block of old-side lines a pull request rewrites or removes.
type Region struct {
	// Path is the file at the base revision (before any rename).
	Path string
	// NewPath is the file after the pull request; it differs from Path when the file was renamed.
	NewPath string
	// Start and End are 1-based inclusive lines at the base revision.
	Start, End int
	// Removed and Added count the lines the hunks delete and insert in the region.
	Removed, Added int
}

// Reason names why a change was left out.
type Reason string

const (
	ReasonNewFile    Reason = "new file, no earlier history"
	ReasonBinary     Reason = "binary file"
	ReasonGenerated  Reason = "lockfile, generated or vendored file"
	ReasonWhitespace Reason = "whitespace-only change"
	ReasonInsertion  Reason = "pure insertion, no earlier lines"
	ReasonLimit      Reason = "over the region limit"
)

// Skipped is a changed file or region that was not selected.
type Skipped struct {
	Path   string
	Reason Reason
	// Lines is how many changed lines the skipped part had.
	Lines int
}

// Options tune Select.
type Options struct {
	// MergeGap joins hunks of one file that are at most this many old lines apart (default 3).
	MergeGap int
	// MaxRegions keeps the largest regions when more qualify; zero means 20.
	MaxRegions int
}

const (
	defaultMergeGap   = 3
	defaultMaxRegions = 20
)

// Select picks the regions of files worth explaining, in file order, plus what it skipped and why.
func Select(files []File, opt Options) (regions []Region, skipped []Skipped) {
	gap, limit := opt.MergeGap, opt.MaxRegions
	if gap <= 0 {
		gap = defaultMergeGap
	}
	if limit <= 0 {
		limit = defaultMaxRegions
	}
	for _, f := range files {
		changed := 0
		for _, h := range f.Hunks {
			changed += len(h.Added) + len(h.Removed)
		}
		switch {
		case f.Binary:
			skipped = append(skipped, Skipped{Path: f.Path, Reason: ReasonBinary})
			continue
		case f.Status == Added:
			skipped = append(skipped, Skipped{Path: f.Path, Reason: ReasonNewFile, Lines: changed})
			continue
		case IsGenerated(f.Path) || IsGenerated(f.OldPath):
			skipped = append(skipped, Skipped{Path: f.Path, Reason: ReasonGenerated, Lines: changed})
			continue
		}
		var rs []Region
		for _, h := range f.Hunks {
			switch {
			case h.OldLines == 0:
				skipped = append(skipped, Skipped{Path: f.Path, Reason: ReasonInsertion, Lines: len(h.Added)})
			case whitespaceOnly(h):
				skipped = append(skipped, Skipped{Path: f.Path, Reason: ReasonWhitespace, Lines: len(h.Removed) + len(h.Added)})
			default:
				r := Region{Path: f.OldPath, NewPath: f.Path, Start: h.OldStart, End: h.OldStart + h.OldLines - 1, Removed: len(h.Removed), Added: len(h.Added)}
				if n := len(rs); n > 0 && r.Start-rs[n-1].End-1 <= gap {
					last := &rs[n-1]
					last.End, last.Removed, last.Added = r.End, last.Removed+r.Removed, last.Added+r.Added
				} else {
					rs = append(rs, r)
				}
			}
		}
		regions = append(regions, rs...)
	}
	if len(regions) > limit {
		regions, skipped = capRegions(regions, skipped, limit)
	}
	return regions, skipped
}

// capRegions keeps the `limit` regions with the most changed lines (earlier ones win ties), preserving file order.
func capRegions(regions []Region, skipped []Skipped, limit int) ([]Region, []Skipped) {
	idx := make([]int, len(regions))
	for i := range idx {
		idx[i] = i
	}
	size := func(i int) int { return regions[i].Removed + regions[i].Added }
	// insertion sort by size descending, stable on index: region counts are small
	for i := 1; i < len(idx); i++ {
		for j := i; j > 0 && size(idx[j]) > size(idx[j-1]); j-- {
			idx[j], idx[j-1] = idx[j-1], idx[j]
		}
	}
	keep := make(map[int]bool, limit)
	for _, i := range idx[:limit] {
		keep[i] = true
	}
	out := make([]Region, 0, limit)
	for i, r := range regions {
		if keep[i] {
			out = append(out, r)
		} else {
			skipped = append(skipped, Skipped{Path: r.NewPath, Reason: ReasonLimit, Lines: size(i)})
		}
	}
	return out, skipped
}

// whitespaceOnly reports whether the hunk only re-indents or re-wraps: removed and added text are equal once
// every whitespace character is dropped.
func whitespaceOnly(h Hunk) bool {
	if len(h.Removed) == 0 || len(h.Added) == 0 {
		return false
	}
	return squash(h.Removed) == squash(h.Added)
}

func squash(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		for _, r := range l {
			if r != ' ' && r != '\t' && r != '\r' {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

var (
	generatedNames = map[string]bool{
		"package-lock.json": true, "npm-shrinkwrap.json": true, "yarn.lock": true, "pnpm-lock.yaml": true,
		"go.sum": true, "cargo.lock": true, "poetry.lock": true, "pipfile.lock": true, "composer.lock": true,
		"gemfile.lock": true, "uv.lock": true, "bun.lockb": true,
	}
	generatedDirs = []string{"vendor", "node_modules", "dist", "build", "third_party", "__snapshots__"}
	generatedExts = []string{".min.js", ".min.css", ".map", ".snap", ".pb.go", ".pb.gw.go", ".lock", ".svg"}
	generatedTags = []string{"_generated.", ".generated.", ".gen.", "_gen."}
)

// IsGenerated reports whether p looks like a lockfile, generated or vendored file.
func IsGenerated(p string) bool {
	if p == "" {
		return false
	}
	lower := strings.ToLower(p)
	if generatedNames[path.Base(lower)] {
		return true
	}
	for _, dir := range strings.Split(path.Dir(lower), "/") {
		for _, g := range generatedDirs {
			if dir == g {
				return true
			}
		}
	}
	base := path.Base(lower)
	for _, ext := range generatedExts {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	for _, tag := range generatedTags {
		if strings.Contains(base, tag) {
			return true
		}
	}
	return false
}
