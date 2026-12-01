package hotspots

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

// syntheticPatch builds the output of `git log -p -U0` for one file that
// starts with `size` lines and is then edited by `commits` single-line patches.
func syntheticPatch(size, commits int) string {
	var b strings.Builder
	b.WriteString("\x00commit c0 1\ndiff --git a/big.txt b/big.txt\nnew file mode 100644\n--- /dev/null\n+++ b/big.txt\n")
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", size)
	for i := 0; i < size; i++ {
		fmt.Fprintf(&b, "+line %d\n", i)
	}
	for c := 1; c <= commits; c++ {
		line := (c*7919)%size + 1
		fmt.Fprintf(&b, "\x00commit c%d %d\ndiff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n@@ -%d +%d @@\n-old\n+new %d\n", c, c+1, line, line, c)
	}
	return b.String()
}

func BenchmarkReplay(b *testing.B) {
	patch := syntheticPatch(20000, 5000)
	b.SetBytes(int64(len(patch)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		counts, err := Replay(strings.NewReader(patch), time.Time{})
		if err != nil || len(counts["big.txt"]) != 20000 {
			b.Fatalf("replay: %v (%d lines)", err, len(counts["big.txt"]))
		}
	}
}

func BenchmarkFind(b *testing.B) {
	r := testrepo.New(b)
	var body strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&body, "line %d\n", i)
	}
	r.Write("big.txt", body.String()).Commit("seed")
	for c := 0; c < 60; c++ {
		lines := strings.Split(strings.TrimSuffix(r.Read("big.txt"), "\n"), "\n")
		lines[(c*37)%len(lines)] = fmt.Sprintf("edit %d", c)
		r.Write("big.txt", strings.Join(lines, "\n")+"\n").Commit(fmt.Sprintf("edit %d", c))
	}
	git := gitx.New(r.Dir())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Find(context.Background(), git, Options{}); err != nil {
			b.Fatal(err)
		}
	}
}

// TestReplayScalesLinearly guards against an accidental quadratic blow-up in
// the replay: ten times the patches must not take anywhere near a hundred times
// as long. The bound is deliberately loose so slow machines do not flake.
func TestReplayScalesLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	measure := func(commits int) time.Duration {
		patch := syntheticPatch(2000, commits)
		best := time.Hour
		for range 3 {
			start := time.Now()
			if _, err := Replay(strings.NewReader(patch), time.Time{}); err != nil {
				t.Fatal(err)
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	small, large := measure(500), measure(5000)
	if large > 60*small+50*time.Millisecond {
		t.Fatalf("replay is not linear: 500 commits took %v, 5000 took %v", small, large)
	}
}
