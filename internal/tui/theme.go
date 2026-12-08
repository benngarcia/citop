package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/benngarcia/citop/internal/model"
)

// Palette defines the temporal visual hierarchy.
var (
	colFg        = lipgloss.Color("#E2E8F0")
	colSubtle    = lipgloss.Color("#94A3B8")
	colMuted     = lipgloss.Color("#64748B")
	colDim       = lipgloss.Color("#334155")
	colBorder    = lipgloss.Color("#242D3E")
	colRowSelBg  = lipgloss.Color("#162033")
	colAccent    = lipgloss.Color("#38BDF8")
	colQueue     = lipgloss.Color("#F59E0B")
	colSetup     = lipgloss.Color("#38BDF8")
	colWorkPass  = lipgloss.Color("#10B981")
	colWorkLive  = lipgloss.Color("#34D399")
	colWorkFail  = lipgloss.Color("#EF4444")
	colWorkCanc  = lipgloss.Color("#64748B")
	colFast      = lipgloss.Color("#34D399")
	colSlow      = lipgloss.Color("#FB923C")
	colWarn      = lipgloss.Color("#FBBF24")
	colBrandBg   = lipgloss.Color("#1E293B")
	colTabActBg  = lipgloss.Color("#1E3A5F")
	colTabActFg  = lipgloss.Color("#E0F2FE")
	colModalBg   = lipgloss.Color("#111827")
	colBtnCancel = lipgloss.Color("#334155")
	colBtnDanger = lipgloss.Color("#991B1B")

	stBrand       = lipgloss.NewStyle().Bold(true).Foreground(colFg).Background(colBrandBg).Padding(0, 1)
	stTabActive   = lipgloss.NewStyle().Bold(true).Foreground(colTabActFg).Background(colTabActBg).Padding(0, 1)
	stTabInactive = lipgloss.NewStyle().Foreground(colSubtle).Padding(0, 1)
	stFg          = lipgloss.NewStyle().Foreground(colFg)
	stBold        = lipgloss.NewStyle().Bold(true).Foreground(colFg)
	stSubtle      = lipgloss.NewStyle().Foreground(colSubtle)
	stMuted       = lipgloss.NewStyle().Foreground(colMuted)
	stDim         = lipgloss.NewStyle().Foreground(colDim)
	stRule        = lipgloss.NewStyle().Foreground(colBorder)
	stQueue       = lipgloss.NewStyle().Foreground(colQueue)
	stSetup       = lipgloss.NewStyle().Foreground(colSetup)
	stWorkPass    = lipgloss.NewStyle().Foreground(colWorkPass)
	stWorkLive    = lipgloss.NewStyle().Foreground(colWorkLive)
	stWorkFail    = lipgloss.NewStyle().Foreground(colWorkFail)
	stWorkCanc    = lipgloss.NewStyle().Foreground(colWorkCanc)
	stFast        = lipgloss.NewStyle().Bold(true).Foreground(colFast)
	stSlow        = lipgloss.NewStyle().Foreground(colSlow)
	stWarn        = lipgloss.NewStyle().Foreground(colWarn)
	stAccent      = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	stSelectedBg  = lipgloss.NewStyle().Background(colRowSelBg)
)

// statusGlyph returns a strictly 1-cell geometric glyph for a RunStatus.
func statusGlyph(st model.RunStatus, tickFrame int) string {
	switch st {
	case model.StatusRunning:
		frames := []string{"◐", "◓", "◑", "◒"}
		return stWorkLive.Render(frames[(tickFrame/2)%len(frames)])
	case model.StatusQueued:
		return stQueue.Render("○")
	case model.StatusPassed:
		return stWorkPass.Render("✓")
	case model.StatusFailed:
		return stWorkFail.Render("✕")
	case model.StatusCanceled:
		return stMuted.Render("⊘")
	case model.StatusSkipped:
		return stDim.Render("·")
	default:
		return stMuted.Render("·")
	}
}

// formatDur formats durations compactly for temporal columns.
func formatDur(d time.Duration, subsecond bool) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		if subsecond {
			return fmt.Sprintf("0.%ds", d.Milliseconds()/100)
		}
		if d == 0 {
			return "0s"
		}
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Minute {
		if subsecond {
			return fmt.Sprintf("%4.1fs", d.Seconds())
		}
		if d < 10*time.Second {
			return fmt.Sprintf("%.1fs", d.Seconds())
		}
		return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds()))
	}
	totalSec := int(d.Round(time.Second).Seconds())
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	return fmt.Sprintf("%dm%02ds", m, s)
}

// formatStopwatch formats a live ticking elapsed clock (MM:SS.t).
func formatStopwatch(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	tenths := (d.Milliseconds() / 100) % 10
	totalSec := int(d.Seconds())
	m := totalSec / 60
	s := totalSec % 60
	return fmt.Sprintf("%02d:%02d.%d", m, s, tenths)
}

// formatDelta renders a signed delta string such as "-2m58s 11x" or "+24s".
// For active (in-flight) runs that have not yet exceeded the baseline, it shows
// muted remaining headroom rather than claiming a premature speedup multiple.
func formatDelta(delta model.TemporalDelta, compact bool) string {
	if !delta.HasBaseline {
		return stDim.Render("—")
	}
	abs := delta.Diff
	if abs < 0 {
		abs = -abs
	}
	if abs < 500*time.Millisecond {
		return stMuted.Render("=0s")
	}
	if delta.IsActive && delta.Faster {
		if compact {
			return stMuted.Render("active")
		}
		return stMuted.Render("-" + strings.TrimSpace(formatDur(abs, false)) + " left")
	}
	if delta.Faster {
		s := "-" + strings.TrimSpace(formatDur(abs, false))
		if !compact && delta.Speedup >= 1.5 {
			if delta.Speedup >= 10 {
				s += fmt.Sprintf(" %.0fx", delta.Speedup)
			} else {
				s += fmt.Sprintf(" %.1fx", delta.Speedup)
			}
		}
		return stFast.Render(s)
	}
	s := "+" + strings.TrimSpace(formatDur(abs, false))
	return stSlow.Render(s)
}

// fitWidth truncates or pads an ANSI string to exact visible cell width.
func fitWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w > width {
		return ansi.Truncate(s, width, "")
	}
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

// clampWidth truncates s to at most width visible cells without right-padding.
func clampWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= width {
		return s
	}
	if width <= 1 {
		return ansi.Truncate(s, width, "")
	}
	return ansi.Truncate(s, width-1, "") + "…"
}

// padLeft right-aligns an ANSI string inside width cells.
func padLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w >= width {
		return ansi.Truncate(s, width, "")
	}
	return strings.Repeat(" ", width-w) + s
}

// hline draws a thin horizontal rule of width cells.
func hline(width int) string {
	if width <= 0 {
		return ""
	}
	return stRule.Render(strings.Repeat("─", width))
}

func shortRepo(repo string) string {
	if idx := strings.LastIndexByte(repo, '/'); idx >= 0 && idx+1 < len(repo) {
		return repo[idx+1:]
	}
	return repo
}
