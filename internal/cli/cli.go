package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/benngarcia/citop/internal/model"
	"github.com/benngarcia/citop/internal/provider"
	"github.com/benngarcia/citop/internal/tui"
)

// Version is stamped at build time via -ldflags.
var Version = "0.2.0"

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		if p := strings.TrimSpace(part); p != "" {
			*m = append(*m, p)
		}
	}
	return nil
}

type fileConfig struct {
	Targets      []string `toml:"targets"`
	PollSeconds  int      `toml:"poll_seconds"`
	Baseline     string   `toml:"baseline"`
	SetupPattern []string `toml:"setup_patterns"`
}

func loadConfig(path string) fileConfig {
	var cfg fileConfig
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return cfg
		}
		path = filepath.Join(dir, "citop", "config.toml")
	}
	_, _ = toml.DecodeFile(path, &cfg)
	return cfg
}

// Execute runs the citop CLI and returns an exit code.
func Execute(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("citop", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var repos multiFlag
	var orgs multiFlag
	var (
		showVersion bool
		demoMode    bool
		allRepos    bool
		maxRepos    int
		jsonFile    string
		jsonCmd     string
		configPath  string
		baselinePin string
		viewFlag    string
		pollSec     int
		onceMode    bool
		jsonOut     bool
		width       int
		height      int
		exportHTML  string
		exportSVG   string
		colorMode   string
		noCache     bool
	)

	fs.Var(&repos, "r", "CI target (repeatable): owner/repo, gh:owner/repo, gl:ns/proj, bk:org/pipe, cci:gh/org/repo")
	fs.Var(&repos, "repo", "Alias for -r")
	fs.BoolVar(&allRepos, "a", false, "Global dashboard across all recently active repos (private + public)")
	fs.BoolVar(&allRepos, "all", false, "Alias for -a")
	fs.Var(&orgs, "org", "Monitor all active repos in a GitHub organization (repeatable)")
	fs.IntVar(&maxRepos, "max-repos", 16, "Maximum recently pushed repos to scan in --all / --org mode")
	fs.BoolVar(&showVersion, "version", false, "Print version and exit")
	fs.BoolVar(&demoMode, "demo", false, "Run with deterministic live-ticking multi-provider demo data")
	fs.StringVar(&jsonFile, "file", "", "Read runs from a JSON file (docs/schema.md)")
	fs.StringVar(&jsonCmd, "cmd", "", "Run a command that outputs JSON runs on stdout")
	fs.StringVar(&configPath, "config", "", "Path to TOML config (default ~/.config/citop/config.toml)")
	fs.StringVar(&baselinePin, "baseline", "", "Pin a runner label as comparison baseline (e.g. ubuntu-latest)")
	fs.StringVar(&viewFlag, "view", "timeline", "Initial view: timeline, waterfall, runners, pulse")
	fs.IntVar(&pollSec, "poll", 4, "Poll interval in seconds for active runs")
	fs.BoolVar(&onceMode, "once", false, "Fetch once, render a single frame to stdout, and exit")
	fs.BoolVar(&jsonOut, "json", false, "Fetch once and print computed temporal breakdown as JSON")
	fs.IntVar(&width, "width", 136, "Terminal width for --once / --export-*")
	fs.IntVar(&height, "height", 36, "Terminal height for --once / --export-*")
	fs.StringVar(&exportHTML, "export-html", "", "Write a rendered frame as standalone HTML and exit")
	fs.StringVar(&exportSVG, "export-svg", "", "Write a rendered frame as standalone SVG and exit")
	fs.StringVar(&colorMode, "color", "auto", "Color mode: auto, always, never")
	fs.BoolVar(&noCache, "no-cache", false, "Disable local hydration disk cache")

	fs.Usage = func() {
		fmt.Fprintf(stderr, `citop %s - temporally oriented top for CI

Usage:
  citop [flags]
  citop --all
  citop --org my-org
  citop -r cli/cli
  citop -r owner/repoA -r owner/repoB
  citop -r gl:gitlab-org/cli
  citop --demo

Flags:
`, Version)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if showVersion {
		fmt.Fprintf(stdout, "citop %s\n", Version)
		return 0
	}

	if os.Getenv("NO_COLOR") != "" || colorMode == "never" {
		lipgloss.SetColorProfile(termenv.Ascii)
	} else if colorMode == "always" || exportHTML != "" || exportSVG != "" {
		lipgloss.SetColorProfile(termenv.TrueColor)
	}

	cfg := loadConfig(configPath)
	if len(repos) == 0 && len(orgs) == 0 && !allRepos && len(cfg.Targets) > 0 && !demoMode && jsonFile == "" && jsonCmd == "" {
		repos = cfg.Targets
	}
	if baselinePin == "" && cfg.Baseline != "" {
		baselinePin = cfg.Baseline
	}
	if pollSec == 4 && cfg.PollSeconds > 0 {
		pollSec = cfg.PollSeconds
	}

	ctx := context.Background()
	httpClient := provider.NewETagClient(12*time.Second, !noCache)

	buildGlobalProviders := func() ([]provider.Provider, string) {
		var gp []provider.Provider
		var gl []string
		if provider.HasGitHubAuth() {
			p := provider.NewGitHubGlobalProvider("", "", maxRepos, httpClient)
			gp = append(gp, p)
			gl = append(gl, "all repos")
		}
		if provider.HasGitLabAuth() {
			p := provider.NewGitLabGlobalProvider("", maxRepos, httpClient)
			gp = append(gp, p)
			if len(gl) == 0 {
				gl = append(gl, "all gitlab projects")
			} else {
				gl = []string{"all repos (gh + gl)"}
			}
		}
		return gp, strings.Join(gl, " + ")
	}

	var providers []provider.Provider
	var labels []string
	globalActive := false

	switch {
	case demoMode:
		dp := provider.NewDemoProvider(time.Now())
		providers = append(providers, dp)
		labels = append(labels, dp.TargetLabel())
	case jsonFile != "":
		jp := provider.NewJSONFileProvider(jsonFile)
		providers = append(providers, jp)
		labels = append(labels, jp.TargetLabel())
	case jsonCmd != "":
		jp := provider.NewJSONCommandProvider(jsonCmd)
		providers = append(providers, jp)
		labels = append(labels, jp.TargetLabel())
	case allRepos:
		gp, gLabel := buildGlobalProviders()
		if len(gp) == 0 {
			fmt.Fprintf(stderr, "citop: --all requires GitHub or GitLab auth (run `gh auth login`, set GH_TOKEN, or set GITLAB_TOKEN)\n")
			return 1
		}
		providers = gp
		labels = []string{gLabel}
		globalActive = true
	case len(orgs) > 0:
		for _, org := range orgs {
			p := provider.NewGitHubGlobalProvider(org, "", maxRepos, httpClient)
			providers = append(providers, p)
			labels = append(labels, p.TargetLabel())
		}
		globalActive = true
	default:
		if len(repos) == 0 {
			spec, err := provider.DetectTargetFromCWD(ctx, "")
			if err != nil {
				// Outside a git checkout: automatically open Global All-Repos Dashboard if authenticated.
				gp, gLabel := buildGlobalProviders()
				if len(gp) > 0 {
					providers = gp
					labels = []string{gLabel}
					globalActive = true
				} else {
					fmt.Fprintf(stderr, "citop: %v (or run `gh auth login` for global all-repos view)\n", err)
					return 1
				}
			} else {
				p, err := provider.BuildProvider(spec, httpClient)
				if err != nil {
					fmt.Fprintf(stderr, "citop: %v\n", err)
					return 1
				}
				providers = append(providers, p)
				labels = append(labels, p.TargetLabel())
			}
		} else {
			for _, raw := range repos {
				spec, err := provider.ParseTarget(raw)
				if err != nil {
					fmt.Fprintf(stderr, "citop: %v\n", err)
					return 1
				}
				p, err := provider.BuildProvider(spec, httpClient)
				if err != nil {
					fmt.Fprintf(stderr, "citop: %v\n", err)
					return 1
				}
				providers = append(providers, p)
				labels = append(labels, p.TargetLabel())
			}
		}
	}

	targetSummary := strings.Join(labels, " + ")
	if len(labels) > 2 {
		targetSummary = fmt.Sprintf("%s (+%d)", labels[0], len(labels)-1)
	}

	initialView := parseViewMode(viewFlag)

	// Non-interactive modes: --json, --once, --export-html, --export-svg.
	if jsonOut || onceMode || exportHTML != "" || exportSVG != "" {
		fctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		agg := provider.FetchAll(fctx, providers, 25)
		runs := provider.HydrateTop(fctx, providers, agg.Runs, 16)

		if len(runs) == 0 && len(agg.Warnings) > 0 {
			fmt.Fprintf(stderr, "citop: %s\n", strings.Join(agg.Warnings, "; "))
			return 1
		}

		now := time.Now()
		if jsonOut {
			return writeJSONSnapshot(stdout, runs, now)
		}

		m := tui.NewModel(tui.Config{
			Providers:     providers,
			TargetSummary: targetSummary,
			GlobalFactory: buildGlobalProviders,
			GlobalActive:  globalActive,
			InitialView:   initialView,
			InitialRuns:   runs,
			BaselinePin:   baselinePin,
			Now:           now,
		})
		m.SetSize(width, height)
		frame := m.RenderFrame()

		if exportHTML != "" {
			doc := tui.ExportHTML(frame, "citop · "+targetSummary, width, height)
			if err := os.WriteFile(exportHTML, []byte(doc), 0o644); err != nil {
				fmt.Fprintf(stderr, "citop: write html: %v\n", err)
				return 1
			}
			return 0
		}
		if exportSVG != "" {
			doc := tui.ExportSVG(frame, "citop · "+targetSummary, width, height)
			if err := os.WriteFile(exportSVG, []byte(doc), 0o644); err != nil {
				fmt.Fprintf(stderr, "citop: write svg: %v\n", err)
				return 1
			}
			return 0
		}
		fmt.Fprintln(stdout, frame)
		return 0
	}

	m := tui.NewModel(tui.Config{
		Providers:     providers,
		TargetSummary: targetSummary,
		GlobalFactory: buildGlobalProviders,
		GlobalActive:  globalActive,
		PollInterval:  time.Duration(pollSec) * time.Second,
		InitialView:   initialView,
		BaselinePin:   baselinePin,
	})
	prog := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := prog.Run(); err != nil {
		fmt.Fprintf(stderr, "citop: %v\n", err)
		return 1
	}
	return 0
}

func parseViewMode(s string) tui.ViewMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "waterfall", "2":
		return tui.ViewWaterfall
	case "runners", "cohorts", "3":
		return tui.ViewRunners
	case "pulse", "4":
		return tui.ViewPulse
	default:
		return tui.ViewTimeline
	}
}

func writeJSONSnapshot(w io.Writer, runs []model.Run, now time.Time) int {
	type runOut struct {
		ID        string  `json:"id"`
		Provider  string  `json:"provider"`
		Repo      string  `json:"repo"`
		Workflow  string  `json:"workflow"`
		Number    int     `json:"number"`
		Branch    string  `json:"branch"`
		Runner    string  `json:"runner"`
		Status    string  `json:"status"`
		WallSec   float64 `json:"wall_sec"`
		QueueSec  float64 `json:"queue_sec"`
		SetupSec  float64 `json:"setup_sec"`
		WorkSec   float64 `json:"work_sec"`
		UsefulPct float64 `json:"useful_pct"`
	}
	out := struct {
		GeneratedAt time.Time           `json:"generated_at"`
		Runs        []runOut            `json:"runs"`
		Cohorts     []model.CohortStats `json:"cohorts"`
	}{
		GeneratedAt: now.UTC(),
		Runs:        make([]runOut, 0, len(runs)),
		Cohorts:     model.ComputeCohorts(runs, true, now),
	}
	for _, r := range runs {
		pb := model.ComputeRunPhases(r, now)
		out.Runs = append(out.Runs, runOut{
			ID:        r.ID,
			Provider:  string(r.Provider),
			Repo:      r.Repo,
			Workflow:  r.Workflow,
			Number:    r.Number,
			Branch:    r.Branch,
			Runner:    r.PrimaryRunner(),
			Status:    string(r.Status),
			WallSec:   pb.Wall.Seconds(),
			QueueSec:  pb.Queue.Seconds(),
			SetupSec:  pb.Setup.Seconds(),
			WorkSec:   pb.Work.Seconds(),
			UsefulPct: pb.UsefulPct,
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return 1
	}
	return 0
}
