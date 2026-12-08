package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

func TestParseTargetAndGitRemote(t *testing.T) {
	cases := []struct {
		in      string
		kind    model.ProviderKind
		project string
	}{
		{"cli/cli", model.ProviderGitHub, "cli/cli"},
		{"gh:BurntSushi/ripgrep", model.ProviderGitHub, "BurntSushi/ripgrep"},
		{"gl:gitlab-org/cli", model.ProviderGitLab, "gitlab-org/cli"},
		{"gl:https://git.corp.example/team/sub/svc", model.ProviderGitLab, "team/sub/svc"},
		{"bk:acme/monorepo", model.ProviderBuildkite, "acme/monorepo"},
		{"cci:gh/acme/api", model.ProviderCircleCI, "gh/acme/api"},
		{"git@github.com:benngarcia/citop.git", model.ProviderGitHub, "benngarcia/citop"},
		{"https://gitlab.com/gitlab-org/cli.git", model.ProviderGitLab, "gitlab-org/cli"},
	}
	for _, tc := range cases {
		spec, err := ParseTarget(tc.in)
		if err != nil {
			t.Fatalf("ParseTarget(%q) err: %v", tc.in, err)
		}
		if spec.Kind != tc.kind || spec.Project != tc.project {
			t.Errorf("ParseTarget(%q) = (%q, %q), want (%q, %q)", tc.in, spec.Kind, spec.Project, tc.kind, tc.project)
		}
	}
}

func TestGitHubProviderETagAndHydrate(t *testing.T) {
	var runCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "4999")
		w.Header().Set("X-RateLimit-Limit", "5000")
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/acme/app/actions/runs/101/jobs"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jobs":[{"id":501,"name":"test","status":"completed","conclusion":"success","runner_name":"runner-1","labels":["arci-4vcpu"],"created_at":"2026-12-08T10:00:00Z","started_at":"2026-12-08T10:00:01Z","completed_at":"2026-12-08T10:00:15Z","steps":[{"name":"actions/checkout@v4","number":1,"status":"completed","conclusion":"success","started_at":"2026-12-08T10:00:01Z","completed_at":"2026-12-08T10:00:02Z"},{"name":"go test ./...","number":2,"status":"completed","conclusion":"success","started_at":"2026-12-08T10:00:02Z","completed_at":"2026-12-08T10:00:15Z"}]}]}`))
		case strings.HasPrefix(r.URL.Path, "/repos/acme/app/actions/runs"):
			runCalls.Add(1)
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":101,"name":"CI","display_title":"fast build","run_number":42,"head_branch":"main","head_sha":"abcdef123456","event":"push","status":"completed","conclusion":"success","html_url":"https://github.com/acme/app/actions/runs/101","created_at":"2026-12-08T10:00:00Z","run_started_at":"2026-12-08T10:00:00Z","updated_at":"2026-12-08T10:00:15Z","actor":{"login":"ben"}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc := NewETagClient(5*time.Second, false)
	gh := NewGitHubProvider("acme/app", srv.URL, hc)
	gh.token = "test-tok"

	runs, rate, err := gh.FetchRuns(context.Background(), 10)
	if err != nil {
		t.Fatalf("FetchRuns 1: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != "101" || rate.CacheHit {
		t.Fatalf("unexpected first fetch: runs=%d rate=%+v", len(runs), rate)
	}

	// Second call must hit ETag 304 cache.
	runs2, rate2, err := gh.FetchRuns(context.Background(), 10)
	if err != nil {
		t.Fatalf("FetchRuns 2: %v", err)
	}
	if !rate2.CacheHit || len(runs2) != 1 {
		t.Fatalf("expected ETag CacheHit=true on second fetch, got rate=%+v", rate2)
	}

	hydrated, err := gh.HydrateRun(context.Background(), runs[0])
	if err != nil {
		t.Fatalf("HydrateRun: %v", err)
	}
	if !hydrated.JobsLoaded || len(hydrated.Jobs) != 1 || hydrated.Jobs[0].RunnerLabel != "arci-4vcpu" {
		t.Fatalf("unexpected hydrated jobs: %+v", hydrated.Jobs)
	}
	if len(hydrated.Jobs[0].Steps) != 2 || hydrated.Jobs[0].Steps[0].Phase != model.PhaseSetup || hydrated.Jobs[0].Steps[1].Phase != model.PhaseWork {
		t.Fatalf("unexpected step classification: %+v", hydrated.Jobs[0].Steps)
	}
}

func TestGitLabProviderPreservesEncodedProjectPath(t *testing.T) {
	var seenURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenURI = r.RequestURI
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.RequestURI, "/projects/gitlab-org%2Fcli/pipelines/99/jobs"):
			_, _ = w.Write([]byte(`[{"id":701,"name":"unit","stage":"test","status":"success","created_at":"2026-12-08T10:00:00Z","started_at":"2026-12-08T10:00:12Z","finished_at":"2026-12-08T10:00:52Z","duration":40.0,"queued_duration":12.0,"tag_list":["gitlab-linux-medium"]}]`))
		case strings.Contains(r.RequestURI, "/projects/gitlab-org%2Fcli/pipelines"):
			_, _ = w.Write([]byte(`[{"id":99,"iid":12,"ref":"main","sha":"1234567890","status":"success","source":"push","web_url":"https://gitlab.com/gitlab-org/cli/-/pipelines/99","created_at":"2026-12-08T10:00:00Z","updated_at":"2026-12-08T10:00:52Z"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc := NewETagClient(5*time.Second, false)
	gl := NewGitLabProvider("gitlab-org/cli", srv.URL, hc)
	gl.token = "test-gl"

	runs, _, err := gl.FetchRuns(context.Background(), 10)
	if err != nil {
		t.Fatalf("GitLab FetchRuns: %v (last URI: %s)", err, seenURI)
	}
	if !strings.Contains(seenURI, "gitlab-org%2Fcli") {
		t.Fatalf("GitLab request URI lost %%2F encoding: %q", seenURI)
	}
	if len(runs) != 1 || runs[0].ID != "99" {
		t.Fatalf("unexpected runs: %+v", runs)
	}
	h, err := gl.HydrateRun(context.Background(), runs[0])
	if err != nil {
		t.Fatalf("GitLab HydrateRun: %v", err)
	}
	if len(h.Jobs) != 1 || h.Jobs[0].QueueDurationOverride != 12*time.Second || h.Jobs[0].RunnerLabel != "gitlab-linux-medium" {
		t.Fatalf("unexpected GitLab hydrated job: %+v", h.Jobs)
	}
}

func TestBuildkiteAndCircleCIProviders(t *testing.T) {
	bkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"b1","number":7,"state":"passed","branch":"main","commit":"deadbeef","message":"ship","created_at":"2026-12-08T10:00:00Z","started_at":"2026-12-08T10:00:05Z","finished_at":"2026-12-08T10:00:45Z","jobs":[{"id":"j1","type":"script","name":"test","state":"passed","created_at":"2026-12-08T10:00:00Z","runnable_at":"2026-12-08T10:00:01Z","started_at":"2026-12-08T10:00:05Z","finished_at":"2026-12-08T10:00:45Z","agent_query_rules":["queue=fast"]}]}]`))
	}))
	defer bkSrv.Close()

	bk := NewBuildkiteProvider("acme/core", bkSrv.URL, NewETagClient(5*time.Second, false))
	bk.token = "bk-tok"
	runs, _, err := bk.FetchRuns(context.Background(), 5)
	if err != nil || len(runs) != 1 || runs[0].Jobs[0].RunnerLabel != "queue=fast" {
		t.Fatalf("Buildkite FetchRuns failed: err=%v runs=%+v", err, runs)
	}

	cciSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/pipeline"):
			_, _ = w.Write([]byte(`{"items":[{"id":"p1","number":3,"created_at":"2026-12-08T10:00:00Z","vcs":{"branch":"main","revision":"cafe1234"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/workflow"):
			_, _ = w.Write([]byte(`{"items":[{"id":"w1","name":"build-test","status":"success","created_at":"2026-12-08T10:00:00Z","stopped_at":"2026-12-08T10:01:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/job"):
			_, _ = w.Write([]byte(`{"items":[{"id":"j1","name":"test","status":"success","started_at":"2026-12-08T10:00:10Z","stopped_at":"2026-12-08T10:01:00Z"}]}`))
		}
	}))
	defer cciSrv.Close()

	cci := NewCircleCIProvider("gh/acme/core", cciSrv.URL, NewETagClient(5*time.Second, false))
	cci.token = "cci-tok"
	cRuns, _, err := cci.FetchRuns(context.Background(), 5)
	if err != nil || len(cRuns) != 1 {
		t.Fatalf("CircleCI FetchRuns failed: err=%v runs=%+v", err, cRuns)
	}
	cHyd, err := cci.HydrateRun(context.Background(), cRuns[0])
	if err != nil || len(cHyd.Jobs) != 1 {
		t.Fatalf("CircleCI HydrateRun failed: err=%v jobs=%+v", err, cHyd.Jobs)
	}
}

func TestJSONFileAndDemoProviders(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runs.json")
	payload := `{"runs":[{"id":"1","repo":"acme/x","workflow":"CI","number":1,"branch":"main","status":"passed","created_at":"2026-12-08T10:00:00Z","finished_at":"2026-12-08T10:00:20Z","jobs":[{"id":"j1","name":"test","status":"passed","runner_label":"fast-4vcpu","created_at":"2026-12-08T10:00:00Z","started_at":"2026-12-08T10:00:01Z","finished_at":"2026-12-08T10:00:20Z"}]}]}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	jp := NewJSONFileProvider(path)
	runs, _, err := jp.FetchRuns(context.Background(), 10)
	if err != nil || len(runs) != 1 || runs[0].PrimaryRunner() != "fast-4vcpu" {
		t.Fatalf("JSONFileProvider failed: err=%v runs=%+v", err, runs)
	}

	dp := NewDemoProvider(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	dRuns, _, err := dp.FetchRuns(context.Background(), 30)
	if err != nil || len(dRuns) < 10 {
		t.Fatalf("DemoProvider failed: err=%v len=%d", err, len(dRuns))
	}
}

func TestRedactError(t *testing.T) {
	err := redactError(errors.New("GET failed with token ghp_secret12345 and glpat-abc999"))
	if strings.Contains(err.Error(), "secret12345") || strings.Contains(err.Error(), "abc999") {
		t.Fatalf("token leaked in redacted error: %q", err.Error())
	}
}

func TestGitHubGlobalProviderDiscoveryAndDelegation(t *testing.T) {
	var emptyRepoHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/user/repos":
			_, _ = w.Write([]byte(`[
				{"full_name":"acme/private-core","archived":false,"disabled":false},
				{"full_name":"acme/public-cli","archived":false,"disabled":false},
				{"full_name":"acme/no-ci","archived":false,"disabled":false},
				{"full_name":"acme/old-archived","archived":true,"disabled":false}
			]`))
		case r.URL.Path == "/repos/acme/private-core/actions/runs":
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":201,"name":"CI","run_number":9,"head_branch":"main","head_sha":"1111111","status":"in_progress","created_at":"2026-12-08T10:00:00Z","run_started_at":"2026-12-08T10:00:00Z","updated_at":"2026-12-08T10:05:00Z"}]}`))
		case r.URL.Path == "/repos/acme/public-cli/actions/runs":
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":301,"name":"CI","run_number":4,"head_branch":"main","head_sha":"2222222","status":"completed","conclusion":"success","created_at":"2026-12-08T10:04:00Z","run_started_at":"2026-12-08T10:04:00Z","updated_at":"2026-12-08T10:04:20Z"}]}`))
		case r.URL.Path == "/repos/acme/no-ci/actions/runs":
			emptyRepoHits.Add(1)
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		case r.URL.Path == "/repos/acme/private-core/actions/runs/201/jobs":
			_, _ = w.Write([]byte(`{"jobs":[{"id":901,"name":"test","status":"in_progress","labels":["arvm-8vcpu"],"created_at":"2026-12-08T10:00:00Z","started_at":"2026-12-08T10:00:01Z"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc := NewETagClient(5*time.Second, false)
	gp := NewGitHubGlobalProvider("", srv.URL, 10, hc)
	gp.token = "test-tok"
	gp.tokenOnce.Do(func() {})

	runs, _, err := gp.FetchRuns(context.Background(), 20)
	if err != nil {
		t.Fatalf("FetchRuns global: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("len(runs) = %d, want 2 (private-core + public-cli)", len(runs))
	}
	// Active run from private-core must sort above newer completed run from public-cli.
	if runs[0].Repo != "acme/private-core" || runs[0].Status != model.StatusRunning {
		t.Fatalf("expected active private-core run pinned first, got %+v", runs[0])
	}
	// Hydrate must delegate cleanly to private-core.
	hyd, err := gp.HydrateRun(context.Background(), runs[0])
	if err != nil || !hyd.JobsLoaded || hyd.PrimaryRunner() != "arvm-8vcpu" {
		t.Fatalf("global HydrateRun failed: err=%v hyd=%+v", err, hyd)
	}
	// Second poll should skip acme/no-ci (cached empty for 5m).
	_, _, err = gp.FetchRuns(context.Background(), 20)
	if err != nil {
		t.Fatalf("second global FetchRuns: %v", err)
	}
	if emptyRepoHits.Load() != 1 {
		t.Fatalf("expected acme/no-ci to be queried once and skipped on repeat poll, got %d hits", emptyRepoHits.Load())
	}
}
