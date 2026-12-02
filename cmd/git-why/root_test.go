package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func execute(t *testing.T, analyze analyzeFunc, args ...string) (stdout string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := newRootCmd(&out, &errOut, analyze)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), err
}

func TestFlagsReachAnalyze(t *testing.T) {
	var got *options
	capture := func(_ io.Writer, o *options) error { got = o; return nil }
	_, err := execute(t, capture, "pkg/a.go:12-20", "--raw", "--depth", "3", "--since", "2024-05-01", "--no-network", "--explain")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("analyze was not called")
	}
	if !got.Raw || !got.NoNetwork || !got.Explain || got.JSON {
		t.Errorf("unexpected flags: %+v", got)
	}
	if got.Depth != 3 {
		t.Errorf("depth = %d, want 3", got.Depth)
	}
	if want := time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC); !got.SinceTime.Equal(want) {
		t.Errorf("since = %v, want %v", got.SinceTime, want)
	}
	if len(got.Targets) != 1 || got.Targets[0] != "pkg/a.go:12-20" {
		t.Errorf("targets = %v", got.Targets)
	}
}

func TestDefaults(t *testing.T) {
	var got *options
	capture := func(_ io.Writer, o *options) error { got = o; return nil }
	if _, err := execute(t, capture, "main.go", "--fn", "Run"); err != nil {
		t.Fatal(err)
	}
	if got.Depth != defaultDepth || got.Fn != "Run" || !got.SinceTime.IsZero() {
		t.Errorf("unexpected defaults: %+v", got)
	}
}

func TestUsageErrors(t *testing.T) {
	never := func(io.Writer, *options) error { t.Error("analyze must not run"); return errors.New("unexpected call") }
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no target", nil, "missing target"},
		{"two targets", []string{"a.go:1", "b.go:2"}, "expected one target"},
		{"raw and json", []string{"a.go:1", "--raw", "--json"}, "cannot be combined"},
		{"markdown and raw", []string{"a.go:1", "--markdown", "--raw"}, "cannot be combined"},
		{"markdown and json", []string{"a.go:1", "--markdown", "--json"}, "cannot be combined"},
		{"hover and json", []string{"a.go:1", "--hover", "--json"}, "cannot be combined"},
		{"hover and tui", []string{"a.go:1", "--hover", "--tui"}, "--tui is interactive"},
		{"hover and pr", []string{"--pr", "3", "--hover"}, "--hover describes one target"},
		{"hover and hotspots", []string{"--hotspots", "--hover"}, "--hotspots prints"},
		{"zero depth", []string{"a.go:1", "--depth", "0"}, "--depth must be at least 1"},
		{"bad since", []string{"a.go:1", "--since", "last tuesday"}, "--since"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := execute(t, never, tc.args...)
			var ue *usageError
			if !errors.As(err, &ue) {
				t.Fatalf("want usageError, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestAnalyzeErrorIsNotUsageError(t *testing.T) {
	boom := errors.New("boom")
	_, err := execute(t, func(io.Writer, *options) error { return boom }, "a.go:1")
	var ue *usageError
	if errors.As(err, &ue) || !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestVersionFlag(t *testing.T) {
	out, err := execute(t, analyze, "--version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "git-why ") {
		t.Errorf("version output = %q", out)
	}
}

func TestModelAndCacheFlagsReachAnalyze(t *testing.T) {
	var got *options
	capture := func(_ io.Writer, o *options) error { got = o; return nil }
	if _, err := execute(t, capture, "a.go:1", "--no-cache", "--model", "m1", "--base-url", "http://h/v1"); err != nil {
		t.Fatal(err)
	}
	if !got.NoCache || got.ModelName != "m1" || got.BaseURL != "http://h/v1" {
		t.Errorf("unexpected options: %+v", got)
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 3, 31, 10, 30, 0, 0, time.UTC)
	cases := []struct {
		in      string
		want    time.Time
		wantErr string
	}{
		{in: "2024-05-01", want: time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC)},
		{in: "2024-05-01T12:00:00Z", want: time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)},
		{in: "90d", want: now.AddDate(0, 0, -90)},
		{in: "2w", want: time.Date(2026, 3, 17, 10, 30, 0, 0, time.UTC)},
		{in: "6m", want: now.AddDate(0, -6, 0)},
		{in: " 1Y ", want: time.Date(2025, 3, 31, 10, 30, 0, 0, time.UTC)},
		{in: "0d", want: now},
		{in: "last tuesday", wantErr: "an age such as"},
		{in: "-3d", wantErr: "an age such as"},
		{in: "3x", wantErr: "an age such as"},
		{in: "d", wantErr: "an age such as"},
		{in: "99999999999999999999d", wantErr: "too large"},
		{in: "20000d", wantErr: "too large"},
	}
	for _, c := range cases {
		got, err := parseSince(c.in, now)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("parseSince(%q) error = %v, want one containing %q", c.in, err, c.wantErr)
			}
			continue
		}
		if err != nil || !got.Equal(c.want) {
			t.Errorf("parseSince(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
}

func TestSinceAgeSetsTheWindow(t *testing.T) {
	o := &options{Depth: defaultDepth, Since: "30d", Targets: []string{"a.go:1"}}
	before := time.Now()
	if err := o.validate(); err != nil {
		t.Fatal(err)
	}
	if want := before.AddDate(0, 0, -30); o.SinceTime.Before(want.Add(-time.Second)) || o.SinceTime.After(time.Now().AddDate(0, 0, -30)) {
		t.Errorf("SinceTime = %v, want about %v", o.SinceTime, want)
	}
}
