package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// HasGitHubAuth reports whether a GitHub token is available via env or gh CLI.
func HasGitHubAuth() bool {
	for _, env := range []string{"CITOP_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
		if strings.TrimSpace(os.Getenv(env)) != "" {
			return true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// HasGitLabAuth reports whether a GitLab token is available via env or glab CLI config.
func HasGitLabAuth() bool {
	for _, env := range []string{"CITOP_GITLAB_TOKEN", "GITLAB_TOKEN"} {
		if strings.TrimSpace(os.Getenv(env)) != "" {
			return true
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil {
		b, err := os.ReadFile(filepath.Join(cfgDir, "glab-cli", "config.yml"))
		if err == nil && strings.Contains(string(b), "token:") {
			for _, line := range strings.Split(string(b), "\n") {
				t := strings.TrimSpace(line)
				if strings.HasPrefix(t, "token:") {
					val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "token:")), `"'`)
					if val != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

// GitHubGlobalProvider discovers recently active repositories (private + public)
// across the authenticated user or a specific GitHub organization and aggregates
// their workflow runs with ETag caching.
type GitHubGlobalProvider struct {
	org      string // empty = all user + org repos via /user/repos
	baseURL  string
	maxRepos int
	http     *ETagClient

	tokenOnce sync.Once
	token     string

	mu            sync.Mutex
	discoveredAt  time.Time
	repos         []string
	repoProviders map[string]*GitHubProvider
	emptyUntil    map[string]time.Time // skip 0-run repos for 5m on repeat polls
}

// NewGitHubGlobalProvider creates a global or org-scoped GitHub discovery provider.
func NewGitHubGlobalProvider(org, baseURL string, maxRepos int, httpClient *ETagClient) *GitHubGlobalProvider {
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	if maxRepos <= 0 {
		maxRepos = 16
	}
	if httpClient == nil {
		httpClient = NewETagClient(12*time.Second, true)
	}
	return &GitHubGlobalProvider{
		org:           strings.TrimSpace(org),
		baseURL:       strings.TrimRight(baseURL, "/"),
		maxRepos:      maxRepos,
		http:          httpClient,
		repoProviders: make(map[string]*GitHubProvider),
		emptyUntil:    make(map[string]time.Time),
	}
}

func (g *GitHubGlobalProvider) Kind() model.ProviderKind { return model.ProviderGitHub }

func (g *GitHubGlobalProvider) TargetLabel() string {
	if g.org != "" {
		return "gh:org/" + g.org
	}
	return "gh:all-repos"
}

func (g *GitHubGlobalProvider) authToken() string {
	g.tokenOnce.Do(func() {
		for _, env := range []string{"CITOP_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				g.token = v
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
		if err == nil {
			g.token = strings.TrimSpace(string(out))
		}
	})
	return g.token
}

func (g *GitHubGlobalProvider) providerFor(repo string) *GitHubProvider {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p, ok := g.repoProviders[repo]; ok {
		return p
	}
	p := NewGitHubProvider(repo, g.baseURL, g.http)
	if tok := g.authToken(); tok != "" {
		p.token = tok
		p.tokenOnce.Do(func() {})
	}
	g.repoProviders[repo] = p
	return p
}

type ghRepoItem struct {
	FullName string `json:"full_name"`
	Archived bool   `json:"archived"`
	Disabled bool   `json:"disabled"`
}

func (g *GitHubGlobalProvider) discoverRepos(ctx context.Context) ([]string, RateInfo, error) {
	g.mu.Lock()
	if len(g.repos) > 0 && time.Since(g.discoveredAt) < 60*time.Second {
		cp := make([]string, len(g.repos))
		copy(cp, g.repos)
		g.mu.Unlock()
		return cp, RateInfo{Remaining: -1, CacheHit: true}, nil
	}
	g.mu.Unlock()

	tok := g.authToken()
	if tok == "" && g.org == "" {
		return nil, RateInfo{Remaining: -1}, fmt.Errorf("global GitHub view requires auth (set GH_TOKEN or run `gh auth login`)")
	}

	var endpoint string
	if g.org != "" {
		endpoint = fmt.Sprintf("/orgs/%s/repos?sort=pushed&direction=desc&per_page=30", g.org)
	} else {
		endpoint = "/user/repos?sort=pushed&direction=desc&per_page=30&affiliation=owner,collaborator,organization_member"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.baseURL+endpoint, nil)
	if err != nil {
		return nil, RateInfo{Remaining: -1}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	body, rate, status, err := g.http.GetJSON(ctx, req)
	if err != nil {
		return nil, rate, err
	}
	if status < 200 || status >= 300 {
		return nil, rate, fmt.Errorf("github repo discovery HTTP %d", status)
	}
	var items []ghRepoItem
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, rate, fmt.Errorf("decode github repos: %w", err)
	}

	repos := make([]string, 0, g.maxRepos)
	for _, it := range items {
		if it.Archived || it.Disabled || it.FullName == "" {
			continue
		}
		repos = append(repos, it.FullName)
		if len(repos) >= g.maxRepos {
			break
		}
	}

	g.mu.Lock()
	g.repos = repos
	g.discoveredAt = time.Now()
	g.mu.Unlock()
	return repos, rate, nil
}

func (g *GitHubGlobalProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	repos, dRate, err := g.discoverRepos(ctx)
	if err != nil {
		return nil, dRate, err
	}
	if len(repos) == 0 {
		return nil, dRate, nil
	}

	perRepo := 6
	if limit > 0 && limit < perRepo {
		perRepo = limit
	}

	now := time.Now()
	toPoll := make([]string, 0, len(repos))
	g.mu.Lock()
	for _, repo := range repos {
		if until, ok := g.emptyUntil[repo]; ok && now.Before(until) {
			continue
		}
		toPoll = append(toPoll, repo)
	}
	g.mu.Unlock()

	type resItem struct {
		repo string
		runs []model.Run
		rate RateInfo
		err  error
	}
	results := make([]resItem, len(toPoll))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup

	for i, repo := range toPoll {
		wg.Add(1)
		go func(idx int, rName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			p := g.providerFor(rName)
			runs, rate, rerr := p.FetchRuns(ctx, perRepo)
			results[idx] = resItem{repo: rName, runs: runs, rate: rate, err: rerr}
		}(i, repo)
	}
	wg.Wait()

	merged := make([]model.Run, 0, len(toPoll)*perRepo)
	aggRate := dRate
	allCached := len(results) > 0
	for _, r := range results {
		if r.err != nil {
			allCached = false
			continue
		}
		if len(r.runs) == 0 {
			g.mu.Lock()
			g.emptyUntil[r.repo] = now.Add(5 * time.Minute)
			g.mu.Unlock()
			continue
		}
		if !r.rate.CacheHit {
			allCached = false
		}
		if r.rate.Remaining >= 0 && (aggRate.Remaining < 0 || r.rate.Remaining < aggRate.Remaining) {
			aggRate.Remaining = r.rate.Remaining
			aggRate.Limit = r.rate.Limit
			aggRate.ResetAt = r.rate.ResetAt
		}
		merged = append(merged, r.runs...)
	}
	aggRate.CacheHit = allCached && len(merged) > 0

	sort.SliceStable(merged, func(i, j int) bool {
		ri, rj := merged[i], merged[j]
		ai, aj := ri.Status.IsActive(), rj.Status.IsActive()
		if ai != aj {
			return ai
		}
		if ai && aj && ri.Status != rj.Status {
			return ri.Status == model.StatusRunning
		}
		ti := model.RunAnchorStart(ri)
		tj := model.RunAnchorStart(rj)
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return ri.ID > rj.ID
	})
	if limit > 0 && len(merged) > limit*2 {
		merged = merged[:limit*2]
	}
	return merged, aggRate, nil
}

func (g *GitHubGlobalProvider) HydrateRun(ctx context.Context, run model.Run) (model.Run, error) {
	return g.providerFor(run.Repo).HydrateRun(ctx, run)
}

func (g *GitHubGlobalProvider) FetchFailureLog(ctx context.Context, run model.Run, job model.Job) (string, error) {
	return g.providerFor(run.Repo).FetchFailureLog(ctx, run, job)
}

func (g *GitHubGlobalProvider) Rerun(ctx context.Context, run model.Run) error {
	return g.providerFor(run.Repo).Rerun(ctx, run)
}

func (g *GitHubGlobalProvider) Cancel(ctx context.Context, run model.Run) error {
	return g.providerFor(run.Repo).Cancel(ctx, run)
}

// GitLabGlobalProvider discovers recently active GitLab projects for the authenticated user.
type GitLabGlobalProvider struct {
	baseURL  string
	maxRepos int
	http     *ETagClient

	mu           sync.Mutex
	discoveredAt time.Time
	projects     []string
	provs        map[string]*GitLabProvider
	emptyUntil   map[string]time.Time
}

// NewGitLabGlobalProvider creates a global GitLab project discovery provider.
func NewGitLabGlobalProvider(baseURL string, maxRepos int, httpClient *ETagClient) *GitLabGlobalProvider {
	if baseURL == "" {
		baseURL = os.Getenv("GITLAB_HOST")
		if baseURL == "" {
			baseURL = "https://gitlab.com"
		} else if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
			baseURL = "https://" + baseURL
		}
	}
	if maxRepos <= 0 {
		maxRepos = 12
	}
	if httpClient == nil {
		httpClient = NewETagClient(12*time.Second, true)
	}
	return &GitLabGlobalProvider{
		baseURL:    strings.TrimRight(baseURL, "/"),
		maxRepos:   maxRepos,
		http:       httpClient,
		provs:      make(map[string]*GitLabProvider),
		emptyUntil: make(map[string]time.Time),
	}
}

func (g *GitLabGlobalProvider) Kind() model.ProviderKind { return model.ProviderGitLab }
func (g *GitLabGlobalProvider) TargetLabel() string      { return "gl:all-projects" }

func (g *GitLabGlobalProvider) providerFor(project string) *GitLabProvider {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p, ok := g.provs[project]; ok {
		return p
	}
	p := NewGitLabProvider(project, g.baseURL, g.http)
	g.provs[project] = p
	return p
}

func (g *GitLabGlobalProvider) discoverProjects(ctx context.Context) ([]string, RateInfo, error) {
	g.mu.Lock()
	if len(g.projects) > 0 && time.Since(g.discoveredAt) < 60*time.Second {
		cp := make([]string, len(g.projects))
		copy(cp, g.projects)
		g.mu.Unlock()
		return cp, RateInfo{Remaining: -1, CacheHit: true}, nil
	}
	g.mu.Unlock()

	probe := NewGitLabProvider("_", g.baseURL, g.http)
	tok := probe.authToken()
	if tok == "" {
		return nil, RateInfo{Remaining: -1}, fmt.Errorf("global GitLab view requires GITLAB_TOKEN or glab login")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/api/v4/projects?membership=true&archived=false&order_by=last_activity_at&per_page=%d", g.baseURL, g.maxRepos), nil)
	if err != nil {
		return nil, RateInfo{Remaining: -1}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("PRIVATE-TOKEN", tok)

	body, rate, status, err := g.http.GetJSON(ctx, req)
	if err != nil {
		return nil, rate, err
	}
	if status < 200 || status >= 300 {
		return nil, rate, fmt.Errorf("gitlab project discovery HTTP %d", status)
	}
	var items []struct {
		PathWithNamespace string `json:"path_with_namespace"`
	}
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, rate, err
	}
	projs := make([]string, 0, len(items))
	for _, it := range items {
		if it.PathWithNamespace != "" {
			projs = append(projs, it.PathWithNamespace)
		}
	}
	g.mu.Lock()
	g.projects = projs
	g.discoveredAt = time.Now()
	g.mu.Unlock()
	return projs, rate, nil
}

func (g *GitLabGlobalProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	projs, rate, err := g.discoverProjects(ctx)
	if err != nil || len(projs) == 0 {
		return nil, rate, err
	}
	now := time.Now()
	var merged []model.Run
	var mu sync.Mutex
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, proj := range projs {
		g.mu.Lock()
		if until, ok := g.emptyUntil[proj]; ok && now.Before(until) {
			g.mu.Unlock()
			continue
		}
		g.mu.Unlock()
		wg.Add(1)
		go func(pName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			runs, _, rerr := g.providerFor(pName).FetchRuns(ctx, 5)
			if rerr != nil {
				return
			}
			if len(runs) == 0 {
				g.mu.Lock()
				g.emptyUntil[pName] = now.Add(5 * time.Minute)
				g.mu.Unlock()
				return
			}
			mu.Lock()
			merged = append(merged, runs...)
			mu.Unlock()
		}(proj)
	}
	wg.Wait()
	return merged, rate, nil
}

func (g *GitLabGlobalProvider) HydrateRun(ctx context.Context, run model.Run) (model.Run, error) {
	return g.providerFor(run.Repo).HydrateRun(ctx, run)
}

func (g *GitLabGlobalProvider) FetchFailureLog(ctx context.Context, run model.Run, job model.Job) (string, error) {
	return g.providerFor(run.Repo).FetchFailureLog(ctx, run, job)
}

func (g *GitLabGlobalProvider) Rerun(ctx context.Context, run model.Run) error {
	return g.providerFor(run.Repo).Rerun(ctx, run)
}

func (g *GitLabGlobalProvider) Cancel(ctx context.Context, run model.Run) error {
	return g.providerFor(run.Repo).Cancel(ctx, run)
}
