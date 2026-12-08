package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// BuildkiteProvider connects to Buildkite REST v2.
type BuildkiteProvider struct {
	org      string
	pipeline string
	baseURL  string
	token    string
	http     *ETagClient
}

// NewBuildkiteProvider constructs a Buildkite provider for "org/pipeline".
func NewBuildkiteProvider(target, baseURL string, httpClient *ETagClient) *BuildkiteProvider {
	parts := strings.SplitN(strings.Trim(target, "/"), "/", 2)
	org, pipe := "", ""
	if len(parts) == 2 {
		org, pipe = parts[0], parts[1]
	}
	if baseURL == "" {
		baseURL = "https://api.buildkite.com"
	}
	if httpClient == nil {
		httpClient = NewETagClient(12*time.Second, true)
	}
	tok := strings.TrimSpace(os.Getenv("CITOP_BUILDKITE_TOKEN"))
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("BUILDKITE_API_TOKEN"))
	}
	return &BuildkiteProvider{
		org:      org,
		pipeline: pipe,
		baseURL:  strings.TrimRight(baseURL, "/"),
		token:    tok,
		http:     httpClient,
	}
}

func (b *BuildkiteProvider) Kind() model.ProviderKind { return model.ProviderBuildkite }
func (b *BuildkiteProvider) TargetLabel() string      { return "bk:" + b.org + "/" + b.pipeline }

func (b *BuildkiteProvider) newReq(ctx context.Context, method, path string) (*http.Request, error) {
	if b.token == "" {
		return nil, fmt.Errorf("BUILDKITE_API_TOKEN is required for Buildkite")
	}
	req, err := http.NewRequestWithContext(ctx, method, b.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func mapBuildkiteStatus(s string) model.RunStatus {
	switch strings.ToLower(s) {
	case "scheduled", "assigned", "accepted", "waiting", "limited", "creating":
		return model.StatusQueued
	case "running", "canceling":
		return model.StatusRunning
	case "passed", "soft_failed":
		return model.StatusPassed
	case "failed", "broken", "timed_out":
		return model.StatusFailed
	case "canceled":
		return model.StatusCanceled
	case "skipped":
		return model.StatusSkipped
	default:
		return model.StatusQueued
	}
}

type bkBuild struct {
	ID         string    `json:"id"`
	Number     int       `json:"number"`
	State      string    `json:"state"`
	Branch     string    `json:"branch"`
	Commit     string    `json:"commit"`
	Message    string    `json:"message"`
	WebURL     string    `json:"web_url"`
	CreatedAt  time.Time `json:"created_at"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Author     struct {
		Name string `json:"name"`
	} `json:"author"`
	Jobs []struct {
		ID              string    `json:"id"`
		Type            string    `json:"type"`
		Name            string    `json:"name"`
		State           string    `json:"state"`
		WebURL          string    `json:"web_url"`
		CreatedAt       time.Time `json:"created_at"`
		RunnableAt      time.Time `json:"runnable_at"`
		StartedAt       time.Time `json:"started_at"`
		FinishedAt      time.Time `json:"finished_at"`
		AgentQueryRules []string  `json:"agent_query_rules"`
		Agent           *struct {
			Hostname string `json:"hostname"`
		} `json:"agent"`
	} `json:"jobs"`
}

func (b *BuildkiteProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	path := fmt.Sprintf("/v2/organizations/%s/pipelines/%s/builds?per_page=%d", b.org, b.pipeline, limit)
	req, err := b.newReq(ctx, http.MethodGet, path)
	if err != nil {
		return nil, RateInfo{Remaining: -1}, err
	}
	body, rate, status, err := b.http.GetJSON(ctx, req)
	if err != nil {
		return nil, rate, err
	}
	if status < 200 || status >= 300 {
		return nil, rate, fmt.Errorf("buildkite HTTP %d for %s/%s", status, b.org, b.pipeline)
	}
	var builds []bkBuild
	if err := json.Unmarshal(body, &builds); err != nil {
		return nil, rate, fmt.Errorf("decode buildkite builds: %w", err)
	}

	runs := make([]model.Run, 0, len(builds))
	for _, bb := range builds {
		sha := bb.Commit
		if len(sha) > 7 {
			sha = sha[:7]
		}
		jobs := make([]model.Job, 0, len(bb.Jobs))
		for _, bj := range bb.Jobs {
			if bj.Type != "" && bj.Type != "script" {
				continue
			}
			created := bj.RunnableAt
			if created.IsZero() {
				created = bj.CreatedAt
			}
			runnerLbl := "buildkite-agent"
			runnerName := ""
			if bj.Agent != nil {
				runnerName = bj.Agent.Hostname
			}
			if len(bj.AgentQueryRules) > 0 {
				runnerLbl = strings.Join(bj.AgentQueryRules, ",")
			} else if runnerName != "" {
				runnerLbl = runnerName
			}
			jobs = append(jobs, model.Job{
				ID:          bj.ID,
				Name:        bj.Name,
				Status:      mapBuildkiteStatus(bj.State),
				RunnerLabel: runnerLbl,
				RunnerName:  runnerName,
				WebURL:      bj.WebURL,
				CreatedAt:   created,
				StartedAt:   bj.StartedAt,
				FinishedAt:  bj.FinishedAt,
			})
		}
		runs = append(runs, model.Run{
			ID:           fmt.Sprintf("%d", bb.Number),
			Provider:     model.ProviderBuildkite,
			Repo:         b.org + "/" + b.pipeline,
			Workflow:     b.pipeline,
			Number:       bb.Number,
			Branch:       bb.Branch,
			CommitSHA:    sha,
			CommitTitle:  firstLine(bb.Message),
			Actor:        bb.Author.Name,
			Status:       mapBuildkiteStatus(bb.State),
			WebURL:       bb.WebURL,
			CreatedAt:    bb.CreatedAt,
			RunStartedAt: bb.StartedAt,
			FinishedAt:   bb.FinishedAt,
			Jobs:         jobs,
			JobsLoaded:   true,
		})
	}
	return runs, rate, nil
}

func (b *BuildkiteProvider) HydrateRun(_ context.Context, run model.Run) (model.Run, error) {
	return run, nil
}

func (b *BuildkiteProvider) FetchFailureLog(ctx context.Context, run model.Run, job model.Job) (string, error) {
	path := fmt.Sprintf("/v2/organizations/%s/pipelines/%s/builds/%s/jobs/%s/log", b.org, b.pipeline, run.ID, job.ID)
	req, err := b.newReq(ctx, http.MethodGet, path)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/plain")
	resp, err := b.http.Client.Do(req)
	if err != nil {
		return "", redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("buildkite log HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return "", redactError(err)
	}
	return extractFailureTail(string(raw), 40), nil
}

func (b *BuildkiteProvider) Rerun(ctx context.Context, run model.Run) error {
	path := fmt.Sprintf("/v2/organizations/%s/pipelines/%s/builds/%s/rebuild", b.org, b.pipeline, run.ID)
	req, err := b.newReq(ctx, http.MethodPut, path)
	if err != nil {
		return err
	}
	resp, err := b.http.Client.Do(req)
	if err != nil {
		return redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("buildkite rebuild HTTP %d", resp.StatusCode)
	}
	return nil
}

func (b *BuildkiteProvider) Cancel(ctx context.Context, run model.Run) error {
	path := fmt.Sprintf("/v2/organizations/%s/pipelines/%s/builds/%s/cancel", b.org, b.pipeline, run.ID)
	req, err := b.newReq(ctx, http.MethodPut, path)
	if err != nil {
		return err
	}
	resp, err := b.http.Client.Do(req)
	if err != nil {
		return redactError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("buildkite cancel HTTP %d", resp.StatusCode)
	}
	return nil
}
