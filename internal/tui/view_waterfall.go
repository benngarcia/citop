package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

type waterfallRow struct {
	isStep    bool
	jobIdx    int
	job       model.Job
	step      model.Step
	offset    time.Duration
	pb        model.PhaseBreakdown
	critical  bool
	expanded  bool
}

func (m *Model) buildWaterfallRows(r model.Run) []waterfallRow {
	runStart := model.RunAnchorStart(r)
	runPB := model.ComputeRunPhases(r, m.now)
	rows := make([]waterfallRow, 0, len(r.Jobs)*4)

	for idx, j := range r.Jobs {
		jpb := model.ComputeJobPhases(j, runStart, m.now)
		jOff := time.Duration(0)
		if !j.CreatedAt.IsZero() && j.CreatedAt.After(runStart) {
			jOff = j.CreatedAt.Sub(runStart)
		}
		expanded := m.expandedJobs[j.ID]
		rows = append(rows, waterfallRow{
			isStep:   false,
			jobIdx:   idx,
			job:      j,
			offset:   jOff,
			pb:       jpb,
			critical: j.ID == runPB.CriticalJobID,
			expanded: expanded,
		})
		if expanded {
			for _, st := range j.Steps {
				if st.Status == model.StatusSkipped || st.StartedAt.IsZero() {
					continue
				}
				sOff := st.StartedAt.Sub(runStart)
				if sOff < 0 {
					sOff = 0
				}
				sEnd := st.FinishedAt
				if sEnd.IsZero() {
					if st.Status.IsActive() {
						sEnd = m.now
					} else {
						sEnd = st.StartedAt
					}
				}
				dur := sEnd.Sub(st.StartedAt)
				if dur < 0 {
					dur = 0
				}
				spb := model.PhaseBreakdown{Wall: dur}
				ph := st.Phase
				if ph == "" {
					ph = model.ClassifyStepPhase(st.Name, nil)
				}
				if ph == model.PhaseSetup {
					spb.Setup = dur
				} else {
					spb.Work = dur
				}
				rows = append(rows, waterfallRow{
					isStep: true,
					jobIdx: idx,
					job:    j,
					step:   st,
					offset: sOff,
					pb:     spb,
				})
			}
		}
	}
	return rows
}

// renderWaterfallView renders [2] Waterfall: a true T+0.0s Gantt flamechart of
// jobs and expandable steps, plus an optional bottom Failure Log Drawer (`l`).
func (m *Model) renderWaterfallView(bodyHeight int) []string {
	if bodyHeight <= 0 {
		return nil
	}
	runs := m.filteredRuns()
	if len(runs) == 0 {
		return padLines([]string{"", fitWidth(stMuted.Render("  No run selected."), m.width)}, bodyHeight, m.width)
	}
	r := m.selectedRunFrom(runs)
	runPB := model.ComputeRunPhases(r, m.now)
	maxAxis := niceAxisMax(runPB.Wall)

	logDrawerH := 0
	if m.showLogDrawer && bodyHeight >= 10 {
		logDrawerH = bodyHeight / 3
		if logDrawerH < 6 {
			logDrawerH = 6
		}
		if logDrawerH > 12 {
			logDrawerH = 12
		}
	}
	chartH := bodyHeight - logDrawerH
	if chartH < 5 {
		chartH = bodyHeight
		logDrawerH = 0
	}

	rows := m.buildWaterfallRows(r)
	if m.waterfallIdx >= len(rows) {
		m.waterfallIdx = len(rows) - 1
	}
	if m.waterfallIdx < 0 {
		m.waterfallIdx = 0
	}

	nameCol := 30
	metaCol := 16
	durCol := 9
	if m.width < 100 {
		nameCol = 20
		metaCol = 10
		durCol = 7
	}
	barWidth := m.width - nameCol - metaCol - durCol - 9
	if barWidth < 14 {
		barWidth = 14
	}

	// Sub-header with run context & shared T+0.0s time axis.
	ctxLine := fmt.Sprintf(" %s #%d  %s  %s  %s  %s",
		stBold.Render(r.Workflow),
		r.Number,
		stFg.Render(clampWidth(r.Branch, 22)),
		stMuted.Render(r.CommitSHA),
		stSubtle.Render(clampWidth(r.CommitTitle, maxInt(12, m.width-66))),
		stMuted.Render("· space expand steps · l log"),
	)
	var axisHdr strings.Builder
	axisHdr.WriteString("     ")
	axisHdr.WriteString(stMuted.Render(fitWidth("JOB / STEP", nameCol)))
	axisHdr.WriteString(" ")
	axisHdr.WriteString(stMuted.Render(fitWidth("RUNNER / PHASE", metaCol)))
	axisHdr.WriteString(" ")
	axisHdr.WriteString(renderTimeAxis(maxAxis, 0, barWidth))
	axisHdr.WriteString(" ")
	axisHdr.WriteString(stMuted.Render(padLeft("DUR", durCol)))

	lines := make([]string, 0, bodyHeight)
	lines = append(lines, fitWidth(ctxLine, m.width))
	lines = append(lines, fitWidth(axisHdr.String(), m.width))
	lines = append(lines, hline(m.width))

	maxVis := chartH - 3
	if maxVis < 1 {
		maxVis = 1
	}
	startIdx := 0
	if m.waterfallIdx >= maxVis {
		startIdx = m.waterfallIdx - maxVis + 1
	}

	if len(rows) == 0 {
		lines = append(lines, fitWidth(stMuted.Render("  Loading job & step timings..."), m.width))
	} else {
		for i := startIdx; i < len(rows) && len(lines) < chartH; i++ {
			rw := rows[i]
			isSel := i == m.waterfallIdx

			var prefix, label, meta, bar, durStr string
			if !rw.isStep {
				caret := "▸"
				if rw.expanded {
					caret = "▾"
				}
				if len(rw.job.Steps) == 0 {
					caret = " "
				}
				crit := " "
				if rw.critical {
					crit = stWarn.Render("★")
				}
				prefix = " " + crit + statusGlyph(rw.job.Status, m.tickFrame) + stMuted.Render(caret) + " "
				if isSel {
					label = stBold.Render(fitWidth(clampWidth(rw.job.Name, nameCol), nameCol))
				} else {
					label = stFg.Render(fitWidth(clampWidth(rw.job.Name, nameCol), nameCol))
				}
				meta = stSubtle.Render(fitWidth(clampWidth(rw.job.EffectiveRunnerLabel(), metaCol), metaCol))
				bar = renderOffsetBar(rw.offset, rw.pb.Queue, rw.pb.Setup, rw.pb.Work, maxAxis, barWidth, rw.job.Status)
				durStr = stFg.Render(padLeft(formatDur(rw.pb.Wall, rw.job.Status.IsActive()), durCol))
			} else {
				prefix = "  " + stDim.Render("└") + statusGlyph(rw.step.Status, m.tickFrame) + " "
				label = stSubtle.Render(fitWidth(clampWidth(rw.step.Name, nameCol), nameCol))
				ph := rw.step.Phase
				if ph == "" {
					ph = model.ClassifyStepPhase(rw.step.Name, nil)
				}
				if ph == model.PhaseSetup {
					meta = stSetup.Render(fitWidth("setup", metaCol))
				} else {
					meta = stWorkPass.Render(fitWidth("work", metaCol))
				}
				bar = renderOffsetBar(rw.offset, 0, rw.pb.Setup, rw.pb.Work, maxAxis, barWidth, rw.step.Status)
				durStr = stMuted.Render(padLeft(formatDur(rw.pb.Wall, rw.step.Status.IsActive()), durCol))
			}

			rowStr := fmt.Sprintf("%s%s %s %s %s", prefix, label, meta, bar, durStr)
			rendered := fitWidth(rowStr, m.width)
			if isSel {
				rendered = stSelectedBg.Render(rendered)
			}
			lines = append(lines, rendered)
		}
	}

	for len(lines) < chartH {
		lines = append(lines, fitWidth("", m.width))
	}

	if logDrawerH > 0 {
		lines = append(lines, m.renderLogDrawer(r, logDrawerH)...)
	}
	return padLines(lines, bodyHeight, m.width)
}

func (m *Model) renderLogDrawer(r model.Run, height int) []string {
	lines := make([]string, 0, height)
	lines = append(lines, hline(m.width))
	hdr := fmt.Sprintf(" %s  %s  %s",
		stWorkFail.Render("FAILURE LOG"),
		stSubtle.Render(m.logDrawerJobName),
		stMuted.Render("· press l or esc to close"),
	)
	lines = append(lines, fitWidth(hdr, m.width))

	content := m.logDrawerContent
	if m.logLoading {
		content = "Loading job log..."
	} else if content == "" {
		// Check if any job already carries an inline FailureSnippet.
		for _, j := range r.Jobs {
			if j.FailureSnippet != "" {
				content = j.FailureSnippet
				break
			}
		}
		if content == "" {
			content = "No failure output for this run."
		}
	}

	rawLines := strings.Split(content, "\n")
	maxLines := height - 2
	start := 0
	if len(rawLines) > maxLines {
		start = len(rawLines) - maxLines
	}
	for i := start; i < len(rawLines) && len(lines) < height; i++ {
		ln := rawLines[i]
		style := stSubtle
		low := strings.ToLower(ln)
		if strings.Contains(low, "fail") || strings.Contains(low, "error") || strings.Contains(low, "got:") {
			style = stWorkFail
		} else if strings.Contains(low, "want:") {
			style = stWorkPass
		}
		lines = append(lines, fitWidth("  "+style.Render(clampWidth(ln, m.width-3)), m.width))
	}
	return padLines(lines, height, m.width)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
