package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arinjaysaxena/git-why/internal/testrepo"
)

// prRepo has a line edited twice on main and a feature branch that rewrites it; origin points at GitHub.
func prRepo(t *testing.T) (r *testrepo.Repo, base, head string) {
	t.Helper()
	r = testrepo.New(t)
	r.AddRemote("origin", "https://github.com/acme/widgets.git")
	r.Write("w.go", "package w\n\nconst limit = 1\n\nfunc f() {}\n")
	r.Commit("set limit 1")
	r.Write("w.go", "package w\n\nconst limit = 2\n\nfunc f() {}\n")
	base = r.Commit("raise limit to 2")
	r.Branch("feature").Checkout("feature")
	r.Write("w.go", "package w\n\nconst limit = 9\n\nfunc f() {}\n")
	head = r.Commit("limit 9")
	r.Checkout("main")
	return r, base, head
}

func prServer(t *testing.T, base, head string) func(env map[string]string) *forgeHooks {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/acme/widgets/pulls/55":
			_, _ = fmt.Fprintf(w, `{"number":55,"title":"Raise the limit","html_url":"https://example.test/55","merged_at":null,"base":{"sha":%q},"head":{"sha":%q}}`, base, head)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/pulls/"):
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
		default:
			_, _ = w.Write([]byte("[]"))
		}
	}))
	t.Cleanup(srv.Close)
	return func(env map[string]string) *forgeHooks {
		return &forgeHooks{
			getenv:     func(k string) string { return env[k] },
			run:        func(context.Context, string, ...string) (string, error) { return "", errors.New("no gh") },
			baseURL:    srv.URL,
			graphqlURL: srv.URL + "/graphql",
		}
	}
}

func analyzePRIn(t *testing.T, r *testrepo.Repo, hooks *forgeHooks, o options) (string, error) {
	t.Helper()
	o.NoCache, o.hooks = true, hooks
	if o.Depth == 0 {
		o.Depth = defaultDepth
	}
	var out bytes.Buffer
	o.Err = &bytes.Buffer{}
	err := analyzeIn(context.Background(), r.Dir(), &out, &o)
	return out.String(), err
}

func TestPRRawExplainsReplacedLines(t *testing.T) {
	r, base, head := prRepo(t)
	hooks := prServer(t, base, head)(map[string]string{"GITHUB_TOKEN": "t"})
	out, err := analyzePRIn(t, r, hooks, options{PR: 55})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pull request #55: Raise the limit", "https://example.test/55", "1 region", "w.go:3", "-1 +1", "const limit = 2", "raise limit to 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPRJSONAndMarkdown(t *testing.T) {
	r, base, head := prRepo(t)
	hooks := prServer(t, base, head)(map[string]string{"GITHUB_TOKEN": "t"})
	out, err := analyzePRIn(t, r, hooks, options{PR: 55, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		SchemaVersion int `json:"schemaVersion"`
		PullRequest   struct {
			Number  int
			BaseRev string
		} `json:"pullRequest"`
		Regions []struct {
			Path       string
			Start, End int
			Analysis   *struct {
				Target struct{ Code []string }
			}
		}
		Skipped []any
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if d.SchemaVersion != 1 || d.PullRequest.Number != 55 || d.PullRequest.BaseRev != base || len(d.Regions) != 1 {
		t.Fatalf("document = %+v", d)
	}
	if reg := d.Regions[0]; reg.Path != "w.go" || reg.Start != 3 || reg.Analysis == nil || reg.Analysis.Target.Code[0] != "const limit = 2" {
		t.Errorf("region = %+v", reg)
	}
	md, err := analyzePRIn(t, r, hooks, options{PR: 55, Markdown: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Why [Pull request #55: Raise the limit](https://example.test/55)", "### Why `w.go:3`", "raise limit to 2"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
}

func TestPRUsageAndErrors(t *testing.T) {
	r, base, head := prRepo(t)
	mk := prServer(t, base, head)
	for name, o := range map[string]options{
		"with a target":   {PR: 55, Targets: []string{"w.go:3"}},
		"with --fn":       {PR: 55, Fn: "f"},
		"with no-network": {PR: 55, NoNetwork: true},
		"negative number": {PR: -1},
	} {
		o.Depth = defaultDepth
		if err := o.validate(); err == nil {
			t.Errorf("%s: validate accepted %+v", name, o)
		} else if ue := new(usageError); !errors.As(err, &ue) {
			t.Errorf("%s: want a usage error, got %v", name, err)
		}
	}
	ok := options{PR: 55, Depth: defaultDepth}
	if err := ok.validate(); err != nil {
		t.Errorf("--pr alone should validate: %v", err)
	}
	if _, err := analyzePRIn(t, r, mk(nil), options{PR: 99}); err == nil || !strings.Contains(err.Error(), "#99") {
		t.Errorf("unknown pull request: %v", err)
	}
	if _, err := analyzePRIn(t, r, nil, options{PR: 55, NoNetwork: true}); err == nil {
		t.Error("no network must fail")
	}
}
