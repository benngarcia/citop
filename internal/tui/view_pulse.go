package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// renderPulseView renders [4] Pulse: chronological run-duration trend chart
// (Queue+Setup vs Work vertical bars) + cumulative wait-tax ledger + slow steps.
func (m *Model) renderPulseView(bodyHeight int) []string {
	if bodyHeight <= 0 {
		return nil
	}
	runs := m.filteredRuns()
	if len(runs) == 0 {
		return padLines([]string{"", fitWidth(stMuted.Render("  No runs available for temporal pulse."), m.width)}, bodyHeight, m.width)
	}

	sum := model.ComputePulseSummary(runs, m.now, 6)
	lines := make([]string, 0, bodyHeight)

	// Top summary strip (empirical wait-time ledger).
	ledger := fmt.Sprintf(" %s  runs: %d (%s pass · %s fail)  │  wall: %s  │  %s %s (%.0f%%)  │  p50: %s · p95: %s",
		stBold.Render("TEMPORAL PULSE"),
		sum.RunCount,
		stWorkPass.Render(fmt.Sprintf("%d", sum.PassedCount)),
		stWorkFail.Render(fmt.Sprintf("%d", sum.FailedCount)),
		stBold.Render(strings.TrimSpace(formatDur(sum.TotalWall, false))),
		stQueue.Render("queue+setup tax:"),
		stSlow.Render(strings.TrimSpace(formatDur(sum.TotalQueue+sum.TotalSetup, false))),
		sum.WastePct,
		stFg.Render(strings.TrimSpace(formatDur(sum.MedianWall, false))),
		stSubtle.Render(strings.TrimSpace(formatDur(sum.P95Wall, false))),
	)
	lines = append(lines, fitWidth(ledger, m.width))
	lines = append(lines, hline(m.width))

	// Chronological run order (oldest -> newest left-to-right).
	chrono := make([]model.Run, len(runs))
	for i := range runs {
		chrono[i] = runs[len(runs)-1-i]
	}

	chartH := 8
	if bodyHeight >= 26 {
		chartH = 10
	} else if bodyHeight < 18 {
		chartH = 6
	}
	yAxisW := 8
	availW := m.width - yAxisW - 3
	if availW < 10 {
		availW = 10
	}

	// Each run bar occupies 2 columns (bar + 1 gap), or 1 column if many runs.
	barStep := 2
	maxBars := availW / barStep
	if maxBars < len(chrono) {
		if availW >= len(chrono) {
			barStep = 1
			maxBars = availW
		} else {
			chrono = chrono[len(chrono)-maxBars:]
		}
	}

	var maxWall time.Duration
	pbs := make([]model.PhaseBreakdown, len(chrono))
	for i, r := range chrono {
		pbs[i] = model.ComputeRunPhases(r, m.now)
		if pbs[i].Wall > maxWall {
			maxWall = pbs[i].Wall
		}
	}
	maxAxis := niceAxisMax(maxWall)

	// Render vertical stacked chart rows top -> bottom (half-block resolution: 2 sub-rows per line).
	totalSubRows := chartH * 2
	for row := 0; row < chartH; row++ {
		var yLbl string
		switch {
		case row == 0:
			yLbl = strings.TrimSpace(formatDur(maxAxis, false))
		case row == chartH/2:
			yLbl = strings.TrimSpace(formatDur(maxAxis/2, false))
		case row == chartH-1:
			yLbl = "0s"
		}
		var b strings.Builder
		b.WriteString(stMuted.Render(padLeft(yLbl, yAxisW)))
		b.WriteString(stRule.Render(" │ "))

		subHi := totalSubRows - row*2     // top half level (1..totalSubRows)
		subLo := totalSubRows - row*2 - 1 // bottom half level

		for i, r := range chrono {
			pb := pbs[i]
			wallH := int(math.Round(float64(pb.Wall) / float64(maxAxis) * float64(totalSubRows)))
			if wallH == 0 && pb.Wall > 0 {
				wallH = 1
			}
			taxH := int(math.Round(float64(pb.Queue+pb.Setup) / float64(maxAxis) * float64(totalSubRows)))
			if taxH > wallH {
				taxH = wallH
			}

			// Draw stacked bar: bottom = Queue+Setup (setup/queue color), top = Work (emerald/coral).
			topFilled := subHi <= wallH
			botFilled := subLo <= wallH

			topIsTax := subHi <= taxH
			botIsTax := subLo <= taxH

			workSt := workStyleForStatus(r.Status)
			taxSt := stSetup
			if pb.Queue > pb.Setup {
				taxSt = stQueue
			}

			var cell string
			switch {
			case topFilled && botFilled:
				if topIsTax && botIsTax {
					cell = taxSt.Render("█")
				} else if !topIsTax && !botIsTax {
					cell = workSt.Render("█")
				} else {
					// Top half is work, bottom half is tax.
					cell = workSt.Render("▀")
				}
			case botFilled:
				if botIsTax {
					cell = taxSt.Render("▄")
				} else {
					cell = workSt.Render("▄")
				}
			default:
				cell = " "
			}
			b.WriteString(cell)
			if barStep == 2 {
				b.WriteString(" ")
			}
		}
		lines = append(lines, fitWidth(b.String(), m.width))
	}

	// X-axis line + legend.
	xAxis := strings.Repeat(" ", yAxisW) + stRule.Render(" └"+strings.Repeat("─", maxInt(1, availW)))
	lines = append(lines, fitWidth(xAxis, m.width))
	xLegend := fmt.Sprintf("%s  %s  %s  %s  %s",
		strings.Repeat(" ", yAxisW),
		stMuted.Render("oldest -> newest"),
		stMuted.Render("·"),
		stSetup.Render("█ queue+setup"),
		stWorkPass.Render("█ work pass")+" "+stWorkFail.Render("█ fail"),
	)
	lines = append(lines, fitWidth(xLegend, m.width))

	// Bottom section: Top recurring slowest steps (bottleneck offenders).
	if len(lines) < bodyHeight-2 && len(sum.TopSlowSteps) > 0 {
		lines = append(lines, hline(m.width))
		lines = append(lines, fitWidth(" "+stBold.Render("TOP TIME SINKS (STEPS)")+"  "+stMuted.Render("ranked by cumulative wall time across window"), m.width))

		maxStepTotal := sum.TopSlowSteps[0].TotalTime
		nameCol := 30
		if m.width < 100 {
			nameCol = 20
		}
		barW := m.width - nameCol - 44
		if barW < 10 {
			barW = 10
		}

		for _, sb := range sum.TopSlowSteps {
			if len(lines) >= bodyHeight {
				break
			}
			phTag := stWorkPass.Render("work ")
			phBar := model.PhaseBreakdown{Wall: sb.TotalTime, Work: sb.TotalTime}
			if sb.Phase == model.PhaseSetup {
				phTag = stSetup.Render("setup")
				phBar = model.PhaseBreakdown{Wall: sb.TotalTime, Setup: sb.TotalTime}
			}
			bar := renderPhaseBar(phBar, maxStepTotal, 0, barW, model.StatusPassed)
			ln := fmt.Sprintf("  %s  %s  %s  %s  %s",
				stFg.Render(fitWidth(clampWidth(sb.Name, nameCol), nameCol)),
				phTag,
				stMuted.Render(padLeft(fmt.Sprintf("p50 %s", strings.TrimSpace(formatDur(sb.P50, false))), 11)),
				bar,
				stSubtle.Render(padLeft(fmt.Sprintf("%s (%dx)", strings.TrimSpace(formatDur(sb.TotalTime, false)), sb.Count), 14)),
			)
			lines = append(lines, fitWidth(ln, m.width))
		}
	}

	return padLines(lines, bodyHeight, m.width)
}
