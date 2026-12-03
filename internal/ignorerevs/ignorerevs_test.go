package ignorerevs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

func TestParseSkipsCommentsAndMatchesAbbreviations(t *testing.T) {
	s, err := Parse(strings.NewReader("# reformat\n\n" + strings.ToUpper(sha) + " # gofmt\n  abcdef1234  \r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Len() != 2 {
		t.Fatalf("Len = %d, want 2", s.Len())
	}
	for _, c := range []struct {
		sha  string
		want bool
	}{
		{sha, true},
		{"abcdef1234ffffffffffffffffffffffffffffff", true},
		{"abcdef0000000000000000000000000000000000", false},
	} {
		if got := s.Contains(c.sha); got != c.want {
			t.Errorf("Contains(%s) = %v, want %v", c.sha, got, c.want)
		}
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, in := range []string{"not-a-sha\n", "abc123\n", "xyzxyzxyz\n"} {
		if _, err := Parse(strings.NewReader(in)); err == nil {
			t.Errorf("Parse(%q) succeeded", in)
		}
	}
}

func TestNilSetIsEmpty(t *testing.T) {
	var s *Set
	if s.Len() != 0 || s.Contains(sha) {
		t.Error("nil set should be empty")
	}
}

func TestLoadPrecedence(t *testing.T) {
	ctx := context.Background()
	dir := testrepo.New(t).Dir()
	git := gitx.New(dir)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if s, err := Load(ctx, git, dir, ""); s != nil || err != nil {
		t.Fatalf("no file: got %v, %v", s, err)
	}
	write(DefaultFile, sha+"\n")
	s, err := Load(ctx, git, dir, "")
	if err != nil || s == nil || !s.Contains(sha) || s.Source != DefaultFile {
		t.Fatalf("default file: %+v, %v", s, err)
	}

	write("custom", "abcdef1234\n")
	if _, err := git.Run(ctx, "config", "blame.ignoreRevsFile", "custom"); err != nil {
		t.Fatal(err)
	}
	if s, err := Load(ctx, git, dir, ""); err != nil || s == nil || s.Source != "custom" || s.Contains(sha) {
		t.Fatalf("config file: %+v, %v", s, err)
	}
	if s, err := Load(ctx, git, dir, DefaultFile); err != nil || !s.Contains(sha) {
		t.Fatalf("explicit file: %+v, %v", s, err)
	}
	if _, err := Load(ctx, git, dir, "missing"); err == nil {
		t.Fatal("explicit missing file must be an error")
	}
	write("bad", "oops\n")
	if _, err := Load(ctx, git, dir, "bad"); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("malformed file error = %v", err)
	}
}
