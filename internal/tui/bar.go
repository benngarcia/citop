package tui

import (
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/benngarcia/citop/internal/model"
)

var eighthBlocks = [9]string{" ", "▏", "▎", "▍", "▌", "▋", "▊", "▉", "█"}

// niceAxisMax rounds a raw duration up to a clean human-readable axis ceiling.
func niceAxisMax(d time.Duration) time.Duration {
	if d <= 10*time.Second {
		return 15 * time.Second
	}
	steps := []time.Duration{
		15 * time.Second,
		30 * time.Second,
		45 * time.Second,
		1 * time.Minute,
		90 * time.Second,
		2 * time.Minute,
		3 * time.Minute,
		4 * time.Minute,
		5 * time.Minute,
		8 * time.Minute,
		10 * time.Minute,
		15 * time.Minute,
		20 * time.Minute,
		30 * time.Minute,
		45 * time.Minute,
		60 * time.Minute,
	}
	for _, s := range steps {
		if d <= s {
			return s
		}
	}
	// Round up to next 15m increment.
	mins := int(math.Ceil(d.Minutes()/15.0)) * 15
	return time.Duration(mins) * time.Minute
}

// renderTimeAxis builds a crisp horizontal axis header with tick labels ("0s", "1m", "2m", ...)
// and an optional ghost baseline tick marker ("┆").
func renderTimeAxis(maxDur, baselineDur time.Duration, width int) string {
	if width < 8 || maxDur <= 0 {
		return fitWidth("", width)
	}
	cells := make([]rune, width)
	for i := range cells {
		cells[i] = ' '
	}

	// Place 4 evenly spaced tick labels (0%, 33%, 66%, 100%).
	numTicks := 4
	if width < 26 {
		numTicks = 3
	}
	for i := 0; i < numTicks; i++ {
		frac := float64(i) / float64(numTicks-1)
		t := time.Duration(frac * float64(maxDur))
		lbl := strings.TrimSpace(formatDur(t, false))
		if i == 0 {
			lbl = "0s"
		}
		pos := int(math.Round(frac * float64(width-1)))
		if i == numTicks-1 {
			pos = width - len([]rune(lbl))
		} else if i > 0 {
			pos -= len([]rune(lbl)) / 2
		}
		if pos < 0 {
			pos = 0
		}
		for k, ch := range []rune(lbl) {
			if pos+k >= 0 && pos+k < width {
				cells[pos+k] = ch
			}
		}
	}

	var b strings.Builder
	baseCol := -1
	if baselineDur > 0 && baselineDur <= maxDur {
		baseCol = int(math.Round(float64(baselineDur) / float64(maxDur) * float64(width-1)))
		if baseCol < 0 {
			baseCol = 0
		}
		if baseCol >= width {
			baseCol = width - 1
		}
	}
	for i, ch := range cells {
		if i == baseCol && ch == ' ' {
			b.WriteString(stMuted.Render("┆"))
		} else {
			b.WriteString(stMuted.Render(string(ch)))
		}
	}
	return b.String()
}

func workStyleForStatus(st model.RunStatus) lipgloss.Style {
	switch st {
	case model.StatusRunning:
		return stWorkLive
	case model.StatusFailed:
		return stWorkFail
	case model.StatusCanceled:
		return stWorkCanc
	case model.StatusSkipped:
		return stDim
	default:
		return stWorkPass
	}
}

// renderPhaseBar renders a proportional stacked Queue + Setup + Work bar with
// 1/8th-cell precision at the leading edge and an optional ghost baseline marker.
func renderPhaseBar(pb model.PhaseBreakdown, maxDur, baselineDur time.Duration, width int, status model.RunStatus) string {
	if width <= 0 || maxDur <= 0 {
		return ""
	}
	// Work in 8ths of a cell for sub-character smoothness.
	totalEighths := width * 8
	toEighths := func(d time.Duration) int {
		if d <= 0 {
			return 0
		}
		e := int(math.Round(float64(d) / float64(maxDur) * float64(totalEighths)))
		if e == 0 && d > 0 {
			e = 1 // never let a non-zero phase vanish completely
		}
		return e
	}

	qE := toEighths(pb.Queue)
	sE := toEighths(pb.Setup)
	wE := toEighths(pb.Work)
	if qE+sE+wE == 0 && pb.Wall > 0 {
		wE = toEighths(pb.Wall)
	}
	// Clamp total bar length to width*8.
	overflow := false
	if qE+sE+wE > totalEighths {
		overflow = true
		rem := totalEighths
		if qE > rem {
			qE = rem
		}
		rem -= qE
		if sE > rem {
			sE = rem
		}
		rem -= sE
		if wE > rem {
			wE = rem
		}
	}

	baseCol := -1
	if baselineDur > 0 && baselineDur <= maxDur {
		baseCol = int(math.Round(float64(baselineDur) / float64(maxDur) * float64(width-1)))
	}

	wStyle := workStyleForStatus(status)
	var b strings.Builder

	endQ := qE
	endS := qE + sE
	endW := qE + sE + wE

	for col := 0; col < width; col++ {
		cStart := col * 8
		cEnd := cStart + 8

		if overflow && col == width-1 {
			b.WriteString(wStyle.Render("▸"))
			continue
		}

		// Empty cell past endW.
		if cStart >= endW {
			if col == baseCol {
				b.WriteString(stMuted.Render("┆"))
			} else {
				b.WriteString(" ")
			}
			continue
		}

		// Determine how much of this cell is filled (1..8) and which phase dominates.
		fill := endW - cStart
		if fill > 8 {
			fill = 8
		}

		// Overlap with each phase in this cell.
		ov := func(a, z int) int {
			lo := cStart
			if a > lo {
				lo = a
			}
			hi := cEnd
			if z < hi {
				hi = z
			}
			if hi <= lo {
				return 0
			}
			return hi - lo
		}
		oq := ov(0, endQ)
		os := ov(endQ, endS)
		ow := ov(endS, endW)

		switch {
		case ow >= os && ow >= oq && ow > 0:
			b.WriteString(wStyle.Render(eighthBlocks[fill]))
		case os >= oq && os > 0:
			if fill >= 4 {
				b.WriteString(stSetup.Render("▓"))
			} else {
				b.WriteString(stSetup.Render(eighthBlocks[fill]))
			}
		default:
			if fill >= 4 {
				b.WriteString(stQueue.Render("▒"))
			} else {
				b.WriteString(stQueue.Render(eighthBlocks[fill]))
			}
		}
	}
	return b.String()
}

// renderOffsetBar renders a Gantt waterfall span starting at offset from T+0.0s.
func renderOffsetBar(offset, queue, setup, work, maxDur time.Duration, width int, status model.RunStatus) string {
	if width <= 0 || maxDur <= 0 {
		return ""
	}
	totalEighths := width * 8
	posE := func(d time.Duration) int {
		if d <= 0 {
			return 0
		}
		e := int(math.Round(float64(d) / float64(maxDur) * float64(totalEighths)))
		if e > totalEighths {
			e = totalEighths
		}
		return e
	}

	s0 := posE(offset)
	sQ := posE(offset + queue)
	sS := posE(offset + queue + setup)
	sW := posE(offset + queue + setup + work)
	if sW == s0 && (queue+setup+work) > 0 && s0 < totalEighths {
		sW = s0 + 1
	}

	wStyle := workStyleForStatus(status)
	var b strings.Builder
	for col := 0; col < width; col++ {
		cStart := col * 8
		cEnd := cStart + 8
		if cEnd <= s0 || cStart >= sW {
			// Faint vertical grid tick every 1/3rd of width for spatial orientation.
			if col > 0 && (col == width/3 || col == (2*width)/3) {
				b.WriteString(stDim.Render("·"))
			} else {
				b.WriteString(" ")
			}
			continue
		}
		ov := func(a, z int) int {
			lo := cStart
			if a > lo {
				lo = a
			}
			hi := cEnd
			if z < hi {
				hi = z
			}
			if hi <= lo {
				return 0
			}
			return hi - lo
		}
		oq := ov(s0, sQ)
		os := ov(sQ, sS)
		ow := ov(sS, sW)
		fill := oq + os + ow
		if fill > 8 {
			fill = 8
		}
		if fill <= 0 {
			b.WriteString(" ")
			continue
		}
		// If a span begins near the right edge of a cell and continues into the next
		// cell, use right-half block (▐) or blank instead of left-aligned ▏ so there
		// is never a detached hairline gap before the bar.
		startsMidCell := s0 > cStart && sW > cEnd
		if startsMidCell {
			if fill < 3 {
				b.WriteString(" ")
				continue
			}
			ch := "▐"
			if fill >= 6 {
				ch = "█"
			}
			switch {
			case ow >= os && ow >= oq && ow > 0:
				b.WriteString(wStyle.Render(ch))
			case os >= oq && os > 0:
				if ch == "█" {
					b.WriteString(stSetup.Render("▓"))
				} else {
					b.WriteString(stSetup.Render(ch))
				}
			default:
				if ch == "█" {
					b.WriteString(stQueue.Render("▒"))
				} else {
					b.WriteString(stQueue.Render(ch))
				}
			}
			continue
		}
		switch {
		case ow >= os && ow >= oq && ow > 0:
			b.WriteString(wStyle.Render(eighthBlocks[fill]))
		case os >= oq && os > 0:
			if fill >= 4 {
				b.WriteString(stSetup.Render("▓"))
			} else {
				b.WriteString(stSetup.Render(eighthBlocks[fill]))
			}
		default:
			if fill >= 4 {
				b.WriteString(stQueue.Render("▒"))
			} else {
				b.WriteString(stQueue.Render(eighthBlocks[fill]))
			}
		}
	}
	return b.String()
}

// renderCohortBar renders a cohort p50 stacked Queue+Setup+Work bar plus a p95 tail whisker.
func renderCohortBar(c model.CohortStats, maxDur time.Duration, width int) string {
	if width <= 0 || maxDur <= 0 {
		return ""
	}
	totalEighths := width * 8
	toE := func(d time.Duration) int {
		if d <= 0 {
			return 0
		}
		e := int(math.Round(float64(d) / float64(maxDur) * float64(totalEighths)))
		if e == 0 {
			e = 1
		}
		return e
	}
	qE := toE(c.P50Queue)
	sE := toE(c.P50Setup)
	wE := toE(c.P50Work)
	if qE+sE+wE == 0 && c.P50Wall > 0 {
		wE = toE(c.P50Wall)
	}
	if qE+sE+wE > totalEighths {
		scale := float64(totalEighths) / float64(qE+sE+wE)
		qE = int(float64(qE) * scale)
		sE = int(float64(sE) * scale)
		wE = totalEighths - qE - sE
	}
	endQ := qE
	endS := qE + sE
	endW := qE + sE + wE

	p95Col := -1
	if c.P95Wall > c.P50Wall {
		p95Col = int(math.Round(float64(c.P95Wall) / float64(maxDur) * float64(width-1)))
		if p95Col >= width {
			p95Col = width - 1
		}
	}

	var b strings.Builder
	for col := 0; col < width; col++ {
		cStart := col * 8
		cEnd := cStart + 8
		if cStart >= endW {
			if p95Col >= col {
				if col == p95Col {
					b.WriteString(stMuted.Render("┤"))
				} else {
					b.WriteString(stDim.Render("─"))
				}
			} else {
				b.WriteString(" ")
			}
			continue
		}
		fill := endW - cStart
		if fill > 8 {
			fill = 8
		}
		ov := func(a, z int) int {
			lo := cStart
			if a > lo {
				lo = a
			}
			hi := cEnd
			if z < hi {
				hi = z
			}
			if hi <= lo {
				return 0
			}
			return hi - lo
		}
		oq := ov(0, endQ)
		os := ov(endQ, endS)
		ow := ov(endS, endW)
		switch {
		case ow >= os && ow >= oq && ow > 0:
			b.WriteString(stWorkPass.Render(eighthBlocks[fill]))
		case os >= oq && os > 0:
			if fill == 8 {
				b.WriteString(stSetup.Render("▓"))
			} else {
				b.WriteString(stSetup.Render(eighthBlocks[fill]))
			}
		default:
			if fill == 8 {
				b.WriteString(stQueue.Render("▒"))
			} else {
				b.WriteString(stQueue.Render(eighthBlocks[fill]))
			}
		}
	}
	return b.String()
}
