package model

import (
	"testing"
	"time"
)

func TestClassifyStepPhase(t *testing.T) {
	cases := []struct {
		name string
		want PhaseKind
	}{
		{"Set up job", PhaseSetup},
		{"actions/checkout@v4", PhaseSetup},
		{"Restore cache", PhaseSetup},
		{"Post actions/checkout@v4", PhaseSetup},
		{"npm ci", PhaseSetup},
		{"uv sync --frozen", PhaseSetup},
		{"cargo fetch", PhaseSetup},
		{"go test -race ./...", PhaseWork},
		{"cargo test --workspace", PhaseWork},
		{"Run Playwright E2E", PhaseWork},
		{"Lint & Typecheck", PhaseWork},
	}
	for _, tc := range cases {
		got := ClassifyStepPhase(tc.name, nil)
		if got != tc.want {
			t.Errorf("ClassifyStepPhase(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRunAnchorStartManualRerun(t *testing.T) {
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	rerunStarted := created.Add(48 * time.Hour)
	finished := rerunStarted.Add(30 * time.Second)
	r := Run{
		ID:           "1",
		Status:       StatusPassed,
		CreatedAt:    created,
		RunStartedAt: rerunStarted,
		FinishedAt:   finished,
		JobsLoaded:   true,
		Jobs: []Job{{
			ID:          "j1",
			Status:      StatusPassed,
			CreatedAt:   rerunStarted,
			StartedAt:   rerunStarted.Add(2 * time.Second),
			FinishedAt:  finished,
			StepsLoaded: true,
			Steps: []Step{
				{Name: "actions/checkout@v4", Status: StatusPassed, StartedAt: rerunStarted.Add(2 * time.Second), FinishedAt: rerunStarted.Add(5 * time.Second)},
				{Name: "go test ./...", Status: StatusPassed, StartedAt: rerunStarted.Add(5 * time.Second), FinishedAt: finished},
			},
		}},
	}
	pb := ComputeRunPhases(r, finished)
	if pb.Wall != 30*time.Second {
		t.Fatalf("Wall = %v, want 30s (must not count 48h pre-rerun gap)", pb.Wall)
	}
	if pb.Queue != 2*time.Second || pb.Setup != 3*time.Second || pb.Work != 25*time.Second {
		t.Fatalf("phases = Q:%v S:%v W:%v, want Q:2s S:3s W:25s", pb.Queue, pb.Setup, pb.Work)
	}
}

func TestComputeRunPhasesSweepLineParallelMatrix(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	// Job A: Q [0..10s], Setup [10..20s], Work [20..40s]
	// Job B: Q [0..5s],  Setup [5..15s],  Work [15..50s]
	// Precedence Work > Setup > Queue:
	// [0..5s] Queue (5s)
	// [5..15s] Setup (10s)
	// [15..50s] Work (35s) -> Wall=50s, totalActive=(30+45)=75s, wallActive=45s -> Concurrency ~1.67x
	r := Run{
		ID:         "matrix",
		Status:     StatusPassed,
		CreatedAt:  t0,
		FinishedAt: t0.Add(50 * time.Second),
		JobsLoaded: true,
		Jobs: []Job{
			{
				ID:          "job-a",
				Name:        "unit",
				Status:      StatusPassed,
				RunnerLabel: "ubuntu-latest",
				CreatedAt:   t0,
				StartedAt:   t0.Add(10 * time.Second),
				FinishedAt:  t0.Add(40 * time.Second),
				StepsLoaded: true,
				Steps: []Step{
					{Name: "Set up job", Status: StatusPassed, StartedAt: t0.Add(10 * time.Second), FinishedAt: t0.Add(20 * time.Second)},
					{Name: "pytest", Status: StatusPassed, StartedAt: t0.Add(20 * time.Second), FinishedAt: t0.Add(40 * time.Second)},
				},
			},
			{
				ID:          "job-b",
				Name:        "integration",
				Status:      StatusPassed,
				RunnerLabel: "ubuntu-latest",
				CreatedAt:   t0,
				StartedAt:   t0.Add(5 * time.Second),
				FinishedAt:  t0.Add(50 * time.Second),
				StepsLoaded: true,
				Steps: []Step{
					{Name: "Restore cache", Status: StatusPassed, StartedAt: t0.Add(5 * time.Second), FinishedAt: t0.Add(15 * time.Second)},
					{Name: "integration tests", Status: StatusPassed, StartedAt: t0.Add(15 * time.Second), FinishedAt: t0.Add(50 * time.Second)},
				},
			},
		},
	}

	pb := ComputeRunPhases(r, t0.Add(60*time.Second))
	if pb.Wall != 50*time.Second {
		t.Fatalf("Wall = %v, want 50s", pb.Wall)
	}
	if pb.Queue != 5*time.Second || pb.Setup != 10*time.Second || pb.Work != 35*time.Second {
		t.Fatalf("phases = Q:%v S:%v W:%v, want Q:5s S:10s W:35s", pb.Queue, pb.Setup, pb.Work)
	}
	if pb.Queue+pb.Setup+pb.Work > pb.Wall {
		t.Fatalf("invariant violated: Q+S+W (%v) > Wall (%v)", pb.Queue+pb.Setup+pb.Work, pb.Wall)
	}
	if pb.CriticalJobID != "job-b" {
		t.Fatalf("CriticalJobID = %q, want job-b", pb.CriticalJobID)
	}
	if pb.Concurrency < 1.6 || pb.Concurrency > 1.75 {
		t.Fatalf("Concurrency = %.2f, want ~1.67", pb.Concurrency)
	}
}

func TestComputeJobPhasesNegativeSkewClamped(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	j := Job{
		ID:         "skew",
		Status:     StatusPassed,
		CreatedAt:  t0,
		StartedAt:  t0.Add(-500 * time.Millisecond), // NTP skew
		FinishedAt: t0.Add(-100 * time.Millisecond),
	}
	pb := ComputeJobPhases(j, t0, t0.Add(5*time.Second))
	if pb.Wall < 0 || pb.Queue < 0 || pb.Setup < 0 || pb.Work < 0 {
		t.Fatalf("negative duration found: %+v", pb)
	}
}

func TestComputeCohortsAndRelativeSpeed(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	makeRun := func(id, runner string, q, s, w time.Duration) Run {
		return Run{
			ID:         id,
			Provider:   ProviderGitHub,
			Repo:       "org/app",
			Workflow:   "CI",
			Branch:     "main",
			Status:     StatusPassed,
			CreatedAt:  t0,
			FinishedAt: t0.Add(q + s + w),
			JobsLoaded: true,
			Jobs: []Job{{
				ID:          id + "-j",
				Status:      StatusPassed,
				RunnerLabel: runner,
				CreatedAt:   t0,
				StartedAt:   t0.Add(q),
				FinishedAt:  t0.Add(q + s + w),
				StepsLoaded: true,
				Steps: []Step{
					{Name: "Restore cache", Status: StatusPassed, StartedAt: t0.Add(q), FinishedAt: t0.Add(q + s)},
					{Name: "cargo test", Status: StatusPassed, StartedAt: t0.Add(q + s), FinishedAt: t0.Add(q + s + w)},
				},
			}},
		}
	}

	runs := []Run{
		makeRun("f1", "fast-4vcpu", 1*time.Second, 1*time.Second, 13*time.Second),
		makeRun("f2", "fast-4vcpu", 1*time.Second, 2*time.Second, 12*time.Second),
		makeRun("s1", "ubuntu-latest", 30*time.Second, 60*time.Second, 60*time.Second),
		makeRun("s2", "ubuntu-latest", 30*time.Second, 60*time.Second, 60*time.Second),
	}

	cohorts := ComputeCohorts(runs, true, t0.Add(5*time.Minute))
	if len(cohorts) != 2 {
		t.Fatalf("len(cohorts) = %d, want 2", len(cohorts))
	}
	if cohorts[0].RunnerLabel != "fast-4vcpu" || cohorts[0].P50Wall != 15*time.Second {
		t.Fatalf("fastest cohort = %+v, want fast-4vcpu @ 15s", cohorts[0])
	}
	if cohorts[1].RunnerLabel != "ubuntu-latest" || cohorts[1].RelativeFactor != 10.0 {
		t.Fatalf("second cohort = %+v, want ubuntu-latest @ 10.0x", cohorts[1])
	}
}
