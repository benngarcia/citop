package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// GitLabProvider connects to GitLab CI REST v4 (gitlab.com or self-hosted).
type GitLabProvider struct {
	project string // e.g. "gitlab-org/cli"
	baseURL string // e.g. "https://gitlab.com"
	http    *ETagClient

	tokenOnce sync.Once
	token     string
}

// NewGitLabProvider builds a GitLab CI provider.
func NewGitLabProvider(project, baseURL string, httpClient *ETagClient) *GitLabProvider {
	if baseURL == "" {
		baseURL = "https://gitlab.com"
	}
	if httpClient == nil {
		httpClient = NewETagClient(12*time.Second, true)
	}
	return &GitLabProvider{
		project: strings.Trim(project, "/"),
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    httpClient,
	}
}

func (g *GitLabProvider) Kind() model.ProviderKind { return model.ProviderGitLab }
func (g *GitLabProvider) TargetLabel() string      { return "gl:" + g.project }

func (g *GitLabProvider) authToken() string {
	g.tokenOnce.Do(func() {
		for _, env := range []string{"CITOP_GITLAB_TOKEN", "GITLAB_TOKEN"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				g.token = v
				return
			}
		}
		// Lightweight check of glab CLI config without extra YAML dependencies.
		if cfgDir, err := os.UserConfigDir(); err == nil {
			b, err := os.ReadFile(filepath.Join(cfgDir, "glab-cli", "config.yml"))
			if err == nil {
				for _, line := range strings.Split(string(b), "\n") {
					trimmed := strings.TrimSpace(line)
					if strings.HasPrefix(trimmed, "token:") {
						tok := strings.TrimSpace(strings.TrimPrefix(trimmed, "token:"))
						tok = strings.Trim(tok, `"'`)
						if tok != "" {
							g.token = tok
							return
						}
					}
				}
			}
		}
	})
	return g.token
}

// buildProjectURL constructs a GitLab v4 URL preserving %2F in RawPath so Go's
// net/http does not unescape the encoded namespace/project identifier.
func (g *GitLabProvider) buildProjectURL(suffix, rawQuery string) (*url.URL, error) {
	base, err := url.Parse(g.baseURL)
	if err != nil {
		return nil, err
	}
	escapedProj := url.PathEscape(g.project)
	basePath := strings.TrimRight(base.Path, "/")
	u := &url.URL{
		Scheme:   base.Scheme,
		Host:     base.Host,
		Path:     basePath + "/api/v4/projects/" + g.project + suffix,
		RawPath:  basePath + "/api/v4/projects/" + escapedProj + suffix,
		RawQuery: rawQuery,
	}
	return u, nil
}

func (g *GitLabProvider) newReq(ctx context.Context, method, suffix, rawQuery string) (*http.Request, error) {
	u, err := g.buildProjectURL(suffix, rawQuery)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	// Preserve RawPath verbatim.
	req.URL = u
	req.Header.Set("Accept", "application/json")
	if tok := g.authToken(); tok != "" {
		req.Header.Set("PRIVATE-TOKEN", tok)
	}
	return req, nil
}

func mapGitLabStatus(s string) model.RunStatus {
	switch strings.ToLower(s) {
	case "created", "waiting_for_resource", "preparing", "pending", "manual", "scheduled":
		return model.StatusQueued
	case "running":
		return model.StatusRunning
	case "success":
		return model.StatusPassed
	case "failed":
		return model.StatusFailed
	case "canceled", "cancelled":
		return model.StatusCanceled
	case "skipped":
		return model.StatusSkipped
	default:
		return model.StatusQueued
	}
}

type glPipeline struct {
	ID        int64     `json:"id"`
	IID       int       `json:"iid"`
	Ref       string    `json:"ref"`
	SHA       string    `json:"sha"`
	Status    string    `json:"status"`
	Source    string    `json:"source"`
	WebURL    string    `json:"web_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (g *GitLabProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	req, err := g.newReq(ctx, http.MethodGet, "/pipelines", fmt.Sprintf("per_page=%d", limit))
	if err != nil {
		return nil, RateInfo{Remaining: -1}, err
	}
	body, rate, status, err := g.http.GetJSON(ctx, req)
	if err != nil {
		return nil, rate, err
	}
	if status == http.StatusTooManyRequests {
		return nil, rate, fmt.Errorf("gitlab rate limited (HTTP 429)")
	}
	if status < 200 || status >= 300 {
		return nil, rate, fmt.Errorf("gitlab HTTP %d for %s", status, g.project)
	}
	var pipes []glPipeline
	if err := json.Unmarshal(body, &pipes); err != nil {
		return nil, rate, fmt.Errorf("decode gitlab pipelines: %w", err)
	}

	runs := make([]model.Run, 0, len(pipes))
	for _, p := range pipes {
		st := mapGitLabStatus(p.Status)
		sha := p.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		var fin time.Time
		if st.IsTerminal() {
			fin = p.UpdatedAt
		}
		num := p.IID
		if num == 0 {
			num = int(p.ID)
		}
		wf := p.Source
		if wf == "" {
			wf = "pipeline"
		}
		r := model.Run{
			ID:        strconv.FormatInt(p.ID, 10),
			Provider:  model.ProviderGitLab,
			Repo:      g.project,
			Workflow:  wf,
			Number:    num,
			Branch:    p.Ref,
			CommitSHA: sha,
			Event:     p.Source,
			Status:    st,
			WebURL:    p.WebURL,
			CreatedAt: p.CreatedAt,
			UpdatedAt: p.UpdatedAt,
			FinishedAt: fin,
		}
		if st.IsTerminal() {
			cacheKey := fmt.Sprintf("gl:%s:%s", g.project, r.ID)
			if jobs, ok := g.http.GetHydratedJobs(cacheKey); ok {
				r.Jobs = jobs
				r.JobsLoaded = true
			}
		}
		runs = append(runs, r)
	}
	return runs, rate, nil
}

type glJob struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Stage          string    `json:"stage"`
	Status         string    `json:"status"`
	WebURL         string    `json:"web_url"`
	CreatedAt      time.Time `json:"created_at"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
	Duration       float64   `json:"duration"`
	QueuedDuration float64   `json:"queued_duration"`
	TagList        []string  `json:"tag_list"`
	Runner         *struct {
		Description string `json:"description"`
	} `json:"runner"`
	Commit *struct {
		Title string `json:"title"`
	} `json:"commit"`
	User *struct {
		Username string `json:"username"`
	} `json:"user"`
}

func (g *GitLabProvider) HydrateRun(ctx context.Context, run model.Run) (model.Run, error) {
	cacheKey := fmt.Sprintf("gl:%s:%s", g.project, run.ID)
	if run.Status.IsTerminal() {
		if jobs, ok := g.http.GetHydratedJobs(cacheKey); ok {
			run.Jobs = jobs
			run.JobsLoaded = true
			return run, nil
		}
	}
	req, err := g.newReq(ctx, http.MethodGet, fmt.Sprintf("/pipelines/%s/jobs", run.ID), "per_page=100")
	if err != nil {
		return run, err
	}
	body, _, status, err := g.http.GetJSON(ctx, req)
	if err != nil {
		return run, err
	}
	if status < 200 || status >= 300 {
		return run, fmt.Errorf("gitlab jobs HTTP %d", status)
	}
	var glJobs []glJob
	if err := json.Unmarshal(body, &glJobs); err != nil {
		return run, err
	}
	jobs := make([]model.Job, 0, len(glJobs))
	var maxFin time.Time
	for _, gj := range glJobs {
		if run.CommitTitle == "" && gj.Commit != nil {
			run.CommitTitle = firstLine(gj.Commit.Title)
		}
		if run.Actor == "" && gj.User != nil {
			run.Actor = gj.User.Username
		}
		runnerLbl := ""
		runnerName := ""
		if gj.Runner != nil {
			runnerName = gj.Runner.Description
		}
		if len(gj.TagList) > 0 {
			runnerLbl = strings.Join(gj.TagList, ",")
		} else if runnerName != "" {
			runnerLbl = runnerName
		} else {
			runnerLbl = "gitlab-shared"
		}
		qOverride := time.Duration(gj.QueuedDuration * float64(time.Second))
		if !gj.FinishedAt.IsZero() && gj.FinishedAt.After(maxFin) {
			maxFin = gj.FinishedAt
		}
		name := gj.Name
		if gj.Stage != "" {
			name = gj.Stage + " / " + gj.Name
		}
		jobs = append(jobs, model.Job{
			ID:                    strconv.FormatInt(gj.ID, 10),
			Name:                  name,
			Status:                mapGitLabStatus(gj.Status),
			RunnerLabel:           runnerLbl,
			RunnerName:            runnerName,
			WebURL:                gj.WebURL,
			CreatedAt:             gj.CreatedAt,
			StartedAt:             gj.StartedAt,
			FinishedAt:            gj.FinishedAt,
			QueueDurationOverride: qOverride,
			StepsLoaded:           false,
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
	if run.Status.IsTerminal() && !maxFin.IsZero() {
		run.FinishedAt = maxFin
		g.http.PutHydratedJobs(cacheKey, jobs)
	}
	return run, nil
}

func (g *GitLabProvider) FetchFailureLog(ctx context.Context, run model.Run, job model.Job) (string, error) {
	req, err := g.newReq(ctx, http.MethodGet, fmt.Sprintf("/jobs/%s/trace", job.ID), "")
	if err != nil {
		return "", err
	}
	resp, err := g.http.Client.Do(req)
	if err != nil {
		return "", redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("gitlab trace unavailable (HTTP %d)", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return "", redactError(err)
	}
	return extractFailureTail(string(raw), 40), nil
}

func (g *GitLabProvider) Rerun(ctx context.Context, run model.Run) error {
	return g.postAction(ctx, fmt.Sprintf("/pipelines/%s/retry", run.ID))
}

func (g *GitLabProvider) Cancel(ctx context.Context, run model.Run) error {
	return g.postAction(ctx, fmt.Sprintf("/pipelines/%s/cancel", run.ID))
}

func (g *GitLabProvider) postAction(ctx context.Context, suffix string) error {
	if g.authToken() == "" {
		return fmt.Errorf("action requires GitLab auth (set GITLAB_TOKEN)")
	}
	req, err := g.newReq(ctx, http.MethodPost, suffix, "")
	if err != nil {
		return err
	}
	resp, err := g.http.Client.Do(req)
	if err != nil {
		return redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gitlab action failed (HTTP %d)", resp.StatusCode)
	}
	return nil
}
