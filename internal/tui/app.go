package tui

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/benngarcia/citop/internal/model"
	"github.com/benngarcia/citop/internal/provider"
)

// ViewMode enumerates the 4 primary screens.
type ViewMode int

const (
	ViewTimeline ViewMode = iota
	ViewWaterfall
	ViewRunners
	ViewPulse
)

type confirmAction struct {
	kind         string // "cancel" or "rerun"
	run          model.Run
	focusConfirm bool // false = Cancel button focused (default safety invariant)
}

type tickMsg time.Time
type pollTriggerMsg struct{}

type runsFetchedMsg struct {
	res provider.AggregateResult
}

type runsHydratedMsg struct {
	runs []model.Run
}

type logFetchedMsg struct {
	jobName string
	content string
	err     error
}

type actionResultMsg struct {
	msg string
	err error
}

// Config configures the Bubble Tea Model.
type Config struct {
	Providers     []provider.Provider
	TargetSummary string
	GlobalFactory func() ([]provider.Provider, string)
	GlobalActive  bool
	PollInterval  time.Duration
	InitialView   ViewMode
	InitialRuns   []model.Run
	BaselinePin   string // optional runner label to pin at startup
	Now           time.Time
}

// Model is the Bubble Tea root state for citop.
type Model struct {
	providers       []provider.Provider
	targetSummary   string
	scopedProviders []provider.Provider
	scopedSummary   string
	globalFactory   func() ([]provider.Provider, string)
	globalActive    bool
	pollInterval    time.Duration

	width  int
	height int
	now    time.Time

	view        ViewMode
	tickFrame   int
	loading     bool
	polling     bool
	lastPollAt  time.Time
	rate        provider.RateInfo
	statusToast string
	warnings    []string

	runs      []model.Run
	baselines map[string]model.PhaseBreakdown

	selectedIdx        int
	waterfallIdx       int
	cohortIdx          int
	expandedJobs       map[string]bool
	groupCohortsByRepo bool

	// Baseline pin (run or cohort).
	pinnedBaselineLabel string
	pinnedBaselinePB    model.PhaseBreakdown

	// Filtering.
	filtering   bool
	filterInput string

	// Log drawer in Waterfall.
	showLogDrawer    bool
	logLoading       bool
	logDrawerJobName string
	logDrawerContent string

	// Overlays.
	showHelp bool
	confirm  *confirmAction
}

// NewModel creates a configured TUI Model.
func NewModel(cfg Config) *Model {
	now := cfg.Now
	if now.IsZero() {
		now = time.Now()
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 4 * time.Second
	}
	m := &Model{
		providers:          cfg.Providers,
		targetSummary:      cfg.TargetSummary,
		scopedProviders:    cfg.Providers,
		scopedSummary:      cfg.TargetSummary,
		globalFactory:      cfg.GlobalFactory,
		globalActive:       cfg.GlobalActive,
		pollInterval:       poll,
		width:              120,
		height:             36,
		now:                now,
		view:               cfg.InitialView,
		loading:            len(cfg.InitialRuns) == 0,
		rate:               provider.RateInfo{Remaining: -1},
		runs:               cfg.InitialRuns,
		expandedJobs:       make(map[string]bool),
		groupCohortsByRepo: true,
	}
	if len(m.runs) > 0 {
		m.recomputeBaselines()
		m.autoExpandFirstJob()
	}
	if cfg.BaselinePin != "" {
		m.pinBaselineByLabel(cfg.BaselinePin)
	}
	return m
}

// SetSize updates terminal dimensions (useful for headless testing & rendering).
func (m *Model) SetSize(w, h int) {
	if w > 0 {
		m.width = w
	}
	if h > 0 {
		m.height = h
	}
}

// SetNow overrides the current clock (useful for deterministic rendering & tests).
func (m *Model) SetNow(t time.Time) {
	m.now = t
	m.tickFrame++
}

// SetView switches active screen programmatically.
func (m *Model) SetView(v ViewMode) {
	m.view = v
}

// SetSelectedIndex selects a run index safely.
func (m *Model) SetSelectedIndex(idx int) {
	runs := m.filteredRuns()
	if idx < 0 {
		idx = 0
	}
	if idx >= len(runs) && len(runs) > 0 {
		idx = len(runs) - 1
	}
	m.selectedIdx = idx
}

// SetShowLogDrawer toggles the Waterfall failure log drawer programmatically.
func (m *Model) SetShowLogDrawer(show bool) {
	m.showLogDrawer = show
	if show {
		runs := m.filteredRuns()
		if len(runs) > 0 {
			r := m.selectedRunFrom(runs)
			for _, j := range r.Jobs {
				if j.Status == model.StatusFailed || j.FailureSnippet != "" {
					m.logDrawerJobName = j.Name
					if j.FailureSnippet != "" {
						m.logDrawerContent = j.FailureSnippet
					}
					break
				}
			}
		}
	}
}

// ExpandAllJobs expands all jobs in the selected run (for Waterfall screenshots/tests).
func (m *Model) ExpandAllJobs() {
	runs := m.filteredRuns()
	if len(runs) == 0 {
		return
	}
	r := m.selectedRunFrom(runs)
	for _, j := range r.Jobs {
		m.expandedJobs[j.ID] = true
	}
}

// OpenConfirmCancel opens the destructive cancel modal (with Cancel focused by default).
func (m *Model) OpenConfirmCancel() {
	runs := m.filteredRuns()
	if len(runs) == 0 {
		return
	}
	m.confirm = &confirmAction{
		kind:         "cancel",
		run:          m.selectedRunFrom(runs),
		focusConfirm: false,
	}
}

// ConfirmFocusIsCancel returns true if Cancel is currently focused on the confirm modal.
func (m *Model) ConfirmFocusIsCancel() bool {
	return m.confirm != nil && !m.confirm.focusConfirm
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.tickCmd()}
	if len(m.providers) > 0 {
		m.polling = true
		cmds = append(cmds, m.fetchRunsCmd())
	}
	return tea.Batch(cmds...)
}

func (m *Model) tickCmd() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m *Model) schedulePollCmd() tea.Cmd {
	interval := m.pollInterval
	if !m.hasActiveRuns() && interval < 10*time.Second {
		interval = 10 * time.Second
	}
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return pollTriggerMsg{}
	})
}

func (m *Model) fetchRunsCmd() tea.Cmd {
	provs := m.providers
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		res := provider.FetchAll(ctx, provs, 25)
		return runsFetchedMsg{res: res}
	}
}

func (m *Model) hydrateRunsCmd(runs []model.Run) tea.Cmd {
	provs := m.providers
	cp := make([]model.Run, len(runs))
	copy(cp, runs)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hydrated := provider.HydrateTop(ctx, provs, cp, 16)
		return runsHydratedMsg{runs: hydrated}
	}
}

func (m *Model) fetchLogCmd(r model.Run, j model.Job) tea.Cmd {
	provs := m.providers
	return func() tea.Msg {
		if j.FailureSnippet != "" {
			return logFetchedMsg{jobName: j.Name, content: j.FailureSnippet}
		}
		p := provider.FindProviderForRun(provs, r)
		if p == nil {
			return logFetchedMsg{jobName: j.Name, content: "(provider unavailable)"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		content, err := p.FetchFailureLog(ctx, r, j)
		return logFetchedMsg{jobName: j.Name, content: content, err: err}
	}
}

func (m *Model) execActionCmd(act confirmAction) tea.Cmd {
	provs := m.providers
	return func() tea.Msg {
		p := provider.FindProviderForRun(provs, act.run)
		if p == nil {
			return actionResultMsg{err: fmt.Errorf("provider unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var err error
		if act.kind == "cancel" {
			err = p.Cancel(ctx, act.run)
		} else {
			err = p.Rerun(ctx, act.run)
		}
		if err != nil {
			return actionResultMsg{err: err}
		}
		return actionResultMsg{msg: fmt.Sprintf("%s requested for #%d", act.kind, act.run.Number)}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tickMsg:
		m.now = time.Time(msg)
		m.tickFrame++
		return m, m.tickCmd()

	case pollTriggerMsg:
		if len(m.providers) == 0 || m.polling {
			return m, m.schedulePollCmd()
		}
		m.polling = true
		return m, m.fetchRunsCmd()

	case runsFetchedMsg:
		m.loading = false
		m.polling = false
		m.lastPollAt = m.now
		m.rate = msg.res.Rate
		m.warnings = msg.res.Warnings
		if len(msg.res.Runs) > 0 {
			m.mergeRuns(msg.res.Runs)
			m.recomputeBaselines()
			m.autoExpandFirstJob()
			return m, tea.Batch(m.hydrateRunsCmd(m.runs), m.schedulePollCmd())
		}
		return m, m.schedulePollCmd()

	case runsHydratedMsg:
		m.mergeRuns(msg.runs)
		m.recomputeBaselines()
		m.autoExpandFirstJob()
		return m, nil

	case logFetchedMsg:
		m.logLoading = false
		m.logDrawerJobName = msg.jobName
		if msg.err != nil {
			m.logDrawerContent = msg.err.Error()
		} else {
			m.logDrawerContent = msg.content
		}
		return m, nil

	case actionResultMsg:
		if msg.err != nil {
			m.statusToast = "error: " + msg.err.Error()
		} else {
			m.statusToast = msg.msg
		}
		if len(m.providers) > 0 && !m.polling {
			m.polling = true
			return m, m.fetchRunsCmd()
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if key == "ctrl+c" {
		return m, tea.Quit
	}

	// Confirmation modal captures all keys until resolved.
	if m.confirm != nil {
		switch key {
		case "esc", "n", "q":
			m.confirm = nil
		case "left", "right", "tab", "h", "l":
			m.confirm.focusConfirm = !m.confirm.focusConfirm
		case "y":
			act := *m.confirm
			m.confirm = nil
			return m, m.execActionCmd(act)
		case "enter":
			if !m.confirm.focusConfirm {
				m.confirm = nil
				return m, nil
			}
			act := *m.confirm
			m.confirm = nil
			return m, m.execActionCmd(act)
		}
		return m, nil
	}

	// Help overlay.
	if m.showHelp {
		if key == "?" || key == "esc" || key == "q" || key == "enter" {
			m.showHelp = false
		}
		return m, nil
	}

	// Filter input mode.
	if m.filtering {
		switch key {
		case "esc":
			m.filtering = false
			m.filterInput = ""
			m.selectedIdx = 0
		case "enter":
			m.filtering = false
			m.selectedIdx = 0
		case "backspace":
			if len(m.filterInput) > 0 {
				m.filterInput = m.filterInput[:len(m.filterInput)-1]
			}
		default:
			if len(key) == 1 && key[0] >= 32 && key[0] < 127 {
				m.filterInput += key
			}
		}
		return m, nil
	}

	// Global navigation & actions.
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.showHelp = true
		return m, nil
	case "1":
		m.view = ViewTimeline
		return m, nil
	case "2":
		m.view = ViewWaterfall
		m.autoExpandFirstJob()
		return m, nil
	case "3", "c":
		m.view = ViewRunners
		return m, nil
	case "4", "p":
		m.view = ViewPulse
		return m, nil
	case "/", "f":
		m.filtering = true
		return m, nil
	case "esc":
		if m.showLogDrawer {
			m.showLogDrawer = false
			return m, nil
		}
		if m.view != ViewTimeline {
			m.view = ViewTimeline
			return m, nil
		}
		if m.filterInput != "" {
			m.filterInput = ""
			m.selectedIdx = 0
		}
		return m, nil
	case "g":
		if m.view == ViewRunners {
			m.groupCohortsByRepo = !m.groupCohortsByRepo
			m.cohortIdx = 0
		}
		return m, nil
	case "b":
		m.togglePinBaseline()
		return m, nil
	case "a":
		if m.globalFactory != nil {
			if !m.globalActive {
				gProvs, gLabel := m.globalFactory()
				if len(gProvs) > 0 {
					m.providers = gProvs
					m.targetSummary = gLabel
					m.globalActive = true
					m.runs = nil
					m.selectedIdx = 0
					m.loading = true
					m.polling = true
					m.statusToast = "global view: all active repos"
					return m, m.fetchRunsCmd()
				}
				m.statusToast = "global view needs GH_TOKEN / gh auth login"
			} else if len(m.scopedProviders) > 0 && m.scopedSummary != m.targetSummary {
				m.providers = m.scopedProviders
				m.targetSummary = m.scopedSummary
				m.globalActive = false
				m.runs = nil
				m.selectedIdx = 0
				m.loading = true
				m.polling = true
				m.statusToast = "switched back to " + m.scopedSummary
				return m, m.fetchRunsCmd()
			}
		}
		return m, nil
	case "R":
		if len(m.providers) > 0 && !m.polling {
			m.polling = true
			m.statusToast = "refreshing..."
			return m, m.fetchRunsCmd()
		}
		return m, nil
	case "o":
		runs := m.filteredRuns()
		if len(runs) > 0 {
			r := m.selectedRunFrom(runs)
			if r.WebURL != "" {
				openBrowser(r.WebURL)
				m.statusToast = "opened " + r.WebURL
			}
		}
		return m, nil
	case "x":
		runs := m.filteredRuns()
		if len(runs) > 0 {
			r := m.selectedRunFrom(runs)
			m.confirm = &confirmAction{kind: "cancel", run: r, focusConfirm: false}
		}
		return m, nil
	case "r":
		runs := m.filteredRuns()
		if len(runs) > 0 {
			r := m.selectedRunFrom(runs)
			m.confirm = &confirmAction{kind: "rerun", run: r, focusConfirm: false}
		}
		return m, nil
	case "l":
		runs := m.filteredRuns()
		if len(runs) == 0 {
			return m, nil
		}
		if m.view != ViewWaterfall {
			m.view = ViewWaterfall
			m.showLogDrawer = true
		} else {
			m.showLogDrawer = !m.showLogDrawer
		}
		if m.showLogDrawer {
			r := m.selectedRunFrom(runs)
			targetJob := m.selectedOrFailedJob(r)
			if targetJob.ID != "" {
				m.logLoading = true
				m.logDrawerJobName = targetJob.Name
				return m, m.fetchLogCmd(r, targetJob)
			}
		}
		return m, nil
	case "j", "down":
		m.moveCursor(1)
		return m, nil
	case "k", "up":
		m.moveCursor(-1)
		return m, nil
	case "enter":
		if m.view == ViewTimeline {
			m.view = ViewWaterfall
			m.waterfallIdx = 0
			m.autoExpandFirstJob()
		} else if m.view == ViewWaterfall {
			m.toggleWaterfallJobExpand()
		}
		return m, nil
	case " ":
		if m.view == ViewWaterfall {
			m.toggleWaterfallJobExpand()
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) moveCursor(delta int) {
	switch m.view {
	case ViewTimeline:
		runs := m.filteredRuns()
		if len(runs) == 0 {
			return
		}
		m.selectedIdx += delta
		if m.selectedIdx < 0 {
			m.selectedIdx = 0
		}
		if m.selectedIdx >= len(runs) {
			m.selectedIdx = len(runs) - 1
		}
		m.waterfallIdx = 0
	case ViewWaterfall:
		runs := m.filteredRuns()
		if len(runs) == 0 {
			return
		}
		rows := m.buildWaterfallRows(m.selectedRunFrom(runs))
		if len(rows) == 0 {
			return
		}
		m.waterfallIdx += delta
		if m.waterfallIdx < 0 {
			m.waterfallIdx = 0
		}
		if m.waterfallIdx >= len(rows) {
			m.waterfallIdx = len(rows) - 1
		}
	case ViewRunners:
		cohorts := model.ComputeCohorts(m.filteredRuns(), m.groupCohortsByRepo, m.now)
		if len(cohorts) == 0 {
			return
		}
		m.cohortIdx += delta
		if m.cohortIdx < 0 {
			m.cohortIdx = 0
		}
		if m.cohortIdx >= len(cohorts) {
			m.cohortIdx = len(cohorts) - 1
		}
	}
}

func (m *Model) toggleWaterfallJobExpand() {
	runs := m.filteredRuns()
	if len(runs) == 0 {
		return
	}
	rows := m.buildWaterfallRows(m.selectedRunFrom(runs))
	if m.waterfallIdx < 0 || m.waterfallIdx >= len(rows) {
		return
	}
	rw := rows[m.waterfallIdx]
	if !rw.isStep {
		m.expandedJobs[rw.job.ID] = !m.expandedJobs[rw.job.ID]
	}
}

func (m *Model) togglePinBaseline() {
	if m.pinnedBaselineLabel != "" {
		m.pinnedBaselineLabel = ""
		m.pinnedBaselinePB = model.PhaseBreakdown{}
		m.statusToast = "cleared pinned baseline (using workflow p50)"
		return
	}
	runs := m.filteredRuns()
	if m.view == ViewRunners {
		cohorts := model.ComputeCohorts(runs, m.groupCohortsByRepo, m.now)
		if m.cohortIdx >= 0 && m.cohortIdx < len(cohorts) {
			c := cohorts[m.cohortIdx]
			m.pinnedBaselineLabel = c.RunnerLabel + " p50"
			m.pinnedBaselinePB = model.PhaseBreakdown{Wall: c.P50Wall, Queue: c.P50Queue, Setup: c.P50Setup, Work: c.P50Work}
			m.statusToast = fmt.Sprintf("pinned baseline: %s (%s)", c.RunnerLabel, strings.TrimSpace(formatDur(c.P50Wall, false)))
		}
		return
	}
	if len(runs) > 0 {
		r := m.selectedRunFrom(runs)
		pb := model.ComputeRunPhases(r, m.now)
		lbl := fmt.Sprintf("#%d", r.Number)
		if rn := r.PrimaryRunner(); rn != "" {
			lbl = rn
		}
		m.pinnedBaselineLabel = lbl
		m.pinnedBaselinePB = pb
		m.statusToast = fmt.Sprintf("pinned baseline: %s (%s)", lbl, strings.TrimSpace(formatDur(pb.Wall, false)))
	}
}

func (m *Model) pinBaselineByLabel(label string) {
	cohorts := model.ComputeCohorts(m.runs, false, m.now)
	for _, c := range cohorts {
		if strings.EqualFold(c.RunnerLabel, label) {
			m.pinnedBaselineLabel = c.RunnerLabel + " p50"
			m.pinnedBaselinePB = model.PhaseBreakdown{Wall: c.P50Wall, Queue: c.P50Queue, Setup: c.P50Setup, Work: c.P50Work}
			return
		}
	}
}

func (m *Model) selectedOrFailedJob(r model.Run) model.Job {
	rows := m.buildWaterfallRows(r)
	if m.waterfallIdx >= 0 && m.waterfallIdx < len(rows) {
		return rows[m.waterfallIdx].job
	}
	for _, j := range r.Jobs {
		if j.Status == model.StatusFailed {
			return j
		}
	}
	if len(r.Jobs) > 0 {
		return r.Jobs[0]
	}
	return model.Job{}
}

func (m *Model) autoExpandFirstJob() {
	runs := m.filteredRuns()
	if len(runs) == 0 {
		return
	}
	r := m.selectedRunFrom(runs)
	if len(r.Jobs) == 0 {
		return
	}
	// Expand failed job first, else critical job.
	pb := model.ComputeRunPhases(r, m.now)
	for _, j := range r.Jobs {
		if j.Status == model.StatusFailed || j.ID == pb.CriticalJobID {
			if _, seen := m.expandedJobs[j.ID]; !seen {
				m.expandedJobs[j.ID] = true
			}
		}
	}
}

func (m *Model) mergeRuns(incoming []model.Run) {
	prevByID := make(map[string]model.Run, len(m.runs))
	for _, r := range m.runs {
		prevByID[string(r.Provider)+":"+r.Repo+":"+r.ID] = r
	}
	merged := make([]model.Run, len(incoming))
	for i, r := range incoming {
		k := string(r.Provider) + ":" + r.Repo + ":" + r.ID
		if !r.JobsLoaded {
			if old, ok := prevByID[k]; ok && old.JobsLoaded {
				r.Jobs = old.Jobs
				r.JobsLoaded = true
			}
		}
		merged[i] = r
	}
	m.runs = merged
	if m.selectedIdx >= len(m.runs) && len(m.runs) > 0 {
		m.selectedIdx = len(m.runs) - 1
	}
}

func (m *Model) recomputeBaselines() {
	m.baselines = model.ComputeWorkflowBaselines(m.runs, m.now)
}

func (m *Model) hasActiveRuns() bool {
	for _, r := range m.runs {
		if r.Status.IsActive() {
			return true
		}
	}
	return false
}

func (m *Model) multiTarget() bool {
	seen := make(map[string]struct{})
	for _, r := range m.runs {
		seen[r.Repo] = struct{}{}
	}
	return len(seen) > 1
}

func (m *Model) filteredRuns() []model.Run {
	q := strings.ToLower(strings.TrimSpace(m.filterInput))
	if q == "" {
		return m.runs
	}
	out := make([]model.Run, 0, len(m.runs))
	for _, r := range m.runs {
		hay := strings.ToLower(strings.Join([]string{
			r.Repo, r.Workflow, r.Branch, string(r.Status), r.PrimaryRunner(), r.Actor, r.CommitTitle, string(r.Provider),
		}, " "))
		if strings.Contains(hay, q) {
			out = append(out, r)
		}
	}
	return out
}

func (m *Model) selectedRunFrom(runs []model.Run) model.Run {
	if len(runs) == 0 {
		return model.Run{}
	}
	idx := m.selectedIdx
	if idx < 0 {
		idx = 0
	}
	if idx >= len(runs) {
		idx = len(runs) - 1
	}
	return runs[idx]
}

func (m *Model) deltaForRun(r model.Run) model.TemporalDelta {
	pb := model.ComputeRunPhases(r, m.now)
	var d model.TemporalDelta
	if m.pinnedBaselineLabel != "" {
		d = model.ComputeDelta(pb, m.pinnedBaselinePB, m.pinnedBaselineLabel, true)
	} else {
		base, ok := m.baselines[r.WorkflowKey()]
		d = model.ComputeDelta(pb, base, "p50", ok)
	}
	d.IsActive = r.Status.IsActive()
	return d
}

// RenderFrame renders the complete TUI frame string at the current width x height.
func (m *Model) RenderFrame() string {
	return m.View()
}

func (m *Model) View() string {
	w := m.width
	h := m.height
	if w < 40 {
		w = 80
	}
	if h < 12 {
		h = 24
	}

	header := m.renderHeader()
	footer := m.renderFooter()
	bodyH := h - len(header) - len(footer)
	if bodyH < 3 {
		bodyH = 3
	}

	var body []string
	switch m.view {
	case ViewTimeline:
		body = m.renderTimelineView(bodyH)
	case ViewWaterfall:
		body = m.renderWaterfallView(bodyH)
	case ViewRunners:
		body = m.renderRunnersView(bodyH)
	case ViewPulse:
		body = m.renderPulseView(bodyH)
	}

	lines := make([]string, 0, h)
	lines = append(lines, header...)
	lines = append(lines, body...)
	lines = append(lines, footer...)

	// Strictly clamp line count & visible width per line.
	if len(lines) > h {
		lines = lines[:h]
	}
	for i := range lines {
		lines[i] = fitWidth(lines[i], w)
	}

	if m.showHelp {
		return m.overlayModal(lines, m.renderHelpModal())
	}
	if m.confirm != nil {
		return m.overlayModal(lines, m.renderConfirmModal())
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderHeader() []string {
	// Line 1: Brand + target + tabs + quiet status.
	tabs := []struct {
		v     ViewMode
		label string
	}{
		{ViewTimeline, "1 Timeline"},
		{ViewWaterfall, "2 Waterfall"},
		{ViewRunners, "3 Runners"},
		{ViewPulse, "4 Pulse"},
	}
	var tabBar strings.Builder
	for _, t := range tabs {
		if m.view == t.v {
			tabBar.WriteString(stTabActive.Render(t.label))
		} else {
			tabBar.WriteString(stTabInactive.Render(t.label))
		}
	}

	target := m.targetSummary
	if target == "" {
		target = "auto"
	}
	left := stBrand.Render("citop") + " " + stSubtle.Render(clampWidth(target, maxInt(10, m.width/5))) + "  " + tabBar.String()

	var statusStr string
	switch {
	case len(m.warnings) > 0:
		statusStr = stWarn.Render("⚠ " + clampWidth(m.warnings[0], 26))
	case m.rate.Remaining >= 0 && m.rate.Remaining < 20:
		statusStr = stWarn.Render(fmt.Sprintf("⚠ rate %d/%d", m.rate.Remaining, m.rate.Limit))
	case m.polling:
		statusStr = stMuted.Render("◐ sync")
	case m.rate.CacheHit:
		statusStr = stWorkPass.Render("●") + stMuted.Render(" live · ETag 0 cost")
	default:
		statusStr = stWorkPass.Render("●") + stMuted.Render(" live")
	}

	gap := m.width - lipgloss.Width(left) - lipgloss.Width(statusStr)
	if gap < 1 {
		gap = 1
	}
	line1 := fitWidth(left+strings.Repeat(" ", gap)+statusStr, m.width)

	// Line 2: Selected Run Temporal Strip (Queue · Setup · Work · % work · Delta).
	runs := m.filteredRuns()
	var line2 string
	if len(runs) > 0 {
		r := m.selectedRunFrom(runs)
		pb := model.ComputeRunPhases(r, m.now)
		delta := m.deltaForRun(r)

		clockStr := formatDur(pb.Wall, false)
		if r.Status.IsActive() {
			clockStr = formatStopwatch(pb.Wall)
		}
		phaseSummary := fmt.Sprintf("%s %s · %s %s · %s %s (%s)",
			stQueue.Render("▒ Queue"),
			stFg.Render(strings.TrimSpace(formatDur(pb.Queue, false))),
			stSetup.Render("▓ Setup"),
			stFg.Render(strings.TrimSpace(formatDur(pb.Setup, false))),
			stWorkPass.Render("█ Work"),
			stFg.Render(strings.TrimSpace(formatDur(pb.Work, false))),
			stSubtle.Render(fmt.Sprintf("%.0f%% work", pb.UsefulPct)),
		)
		deltaPart := ""
		if delta.HasBaseline && m.width >= 104 {
			deltaPart = fmt.Sprintf("  │  vs %s: %s", stMuted.Render(delta.BaselineLabel), formatDelta(delta, false))
		} else if delta.HasBaseline && m.width >= 88 {
			deltaPart = fmt.Sprintf("  │  %s", formatDelta(delta, true))
		}
		line2 = clampWidth(fmt.Sprintf(" %s #%d %s  %s  │  %s%s",
			statusGlyph(r.Status, m.tickFrame),
			r.Number,
			stBold.Render(clampWidth(r.Branch, 18)),
			stBold.Render(clockStr),
			phaseSummary,
			deltaPart,
		), m.width)
	} else {
		line2 = " " + stMuted.Render("▒ Queue  ▓ Setup  █ Work  ┆ Baseline")
	}
	return []string{line1, fitWidth(line2, m.width), hline(m.width)}
}

func (m *Model) renderFooter() []string {
	if m.filtering {
		bar := fmt.Sprintf(" %s %s%s  %s",
			stAccent.Render("FILTER:"),
			stFg.Render(m.filterInput),
			stAccent.Render("▏"),
			stMuted.Render("(enter apply · esc clear)"),
		)
		return []string{hline(m.width), fitWidth(bar, m.width)}
	}

	left := " " + stMuted.Render("j/k select · enter waterfall · c runners · p pulse · a all repos · b baseline · / filter · l log · r/x · ? keys · q")
	if m.width < 115 {
		left = " " + stMuted.Render("j/k · enter waterfall · c runners · a all · b base · / filter · l log · r/x · ? · q")
	}
	if m.filterInput != "" {
		left = " " + stAccent.Render("filter:"+m.filterInput) + "  " + stMuted.Render("esc clear · ? keys · q quit")
	}
	if m.statusToast != "" {
		right := stSubtle.Render(clampWidth(m.statusToast, 34))
		gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
		if gap >= 2 {
			left = left + strings.Repeat(" ", gap) + right
		}
	}
	return []string{hline(m.width), fitWidth(left, m.width)}
}

func (m *Model) renderHelpModal() []string {
	boxW := 74
	if m.width-4 < boxW {
		boxW = m.width - 4
	}
	inner := []string{
		stBold.Render("citop  keybindings & temporal legend"),
		"",
		stQueue.Render("▒ Queue") + stSubtle.Render("  wait before a runner starts the job"),
		stSetup.Render("▓ Setup") + stSubtle.Render("  checkout, toolchain, cache, dependency install"),
		stWorkPass.Render("█ Work ") + stSubtle.Render("  compile, lint, tests (") + stWorkFail.Render("█ red") + stSubtle.Render(" on failure)"),
		stMuted.Render("┆ Base ") + stSubtle.Render("  workflow p50 or user-pinned baseline"),
		"",
		stFg.Render("1 2 3 4    ") + stMuted.Render("Timeline · Waterfall · Runners · Pulse"),
		stFg.Render("j/k, enter ") + stMuted.Render("Move cursor · open Waterfall / expand steps"),
		stFg.Render("c / p / g  ") + stMuted.Render("Runners view · Pulse · toggle repo grouping"),
		stFg.Render("a / b      ") + stMuted.Render("Toggle global all-repos · pin/clear baseline"),
		stFg.Render("/ or f     ") + stMuted.Render("Filter by branch, runner, repo, status (esc clear)"),
		stFg.Render("l / o      ") + stMuted.Render("Toggle failure log drawer · open in browser"),
		stFg.Render("r / x / R  ") + stMuted.Render("Rerun (confirm) · Cancel (confirm) · refresh"),
		"",
		stMuted.Render("press ? or esc to close"),
	}
	return renderBox(inner, boxW)
}

func (m *Model) renderConfirmModal() []string {
	boxW := 56
	if m.width-4 < boxW {
		boxW = m.width - 4
	}
	act := m.confirm
	verb := "Cancel"
	if act.kind == "rerun" {
		verb = "Rerun"
	}

	cancelBtn := lipgloss.NewStyle().Foreground(colFg).Background(colBtnCancel).Padding(0, 2).Render("Cancel")
	confirmBtn := lipgloss.NewStyle().Foreground(colSubtle).Padding(0, 2).Render(verb + " Run")
	if !act.focusConfirm {
		cancelBtn = lipgloss.NewStyle().Bold(true).Foreground(colTabActFg).Background(colTabActBg).Padding(0, 2).Render("[ Cancel ]")
	} else {
		confirmBtn = lipgloss.NewStyle().Bold(true).Foreground(colFg).Background(colBtnDanger).Padding(0, 2).Render("[ " + verb + " Run ]")
	}

	inner := []string{
		stBold.Render(fmt.Sprintf("%s CI run #%d?", verb, act.run.Number)),
		"",
		stSubtle.Render(fmt.Sprintf("Repo:   %s (%s)", act.run.Repo, act.run.Provider.ShortLabel())),
		stSubtle.Render(fmt.Sprintf("Branch: %s  ·  %s", act.run.Branch, act.run.Workflow)),
		"",
		cancelBtn + "   " + confirmBtn,
		"",
		stMuted.Render("tab/arrows switch · enter confirm · esc abort"),
	}
	return renderBox(inner, boxW)
}

func renderBox(content []string, width int) []string {
	if width < 24 {
		width = 24
	}
	innerW := width - 4
	top := stRule.Render("┌" + strings.Repeat("─", width-2) + "┐")
	bot := stRule.Render("└" + strings.Repeat("─", width-2) + "┘")
	out := make([]string, 0, len(content)+2)
	out = append(out, top)
	for _, ln := range content {
		padded := fitWidth(ln, innerW)
		out = append(out, stRule.Render("│")+" "+padded+" "+stRule.Render("│"))
	}
	out = append(out, bot)
	return out
}

func (m *Model) overlayModal(base []string, modal []string) string {
	out := make([]string, len(base))
	copy(out, base)
	topRow := (len(out) - len(modal)) / 2
	if topRow < 1 {
		topRow = 1
	}
	for i, ml := range modal {
		r := topRow + i
		if r >= len(out) {
			break
		}
		mw := lipgloss.Width(ml)
		leftPad := (m.width - mw) / 2
		if leftPad < 0 {
			leftPad = 0
		}
		out[r] = fitWidth(strings.Repeat(" ", leftPad)+ml, m.width)
	}
	return strings.Join(out, "\n")
}

func openBrowser(rawURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	_ = cmd.Start()
}
