package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// DemoProvider supplies a deterministic, live-ticking multi-provider CI dataset
// illustrating temporal phase decomposition (Queue / Setup / Work), critical-path
// bottlenecks, and runner cohort speed differences without network access.
type DemoProvider struct {
	anchor time.Time
}

// NewDemoProvider constructs a DemoProvider anchored at t0 (defaults to time.Now()).
func NewDemoProvider(t0 time.Time) *DemoProvider {
	if t0.IsZero() {
		t0 = time.Now()
	}
	return &DemoProvider{anchor: t0}
}

func (d *DemoProvider) Kind() model.ProviderKind { return model.ProviderDemo }
func (d *DemoProvider) TargetLabel() string      { return "demo:multi-ci" }

func (d *DemoProvider) FetchRuns(_ context.Context, _ int) ([]model.Run, RateInfo, error) {
	now := d.anchor
	runs := []model.Run{
		// 1. Live in-flight run on a warm runner: ~1s queue, ~1s setup, ticking in Work!
		{
			ID:           "4912",
			Provider:     model.ProviderGitHub,
			Repo:         "acme/search-engine",
			Workflow:     "CI",
			Number:       4912,
			Branch:       "feat/incremental-index",
			CommitSHA:    "8f4c12a",
			CommitTitle:  "stream delta blocks on hot reload",
			Actor:        "maya",
			Event:        "pull_request",
			Status:       model.StatusRunning,
			CreatedAt:    now.Add(-11 * time.Second),
			RunStartedAt: now.Add(-11 * time.Second),
			UpdatedAt:    now,
			JobsLoaded:   true,
			Jobs: []model.Job{
				{
					ID:          "4912-lint",
					Name:        "lint & typecheck",
					Status:      model.StatusPassed,
					RunnerLabel: "warm-microvm-4vcpu",
					CreatedAt:   now.Add(-11 * time.Second),
					StartedAt:   now.Add(-10300 * time.Millisecond),
					FinishedAt:  now.Add(-5200 * time.Millisecond),
					StepsLoaded: true,
					Steps: []model.Step{
						{ID: "1", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-10300 * time.Millisecond), FinishedAt: now.Add(-9600 * time.Millisecond)},
						{ID: "2", Name: "golangci-lint run", Status: model.StatusPassed, Phase: model.PhaseWork, StartedAt: now.Add(-9600 * time.Millisecond), FinishedAt: now.Add(-5200 * time.Millisecond)},
					},
				},
				{
					ID:          "4912-unit",
					Name:        "unit tests (go -race)",
					Status:      model.StatusRunning,
					RunnerLabel: "warm-microvm-4vcpu",
					CreatedAt:   now.Add(-11 * time.Second),
					StartedAt:   now.Add(-10200 * time.Millisecond),
					StepsLoaded: true,
					Steps: []model.Step{
						{ID: "1", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-10200 * time.Millisecond), FinishedAt: now.Add(-9500 * time.Millisecond)},
						{ID: "2", Name: "go test -race ./...", Status: model.StatusRunning, Phase: model.PhaseWork, StartedAt: now.Add(-9500 * time.Millisecond)},
					},
				},
			},
		},

		// 2. Live in-flight run on standard cold cloud runner: already 1m 48s in, still in Setup/Work!
		{
			ID:           "4911",
			Provider:     model.ProviderGitHub,
			Repo:         "acme/search-engine",
			Workflow:     "CI",
			Number:       4911,
			Branch:       "feat/incremental-index",
			CommitSHA:    "8f4c12a",
			CommitTitle:  "stream delta blocks on hot reload",
			Actor:        "maya",
			Event:        "pull_request",
			Status:       model.StatusRunning,
			CreatedAt:    now.Add(-108 * time.Second),
			RunStartedAt: now.Add(-108 * time.Second),
			UpdatedAt:    now,
			JobsLoaded:   true,
			Jobs: []model.Job{
				{
					ID:          "4911-lint",
					Name:        "lint & typecheck",
					Status:      model.StatusPassed,
					RunnerLabel: "ubuntu-latest",
					CreatedAt:   now.Add(-108 * time.Second),
					StartedAt:   now.Add(-82 * time.Second),
					FinishedAt:  now.Add(-24 * time.Second),
					StepsLoaded: true,
					Steps: []model.Step{
						{ID: "1", Name: "Set up job", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-82 * time.Second), FinishedAt: now.Add(-76 * time.Second)},
						{ID: "2", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-76 * time.Second), FinishedAt: now.Add(-69 * time.Second)},
						{ID: "3", Name: "Restore cache", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-69 * time.Second), FinishedAt: now.Add(-46 * time.Second)},
						{ID: "4", Name: "golangci-lint run", Status: model.StatusPassed, Phase: model.PhaseWork, StartedAt: now.Add(-46 * time.Second), FinishedAt: now.Add(-24 * time.Second)},
					},
				},
				{
					ID:          "4911-unit",
					Name:        "unit tests (go -race)",
					Status:      model.StatusRunning,
					RunnerLabel: "ubuntu-latest",
					CreatedAt:   now.Add(-108 * time.Second),
					StartedAt:   now.Add(-78 * time.Second),
					StepsLoaded: true,
					Steps: []model.Step{
						{ID: "1", Name: "Set up job", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-78 * time.Second), FinishedAt: now.Add(-71 * time.Second)},
						{ID: "2", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-71 * time.Second), FinishedAt: now.Add(-64 * time.Second)},
						{ID: "3", Name: "actions/setup-go@v5", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-64 * time.Second), FinishedAt: now.Add(-42 * time.Second)},
						{ID: "4", Name: "Restore cache", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-42 * time.Second), FinishedAt: now.Add(-18 * time.Second)},
						{ID: "5", Name: "go test -race ./...", Status: model.StatusRunning, Phase: model.PhaseWork, StartedAt: now.Add(-18 * time.Second)},
					},
				},
			},
		},

		// 3. Failed run with rich step waterfall & assertion log (shows slow failure feedback).
		{
			ID:           "4910",
			Provider:     model.ProviderGitHub,
			Repo:         "acme/search-engine",
			Workflow:     "CI",
			Number:       4910,
			Branch:       "fix/shard-rebalance",
			CommitSHA:    "3b19e04",
			CommitTitle:  "rebalance lease table on failover",
			Actor:        "devon",
			Event:        "pull_request",
			Status:       model.StatusFailed,
			CreatedAt:    now.Add(-9 * time.Minute),
			RunStartedAt: now.Add(-9 * time.Minute),
			FinishedAt:   now.Add(-9*time.Minute + 168*time.Second),
			JobsLoaded:   true,
			Jobs: []model.Job{
				{
					ID:          "4910-lint",
					Name:        "lint & typecheck",
					Status:      model.StatusPassed,
					RunnerLabel: "ubuntu-latest",
					CreatedAt:   now.Add(-9 * time.Minute),
					StartedAt:   now.Add(-9*time.Minute + 24*time.Second),
					FinishedAt:  now.Add(-9*time.Minute + 82*time.Second),
					StepsLoaded: true,
					Steps: []model.Step{
						{ID: "1", Name: "Set up job", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 24*time.Second), FinishedAt: now.Add(-9*time.Minute + 31*time.Second)},
						{ID: "2", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 31*time.Second), FinishedAt: now.Add(-9*time.Minute + 38*time.Second)},
						{ID: "3", Name: "Restore cache", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 38*time.Second), FinishedAt: now.Add(-9*time.Minute + 60*time.Second)},
						{ID: "4", Name: "golangci-lint run", Status: model.StatusPassed, Phase: model.PhaseWork, StartedAt: now.Add(-9*time.Minute + 60*time.Second), FinishedAt: now.Add(-9*time.Minute + 82*time.Second)},
					},
				},
				{
					ID:          "4910-integration",
					Name:        "integration suite",
					Status:      model.StatusFailed,
					RunnerLabel: "ubuntu-latest",
					CreatedAt:   now.Add(-9 * time.Minute),
					StartedAt:   now.Add(-9*time.Minute + 31*time.Second),
					FinishedAt:  now.Add(-9*time.Minute + 168*time.Second),
					StepsLoaded: true,
					FailureSnippet: `=== RUN   TestLeaseFailoverRebalance
    lease_test.go:184: shard 7 owner mismatch after node-2 drain
        want: node-3 (epoch 14)
        got:  node-1 (epoch 13)
--- FAIL: TestLeaseFailoverRebalance (4.12s)
FAIL    github.com/acme/search-engine/internal/lease    41.802s`,
					Steps: []model.Step{
						{ID: "1", Name: "Set up job", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 31*time.Second), FinishedAt: now.Add(-9*time.Minute + 39*time.Second)},
						{ID: "2", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 39*time.Second), FinishedAt: now.Add(-9*time.Minute + 47*time.Second)},
						{ID: "3", Name: "actions/setup-go@v5", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 47*time.Second), FinishedAt: now.Add(-9*time.Minute + 68*time.Second)},
						{ID: "4", Name: "Restore cache", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 68*time.Second), FinishedAt: now.Add(-9*time.Minute + 112*time.Second)},
						{ID: "5", Name: "go test ./internal/lease/...", Status: model.StatusFailed, Phase: model.PhaseWork, StartedAt: now.Add(-9*time.Minute + 112*time.Second), FinishedAt: now.Add(-9*time.Minute + 162*time.Second)},
						{ID: "6", Name: "Post actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: now.Add(-9*time.Minute + 162*time.Second), FinishedAt: now.Add(-9*time.Minute + 168*time.Second)},
					},
				},
			},
		},
	}

	// Historical completed runs across 4 runner cohorts + 3 providers for rich Runners & Pulse views.
	type cohortSeed struct {
		provider model.ProviderKind
		repo     string
		runner   string
		branch   string
		q, s, w  []int // seconds
	}
	seeds := []cohortSeed{
		{
			provider: model.ProviderGitHub,
			repo:     "acme/search-engine",
			runner:   "warm-microvm-4vcpu",
			branch:   "main",
			q:        []int{1, 1, 1, 1, 1},
			s:        []int{1, 2, 1, 1, 2},
			w:        []int{12, 11, 13, 12, 14},
		},
		{
			provider: model.ProviderBuildkite,
			repo:     "acme/search-engine",
			runner:   "bk-nvme-4vcpu",
			branch:   "main",
			q:        []int{4, 5, 3, 6, 4},
			s:        []int{22, 26, 21, 24, 25},
			w:        []int{38, 42, 39, 41, 40},
		},
		{
			provider: model.ProviderGitLab,
			repo:     "acme/billing-api",
			runner:   "gitlab-linux-medium",
			branch:   "main",
			q:        []int{18, 22, 16, 25, 19},
			s:        []int{48, 52, 44, 55, 50},
			w:        []int{54, 58, 51, 61, 56},
		},
		{
			provider: model.ProviderGitHub,
			repo:     "acme/search-engine",
			runner:   "ubuntu-latest",
			branch:   "main",
			q:        []int{26, 31, 22, 34, 29, 28},
			s:        []int{88, 94, 84, 98, 91, 92},
			w:        []int{76, 81, 74, 84, 79, 78},
		},
	}

	runNum := 4909
	minutesAgo := 14
	for round := 0; round < 6; round++ {
		for _, cs := range seeds {
			if round >= len(cs.q) {
				continue
			}
			q := time.Duration(cs.q[round]) * time.Second
			s := time.Duration(cs.s[round]) * time.Second
			w := time.Duration(cs.w[round]) * time.Second
			start := now.Add(-time.Duration(minutesAgo) * time.Minute)
			fin := start.Add(q + s + w)
			id := fmt.Sprintf("%d", runNum)
			runs = append(runs, model.Run{
				ID:           id,
				Provider:     cs.provider,
				Repo:         cs.repo,
				Workflow:     "CI",
				Number:       runNum,
				Branch:       cs.branch,
				CommitSHA:    fmt.Sprintf("a%06x", runNum*17),
				CommitTitle:  fmt.Sprintf("merge PR #%d: tighten query planner", runNum-4100),
				Actor:        "alex",
				Event:        "push",
				Status:       model.StatusPassed,
				CreatedAt:    start,
				RunStartedAt: start,
				FinishedAt:   fin,
				JobsLoaded:   true,
				Jobs: []model.Job{
					{
						ID:          id + "-test",
						Name:        "build & test",
						Status:      model.StatusPassed,
						RunnerLabel: cs.runner,
						CreatedAt:   start,
						StartedAt:   start.Add(q),
						FinishedAt:  fin,
						StepsLoaded: true,
						Steps: []model.Step{
							{ID: "1", Name: "actions/checkout@v4", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: start.Add(q), FinishedAt: start.Add(q + s/4)},
							{ID: "2", Name: "Restore cache", Status: model.StatusPassed, Phase: model.PhaseSetup, StartedAt: start.Add(q + s/4), FinishedAt: start.Add(q + s)},
							{ID: "3", Name: "go test -race ./...", Status: model.StatusPassed, Phase: model.PhaseWork, StartedAt: start.Add(q + s), FinishedAt: fin},
						},
					},
				},
			})
			runNum--
			minutesAgo += 9
		}
	}

	return runs, RateInfo{Remaining: -1, CacheHit: true}, nil
}

func (d *DemoProvider) HydrateRun(_ context.Context, run model.Run) (model.Run, error) {
	return run, nil
}

func (d *DemoProvider) FetchFailureLog(_ context.Context, _ model.Run, job model.Job) (string, error) {
	if job.FailureSnippet != "" {
		return job.FailureSnippet, nil
	}
	return "All steps passed; no error output.", nil
}

func (d *DemoProvider) Rerun(_ context.Context, run model.Run) error {
	return fmt.Errorf("demo mode: simulated rerun for #%d", run.Number)
}

func (d *DemoProvider) Cancel(_ context.Context, run model.Run) error {
	return fmt.Errorf("demo mode: simulated cancel for #%d", run.Number)
}
