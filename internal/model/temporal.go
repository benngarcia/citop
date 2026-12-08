package model

import (
	"math"
	"sort"
	"strings"
	"time"
)

var defaultSetupSubstrings = []string{
	"set up job",
	"setup job",
	"complete job",
	"initialize containers",
	"pulling ",
	"checkout",
	"actions/checkout",
	"setup-",
	"set up ",
	"restore cache",
	"save cache",
	"actions/cache",
	"cache ",
	"install dependencies",
	"install deps",
	"install toolchain",
	"install rust",
	"install go",
	"install node",
	"install python",
	"install uv",
	"install bun",
	"install pnpm",
	"rust-toolchain",
	"mise-action",
	"docker/setup-",
	"docker/login-",
	"npm ci",
	"npm install",
	"pnpm install",
	"yarn install",
	"bun install",
	"pip install",
	"uv sync",
	"poetry install",
	"bundle install",
	"cargo fetch",
	"go mod download",
	"apt-get install",
	"apk add",
	"brew install",
	"configure aws",
	"prepare environment",
	"boot runner",
	"bootstrap",
}

// ClassifyStepPhase deterministically separates setup/cache/lifecycle overhead
// from active compile/lint/test work.
func ClassifyStepPhase(stepName string, extraSetupPatterns []string) PhaseKind {
	lower := strings.ToLower(strings.TrimSpace(stepName))
	if lower == "" {
		return PhaseWork
	}
	if strings.HasPrefix(lower, "post ") || strings.HasPrefix(lower, "pre ") {
		return PhaseSetup
	}
	for _, pat := range extraSetupPatterns {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p != "" && strings.Contains(lower, p) {
			return PhaseSetup
		}
	}
	for _, sub := range defaultSetupSubstrings {
		if strings.Contains(lower, sub) {
			return PhaseSetup
		}
	}
	return PhaseWork
}

// RunAnchorStart returns the effective start time of a run.
// Using RunStartedAt when newer than CreatedAt avoids attributing multi-day gaps
// before manual GitHub Actions reruns to runner queue wait.
func RunAnchorStart(r Run) time.Time {
	if !r.RunStartedAt.IsZero() && (r.CreatedAt.IsZero() || r.RunStartedAt.After(r.CreatedAt)) {
		return r.RunStartedAt
	}
	return r.CreatedAt
}

// RunEffectiveEnd returns the wall-clock end timestamp of a run.
func RunEffectiveEnd(r Run, now time.Time) time.Time {
	start := RunAnchorStart(r)
	if r.Status.IsActive() {
		if now.Before(start) {
			return start
		}
		return now
	}
	end := r.FinishedAt
	for _, j := range r.Jobs {
		if !j.FinishedAt.IsZero() && j.FinishedAt.After(end) {
			end = j.FinishedAt
		}
	}
	if end.IsZero() {
		end = r.UpdatedAt
	}
	if end.IsZero() || end.Before(start) {
		return start
	}
	return end
}

type phaseSpan struct {
	start time.Time
	end   time.Time
	phase PhaseKind
}

func clampDuration(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}

func jobSpans(j Job, runStart time.Time, now time.Time) (spans []phaseSpan, jobStart time.Time, jobEnd time.Time, activeDur time.Duration, estimated bool) {
	if j.Status == StatusSkipped {
		return nil, runStart, runStart, 0, false
	}
	created := j.CreatedAt
	if created.IsZero() || created.Before(runStart) {
		created = runStart
	}

	// Queue span.
	var qStart, qEnd time.Time
	if j.QueueDurationOverride > 0 {
		if !j.StartedAt.IsZero() {
			qEnd = j.StartedAt
			qStart = qEnd.Add(-j.QueueDurationOverride)
			if qStart.Before(runStart) {
				qStart = runStart
			}
		} else if j.Status == StatusQueued {
			qEnd = now
			qStart = qEnd.Add(-j.QueueDurationOverride)
			if qStart.Before(runStart) {
				qStart = runStart
			}
		}
	} else {
		if !j.StartedAt.IsZero() {
			if j.StartedAt.After(created) {
				qStart = created
				qEnd = j.StartedAt
			}
		} else if j.Status == StatusQueued {
			if now.After(created) {
				qStart = created
				qEnd = now
			}
		}
	}
	if !qStart.IsZero() && qEnd.After(qStart) {
		spans = append(spans, phaseSpan{start: qStart, end: qEnd, phase: PhaseQueue})
	}

	// Active execution span (Setup + Work).
	if !j.StartedAt.IsZero() {
		aStart := j.StartedAt
		if aStart.Before(runStart) {
			aStart = runStart
		}
		aEnd := j.FinishedAt
		if aEnd.IsZero() {
			if j.Status.IsActive() {
				aEnd = now
			} else {
				aEnd = aStart
			}
		}
		if aEnd.Before(aStart) {
			aEnd = aStart
		}
		activeDur = aEnd.Sub(aStart)

		if len(j.Steps) > 0 {
			stepSpans := make([]phaseSpan, 0, len(j.Steps))
			for _, st := range j.Steps {
				if st.Status == StatusSkipped || st.StartedAt.IsZero() {
					continue
				}
				sStart := st.StartedAt
				if sStart.Before(aStart) {
					sStart = aStart
				}
				sEnd := st.FinishedAt
				if sEnd.IsZero() {
					if st.Status.IsActive() {
						sEnd = now
					} else {
						sEnd = sStart
					}
				}
				if sEnd.After(aEnd) {
					sEnd = aEnd
				}
				if !sEnd.After(sStart) {
					continue
				}
				ph := st.Phase
				if ph == "" {
					ph = ClassifyStepPhase(st.Name, nil)
				}
				stepSpans = append(stepSpans, phaseSpan{start: sStart, end: sEnd, phase: ph})
			}
			if len(stepSpans) > 0 {
				// Base active window fills tiny inter-step gaps as runner Setup overhead;
				// step spans override via sweep-line precedence (Work > Setup).
				spans = append(spans, phaseSpan{start: aStart, end: aEnd, phase: PhaseSetup})
				spans = append(spans, stepSpans...)
			} else if activeDur > 0 {
				spans = append(spans, phaseSpan{start: aStart, end: aEnd, phase: PhaseWork})
				estimated = !j.StepsLoaded
			}
		} else if activeDur > 0 {
			spans = append(spans, phaseSpan{start: aStart, end: aEnd, phase: PhaseWork})
			estimated = !j.StepsLoaded
		}

		jobStart = created
		if !qStart.IsZero() && qStart.Before(jobStart) {
			jobStart = qStart
		}
		jobEnd = aEnd
	} else {
		jobStart = created
		if !qEnd.IsZero() {
			jobEnd = qEnd
		} else {
			jobEnd = created
		}
	}

	return spans, jobStart, jobEnd, activeDur, estimated
}

func sweepPhases(spans []phaseSpan, clipStart, clipEnd time.Time) (queue, setup, work time.Duration) {
	if !clipEnd.After(clipStart) || len(spans) == 0 {
		return 0, 0, 0
	}
	clipped := make([]phaseSpan, 0, len(spans))
	points := make([]time.Time, 0, len(spans)*2)
	for _, sp := range spans {
		s := sp.start
		e := sp.end
		if s.Before(clipStart) {
			s = clipStart
		}
		if e.After(clipEnd) {
			e = clipEnd
		}
		if !e.After(s) {
			continue
		}
		clipped = append(clipped, phaseSpan{start: s, end: e, phase: sp.phase})
		points = append(points, s, e)
	}
	if len(clipped) == 0 {
		return 0, 0, 0
	}
	sort.Slice(points, func(i, j int) bool { return points[i].Before(points[j]) })
	// Deduplicate timestamps.
	uniq := points[:0]
	for _, p := range points {
		if len(uniq) == 0 || !p.Equal(uniq[len(uniq)-1]) {
			uniq = append(uniq, p)
		}
	}

	for i := 0; i+1 < len(uniq); i++ {
		segStart := uniq[i]
		segEnd := uniq[i+1]
		dt := segEnd.Sub(segStart)
		if dt <= 0 {
			continue
		}
		prio := 0 // 1=Queue, 2=Setup, 3=Work
		for _, sp := range clipped {
			if !sp.start.After(segStart) && !sp.end.Before(segEnd) {
				switch sp.phase {
				case PhaseWork:
					prio = 3
				case PhaseSetup:
					if prio < 2 {
						prio = 2
					}
				case PhaseQueue:
					if prio < 1 {
						prio = 1
					}
				}
				if prio == 3 {
					break
				}
			}
		}
		switch prio {
		case 3:
			work += dt
		case 2:
			setup += dt
		case 1:
			queue += dt
		}
	}
	return queue, setup, work
}

// ComputeJobPhases computes Queue, Setup, and Work durations for a single job.
func ComputeJobPhases(j Job, runStart time.Time, now time.Time) PhaseBreakdown {
	if j.Status == StatusSkipped {
		return PhaseBreakdown{}
	}
	if runStart.IsZero() {
		runStart = j.CreatedAt
		if runStart.IsZero() {
			runStart = j.StartedAt
		}
	}
	spans, jStart, jEnd, activeDur, est := jobSpans(j, runStart, now)
	wall := clampDuration(jEnd.Sub(jStart))
	q, s, w := sweepPhases(spans, jStart, jEnd)
	if j.QueueDurationOverride > 0 && q == 0 && j.Status != StatusSkipped {
		q = j.QueueDurationOverride
		if wall < q+activeDur {
			wall = q + activeDur
		}
	}
	useful := 0.0
	if wall > 0 {
		useful = math.Min(100, math.Max(0, float64(w)/float64(wall)*100))
	}
	return PhaseBreakdown{
		Wall:          wall,
		Queue:         q,
		Setup:         s,
		Work:          w,
		UsefulPct:     useful,
		Concurrency:   1.0,
		CriticalJobID: j.ID,
		Estimated:     est,
	}
}

// ComputeRunPhases projects all jobs of a run onto its wall-clock timeline via
// exact sweep-line union (Work > Setup > Queue) and identifies the critical job.
func ComputeRunPhases(r Run, now time.Time) PhaseBreakdown {
	runStart := RunAnchorStart(r)
	runEnd := RunEffectiveEnd(r, now)
	wall := clampDuration(runEnd.Sub(runStart))

	if len(r.Jobs) == 0 {
		var q, w time.Duration
		if r.Status == StatusQueued {
			q = wall
		} else {
			w = wall
		}
		useful := 0.0
		if wall > 0 {
			useful = float64(w) / float64(wall) * 100
		}
		return PhaseBreakdown{
			Wall:        wall,
			Queue:       q,
			Work:        w,
			UsefulPct:   useful,
			Concurrency: 1.0,
			Estimated:   true,
		}
	}

	var allSpans []phaseSpan
	var totalJobActive time.Duration
	estimated := !r.JobsLoaded

	var earliestFailJob string
	var earliestFailTime time.Time
	var latestJob string
	var latestEndTime time.Time

	for _, j := range r.Jobs {
		if j.Status == StatusSkipped {
			continue
		}
		spans, _, jEnd, activeDur, est := jobSpans(j, runStart, now)
		if est {
			estimated = true
		}
		allSpans = append(allSpans, spans...)
		totalJobActive += activeDur

		if jEnd.After(runEnd) {
			runEnd = jEnd
		}
		if j.Status == StatusFailed {
			ft := jEnd
			if earliestFailJob == "" || ft.Before(earliestFailTime) {
				earliestFailJob = j.ID
				earliestFailTime = ft
			}
		}
		if latestJob == "" || jEnd.After(latestEndTime) {
			latestJob = j.ID
			latestEndTime = jEnd
		}
	}

	wall = clampDuration(runEnd.Sub(runStart))
	q, s, w := sweepPhases(allSpans, runStart, runEnd)

	// Any uncovered gap between jobs (e.g. stage fan-out handoff) counts as Queue wait
	// only if there is no active work, keeping Queue+Setup+Work <= Wall strictly.
	useful := 0.0
	if wall > 0 {
		useful = math.Min(100, math.Max(0, float64(w)/float64(wall)*100))
	}
	wallActive := s + w
	conc := 1.0
	if wallActive > 0 && totalJobActive > 0 {
		conc = float64(totalJobActive) / float64(wallActive)
		if conc < 1.0 {
			conc = 1.0
		}
	}

	crit := latestJob
	if r.Status == StatusFailed && earliestFailJob != "" {
		crit = earliestFailJob
	}

	return PhaseBreakdown{
		Wall:          wall,
		Queue:         q,
		Setup:         s,
		Work:          w,
		UsefulPct:     useful,
		Concurrency:   conc,
		CriticalJobID: crit,
		Estimated:     estimated,
	}
}

// ComputeDelta compares current against a baseline duration.
func ComputeDelta(current PhaseBreakdown, baseline PhaseBreakdown, label string, hasBaseline bool) TemporalDelta {
	if !hasBaseline || baseline.Wall <= 0 {
		return TemporalDelta{}
	}
	diff := current.Wall - baseline.Wall
	faster := diff < 0
	var speedup float64
	if current.Wall > 0 {
		if faster {
			speedup = float64(baseline.Wall) / float64(current.Wall)
		} else {
			speedup = float64(current.Wall) / float64(baseline.Wall)
		}
	}
	return TemporalDelta{
		HasBaseline:   true,
		BaselineLabel: label,
		BaselineWall:  baseline.Wall,
		Diff:          diff,
		Speedup:       speedup,
		Faster:        faster,
	}
}

// PercentileDuration returns the p-th percentile (0..100) of a slice of durations.
func PercentileDuration(vals []time.Duration, p float64) time.Duration {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]time.Duration, len(vals))
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if len(cp) == 1 || p <= 0 {
		return cp[0]
	}
	if p >= 100 {
		return cp[len(cp)-1]
	}
	rank := (p / 100.0) * float64(len(cp)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return cp[lo]
	}
	frac := rank - float64(lo)
	return time.Duration(float64(cp[lo]) + frac*float64(cp[hi]-cp[lo]))
}

func isDefaultBranch(branch string) bool {
	b := strings.ToLower(strings.TrimSpace(branch))
	return b == "main" || b == "master" || b == "trunk"
}

// ComputeWorkflowBaselines computes rolling median (p50) breakdowns per workflow,
// preferring default-branch passing runs when at least 3 samples exist.
func ComputeWorkflowBaselines(runs []Run, now time.Time) map[string]PhaseBreakdown {
	type bucket struct {
		defaultBranch []PhaseBreakdown
		allPassing    []PhaseBreakdown
	}
	groups := make(map[string]*bucket)
	for _, r := range runs {
		if r.Status != StatusPassed {
			continue
		}
		pb := ComputeRunPhases(r, now)
		if pb.Wall <= 0 {
			continue
		}
		k := r.WorkflowKey()
		b, ok := groups[k]
		if !ok {
			b = &bucket{}
			groups[k] = b
		}
		b.allPassing = append(b.allPassing, pb)
		if isDefaultBranch(r.Branch) {
			b.defaultBranch = append(b.defaultBranch, pb)
		}
	}

	out := make(map[string]PhaseBreakdown, len(groups))
	for k, b := range groups {
		src := b.allPassing
		if len(b.defaultBranch) >= 3 {
			src = b.defaultBranch
		}
		if len(src) == 0 {
			continue
		}
		walls := make([]time.Duration, len(src))
		queues := make([]time.Duration, len(src))
		setups := make([]time.Duration, len(src))
		works := make([]time.Duration, len(src))
		for i, pb := range src {
			walls[i] = pb.Wall
			queues[i] = pb.Queue
			setups[i] = pb.Setup
			works[i] = pb.Work
		}
		p50Wall := PercentileDuration(walls, 50)
		p50Work := PercentileDuration(works, 50)
		useful := 0.0
		if p50Wall > 0 {
			useful = math.Min(100, float64(p50Work)/float64(p50Wall)*100)
		}
		out[k] = PhaseBreakdown{
			Wall:      p50Wall,
			Queue:     PercentileDuration(queues, 50),
			Setup:     PercentileDuration(setups, 50),
			Work:      p50Work,
			UsefulPct: useful,
		}
	}
	return out
}

// ComputeCohorts aggregates completed runs by runner label cohort for side-by-side
// temporal comparison on a shared axis.
func ComputeCohorts(runs []Run, groupByRepo bool, now time.Time) []CohortStats {
	type sample struct {
		pb     PhaseBreakdown
		passed bool
	}
	type cohortAcc struct {
		provider ProviderKind
		repo     string
		runner   string
		samples  []sample
	}

	acc := make(map[string]*cohortAcc)
	for _, r := range runs {
		if r.Status.IsActive() || r.Status == StatusSkipped {
			continue
		}
		runner := r.PrimaryRunner()
		if runner == "" {
			runner = string(r.Provider) + "-default"
		}
		pb := ComputeRunPhases(r, now)
		if pb.Wall <= 0 {
			continue
		}
		key := runner
		repoLabel := r.Repo
		if groupByRepo {
			key = string(r.Provider) + "|" + r.Repo + "|" + runner
		} else {
			key = string(r.Provider) + "|" + runner
			repoLabel = ""
		}
		c, ok := acc[key]
		if !ok {
			c = &cohortAcc{
				provider: r.Provider,
				repo:     repoLabel,
				runner:   runner,
			}
			acc[key] = c
		}
		c.samples = append(c.samples, sample{pb: pb, passed: r.Status == StatusPassed})
	}

	cohorts := make([]CohortStats, 0, len(acc))
	for k, c := range acc {
		walls := make([]time.Duration, len(c.samples))
		queues := make([]time.Duration, len(c.samples))
		setups := make([]time.Duration, len(c.samples))
		works := make([]time.Duration, len(c.samples))
		passed := 0
		for i, s := range c.samples {
			walls[i] = s.pb.Wall
			queues[i] = s.pb.Queue
			setups[i] = s.pb.Setup
			works[i] = s.pb.Work
			if s.passed {
				passed++
			}
		}
		p50Wall := PercentileDuration(walls, 50)
		p95Wall := PercentileDuration(walls, 95)
		p50Q := PercentileDuration(queues, 50)
		p50S := PercentileDuration(setups, 50)
		p50W := PercentileDuration(works, 50)
		useful := 0.0
		if p50Wall > 0 {
			useful = math.Min(100, float64(p50W)/float64(p50Wall)*100)
		}
		cohorts = append(cohorts, CohortStats{
			Key:         k,
			Provider:    c.provider,
			Repo:        c.repo,
			RunnerLabel: c.runner,
			SampleCount: len(c.samples),
			PassRate:    float64(passed) / float64(len(c.samples)) * 100.0,
			P50Wall:     p50Wall,
			P95Wall:     p95Wall,
			P50Queue:    p50Q,
			P50Setup:    p50S,
			P50Work:     p50W,
			UsefulPct:   useful,
		})
	}

	sort.Slice(cohorts, func(i, j int) bool {
		if cohorts[i].P50Wall != cohorts[j].P50Wall {
			return cohorts[i].P50Wall < cohorts[j].P50Wall
		}
		return cohorts[i].RunnerLabel < cohorts[j].RunnerLabel
	})

	if len(cohorts) > 0 && cohorts[0].P50Wall > 0 {
		fastest := float64(cohorts[0].P50Wall)
		for i := range cohorts {
			cohorts[i].RelativeFactor = float64(cohorts[i].P50Wall) / fastest
		}
	}
	return cohorts
}

// ComputePulseSummary calculates cumulative wait-time tax and recurring slowest steps.
func ComputePulseSummary(runs []Run, now time.Time, maxSteps int) PulseSummary {
	var sum PulseSummary
	var walls []time.Duration
	var failWalls []time.Duration

	type stepAcc struct {
		phase PhaseKind
		durs  []time.Duration
		total time.Duration
	}
	stepMap := make(map[string]*stepAcc)

	for _, r := range runs {
		if r.Status == StatusSkipped {
			continue
		}
		pb := ComputeRunPhases(r, now)
		sum.RunCount++
		switch r.Status {
		case StatusPassed:
			sum.PassedCount++
		case StatusFailed:
			sum.FailedCount++
			if pb.Wall > 0 {
				failWalls = append(failWalls, pb.Wall)
			}
		}
		sum.TotalWall += pb.Wall
		sum.TotalQueue += pb.Queue
		sum.TotalSetup += pb.Setup
		sum.TotalWork += pb.Work
		if pb.Wall > 0 {
			walls = append(walls, pb.Wall)
		}

		for _, j := range r.Jobs {
			for _, st := range j.Steps {
				if st.Status == StatusSkipped || st.StartedAt.IsZero() {
					continue
				}
				end := st.FinishedAt
				if end.IsZero() {
					if st.Status.IsActive() {
						end = now
					} else {
						continue
					}
				}
				d := clampDuration(end.Sub(st.StartedAt))
				if d <= 0 {
					continue
				}
				ph := st.Phase
				if ph == "" {
					ph = ClassifyStepPhase(st.Name, nil)
				}
				sa, ok := stepMap[st.Name]
				if !ok {
					sa = &stepAcc{phase: ph}
					stepMap[st.Name] = sa
				}
				sa.durs = append(sa.durs, d)
				sa.total += d
			}
		}
	}

	if sum.TotalWall > 0 {
		sum.WastePct = math.Min(100, float64(sum.TotalQueue+sum.TotalSetup)/float64(sum.TotalWall)*100)
	}
	sum.MedianWall = PercentileDuration(walls, 50)
	sum.P95Wall = PercentileDuration(walls, 95)
	sum.MedianFailTime = PercentileDuration(failWalls, 50)

	bottlenecks := make([]StepBottleneck, 0, len(stepMap))
	for name, sa := range stepMap {
		bottlenecks = append(bottlenecks, StepBottleneck{
			Name:      name,
			Phase:     sa.phase,
			Count:     len(sa.durs),
			P50:       PercentileDuration(sa.durs, 50),
			TotalTime: sa.total,
		})
	}
	sort.Slice(bottlenecks, func(i, j int) bool {
		if bottlenecks[i].TotalTime != bottlenecks[j].TotalTime {
			return bottlenecks[i].TotalTime > bottlenecks[j].TotalTime
		}
		return bottlenecks[i].Name < bottlenecks[j].Name
	})
	if maxSteps > 0 && len(bottlenecks) > maxSteps {
		bottlenecks = bottlenecks[:maxSteps]
	}
	sum.TopSlowSteps = bottlenecks
	return sum
}
