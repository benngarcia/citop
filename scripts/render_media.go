//go:build ignore

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/benngarcia/citop/internal/provider"
	"github.com/benngarcia/citop/internal/tui"
)

const (
	cols = 136
	rows = 34
)

func chromeBin() string {
	for _, p := range []string{"/usr/bin/google-chrome-stable", "/usr/bin/chromium", "google-chrome", "chromium"} {
		if path, err := exec.LookPath(p); err == nil {
			return path
		}
	}
	panic("chromium / google-chrome-stable not found")
}

func renderHTMLToPNG(chrome, htmlPath, pngPath string, winW, winH int) error {
	cmd := exec.Command(chrome,
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--hide-scrollbars",
		"--force-device-scale-factor=2",
		fmt.Sprintf("--window-size=%d,%d", winW, winH),
		"--screenshot="+pngPath,
		"file://"+htmlPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("chrome %s: %v (%s)", pngPath, err, string(out))
	}
	return nil
}

func main() {
	lipgloss.SetColorProfile(termenv.TrueColor)
	chrome := chromeBin()

	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	dp := provider.NewDemoProvider(t0)
	runs, _, err := dp.FetchRuns(context.Background(), 30)
	if err != nil {
		panic(err)
	}

	outDir := filepath.Join("docs", "images")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		panic(err)
	}

	tmpDir, err := os.MkdirTemp("", "citop-media-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	// Exact viewport matching 136x34 @ 13px monospace + window chrome + 14px margin.
	winW, winH := 1126, 656

	newModel := func() *tui.Model {
		m := tui.NewModel(tui.Config{
			Providers:     []provider.Provider{dp},
			TargetSummary: "acme/search-engine + acme/billing-api",
			InitialRuns:   runs,
			BaselinePin:   "ubuntu-latest",
			Now:           t0,
		})
		m.SetSize(cols, rows)
		return m
	}

	// 1. Static 2x Retina screenshots for README & report.
	type shot struct {
		name  string
		title string
		build func() string
	}
	shots := []shot{
		{
			name:  "timeline.png",
			title: "citop · [1] Timeline (live temporal phases + ghost baseline)",
			build: func() string {
				m := newModel()
				m.SetNow(t0.Add(2400 * time.Millisecond))
				m.SetView(tui.ViewTimeline)
				return m.RenderFrame()
			},
		},
		{
			name:  "waterfall.png",
			title: "citop · [2] Waterfall (step flamechart + failure log drawer)",
			build: func() string {
				m := newModel()
				m.SetSelectedIndex(2) // failed run #4910
				m.SetView(tui.ViewWaterfall)
				m.ExpandAllJobs()
				m.SetShowLogDrawer(true)
				return m.RenderFrame()
			},
		},
		{
			name:  "runners.png",
			title: "citop · [3] Runners (multi-cohort speed comparison)",
			build: func() string {
				m := newModel()
				m.SetView(tui.ViewRunners)
				return m.RenderFrame()
			},
		},
		{
			name:  "pulse.png",
			title: "citop · [4] Pulse (wait-time tax & top time sinks)",
			build: func() string {
				m := newModel()
				m.SetView(tui.ViewPulse)
				return m.RenderFrame()
			},
		},
	}

	for _, sh := range shots {
		frame := sh.build()
		htmlPath := filepath.Join(tmpDir, sh.name+".html")
		pngPath := filepath.Join(outDir, sh.name)
		if err := os.WriteFile(htmlPath, []byte(tui.ExportHTML(frame, sh.title, cols, rows)), 0o644); err != nil {
			panic(err)
		}
		if err := renderHTMLToPNG(chrome, htmlPath, pngPath, winW, winH); err != nil {
			panic(err)
		}
		fmt.Printf("wrote %s\n", pngPath)
	}

	// 2. Animated GIF frames (42 frames @ 5fps = 8.4s smooth narrative loop).
	type gifJob struct {
		idx   int
		title string
		frame string
	}
	var jobs []gifJob
	addFrame := func(title, frame string) {
		jobs = append(jobs, gifJob{idx: len(jobs), title: title, frame: frame})
	}

	// Scene 1: Live ticking Timeline (14 frames, advancing +300ms each = 4.2s of live stopwatch glide).
	m := newModel()
	m.SetView(tui.ViewTimeline)
	for i := 0; i < 14; i++ {
		m.SetNow(t0.Add(time.Duration(i*300) * time.Millisecond))
		addFrame("citop · live CI timeline", m.RenderFrame())
	}

	// Scene 2: Move selection down to #4911 then #4910 (failed run) (4 frames).
	m.SetSelectedIndex(1)
	m.SetNow(t0.Add(4500 * time.Millisecond))
	addFrame("citop · live CI timeline", m.RenderFrame())
	addFrame("citop · live CI timeline", m.RenderFrame())
	m.SetSelectedIndex(2)
	m.SetNow(t0.Add(4800 * time.Millisecond))
	addFrame("citop · live CI timeline", m.RenderFrame())
	addFrame("citop · live CI timeline", m.RenderFrame())

	// Scene 3: Drill into [2] Waterfall (expanded steps), then open failure log drawer (10 frames).
	m.SetView(tui.ViewWaterfall)
	m.ExpandAllJobs()
	wfPlain := m.RenderFrame()
	for i := 0; i < 4; i++ {
		addFrame("citop · step waterfall", wfPlain)
	}
	m.SetShowLogDrawer(true)
	wfLog := m.RenderFrame()
	for i := 0; i < 6; i++ {
		addFrame("citop · step waterfall + failure log", wfLog)
	}

	// Scene 4: Jump to [3] Runners multi-cohort comparison (10 frames).
	m.SetShowLogDrawer(false)
	m.SetView(tui.ViewRunners)
	runFrame := m.RenderFrame()
	for i := 0; i < 10; i++ {
		addFrame("citop · runner cohort speed comparison", runFrame)
	}

	// Scene 5: [4] Pulse wait-time tax & top time sinks (6 frames).
	m.SetView(tui.ViewPulse)
	pulseFrame := m.RenderFrame()
	for i := 0; i < 6; i++ {
		addFrame("citop · temporal pulse", pulseFrame)
	}

	// Render unique frames in parallel, then hardlink duplicates for speed!
	type uniqueItem struct {
		key      string
		htmlPath string
		pngPath  string
	}
	uniqueMap := make(map[string]*uniqueItem)
	frameSrc := make([]string, len(jobs))
	var toRender []*uniqueItem

	for _, jb := range jobs {
		key := jb.title + "\x00" + jb.frame
		u, ok := uniqueMap[key]
		if !ok {
			id := len(toRender)
			u = &uniqueItem{
				key:      key,
				htmlPath: filepath.Join(tmpDir, fmt.Sprintf("u_%03d.html", id)),
				pngPath:  filepath.Join(tmpDir, fmt.Sprintf("u_%03d.png", id)),
			}
			if err := os.WriteFile(u.htmlPath, []byte(tui.ExportHTML(jb.frame, jb.title, cols, rows)), 0o644); err != nil {
				panic(err)
			}
			uniqueMap[key] = u
			toRender = append(toRender, u)
		}
		frameSrc[jb.idx] = u.pngPath
	}

	fmt.Printf("rendering %d unique GIF keyframes (%d total frames)...\n", len(toRender), len(jobs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var renderErr error
	var errMu sync.Mutex
	for _, u := range toRender {
		wg.Add(1)
		go func(it *uniqueItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := renderHTMLToPNG(chrome, it.htmlPath, it.pngPath, winW, winH); err != nil {
				errMu.Lock()
				renderErr = err
				errMu.Unlock()
			}
		}(u)
	}
	wg.Wait()
	if renderErr != nil {
		panic(renderErr)
	}

	for idx, src := range frameSrc {
		dst := filepath.Join(tmpDir, fmt.Sprintf("frame_%03d.png", idx))
		if err := os.Link(src, dst); err != nil {
			b, rerr := os.ReadFile(src)
			if rerr != nil {
				panic(rerr)
			}
			if werr := os.WriteFile(dst, b, 0o644); werr != nil {
				panic(werr)
			}
		}
	}

	// Assemble crisp high-DPI palette GIF (1120px wide for fast GitHub load + crystal text).
	palettePath := filepath.Join(tmpDir, "palette.png")
	gifPath := filepath.Join(outDir, "demo.gif")
	pattern := filepath.Join(tmpDir, "frame_%03d.png")

	palCmd := exec.Command("ffmpeg", "-y", "-framerate", "5", "-i", pattern,
		"-vf", "scale=1126:-1:flags=lanczos,palettegen=stats_mode=diff",
		palettePath,
	)
	if out, err := palCmd.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("ffmpeg palettegen: %v\n%s", err, string(out)))
	}

	gifCmd := exec.Command("ffmpeg", "-y", "-framerate", "5", "-i", pattern, "-i", palettePath,
		"-lavfi", "scale=1126:-1:flags=lanczos[x];[x][1:v]paletteuse=dither=bayer:bayer_scale=3",
		gifPath,
	)
	if out, err := gifCmd.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("ffmpeg gif: %v\n%s", err, string(out)))
	}
	fi, _ := os.Stat(gifPath)
	fmt.Printf("wrote %s (%d KB)\n", gifPath, fi.Size()/1024)
}
