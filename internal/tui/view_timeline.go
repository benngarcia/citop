package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// renderTimelineView renders [1] Timeline: live runs on a shared proportional
// wall-clock axis with ghost baseline marker + bottom critical-path job strip.
func (m *Model) renderTimelineView(bodyHeight int) []string {
	if bodyHeight <= 0 {
		return nil
	}
	runs := m.filteredRuns()
	if len(runs) == 0 {
		msg := stMuted.Render("  No CI runs match the current filter. Press / to clear filter or r to refresh.")
		if m.loading {
			msg = stSubtle.Render("  Fetching CI timelines...")
		}
		lines := []string{"", fitWidth(msg, m.width)}
		return padLines(lines, bodyHeight, m.width)
	}

	// Reserve bottom preview strip for the selected run's critical path jobs when space allows.
	previewRows := 0
	if bodyHeight >= 14 {
		previewRows = 6
	} else if bodyHeight >= 10 {
		previewRows = 4
	}
	listHeight := bodyHeight - previewRows
	if listHeight < 4 {
		listHeight = bodyHeight
		previewRows = 0
	}

	// Compute shared horizontal axis ceiling cleanly clamped against extreme outliers.
	maxAxis := m.computeTimelineAxisMax(runs)
	selRun := m.selectedRunFrom(runs)
	selDelta := m.deltaForRun(selRun)

	// Adaptive column widths from 80 cols up to 200+ cols.
	compact := m.width < 105
	showRepo := m.multiTarget() && m.width >= 88
	showRunner := m.width >= 110

	colSt := 4 // "▸ ✓ "
	colNum := 6
	colRepo := 0
	if showRepo {
		colRepo = 14
	}
	colBranch := 16
	if compact {
		colBranch = 13
	} else if m.width >= 145 {
		colBranch = 22
	}
	colRunner := 0
	if showRunner {
		colRunner = 18
		if m.width >= 150 {
			colRunner = 20
		}
	}
	colWall := 8
	colDelta := 13
	if compact {
		colDelta = 8
	}

	fixed := colSt + colNum + colRepo + colBranch + colRunner + colWall + colDelta + 7 // spaces
	barWidth := m.width - fixed
	if barWidth < 16 {
		barWidth = 16
	}

	// Column header row.
	var hdr strings.Builder
	hdr.WriteString(stMuted.Render(fitWidth("  ", colSt)))
	hdr.WriteString(stMuted.Render(fitWidth("RUN", colNum)))
	hdr.WriteString(" ")
	if showRepo {
		hdr.WriteString(stMuted.Render(fitWidth("REPO", colRepo)))
		hdr.WriteString(" ")
	}
	hdr.WriteString(stMuted.Render(fitWidth("BRANCH", colBranch)))
	hdr.WriteString(" ")
	if showRunner {
		hdr.WriteString(stMuted.Render(fitWidth("RUNNER", colRunner)))
		hdr.WriteString(" ")
	}
	hdr.WriteString(renderTimeAxis(maxAxis, selDelta.BaselineWall, barWidth))
	hdr.WriteString(" ")
	hdr.WriteString(stMuted.Render(padLeft("WALL", colWall)))
	hdr.WriteString(" ")
	hdr.WriteString(stMuted.Render(padLeft("DELTA", colDelta)))

	lines := make([]string, 0, bodyHeight)
	lines = append(lines, fitWidth(hdr.String(), m.width))
	lines = append(lines, hline(m.width))

	maxVisible := listHeight - 2
	if maxVisible < 1 {
		maxVisible = 1
	}
	startIdx := 0
	if m.selectedIdx >= maxVisible {
		startIdx = m.selectedIdx - maxVisible + 1
	}
	if startIdx+maxVisible > len(runs) {
		startIdx = len(runs) - maxVisible
		if startIdx < 0 {
			startIdx = 0
		}
	}

	for i := startIdx; i < len(runs) && len(lines) < listHeight; i++ {
		r := runs[i]
		pb := model.ComputeRunPhases(r, m.now)
		delta := m.deltaForRun(r)
		isSel := i == m.selectedIdx

		glyph := statusGlyph(r.Status, m.tickFrame)
		numStr := fmt.Sprintf("#%d", r.Number)
		if r.Number == 0 {
			numStr = clampWidth(r.ID, colNum)
		}

		branchLabel := r.Branch
		if branchLabel == "" {
			branchLabel = r.Workflow
		}
		runnerLabel := r.PrimaryRunner()
		if runnerLabel == "" {
			if !r.JobsLoaded {
				runnerLabel = "…"
			} else {
				runnerLabel = string(r.Provider)
			}
		}

		wallStr := formatDur(pb.Wall, r.Status.IsActive())
		if pb.Estimated {
			wallStr = "≈" + strings.TrimSpace(wallStr)
		}
		var wallStyled string
		switch r.Status {
		case model.StatusRunning:
			wallStyled = stWorkLive.Render(padLeft(wallStr, colWall))
		case model.StatusFailed:
			wallStyled = stWorkFail.Render(padLeft(wallStr, colWall))
		case model.StatusQueued:
			wallStyled = stQueue.Render(padLeft(wallStr, colWall))
		default:
			wallStyled = stFg.Render(padLeft(wallStr, colWall))
		}

		bar := renderPhaseBar(pb, maxAxis, delta.BaselineWall, barWidth, r.Status)
		deltaStr := padLeft(formatDelta(delta, compact), colDelta)

		var row strings.Builder
		if isSel {
			row.WriteString(stAccent.Render("▸") + " " + glyph + " ")
		} else {
			row.WriteString("  " + glyph + " ")
		}
		row.WriteString(stMuted.Render(fitWidth(numStr, colNum)))
		row.WriteString(" ")
		if showRepo {
			row.WriteString(stSubtle.Render(fitWidth(clampWidth(shortRepo(r.Repo), colRepo), colRepo)))
			row.WriteString(" ")
		}
		if isSel {
			row.WriteString(stBold.Render(fitWidth(clampWidth(branchLabel, colBranch), colBranch)))
		} else {
			row.WriteString(stFg.Render(fitWidth(clampWidth(branchLabel, colBranch), colBranch)))
		}
		row.WriteString(" ")
		if showRunner {
			row.WriteString(stSubtle.Render(fitWidth(clampWidth(runnerLabel, colRunner), colRunner)))
			row.WriteString(" ")
		}
		row.WriteString(bar)
		row.WriteString(" ")
		row.WriteString(wallStyled)
		row.WriteString(" ")
		row.WriteString(deltaStr)

		rendered := fitWidth(row.String(), m.width)
		if isSel {
			rendered = stSelectedBg.Render(rendered)
		}
		lines = append(lines, rendered)
	}

	for len(lines) < listHeight {
		lines = append(lines, fitWidth("", m.width))
	}

	// Bottom selected-run critical-path jobs preview.
	if previewRows > 0 {
		lines = append(lines, m.renderSelectedPreview(selRun, previewRows)...)
	}
	return padLines(lines, bodyHeight, m.width)
}

func (m *Model) renderSelectedPreview(r model.Run, height int) []string {
	pb := model.ComputeRunPhases(r, m.now)
	runStart := model.RunAnchorStart(r)
	lines := make([]string, 0, height)

	hint := fmt.Sprintf("%.1fx parallel  ·  enter for waterfall", pb.Concurrency)
	if m.width < 95 {
		hint = fmt.Sprintf("%.1fx parallel", pb.Concurrency)
	}
	title := clampWidth(fmt.Sprintf(" %s  %s #%d  %s  %s",
		stBold.Render("JOBS"),
		stSubtle.Render(r.Repo),
		r.Number,
		stMuted.Render("·"),
		stSubtle.Render(hint),
	), m.width)
	lines = append(lines, hline(m.width))
	lines = append(lines, fitWidth(title, m.width))

	maxJobRows := height - 2
	if len(r.Jobs) == 0 {
		msg := stMuted.Render("  Loading job & step timings...")
		if r.JobsLoaded {
			msg = stMuted.Render("  No individual jobs reported for this run.")
		}
		lines = append(lines, fitWidth(msg, m.width))
		return padLines(lines, height, m.width)
	}

	maxDur := niceAxisMax(pb.Wall)
	nameCol := 26
	runnerCol := 18
	durCol := 10
	if m.width < 100 {
		nameCol = 18
		runnerCol = 12
	}
	barW := m.width - nameCol - runnerCol - durCol - 10
	if barW < 12 {
		barW = 12
	}

	for i := 0; i < len(r.Jobs) && len(lines) < height && i < maxJobRows; i++ {
		j := r.Jobs[i]
		jpb := model.ComputeJobPhases(j, runStart, m.now)
		offset := time.Duration(0)
		if !j.CreatedAt.IsZero() && j.CreatedAt.After(runStart) {
			offset = j.CreatedAt.Sub(runStart)
		}
		critBadge := " "
		if j.ID == pb.CriticalJobID {
			critBadge = stWarn.Render("★")
		}
		bar := renderOffsetBar(offset, jpb.Queue, jpb.Setup, jpb.Work, maxDur, barW, j.Status)
		line := fmt.Sprintf(" %s%s %s %s %s %s",
			critBadge,
			statusGlyph(j.Status, m.tickFrame),
			stFg.Render(fitWidth(clampWidth(j.Name, nameCol), nameCol)),
			stMuted.Render(fitWidth(clampWidth(j.EffectiveRunnerLabel(), runnerCol), runnerCol)),
			bar,
			stSubtle.Render(padLeft(formatDur(jpb.Wall, j.Status.IsActive()), durCol)),
		)
		lines = append(lines, fitWidth(line, m.width))
	}
	return padLines(lines, height, m.width)
}

func (m *Model) computeTimelineAxisMax(runs []model.Run) time.Duration {
	if len(runs) == 0 {
		return time.Minute
	}
	durs := make([]time.Duration, 0, len(runs))
	for _, r := range runs {
		pb := model.ComputeRunPhases(r, m.now)
		if pb.Wall > 0 {
			durs = append(durs, pb.Wall)
		}
	}
	if len(durs) == 0 {
		return time.Minute
	}
	p95 := model.PercentileDuration(durs, 95)
	sel := m.selectedRunFrom(runs)
	selPB := model.ComputeRunPhases(sel, m.now)
	selDelta := m.deltaForRun(sel)

	ceiling := time.Duration(float64(p95) * 1.1)
	if selPB.Wall > ceiling {
		ceiling = selPB.Wall
	}
	if selDelta.HasBaseline && selDelta.BaselineWall > ceiling {
		ceiling = selDelta.BaselineWall
	}
	return niceAxisMax(ceiling)
}

func padLines(lines []string, height, width int) []string {
	if len(lines) > height {
		return lines[:height]
	}
	blank := strings.Repeat(" ", width)
	for len(lines) < height {
		lines = append(lines, blank)
	}
	return lines
}
