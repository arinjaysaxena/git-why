// Package ignorerevs reads ignore-revision lists in the format of git blame's
// --ignore-revs-file (one object name per line, '#' starts a comment) so bulk
// reformatting commits can be left out of a line's history.
package ignorerevs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/gitx"
)

// DefaultFile is the conventional name looked up at the repository root.
const DefaultFile = ".git-blame-ignore-revs"

// minAbbrev is the shortest abbreviation accepted; git itself refuses shorter ones.
const minAbbrev = 7

// Set is a collection of commit names. The zero value and nil are empty.
type Set struct {
	// Source is the file the set was read from, for messages.
	Source string
	full   map[string]struct{}
	abbrev []string
}

// Parse reads a list. Blank lines and comments (a whole line or the tail of a
// line after '#') are skipped. Any other line must be a hexadecimal object name.
func Parse(r io.Reader) (*Set, error) {
	s := &Set{full: map[string]struct{}{}}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" {
			continue
		}
		if !isHex(line) || len(line) < minAbbrev || len(line) > 64 {
			return nil, fmt.Errorf("line %d: %q is not a commit name of at least %d hex digits", n, line, minAbbrev)
		}
		if len(line) >= 40 {
			s.full[line] = struct{}{}
		} else {
			s.abbrev = append(s.abbrev, line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Len reports how many names the set holds.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	return len(s.full) + len(s.abbrev)
}

// Contains reports whether sha, a full commit name, is listed, either exactly
// or through an abbreviation.
func (s *Set) Contains(sha string) bool {
	if s == nil {
		return false
	}
	sha = strings.ToLower(sha)
	if _, ok := s.full[sha]; ok {
		return true
	}
	for _, a := range s.abbrev {
		if strings.HasPrefix(sha, a) {
			return true
		}
	}
	return false
}

// Load finds the list to use. An explicit path must exist. Otherwise the
// blame.ignoreRevsFile setting and then <top>/.git-blame-ignore-revs are tried,
// and a missing file there simply means there is nothing to ignore (nil, nil).
// Relative paths are relative to the repository root top.
func Load(ctx context.Context, git *gitx.Client, top, explicit string) (*Set, error) {
	path, must := explicit, explicit != ""
	if path == "" && git != nil {
		if out, err := git.Run(ctx, "config", "--get", "blame.ignoreRevsFile"); err == nil {
			path, must = strings.TrimSpace(out), false
		}
	}
	if path == "" {
		path = DefaultFile
	}
	full := path
	if !filepath.IsAbs(full) {
		full = filepath.Join(top, filepath.FromSlash(path))
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !must {
			return nil, nil
		}
		return nil, fmt.Errorf("ignore-revs file: %w", err)
	}
	defer func() { _ = f.Close() }()
	s, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", full, err)
	}
	s.Source = path
	return s, nil
}
