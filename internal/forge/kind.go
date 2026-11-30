package forge

import (
	"fmt"
	"os"
	"strings"
)

// Kind names a supported code host.
type Kind string

const (
	KindGitHub Kind = "github"
	KindGitLab Kind = "gitlab"
)

// Name is the host's display name, for notices.
func (k Kind) Name() string {
	if k == KindGitLab {
		return "GitLab"
	}
	return "GitHub"
}

// DetectKind picks the forge for a remote host. override (the GIT_WHY_FORGE
// setting) wins when set; otherwise gitlab.com and hosts whose first label is
// "gitlab" are GitLab, and everything else is treated as GitHub (including
// GitHub Enterprise).
func DetectKind(host, override string) (Kind, error) {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "":
	case "github":
		return KindGitHub, nil
	case "gitlab":
		return KindGitLab, nil
	default:
		return "", fmt.Errorf("GIT_WHY_FORGE must be github or gitlab, not %q", override)
	}
	first, _, _ := strings.Cut(strings.ToLower(host), ".")
	if first == "gitlab" {
		return KindGitLab, nil
	}
	return KindGitHub, nil
}

// DiscoverGitLabToken reads GITLAB_TOKEN, then GL_TOKEN. getenv nil uses the process environment.
func DiscoverGitLabToken(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, name := range []string{"GITLAB_TOKEN", "GL_TOKEN"} {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
	}
	return ""
}
