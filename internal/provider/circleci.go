package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// CircleCIProvider connects to CircleCI API v2.
type CircleCIProvider struct {
	slug    string // e.g. "gh/org/repo"
	baseURL string
	http    *ETagClient

	tokenOnce sync.Once
	token     string
}

// NewCircleCIProvider builds a CircleCI provider for "[gh|gl|bb]/org/repo".
func NewCircleCIProvider(slug, baseURL string, httpClient *ETagClient) *CircleCIProvider {
	if baseURL == "" {
		baseURL = "https://circleci.com"
	}
	if httpClient == nil {
		httpClient = NewETagClient(12*time.Second, true)
	}
	return &CircleCIProvider{
		slug:    strings.Trim(slug, "/"),
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    httpClient,
	}
}

func (c *CircleCIProvider) Kind() model.ProviderKind { return model.ProviderCircleCI }
func (c *CircleCIProvider) TargetLabel() string      { return "cci:" + c.slug }

func (c *CircleCIProvider) authToken() string {
	c.tokenOnce.Do(func() {
		for _, env := range []string{"CITOP_CIRCLE_TOKEN", "CIRCLE_TOKEN"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				c.token = v
				return
			}
		}
		if home, err := os.UserHomeDir(); err == nil {
			b, err := os.ReadFile(filepath.Join(home, ".circleci", "cli.yml"))
			if err == nil {
				for _, line := range strings.Split(string(b), "\n") {
					trimmed := strings.TrimSpace(line)
					if strings.HasPrefix(trimmed, "token:") {
						tok := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "token:")), `"'`)
						if tok != "" {
							c.token = tok
							return
						}
					}
				}
			}
		}
	})
	return c.token
}

func (c *CircleCIProvider) newReq(ctx context.Context, method, path string) (*http.Request, error) {
	tok := c.authToken()
	if tok == "" {
		return nil, fmt.Errorf("CIRCLE_TOKEN is required for CircleCI")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Circle-Token", tok)
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func mapCircleStatus(s string) model.RunStatus {
	switch strings.ToLower(s) {
	case "queued", "not_running", "on_hold", "blocked":
		return model.StatusQueued
	case "running":
		return model.StatusRunning
	case "success":
		return model.StatusPassed
	case "failed", "failing", "error", "infrastructure_fail", "timedout":
		return model.StatusFailed
	case "canceled", "cancelled":
		return model.StatusCanceled
	case "not_run":
		return model.StatusSkipped
	default:
		return model.StatusQueued
	}
}

type cciPipelinesResp struct {
	Items []struct {
		ID        string    `json:"id"`
		Number    int       `json:"number"`
		CreatedAt time.Time `json:"created_at"`
		VCS       struct {
			Branch   string `json:"branch"`
			Revision string `json:"revision"`
			Commit   struct {
				Subject string `json:"subject"`
			} `json:"commit"`
		} `json:"vcs"`
		Trigger struct {
			Actor struct {
				Login string `json:"login"`
			} `json:"actor"`
		} `json:"trigger"`
	} `json:"items"`
}

type cciWorkflowsResp struct {
	Items []struct {
		ID        string    `json:"id"`
		Name      string    `json:"name"`
		Status    string    `json:"status"`
		CreatedAt time.Time `json:"created_at"`
		StoppedAt time.Time `json:"stopped_at"`
	} `json:"items"`
}

type cciJobsResp struct {
	Items []struct {
		ID        string    `json:"id"`
		Name      string    `json:"name"`
		Status    string    `json:"status"`
		JobNumber int       `json:"job_number"`
		StartedAt time.Time `json:"started_at"`
		StoppedAt time.Time `json:"stopped_at"`
	} `json:"items"`
}

func (c *CircleCIProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	if limit <= 0 || limit > 20 {
		limit = 12
	}
	req, err := c.newReq(ctx, http.MethodGet, fmt.Sprintf("/api/v2/project/%s/pipeline", c.slug))
	if err != nil {
		return nil, RateInfo{Remaining: -1}, err
	}
	body, rate, status, err := c.http.GetJSON(ctx, req)
	if err != nil {
		return nil, rate, err
	}
	if status < 200 || status >= 300 {
		return nil, rate, fmt.Errorf("circleci HTTP %d for %s", status, c.slug)
	}
	var pipes cciPipelinesResp
	if err := json.Unmarshal(body, &pipes); err != nil {
		return nil, rate, err
	}
	maxPipes := limit
	if len(pipes.Items) < maxPipes {
		maxPipes = len(pipes.Items)
	}
	runs := make([]model.Run, 0, maxPipes)
	for _, p := range pipes.Items[:maxPipes] {
		wReq, err := c.newReq(ctx, http.MethodGet, fmt.Sprintf("/api/v2/pipeline/%s/workflow", p.ID))
		if err != nil {
			continue
		}
		wBody, _, wStatus, err := c.http.GetJSON(ctx, wReq)
		if err != nil || wStatus < 200 || wStatus >= 300 {
			continue
		}
		var wfs cciWorkflowsResp
		if err := json.Unmarshal(wBody, &wfs); err != nil {
			continue
		}
		sha := p.VCS.Revision
		if len(sha) > 7 {
			sha = sha[:7]
		}
		for _, wf := range wfs.Items {
			runs = append(runs, model.Run{
				ID:          wf.ID,
				Provider:    model.ProviderCircleCI,
				Repo:        c.slug,
				Workflow:    wf.Name,
				Number:      p.Number,
				Branch:      p.VCS.Branch,
				CommitSHA:   sha,
				CommitTitle: firstLine(p.VCS.Commit.Subject),
				Actor:       p.Trigger.Actor.Login,
				Status:      mapCircleStatus(wf.Status),
				WebURL:      fmt.Sprintf("https://app.circleci.com/pipelines/%s/%d/workflows/%s", c.slug, p.Number, wf.ID),
				CreatedAt:   wf.CreatedAt,
				FinishedAt:  wf.StoppedAt,
			})
		}
	}
	return runs, rate, nil
}

func (c *CircleCIProvider) HydrateRun(ctx context.Context, run model.Run) (model.Run, error) {
	cacheKey := fmt.Sprintf("cci:%s:%s", c.slug, run.ID)
	if run.Status.IsTerminal() {
		if jobs, ok := c.http.GetHydratedJobs(cacheKey); ok {
			run.Jobs = jobs
			run.JobsLoaded = true
			return run, nil
		}
	}
	req, err := c.newReq(ctx, http.MethodGet, fmt.Sprintf("/api/v2/workflow/%s/job", run.ID))
	if err != nil {
		return run, err
	}
	body, _, status, err := c.http.GetJSON(ctx, req)
	if err != nil {
		return run, err
	}
	if status < 200 || status >= 300 {
		return run, fmt.Errorf("circleci jobs HTTP %d", status)
	}
	var payload cciJobsResp
	if err := json.Unmarshal(body, &payload); err != nil {
		return run, err
	}
	jobs := make([]model.Job, 0, len(payload.Items))
	for _, cj := range payload.Items {
		jobs = append(jobs, model.Job{
			ID:          cj.ID,
			Name:        cj.Name,
			Status:      mapCircleStatus(cj.Status),
			RunnerLabel: "circleci",
			CreatedAt:   run.CreatedAt,
			StartedAt:   cj.StartedAt,
			FinishedAt:  cj.StoppedAt,
		})
	}
	run.Jobs = jobs
	run.JobsLoaded = true
	if run.Status.IsTerminal() {
		c.http.PutHydratedJobs(cacheKey, jobs)
	}
	return run, nil
}

func (c *CircleCIProvider) FetchFailureLog(_ context.Context, _ model.Run, job model.Job) (string, error) {
	return fmt.Sprintf("Open CircleCI web view for full job step output (%s).", job.Name), nil
}

func (c *CircleCIProvider) Rerun(ctx context.Context, run model.Run) error {
	req, err := c.newReq(ctx, http.MethodPost, fmt.Sprintf("/api/v2/workflow/%s/rerun", run.ID))
	if err != nil {
		return err
	}
	resp, err := c.http.Client.Do(req)
	if err != nil {
		return redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("circleci rerun HTTP %d", resp.StatusCode)
	}
	return nil
}

func (c *CircleCIProvider) Cancel(ctx context.Context, run model.Run) error {
	req, err := c.newReq(ctx, http.MethodPost, fmt.Sprintf("/api/v2/workflow/%s/cancel", run.ID))
	if err != nil {
		return err
	}
	resp, err := c.http.Client.Do(req)
	if err != nil {
		return redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("circleci cancel HTTP %d", resp.StatusCode)
	}
	return nil
}
