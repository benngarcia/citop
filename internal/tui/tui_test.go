package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/benngarcia/citop/internal/provider"
)

func testDemoModel(t *testing.T) (*Model, time.Time) {
	t.Helper()
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	dp := provider.NewDemoProvider(t0)
	runs, _, err := dp.FetchRuns(context.Background(), 30)
	if err != nil {
		t.Fatalf("demo fetch: %v", err)
	}
	m := NewModel(Config{
		Providers:     []provider.Provider{dp},
		TargetSummary: "demo:multi-ci",
		InitialRuns:   runs,
		Now:           t0,
	})
	return m, t0
}

func TestViewsFitDimensionsStrictly(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	sizes := []struct{ w, h int }{
		{80, 24},
		{120, 36},
		{160, 48},
	}
	views := []struct {
		name  string
		setup func(*Model)
	}{
		{"timeline", func(m *Model) { m.SetView(ViewTimeline) }},
		{"waterfall", func(m *Model) { m.SetSelectedIndex(2); m.SetView(ViewWaterfall); m.ExpandAllJobs() }},
		{"waterfall_log", func(m *Model) { m.SetSelectedIndex(2); m.SetView(ViewWaterfall); m.ExpandAllJobs(); m.SetShowLogDrawer(true) }},
		{"runners", func(m *Model) { m.SetView(ViewRunners) }},
		{"pulse", func(m *Model) { m.SetView(ViewPulse) }},
		{"help", func(m *Model) { m.showHelp = true }},
		{"confirm_cancel", func(m *Model) { m.OpenConfirmCancel() }},
	}

	for _, sz := range sizes {
		for _, vw := range views {
			m, _ := testDemoModel(t)
			m.SetSize(sz.w, sz.h)
			vw.setup(m)
			frame := m.RenderFrame()
			lines := strings.Split(frame, "\n")
			if len(lines) > sz.h {
				t.Errorf("%s @ %dx%d: got %d lines, want <= %d", vw.name, sz.w, sz.h, len(lines), sz.h)
			}
			for i, ln := range lines {
				visW := ansi.StringWidth(ln)
				if visW > sz.w {
					t.Errorf("%s @ %dx%d line %d overflow: visible width %d > %d", vw.name, sz.w, sz.h, i, visW, sz.w)
				}
			}
		}
	}
}

func TestConfirmModalDefaultsToCancel(t *testing.T) {
	m, _ := testDemoModel(t)
	m.SetSize(120, 36)
	m.OpenConfirmCancel()
	if !m.ConfirmFocusIsCancel() {
		t.Fatal("expected confirm modal to default focus to Cancel")
	}
	// Pressing Enter with Cancel focused must close modal without executing cancel.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	um := updated.(*Model)
	if um.confirm != nil {
		t.Fatal("expected Enter on Cancel button to dismiss modal")
	}
	if cmd != nil {
		t.Fatal("expected nil command when Cancel is chosen")
	}
}

func TestLiveStopwatchAdvancesWithNow(t *testing.T) {
	m, t0 := testDemoModel(t)
	m.SetSize(130, 36)
	m.SetView(ViewTimeline)
	f1 := ansi.Strip(m.RenderFrame())
	if !strings.Contains(f1, "00:11.0") {
		t.Fatalf("expected initial live stopwatch 00:11.0 in frame")
	}
	m.SetNow(t0.Add(600 * time.Millisecond))
	f2 := ansi.Strip(m.RenderFrame())
	if !strings.Contains(f2, "00:11.6") {
		t.Fatalf("expected updated live stopwatch 00:11.6 after +600ms")
	}
}

func TestExportHTMLAndSVG(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	m, _ := testDemoModel(t)
	m.SetSize(120, 36)
	frame := m.RenderFrame()

	doc := ExportHTML(frame, "citop demo", 120, 36)
	if !strings.Contains(doc, "#0B0E14") || !strings.Contains(doc, "<span style=") {
		t.Fatal("ExportHTML missing expected dark background or styled spans")
	}
	svg := ExportSVG(frame, "citop demo", 120, 36)
	if !strings.Contains(svg, "<svg ") || !strings.Contains(svg, "foreignObject") {
		t.Fatal("ExportSVG missing expected svg structure")
	}
}

func TestInFlightDeltaDoesNotClaimSpeedup(t *testing.T) {
	m, _ := testDemoModel(t)
	m.SetSize(136, 36)
	m.SetView(ViewTimeline)
	// Run 0 (#4912) is running at 11s against ~3m18s p50 baseline.
	runs := m.filteredRuns()
	d := m.deltaForRun(runs[0])
	if !d.IsActive {
		t.Fatalf("expected active run delta to have IsActive=true")
	}
	got := ansi.Strip(formatDelta(d, false))
	if strings.Contains(got, "x") {
		t.Fatalf("in-flight run must not claim premature speedup multiple, got %q", got)
	}
	if !strings.Contains(got, "left") {
		t.Fatalf("expected muted headroom 'left' for active run under baseline, got %q", got)
	}
}
