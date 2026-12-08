package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// renderRunnersView renders [3] Runners: one multi-cohort horizontal speed
// comparison graph on a shared time axis (Queue + Setup + Work p50 + p95 whisker).
func (m *Model) renderRunnersView(bodyHeight int) []string {
	if bodyHeight <= 0 {
		return nil
	}
	runs := m.filteredRuns()
	cohorts := model.ComputeCohorts(runs, m.groupCohortsByRepo, m.now)
	if len(cohorts) == 0 {
		msg := stMuted.Render("  Waiting for completed hydrated runs to build runner cohorts...")
		return padLines([]string{"", fitWidth(msg, m.width)}, bodyHeight, m.width)
	}

	if m.cohortIdx >= len(cohorts) {
		m.cohortIdx = len(cohorts) - 1
	}
	if m.cohortIdx < 0 {
		m.cohortIdx = 0
	}

	var maxDur time.Duration
	for _, c := range cohorts {
		if c.P95Wall > maxDur {
			maxDur = c.P95Wall
		}
		if c.P50Wall > maxDur {
			maxDur = c.P50Wall
		}
	}
	maxAxis := niceAxisMax(maxDur)

	compact := m.width < 110
	showRepo := m.groupCohortsByRepo && m.width >= 100
	showPhaseCols := m.width >= 128

	colName := 20
	if compact {
		colName = 16
	}
	colRepo := 0
	if showRepo {
		colRepo = 14
	}
	colN := 4
	colP50 := 8
	colPhase := 0
	if showPhaseCols {
		colPhase = 22 // Q + S + W compact breakdown
	}
	colUseful := 6
	colRel := 13
	if compact {
		colRel = 9
	}

	fixed := 4 + colName + colRepo + colN + colP50 + colPhase + colUseful + colRel + 10
	barWidth := m.width - fixed
	if barWidth < 14 {
		barWidth = 14
	}

	groupLabel := "grouped by runner + repo"
	if !m.groupCohortsByRepo {
		groupLabel = "grouped by runner across repos"
	}
	sub := fmt.Sprintf(" %s  %s  %s  %s",
		stBold.Render("RUNNER COHORTS"),
		stMuted.Render("("+groupLabel+" · g toggle · b pin baseline)"),
		stMuted.Render("·"),
		stQueue.Render("▒ Queue")+" "+stSetup.Render("▓ Setup")+" "+stWorkPass.Render("█ Work")+" "+stMuted.Render("─┤ p95"),
	)

	var hdr strings.Builder
	hdr.WriteString("    ")
	hdr.WriteString(stMuted.Render(fitWidth("RUNNER", colName)))
	hdr.WriteString(" ")
	if showRepo {
		hdr.WriteString(stMuted.Render(fitWidth("REPO", colRepo)))
		hdr.WriteString(" ")
	}
	hdr.WriteString(stMuted.Render(padLeft("N", colN)))
	hdr.WriteString(" ")
	hdr.WriteString(stMuted.Render(padLeft("p50", colP50)))
	hdr.WriteString(" ")
	if showPhaseCols {
		hdr.WriteString(stMuted.Render(fitWidth("QUEUE / SETUP / WORK", colPhase)))
		hdr.WriteString(" ")
	}
	hdr.WriteString(stMuted.Render(padLeft("WORK%", colUseful)))
	hdr.WriteString("  ")
	hdr.WriteString(renderTimeAxis(maxAxis, 0, barWidth))
	hdr.WriteString("  ")
	hdr.WriteString(stMuted.Render(padLeft("SPEED", colRel)))

	lines := make([]string, 0, bodyHeight)
	lines = append(lines, fitWidth(sub, m.width))
	lines = append(lines, fitWidth(hdr.String(), m.width))
	lines = append(lines, hline(m.width))

	for i, c := range cohorts {
		if len(lines) >= bodyHeight-3 {
			break
		}
		isSel := i == m.cohortIdx
		var prefix string
		switch {
		case isSel && i == 0:
			prefix = " " + stAccent.Render("▸") + stFast.Render("★") + " "
		case isSel:
			prefix = " " + stAccent.Render("▸") + "  "
		case i == 0:
			prefix = "  " + stFast.Render("★") + " "
		default:
			prefix = "    "
		}

		nameCell := fitWidth(clampWidth(c.RunnerLabel, colName), colName)
		if isSel || i == 0 {
			nameCell = stBold.Render(nameCell)
		} else {
			nameCell = stFg.Render(nameCell)
		}

		var row strings.Builder
		row.WriteString(prefix)
		row.WriteString(nameCell)
		row.WriteString(" ")
		if showRepo {
			row.WriteString(stSubtle.Render(fitWidth(clampWidth(shortRepo(c.Repo), colRepo), colRepo)))
			row.WriteString(" ")
		}
		row.WriteString(stMuted.Render(padLeft(fmt.Sprintf("%d", c.SampleCount), colN)))
		row.WriteString(" ")
		p50Str := padLeft(formatDur(c.P50Wall, false), colP50)
		if i == 0 {
			row.WriteString(stFast.Render(p50Str))
		} else {
			row.WriteString(stFg.Render(p50Str))
		}
		row.WriteString(" ")
		if showPhaseCols {
			phStr := fmt.Sprintf("%s %s %s",
				stQueue.Render(padLeft(strings.TrimSpace(formatDur(c.P50Queue, false)), 6)),
				stSetup.Render(padLeft(strings.TrimSpace(formatDur(c.P50Setup, false)), 6)),
				stWorkPass.Render(padLeft(strings.TrimSpace(formatDur(c.P50Work, false)), 7)),
			)
			row.WriteString(fitWidth(phStr, colPhase))
			row.WriteString(" ")
		}
		usefulStr := padLeft(fmt.Sprintf("%.0f%%", c.UsefulPct), colUseful)
		if c.UsefulPct >= 70 {
			row.WriteString(stFast.Render(usefulStr))
		} else if c.UsefulPct < 45 {
			row.WriteString(stSlow.Render(usefulStr))
		} else {
			row.WriteString(stSubtle.Render(usefulStr))
		}
		row.WriteString("  ")
		row.WriteString(renderCohortBar(c, maxAxis, barWidth))
		row.WriteString("  ")

		var relCell string
		if i == 0 {
			if compact {
				relCell = stFast.Render(padLeft("1.0x", colRel))
			} else {
				relCell = stFast.Render(padLeft("1.0x fastest", colRel))
			}
		} else if c.RelativeFactor < 1.05 {
			if compact {
				relCell = stSubtle.Render(padLeft("1.0x", colRel))
			} else {
				relCell = stSubtle.Render(padLeft("1.0x tied", colRel))
			}
		} else {
			if compact {
				relCell = stSlow.Render(padLeft(fmt.Sprintf("%.1fx", c.RelativeFactor), colRel))
			} else {
				relCell = stSlow.Render(padLeft(fmt.Sprintf("%.1fx slower", c.RelativeFactor), colRel))
			}
		}
		row.WriteString(relCell)

		rendered := fitWidth(row.String(), m.width)
		if isSel {
			rendered = stSelectedBg.Render(rendered)
		}
		lines = append(lines, rendered)
	}

	// Bottom temporal comparison takeaway strip for fastest vs slowest cohort.
	if len(cohorts) >= 2 && len(lines) < bodyHeight-2 {
		lines = append(lines, fitWidth("", m.width))
		lines = append(lines, hline(m.width))
		fast := cohorts[0]
		slow := cohorts[len(cohorts)-1]
		saved := slow.P50Wall - fast.P50Wall
		wasteFast := fast.P50Queue + fast.P50Setup
		wasteSlow := slow.P50Queue + slow.P50Setup
		summary := fmt.Sprintf(" %s  %s (%s, %s overhead) vs %s (%s, %s overhead)  ·  %s per run",
			stBold.Render("SPREAD"),
			stFast.Render(fast.RunnerLabel),
			strings.TrimSpace(formatDur(fast.P50Wall, false)),
			strings.TrimSpace(formatDur(wasteFast, false)),
			stSlow.Render(slow.RunnerLabel),
			strings.TrimSpace(formatDur(slow.P50Wall, false)),
			strings.TrimSpace(formatDur(wasteSlow, false)),
			stFast.Render(fmt.Sprintf("-%s (%.1fx faster)", strings.TrimSpace(formatDur(saved, false)), slow.RelativeFactor)),
		)
		lines = append(lines, fitWidth(summary, m.width))
	}

	return padLines(lines, bodyHeight, m.width)
}
