package forge

import "testing"

func TestDetectKind(t *testing.T) {
	cases := []struct {
		host, override string
		want           Kind
		wantErr        bool
	}{
		{"github.com", "", KindGitHub, false},
		{"ghe.example.com", "", KindGitHub, false},
		{"gitlab.com", "", KindGitLab, false},
		{"GitLab.Example.org", "", KindGitLab, false},
		{"code.example.org", "", KindGitHub, false},
		{"notgitlab.com", "", KindGitHub, false},
		{"code.example.org", "gitlab", KindGitLab, false},
		{"gitlab.com", " GitHub ", KindGitHub, false},
		{"gitlab.com", "bitbucket", "", true},
	}
	for _, c := range cases {
		got, err := DetectKind(c.host, c.override)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("DetectKind(%q, %q) = %q, %v; want %q (err=%v)", c.host, c.override, got, err, c.want, c.wantErr)
		}
	}
}

func TestDiscoverGitLabToken(t *testing.T) {
	env := map[string]string{"GL_TOKEN": " b "}
	get := func(k string) string { return env[k] }
	if got := DiscoverGitLabToken(get); got != "b" {
		t.Errorf("got %q", got)
	}
	env["GITLAB_TOKEN"] = "a"
	if got := DiscoverGitLabToken(get); got != "a" {
		t.Errorf("GITLAB_TOKEN should win, got %q", got)
	}
	if got := DiscoverGitLabToken(func(string) string { return "" }); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestKindName(t *testing.T) {
	if KindGitLab.Name() != "GitLab" || KindGitHub.Name() != "GitHub" {
		t.Fatal("unexpected display names")
	}
}
