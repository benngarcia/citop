package model

import "time"

// ProviderKind identifies the upstream CI system.
type ProviderKind string

const (
	ProviderGitHub    ProviderKind = "github"
	ProviderGitLab    ProviderKind = "gitlab"
	ProviderBuildkite ProviderKind = "buildkite"
	ProviderCircleCI  ProviderKind = "circleci"
	ProviderJSON      ProviderKind = "json"
	ProviderDemo      ProviderKind = "demo"
)

// ShortLabel returns a compact 2-4 char badge for narrow terminal columns.
func (p ProviderKind) ShortLabel() string {
	switch p {
	case ProviderGitHub:
		return "gh"
	case ProviderGitLab:
		return "gl"
	case ProviderBuildkite:
		return "bk"
	case ProviderCircleCI:
		return "cci"
	case ProviderJSON:
		return "json"
	case ProviderDemo:
		return "demo"
	default:
		return string(p)
	}
}

// RunStatus is the normalized lifecycle state of a run, job, or step.
type RunStatus string

const (
	StatusQueued   RunStatus = "queued"
	StatusRunning  RunStatus = "running"
	StatusPassed   RunStatus = "passed"
	StatusFailed   RunStatus = "failed"
	StatusCanceled RunStatus = "canceled"
	StatusSkipped  RunStatus = "skipped"
)

// IsActive reports whether the item is currently in flight.
func (s RunStatus) IsActive() bool {
	return s == StatusQueued || s == StatusRunning
}

// IsTerminal reports whether the item has reached a final state.
func (s RunStatus) IsTerminal() bool {
	return !s.IsActive()
}

// PhaseKind classifies wall-clock time into three physical buckets.
type PhaseKind string

const (
	PhaseQueue PhaseKind = "queue"
	PhaseSetup PhaseKind = "setup"
	PhaseWork  PhaseKind = "work"
)

// Step is a single command or action executed inside a job.
type Step struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Status     RunStatus `json:"status"`
	Phase      PhaseKind `json:"phase,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

// Job is a single scheduled execution unit within a run.
type Job struct {
	ID                    string        `json:"id"`
	Name                  string        `json:"name"`
	Status                RunStatus     `json:"status"`
	RunnerLabel           string        `json:"runner_label,omitempty"`
	RunnerName            string        `json:"runner_name,omitempty"`
	WebURL                string        `json:"web_url,omitempty"`
	CreatedAt             time.Time     `json:"created_at,omitempty"`
	StartedAt             time.Time     `json:"started_at,omitempty"`
	FinishedAt            time.Time     `json:"finished_at,omitempty"`
	QueueDurationOverride time.Duration `json:"queue_duration_ns,omitempty"`
	Steps                 []Step        `json:"steps,omitempty"`
	StepsLoaded           bool          `json:"steps_loaded,omitempty"`
	FailureSnippet        string        `json:"failure_snippet,omitempty"`
}

// Run is a single CI pipeline or workflow execution.
type Run struct {
	ID           string       `json:"id"`
	Provider     ProviderKind `json:"provider"`
	Repo         string       `json:"repo"`
	Workflow     string       `json:"workflow"`
	Number       int          `json:"number"`
	Branch       string       `json:"branch"`
	CommitSHA    string       `json:"commit_sha,omitempty"`
	CommitTitle  string       `json:"commit_title,omitempty"`
	Actor        string       `json:"actor,omitempty"`
	Event        string       `json:"event,omitempty"`
	Status       RunStatus    `json:"status"`
	WebURL       string       `json:"web_url,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	RunStartedAt time.Time    `json:"run_started_at,omitempty"`
	UpdatedAt    time.Time    `json:"updated_at,omitempty"`
	FinishedAt   time.Time    `json:"finished_at,omitempty"`
	Jobs         []Job        `json:"jobs,omitempty"`
	JobsLoaded   bool         `json:"jobs_loaded,omitempty"`
}

// WorkflowKey uniquely identifies a workflow within a repository.
func (r Run) WorkflowKey() string {
	return string(r.Provider) + ":" + r.Repo + "::" + r.Workflow
}

// PrimaryRunner returns the dominant runner label observed across the run's jobs.
func (r Run) PrimaryRunner() string {
	if len(r.Jobs) == 0 {
		return ""
	}
	counts := make(map[string]int, len(r.Jobs))
	best := ""
	bestCount := 0
	for _, j := range r.Jobs {
		lbl := j.EffectiveRunnerLabel()
		if lbl == "" {
			continue
		}
		counts[lbl]++
		if counts[lbl] > bestCount || (counts[lbl] == bestCount && lbl < best) {
			best = lbl
			bestCount = counts[lbl]
		}
	}
	return best
}

// EffectiveRunnerLabel returns RunnerLabel or falls back to a normalized RunnerName.
func (j Job) EffectiveRunnerLabel() string {
	if j.RunnerLabel != "" {
		return j.RunnerLabel
	}
	return j.RunnerName
}

// PhaseBreakdown summarizes how wall-clock seconds were spent.
type PhaseBreakdown struct {
	Wall          time.Duration
	Queue         time.Duration
	Setup         time.Duration
	Work          time.Duration
	UsefulPct     float64
	Concurrency   float64
	CriticalJobID string
	Estimated     bool
}

// TemporalDelta compares a run's elapsed time against a baseline.
type TemporalDelta struct {
	HasBaseline   bool
	BaselineLabel string
	BaselineWall  time.Duration
	Diff          time.Duration // current - baseline; negative means faster
	Speedup       float64       // baseline/current when faster (>1), or current/baseline when slower (>1)
	Faster        bool
	IsActive      bool // true while the run is still queued or running
}

// CohortStats aggregates timing distributions for a runner cohort.
type CohortStats struct {
	Key            string
	Provider       ProviderKind
	Repo           string
	RunnerLabel    string
	SampleCount    int
	PassRate       float64
	P50Wall        time.Duration
	P95Wall        time.Duration
	P50Queue       time.Duration
	P50Setup       time.Duration
	P50Work        time.Duration
	UsefulPct      float64
	RelativeFactor float64 // P50Wall / fastest.P50Wall
}

// StepBottleneck tracks recurring slow steps for the Pulse view.
type StepBottleneck struct {
	Name      string
	Phase     PhaseKind
	Count     int
	P50       time.Duration
	TotalTime time.Duration
}

// PulseSummary aggregates historical wait-time metrics across a run window.
type PulseSummary struct {
	RunCount        int
	PassedCount     int
	FailedCount     int
	TotalWall       time.Duration
	TotalQueue      time.Duration
	TotalSetup      time.Duration
	TotalWork       time.Duration
	WastePct        float64
	MedianWall      time.Duration
	P95Wall         time.Duration
	MedianFailTime  time.Duration
	TopSlowSteps    []StepBottleneck
}
