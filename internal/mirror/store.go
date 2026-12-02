// Package mirror keeps a local copy of the pull requests and issues behind a repository's history, so git-why can
// reconstruct decision histories with no network at all. Sync fills the store from a live forge; Mirror serves it
// back through the forge.Forge interface.
package mirror

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arinjaysaxena/git-why/internal/forge"
)

// formatVersion is bumped when the on-disk layout changes incompatibly; an unknown version is treated as empty.
const formatVersion = 1

// Meta describes the state of a store.
type Meta struct {
	Version      int       `json:"version"`
	SyncedAt     time.Time `json:"syncedAt"`
	Commits      int       `json:"commits"`
	PullRequests int       `json:"pullRequests"`
	Issues       int       `json:"issues"`
}

// Pull is a stored pull request with its discussion and, when the forge supplied them, its delimiting commits.
type Pull struct {
	Details forge.PullRequestDetails `json:"details"`
	Refs    *forge.PullRequestRefs   `json:"refs,omitempty"`
}

// Store is a directory of JSON files: meta.json, commits.json (commit → pull request numbers), pulls/<n>.json and
// issues/<n>.json. Files are replaced atomically, so an interrupted sync never leaves a half-written entry.
type Store struct{ dir string }

// Open returns a store rooted at dir; nothing is created until the first write.
func Open(dir string) *Store { return &Store{dir: dir} }

// DirFor is the store directory for one repository under a base directory.
func DirFor(base string, kind forge.Kind, owner, repo string) string {
	return filepath.Join(base, "mirror", string(kind), safe(owner), safe(repo))
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '_'
	}, s)
}

// Dir is the store's root directory.
func (s *Store) Dir() string { return s.dir }

func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

func (s *Store) write(v any, parts ...string) error {
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	target := s.path(parts...)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".tmp-*")
	if err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("mirror: write %s: %w", target, err)
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("mirror: replace %s: %w", target, err)
	}
	return nil
}

// read decodes a file into v and reports whether it existed.
func (s *Store) read(v any, parts ...string) (bool, error) {
	data, err := os.ReadFile(s.path(parts...))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mirror: %w", err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("mirror: %s is corrupt (%w); run `git why mirror clear` and sync again", s.path(parts...), err)
	}
	return true, nil
}

// Meta returns the store's metadata; ok is false for an empty or incompatible store.
func (s *Store) Meta() (m Meta, ok bool, err error) {
	ok, err = s.read(&m, "meta.json")
	if err != nil || !ok || m.Version != formatVersion {
		return Meta{}, false, err
	}
	return m, true, nil
}

// SetMeta records the sync time and the entry counts.
func (s *Store) SetMeta(m Meta) error {
	m.Version = formatVersion
	return s.write(m, "meta.json")
}

// Index maps every synced commit to the pull request numbers that contain it (an empty list means "checked, none").
func (s *Store) Index() (map[string][]int, error) {
	idx := map[string][]int{}
	if _, err := s.read(&idx, "commits.json"); err != nil {
		return nil, err
	}
	return idx, nil
}

// SetIndex replaces the commit index.
func (s *Store) SetIndex(idx map[string][]int) error { return s.write(idx, "commits.json") }

// PutPull stores one pull request.
func (s *Store) PutPull(p Pull) error {
	return s.write(p, "pulls", strconv.Itoa(p.Details.Number)+".json")
}

// Pull loads a stored pull request.
func (s *Store) Pull(n int) (Pull, bool, error) {
	var p Pull
	ok, err := s.read(&p, "pulls", strconv.Itoa(n)+".json")
	return p, ok, err
}

// PutIssue stores one issue.
func (s *Store) PutIssue(is forge.Issue) error {
	return s.write(is, "issues", strconv.Itoa(is.Number)+".json")
}

// Issue loads a stored issue.
func (s *Store) Issue(n int) (forge.Issue, bool, error) {
	var is forge.Issue
	ok, err := s.read(&is, "issues", strconv.Itoa(n)+".json")
	return is, ok, err
}

// Numbers lists the stored pull request (kind "pulls") or issue ("issues") numbers in ascending order.
func (s *Store) Numbers(kind string) ([]int, error) {
	entries, err := os.ReadDir(s.path(kind))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mirror: %w", err)
	}
	var out []int
	for _, e := range entries {
		if n, err := strconv.Atoi(strings.TrimSuffix(e.Name(), ".json")); err == nil && !e.IsDir() {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out, nil
}

// Clear deletes the whole store and reports how many files were removed.
func (s *Store) Clear() (int, error) {
	n := 0
	err := filepath.WalkDir(s.dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("mirror: %w", err)
	}
	if err := os.RemoveAll(s.dir); err != nil {
		return 0, fmt.Errorf("mirror: %w", err)
	}
	return n, nil
}

// ReviewThread is a stored review thread with the pull request it belongs to.
type ReviewThread struct {
	Pull       int
	Path       string
	Start, End int
}

// ReviewThreads lists the stored review threads that are still anchored to the current version of a file: threads
// marked outdated, or without a current line, are left out because their line numbers describe code that no longer
// exists. Line numbers are those of the pull request head, so they can drift from HEAD for old pull requests.
func (s *Store) ReviewThreads() ([]ReviewThread, error) {
	numbers, err := s.Numbers("pulls")
	if err != nil {
		return nil, err
	}
	var out []ReviewThread
	for _, n := range numbers {
		p, ok, err := s.Pull(n)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, t := range p.Details.Threads {
			if t.Outdated || t.Line <= 0 || t.Path == "" {
				continue
			}
			start := t.StartLine
			if start <= 0 || start > t.Line {
				start = t.Line
			}
			out = append(out, ReviewThread{Pull: n, Path: t.Path, Start: start, End: t.Line})
		}
	}
	return out, nil
}
