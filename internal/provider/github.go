package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// GitHubProvider connects to GitHub Actions REST v3 using ETag caching.
type GitHubProvider struct {
	repo    string
	baseURL string
	http    *ETagClient

	tokenOnce sync.Once
	token     string
}

// NewGitHubProvider builds a GitHub Actions provider for "owner/repo".
func NewGitHubProvider(repo, baseURL string, httpClient *ETagClient) *GitHubProvider {
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	if httpClient == nil {
		httpClient = NewETagClient(12*time.Second, true)
	}
	return &GitHubProvider{
		repo:    strings.Trim(repo, "/"),
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    httpClient,
	}
}

func (g *GitHubProvider) Kind() model.ProviderKind { return model.ProviderGitHub }
func (g *GitHubProvider) TargetLabel() string      { return "gh:" + g.repo }

func (g *GitHubProvider) authToken() string {
	g.tokenOnce.Do(func() {
		for _, env := range []string{"CITOP_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				g.token = v
				return
			}
		}
		// Reuse existing gh CLI session in memory only.
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
		if err == nil {
			g.token = strings.TrimSpace(string(out))
		}
	})
	return g.token
}

func (g *GitHubProvider) newReq(ctx context.Context, method, path string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, g.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if tok := g.authToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return req, nil
}

type ghRunsResp struct {
	WorkflowRuns []struct {
		ID           int64     `json:"id"`
		Name         string    `json:"name"`
		DisplayTitle string    `json:"display_title"`
		RunNumber    int       `json:"run_number"`
		HeadBranch   string    `json:"head_branch"`
		HeadSHA      string    `json:"head_sha"`
		Event        string    `json:"event"`
		Status       string    `json:"status"`
		Conclusion   string    `json:"conclusion"`
		HTMLURL      string    `json:"html_url"`
		CreatedAt    time.Time `json:"created_at"`
		RunStartedAt time.Time `json:"run_started_at"`
		UpdatedAt    time.Time `json:"updated_at"`
		Actor        struct {
			Login string `json:"login"`
		} `json:"actor"`
	} `json:"workflow_runs"`
}

func mapGitHubStatus(status, conclusion string) model.RunStatus {
	switch strings.ToLower(status) {
	case "queued", "requested", "waiting", "pending":
		return model.StatusQueued
	case "in_progress":
		return model.StatusRunning
	case "completed":
		switch strings.ToLower(conclusion) {
		case "success", "neutral":
			return model.StatusPassed
		case "cancelled", "stale":
			return model.StatusCanceled
		case "skipped":
			return model.StatusSkipped
		default:
			return model.StatusFailed
		}
	default:
		return model.StatusQueued
	}
}

func (g *GitHubProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	if limit <= 0 || limit > 50 {
		limit = 25
	}
	path := fmt.Sprintf("/repos/%s/actions/runs?per_page=%d", g.repo, limit)
	req, err := g.newReq(ctx, http.MethodGet, path)
	if err != nil {
		return nil, RateInfo{Remaining: -1}, err
	}
	body, rate, status, err := g.http.GetJSON(ctx, req)
	if err != nil {
		return nil, rate, err
	}
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		return nil, rate, fmt.Errorf("github rate limited (HTTP %d); set GH_TOKEN or run `gh auth login`", status)
	}
	if status < 200 || status >= 300 {
		return nil, rate, fmt.Errorf("github HTTP %d for %s", status, g.repo)
	}
	var payload ghRunsResp
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, rate, fmt.Errorf("decode github runs: %w", err)
	}

	runs := make([]model.Run, 0, len(payload.WorkflowRuns))
	for _, wr := range payload.WorkflowRuns {
		st := mapGitHubStatus(wr.Status, wr.Conclusion)
		var finished time.Time
		if st.IsTerminal() {
			finished = wr.UpdatedAt
		}
		sha := wr.HeadSHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		r := model.Run{
			ID:           strconv.FormatInt(wr.ID, 10),
			Provider:     model.ProviderGitHub,
			Repo:         g.repo,
			Workflow:     wr.Name,
			Number:       wr.RunNumber,
			Branch:       wr.HeadBranch,
			CommitSHA:    sha,
			CommitTitle:  firstLine(wr.DisplayTitle),
			Actor:        wr.Actor.Login,
			Event:        wr.Event,
			Status:       st,
			WebURL:       wr.HTMLURL,
			CreatedAt:    wr.CreatedAt,
			RunStartedAt: wr.RunStartedAt,
			UpdatedAt:    wr.UpdatedAt,
			FinishedAt:   finished,
		}
		// Attach cached immutable job hydration if already fetched.
		if st.IsTerminal() {
			cacheKey := fmt.Sprintf("gh:%s:%s", g.repo, r.ID)
			if jobs, ok := g.http.GetHydratedJobs(cacheKey); ok {
				r.Jobs = jobs
				r.JobsLoaded = true
			}
		}
		runs = append(runs, r)
	}
	return runs, rate, nil
}

type ghJobsResp struct {
	Jobs []struct {
		ID          int64     `json:"id"`
		Name        string    `json:"name"`
		Status      string    `json:"status"`
		Conclusion  string    `json:"conclusion"`
		HTMLURL     string    `json:"html_url"`
		RunnerName  string    `json:"runner_name"`
		Labels      []string  `json:"labels"`
		CreatedAt   time.Time `json:"created_at"`
		StartedAt   time.Time `json:"started_at"`
		CompletedAt time.Time `json:"completed_at"`
		Steps       []struct {
			Name        string    `json:"name"`
			Number      int       `json:"number"`
			Status      string    `json:"status"`
			Conclusion  string    `json:"conclusion"`
			StartedAt   time.Time `json:"started_at"`
			CompletedAt time.Time `json:"completed_at"`
		} `json:"steps"`
	} `json:"jobs"`
}

func (g *GitHubProvider) HydrateRun(ctx context.Context, run model.Run) (model.Run, error) {
	cacheKey := fmt.Sprintf("gh:%s:%s", g.repo, run.ID)
	if run.Status.IsTerminal() {
		if jobs, ok := g.http.GetHydratedJobs(cacheKey); ok {
			run.Jobs = jobs
			run.JobsLoaded = true
			return run, nil
		}
	}
	path := fmt.Sprintf("/repos/%s/actions/runs/%s/jobs?per_page=100", g.repo, run.ID)
	req, err := g.newReq(ctx, http.MethodGet, path)
	if err != nil {
		return run, err
	}
	body, _, status, err := g.http.GetJSON(ctx, req)
	if err != nil {
		return run, err
	}
	if status < 200 || status >= 300 {
		return run, fmt.Errorf("github jobs HTTP %d", status)
	}
	var payload ghJobsResp
	if err := json.Unmarshal(body, &payload); err != nil {
		return run, err
	}

	jobs := make([]model.Job, 0, len(payload.Jobs))
	var maxFinished time.Time
	for _, gj := range payload.Jobs {
		jst := mapGitHubStatus(gj.Status, gj.Conclusion)
		steps := make([]model.Step, 0, len(gj.Steps))
		for _, gs := range gj.Steps {
			steps = append(steps, model.Step{
				ID:         strconv.Itoa(gs.Number),
				Name:       gs.Name,
				Status:     mapGitHubStatus(gs.Status, gs.Conclusion),
				Phase:      model.ClassifyStepPhase(gs.Name, nil),
				StartedAt:  gs.StartedAt,
				FinishedAt: gs.CompletedAt,
			})
		}
		lbl := pickRunnerLabel(gj.Labels, gj.RunnerName)
		if !gj.CompletedAt.IsZero() && gj.CompletedAt.After(maxFinished) {
			maxFinished = gj.CompletedAt
		}
		jobs = append(jobs, model.Job{
			ID:          strconv.FormatInt(gj.ID, 10),
			Name:        gj.Name,
			Status:      jst,
			RunnerLabel: lbl,
			RunnerName:  gj.RunnerName,
			WebURL:      gj.HTMLURL,
			CreatedAt:   gj.CreatedAt,
			StartedAt:   gj.StartedAt,
			FinishedAt:  gj.CompletedAt,
			Steps:       steps,
			StepsLoaded: true,
		})
	}
	run.Jobs = jobs
	run.JobsLoaded = true
	if run.Status == model.StatusQueued {
		for _, j := range jobs {
			if j.Status == model.StatusRunning || (!j.StartedAt.IsZero() && j.Status.IsActive()) {
				run.Status = model.StatusRunning
				break
			}
		}
	}
	if run.Status.IsTerminal() && !maxFinished.IsZero() {
		run.FinishedAt = maxFinished
		g.http.PutHydratedJobs(cacheKey, jobs)
	}
	return run, nil
}

func pickRunnerLabel(labels []string, runnerName string) string {
	for _, l := range labels {
		low := strings.ToLower(strings.TrimSpace(l))
		if low != "" && low != "self-hosted" && low != "linux" && low != "x64" && low != "arm64" {
			return strings.TrimSpace(l)
		}
	}
	if len(labels) > 0 {
		return strings.Join(labels, ",")
	}
	if runnerName != "" {
		// Trim trailing numeric instance suffixes (e.g. "GitHub Actions 42" -> "GitHub Actions").
		parts := strings.Fields(runnerName)
		if len(parts) > 1 {
			if _, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
				return strings.Join(parts[:len(parts)-1], " ")
			}
		}
		return runnerName
	}
	return "github-hosted"
}

func (g *GitHubProvider) FetchFailureLog(ctx context.Context, run model.Run, job model.Job) (string, error) {
	path := fmt.Sprintf("/repos/%s/actions/jobs/%s/logs", g.repo, job.ID)
	req, err := g.newReq(ctx, http.MethodGet, path)
	if err != nil {
		return "", err
	}
	resp, err := g.http.Client.Do(req)
	if err != nil {
		return "", redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("log unavailable (HTTP %d; requires auth for private or archived logs)", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return "", redactError(err)
	}
	return extractFailureTail(string(raw), 40), nil
}

func (g *GitHubProvider) Rerun(ctx context.Context, run model.Run) error {
	path := fmt.Sprintf("/repos/%s/actions/runs/%s/rerun", g.repo, run.ID)
	return g.postAction(ctx, path)
}

func (g *GitHubProvider) Cancel(ctx context.Context, run model.Run) error {
	path := fmt.Sprintf("/repos/%s/actions/runs/%s/cancel", g.repo, run.ID)
	return g.postAction(ctx, path)
}

func (g *GitHubProvider) postAction(ctx context.Context, path string) error {
	if g.authToken() == "" {
		return fmt.Errorf("action requires GitHub auth (set GH_TOKEN or run `gh auth login`)")
	}
	req, err := g.newReq(ctx, http.MethodPost, path)
	if err != nil {
		return err
	}
	resp, err := g.http.Client.Do(req)
	if err != nil {
		return redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("github action failed (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

func extractFailureTail(logText string, maxLines int) string {
	lines := strings.Split(strings.ReplaceAll(logText, "\r\n", "\n"), "\n")
	// Prefer lines around error markers if present, else return tail.
	errIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		low := strings.ToLower(lines[i])
		if strings.Contains(low, "##[error]") || strings.Contains(low, "error:") || strings.Contains(low, "fail:") || strings.Contains(low, "--- fail:") || strings.Contains(low, "assertionerror") {
			errIdx = i
			break
		}
	}
	var slice []string
	if errIdx >= 0 {
		start := errIdx - maxLines/2
		if start < 0 {
			start = 0
		}
		end := start + maxLines
		if end > len(lines) {
			end = len(lines)
		}
		slice = lines[start:end]
	} else {
		start := len(lines) - maxLines
		if start < 0 {
			start = 0
		}
		slice = lines[start:]
	}
	out := make([]string, 0, len(slice))
	for _, l := range slice {
		l = strings.TrimRight(l, " \t")
		if l == "" {
			continue
		}
		// Strip leading RFC3339 timestamp GitHub prepends ("2026-12-08T12:00:01.1234567Z ").
		if len(l) > 29 && l[4] == '-' && l[10] == 'T' && l[28] == ' ' {
			l = l[29:]
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return "(empty log)"
	}
	return strings.Join(out, "\n")
}
