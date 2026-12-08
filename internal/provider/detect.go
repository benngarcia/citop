package provider

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// TargetSpec describes a parsed CLI or config monitoring target.
type TargetSpec struct {
	Kind    model.ProviderKind
	Host    string // optional base host (e.g. self-hosted GitLab)
	Project string // e.g. "owner/repo", "group/sub/proj", "org/pipeline", "gh/org/repo"
}

// ParseTarget parses a target string such as:
//   - "cli/cli" or "gh:cli/cli" -> GitHub Actions
//   - "gl:gitlab-org/cli" or "gl:https://gitlab.example.com/team/app" -> GitLab CI
//   - "bk:my-org/my-pipeline" -> Buildkite
//   - "cci:gh/org/repo" or "cci:gl/org/repo" -> CircleCI
func ParseTarget(raw string) (TargetSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return TargetSpec{}, fmt.Errorf("empty target")
	}

	// Explicit provider prefixes.
	switch {
	case strings.HasPrefix(s, "gh:") || strings.HasPrefix(s, "github:"):
		rest := s[strings.IndexByte(s, ':')+1:]
		return parseGitHubTarget(rest)
	case strings.HasPrefix(s, "gl:") || strings.HasPrefix(s, "gitlab:"):
		rest := s[strings.IndexByte(s, ':')+1:]
		return parseGitLabTarget(rest)
	case strings.HasPrefix(s, "bk:") || strings.HasPrefix(s, "buildkite:"):
		rest := strings.Trim(s[strings.IndexByte(s, ':')+1:], "/")
		if !strings.Contains(rest, "/") {
			return TargetSpec{}, fmt.Errorf("buildkite target must be org/pipeline, got %q", raw)
		}
		return TargetSpec{Kind: model.ProviderBuildkite, Project: rest}, nil
	case strings.HasPrefix(s, "cci:") || strings.HasPrefix(s, "circleci:"):
		rest := strings.Trim(s[strings.IndexByte(s, ':')+1:], "/")
		parts := strings.Split(rest, "/")
		if len(parts) == 2 {
			rest = "gh/" + rest
		} else if len(parts) < 3 {
			return TargetSpec{}, fmt.Errorf("circleci target must be [gh|gl|bb]/org/repo, got %q", raw)
		}
		return TargetSpec{Kind: model.ProviderCircleCI, Project: rest}, nil
	}

	// Full URLs.
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "git@") {
		return ParseGitRemote(s)
	}

	// Bare owner/repo defaults to GitHub Actions.
	return parseGitHubTarget(s)
}

func parseGitHubTarget(rest string) (TargetSpec, error) {
	rest = strings.TrimSuffix(strings.Trim(rest, "/"), ".git")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return TargetSpec{}, fmt.Errorf("github target must be owner/repo, got %q", rest)
	}
	return TargetSpec{Kind: model.ProviderGitHub, Host: "https://api.github.com", Project: parts[0] + "/" + parts[1]}, nil
}

func parseGitLabTarget(rest string) (TargetSpec, error) {
	rest = strings.TrimSpace(rest)
	host := os.Getenv("GITLAB_HOST")
	if host == "" {
		host = "https://gitlab.com"
	} else if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
		host = "https://" + host
	}
	if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
		u, err := url.Parse(rest)
		if err != nil {
			return TargetSpec{}, fmt.Errorf("invalid gitlab url %q: %w", rest, err)
		}
		host = u.Scheme + "://" + u.Host
		rest = strings.Trim(u.Path, "/")
	}
	rest = strings.TrimSuffix(strings.Trim(rest, "/"), ".git")
	if !strings.Contains(rest, "/") {
		return TargetSpec{}, fmt.Errorf("gitlab target must be namespace/project, got %q", rest)
	}
	return TargetSpec{Kind: model.ProviderGitLab, Host: strings.TrimRight(host, "/"), Project: rest}, nil
}

// ParseGitRemote converts a git remote URL (SSH or HTTPS) into a TargetSpec.
func ParseGitRemote(remoteURL string) (TargetSpec, error) {
	s := strings.TrimSpace(remoteURL)
	if s == "" {
		return TargetSpec{}, fmt.Errorf("empty git remote")
	}
	var host, path string
	if strings.HasPrefix(s, "git@") {
		withoutPrefix := strings.TrimPrefix(s, "git@")
		colon := strings.IndexByte(withoutPrefix, ':')
		if colon < 0 {
			return TargetSpec{}, fmt.Errorf("unrecognized ssh remote %q", s)
		}
		host = withoutPrefix[:colon]
		path = withoutPrefix[colon+1:]
	} else {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return TargetSpec{}, fmt.Errorf("unrecognized remote url %q", s)
		}
		host = u.Hostname()
		path = strings.TrimPrefix(u.Path, "/")
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	lowerHost := strings.ToLower(host)
	switch {
	case lowerHost == "github.com" || strings.HasSuffix(lowerHost, ".github.com"):
		return parseGitHubTarget(path)
	case lowerHost == "gitlab.com" || strings.Contains(lowerHost, "gitlab"):
		return TargetSpec{Kind: model.ProviderGitLab, Host: "https://" + host, Project: path}, nil
	default:
		// Check if user configured GITLAB_HOST matching this host.
		if glHost := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(os.Getenv("GITLAB_HOST")), "https://"), "http://"); glHost != "" && glHost == lowerHost {
			return TargetSpec{Kind: model.ProviderGitLab, Host: "https://" + host, Project: path}, nil
		}
		return TargetSpec{}, fmt.Errorf("unsupported git host %q (pass -r gh:owner/repo, gl:ns/proj, bk:org/pipe, or cci:gh/org/repo)", host)
	}
}

// DetectTargetFromCWD inspects git remote origin and well-known env vars.
func DetectTargetFromCWD(ctx context.Context, dir string) (TargetSpec, error) {
	if org, pipe := os.Getenv("BUILDKITE_ORG"), os.Getenv("BUILDKITE_PIPELINE"); org != "" && pipe != "" {
		return TargetSpec{Kind: model.ProviderBuildkite, Project: org + "/" + pipe}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "remote", "get-url", "origin")
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.Output()
	if err == nil {
		if spec, perr := ParseGitRemote(string(out)); perr == nil {
			return spec, nil
		}
	}
	return TargetSpec{}, fmt.Errorf("could not auto-detect CI target from git remote origin; pass -r owner/repo, -r gl:ns/proj, or --demo")
}

// BuildProvider instantiates a concrete Provider from a parsed TargetSpec.
func BuildProvider(spec TargetSpec, httpClient *ETagClient) (Provider, error) {
	switch spec.Kind {
	case model.ProviderGitHub:
		return NewGitHubProvider(spec.Project, spec.Host, httpClient), nil
	case model.ProviderGitLab:
		return NewGitLabProvider(spec.Project, spec.Host, httpClient), nil
	case model.ProviderBuildkite:
		return NewBuildkiteProvider(spec.Project, "", httpClient), nil
	case model.ProviderCircleCI:
		return NewCircleCIProvider(spec.Project, "", httpClient), nil
	default:
		return nil, fmt.Errorf("unknown provider kind %q", spec.Kind)
	}
}
