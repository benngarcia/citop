package provider

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// RateInfo summarizes upstream API rate-limit and ETag cache state.
type RateInfo struct {
	Remaining int       // -1 when unknown
	Limit     int       // 0 when unknown
	ResetAt   time.Time
	CacheHit  bool // true when served via HTTP 304 ETag at 0 rate cost
}

// Provider fetches CI runs, step-level job details, logs, and control actions
// from a single upstream target.
type Provider interface {
	Kind() model.ProviderKind
	TargetLabel() string
	FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error)
	HydrateRun(ctx context.Context, run model.Run) (model.Run, error)
	FetchFailureLog(ctx context.Context, run model.Run, job model.Job) (string, error)
	Rerun(ctx context.Context, run model.Run) error
	Cancel(ctx context.Context, run model.Run) error
}

// AggregateResult bundles runs and rate telemetry across one or more providers.
type AggregateResult struct {
	Runs     []model.Run
	Rate     RateInfo
	Warnings []string
}

// FetchAll queries every provider concurrently and merges runs newest-first.
func FetchAll(ctx context.Context, providers []Provider, limitPerProvider int) AggregateResult {
	if limitPerProvider <= 0 {
		limitPerProvider = 20
	}
	type item struct {
		runs []model.Run
		rate RateInfo
		err  error
		lbl  string
	}
	results := make([]item, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(idx int, prov Provider) {
			defer wg.Done()
			runs, rate, err := prov.FetchRuns(ctx, limitPerProvider)
			results[idx] = item{runs: runs, rate: rate, err: err, lbl: prov.TargetLabel()}
		}(i, p)
	}
	wg.Wait()

	out := AggregateResult{
		Rate: RateInfo{Remaining: -1},
	}
	allCacheHits := len(results) > 0
	for _, r := range results {
		if r.err != nil {
			out.Warnings = append(out.Warnings, r.lbl+": "+r.err.Error())
			allCacheHits = false
			continue
		}
		out.Runs = append(out.Runs, r.runs...)
		if !r.rate.CacheHit {
			allCacheHits = false
		}
		if r.rate.Remaining >= 0 {
			if out.Rate.Remaining < 0 || r.rate.Remaining < out.Rate.Remaining {
				out.Rate.Remaining = r.rate.Remaining
				out.Rate.Limit = r.rate.Limit
				out.Rate.ResetAt = r.rate.ResetAt
			}
		}
	}
	out.Rate.CacheHit = allCacheHits && len(out.Runs) > 0

	sort.SliceStable(out.Runs, func(i, j int) bool {
		ri, rj := out.Runs[i], out.Runs[j]
		ai, aj := ri.Status.IsActive(), rj.Status.IsActive()
		if ai != aj {
			return ai // active (running/queued) runs stay pinned at top
		}
		if ai && aj && ri.Status != rj.Status {
			return ri.Status == model.StatusRunning // running above queued
		}
		ti := model.RunAnchorStart(ri)
		tj := model.RunAnchorStart(rj)
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return ri.ID > rj.ID
	})
	return out
}

// HydrateTop concurrently hydrates job/step timings for up to maxHydrate runs
// that are not yet hydrated.
func HydrateTop(ctx context.Context, providers []Provider, runs []model.Run, maxHydrate int) []model.Run {
	if len(runs) == 0 || maxHydrate <= 0 {
		return runs
	}
	byTarget := make(map[string]Provider, len(providers))
	for _, p := range providers {
		byTarget[string(p.Kind())+":"+strings.ToLower(p.TargetLabel())] = p
		byTarget[string(p.Kind())] = p
	}

	out := make([]model.Run, len(runs))
	copy(out, runs)

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	count := 0
	for i := range out {
		if out[i].JobsLoaded && out[i].Status.IsTerminal() {
			continue
		}
		if count >= maxHydrate {
			break
		}
		prov := findProviderForRun(providers, out[i])
		if prov == nil {
			continue
		}
		count++
		wg.Add(1)
		go func(idx int, p Provider, r model.Run) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			hydrated, err := p.HydrateRun(ctx, r)
			if err == nil {
				out[idx] = hydrated
			}
		}(i, prov, out[i])
	}
	wg.Wait()
	return out
}

func findProviderForRun(providers []Provider, r model.Run) Provider {
	for _, p := range providers {
		if p.Kind() != r.Provider {
			continue
		}
		lbl := strings.ToLower(p.TargetLabel())
		repo := strings.ToLower(r.Repo)
		if strings.HasSuffix(lbl, repo) || lbl == repo {
			return p
		}
	}
	for _, p := range providers {
		if p.Kind() == r.Provider {
			return p
		}
	}
	return nil
}

// FindProviderForRun locates the owning provider for a run.
func FindProviderForRun(providers []Provider, r model.Run) Provider {
	return findProviderForRun(providers, r)
}
