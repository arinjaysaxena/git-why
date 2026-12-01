package history_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arinjaysaxena/git-why/internal/cache"
	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

func cachedWalker(r *testrepo.Repo) (*history.Walker, *cache.Cache) {
	c := cache.Open(r.Path("../history-cache"))
	return &history.Walker{Git: gitx.New(r.Dir()), Cache: c}, c
}

func threeCommits(t *testing.T) *testrepo.Repo {
	t.Helper()
	r := testrepo.New(t)
	r.Write("a.go", src("1"))
	r.Commit("add F")
	r.Write("a.go", src("2"))
	r.Commit("return two")
	r.Write("a.go", src("3"))
	r.Commit("return three")
	return r
}

func TestCachedWalkMatchesUncachedAndIsStored(t *testing.T) {
	r := threeCommits(t)
	w, c := cachedWalker(r)
	q := history.Query{Path: "a.go", Start: 4, End: 4}
	want, err := walker(r).Walk(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	cold, err := w.Walk(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := c.Stats(); st.Entries != 1 {
		t.Fatalf("entries after cold walk = %d, want 1", st.Entries)
	}
	warm, err := w.Walk(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	// Compare encodings: a decoded time may carry an equivalent but not identical zone value.
	enc := func(r history.Result) string { b, _ := json.Marshal(r); return string(b) }
	if enc(cold) != enc(want) || enc(warm) != enc(want) {
		t.Fatalf("cached results differ\ncold: %s\nwarm: %s\nwant: %s", enc(cold), enc(warm), enc(want))
	}
}

// A hit must not run git log -L again: the stored body is returned verbatim.
func TestWarmWalkIsServedFromTheEntry(t *testing.T) {
	r := threeCommits(t)
	w, c := cachedWalker(r)
	q := history.Query{Path: "a.go", Start: 4, End: 4}
	if _, err := w.Walk(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	sha := r.Head()
	key := "local/history/v1/" + sha + "/a.go:4-4:d8:s0"
	if _, ok := c.Get(key); !ok {
		t.Fatalf("expected an entry under %s", key)
	}
	marker := history.Result{Stop: history.StopDepth}
	body, _ := json.Marshal(marker)
	if err := c.Put(key, cache.Entry{Body: body}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Walk(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stop != history.StopDepth || len(got.Commits) != 0 {
		t.Fatalf("walk was recomputed instead of read from the cache: %+v", got)
	}
}

func TestCacheKeysSeparateRangesDepthsAndSince(t *testing.T) {
	r := threeCommits(t)
	w, c := cachedWalker(r)
	since := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, q := range []history.Query{
		{Path: "a.go", Start: 4, End: 4},
		{Path: "a.go", Start: 3, End: 5},
		{Path: "a.go", Start: 4, End: 4, Depth: 1},
		{Path: "a.go", Start: 4, End: 4, Since: &since},
	} {
		if _, err := w.Walk(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := c.Stats(); st.Entries != 4 {
		t.Fatalf("entries = %d, want 4", st.Entries)
	}
	one, err := w.Walk(context.Background(), history.Query{Path: "a.go", Start: 4, End: 4, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Commits) != 1 || one.Stop != history.StopDepth {
		t.Fatalf("depth-1 walk = %+v", one)
	}
}

func TestNewCommitAndRevNamesResolveToTheRightEntry(t *testing.T) {
	r := threeCommits(t)
	w, c := cachedWalker(r)
	q := history.Query{Path: "a.go", Start: 4, End: 4}
	before, err := w.Walk(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	// An explicit SHA names the same walk as HEAD.
	q2 := q
	q2.Rev = r.Head()
	if _, err := w.Walk(context.Background(), q2); err != nil {
		t.Fatal(err)
	}
	if st, _ := c.Stats(); st.Entries != 1 {
		t.Fatalf("HEAD and its SHA must share an entry, got %d entries", st.Entries)
	}
	r.Write("a.go", src("4"))
	r.Commit("return four")
	after, err := w.Walk(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Commits) != len(before.Commits)+1 || after.Commits[0].Subject != "return four" {
		t.Fatalf("a new commit must not be answered from the old entry: %+v", after)
	}
}

func TestCorruptEntryIsRecomputedAndErrorsAreNotCached(t *testing.T) {
	r := threeCommits(t)
	w, c := cachedWalker(r)
	q := history.Query{Path: "a.go", Start: 4, End: 4}
	key := "local/history/v1/" + r.Head() + "/a.go:4-4:d8:s0"
	if err := c.Put(key, cache.Entry{Body: []byte("{not json")}); err != nil {
		t.Fatal(err)
	}
	res, err := w.Walk(context.Background(), q)
	if err != nil || len(res.Commits) != 3 {
		t.Fatalf("corrupt entry: res=%+v err=%v", res, err)
	}
	if _, err := w.Walk(context.Background(), history.Query{Path: "a.go", Start: 4, End: 4, Rev: "no-such-rev"}); err == nil {
		t.Fatal("expected an error for an unknown revision")
	}
	if _, err := w.Walk(context.Background(), history.Query{Path: "a.go", Start: 0, End: 4}); err == nil {
		t.Fatal("expected an error for an invalid range")
	}
	if st, _ := c.Stats(); st.Entries != 1 {
		t.Fatalf("failures must not create entries, got %d", st.Entries)
	}
}

// largeHistory builds a repository whose tracked line changed in every one of n commits, with unrelated churn
// elsewhere in the file, the shape that makes `git log -L` expensive.
func largeHistory(b *testing.B, n int) *testrepo.Repo {
	b.Helper()
	r := testrepo.New(b)
	body := make([]string, 400)
	for i := range body {
		body[i] = fmt.Sprintf("line %d", i)
	}
	r.Write("big.txt", strings.Join(body, "\n")+"\n").Commit("seed")
	for c := 0; c < n; c++ {
		body[200] = fmt.Sprintf("revision %d", c)
		body[(c*7)%len(body)+0] = fmt.Sprintf("noise %d", c)
		r.Write("big.txt", strings.Join(body, "\n")+"\n").Commit(fmt.Sprintf("edit %d", c))
	}
	return r
}

// BenchmarkWalkLargeHistory compares a walk of a long history without a cache (git log -L every time) with the
// same walk served from the cache.
func BenchmarkWalkLargeHistory(b *testing.B) {
	r := largeHistory(b, 300)
	q := history.Query{Path: "big.txt", Start: 201, End: 201, Depth: 300}
	b.Run("uncached", func(b *testing.B) {
		w := &history.Walker{Git: gitx.New(r.Dir())}
		for i := 0; i < b.N; i++ {
			if res, err := w.Walk(context.Background(), q); err != nil || len(res.Commits) < 300 {
				b.Fatalf("walk: %v (%d commits)", err, len(res.Commits))
			}
		}
	})
	b.Run("cached", func(b *testing.B) {
		w := &history.Walker{Git: gitx.New(r.Dir()), Cache: cache.Open(b.TempDir())}
		if _, err := w.Walk(context.Background(), q); err != nil { // warm the entry
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if res, err := w.Walk(context.Background(), q); err != nil || len(res.Commits) < 300 {
				b.Fatalf("walk: %v (%d commits)", err, len(res.Commits))
			}
		}
	})
}
