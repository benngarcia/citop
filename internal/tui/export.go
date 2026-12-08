package tui

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

type ansiState struct {
	fg   string
	bg   string
	bold bool
}

// ExportHTML converts a rendered ANSI TUI frame into a standalone, pixel-aligned
// dark terminal HTML document suitable for headless Chromium 2x screenshots.
func ExportHTML(frame string, title string, cols, rows int) string {
	if title == "" {
		title = "citop"
	}
	bodyHTML := ansiToHTML(frame)
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<title>%s</title>
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  html, body {
    background: #070A0F;
    color: #E2E8F0;
    font-family: "JetBrains Mono", "Cascadia Mono", "Fira Code", "DejaVu Sans Mono", "Liberation Mono", ui-monospace, monospace;
    display: inline-block;
  }
  .window {
    background: #0B0E14;
    border: 1px solid #1E293B;
    border-radius: 10px;
    box-shadow: 0 24px 60px rgba(0, 0, 0, 0.55);
    margin: 14px;
    overflow: hidden;
    display: inline-block;
  }
  .chrome {
    height: 30px;
    background: #0F141E;
    border-bottom: 1px solid #1B2333;
    display: flex;
    align-items: center;
    padding: 0 12px;
    gap: 7px;
    font-size: 12px;
    color: #64748B;
  }
  .dot { width: 10px; height: 10px; border-radius: 50%%; display: inline-block; }
  .dot.r { background: #EF4444; opacity: 0.85; }
  .dot.y { background: #F59E0B; opacity: 0.85; }
  .dot.g { background: #10B981; opacity: 0.85; }
  .title { margin-left: 8px; color: #94A3B8; font-weight: 500; letter-spacing: 0.02em; }
  pre.term {
    padding: 12px 16px 14px 16px;
    font-size: 13px;
    line-height: 1.32;
    letter-spacing: 0;
    font-variant-ligatures: none;
    white-space: pre;
    background: #0B0E14;
    color: #E2E8F0;
    min-width: %dch;
  }
</style>
</head>
<body>
  <div class="window">
    <div class="chrome">
      <span class="dot r"></span><span class="dot y"></span><span class="dot g"></span>
      <span class="title">%s</span>
    </div>
    <pre class="term">%s</pre>
  </div>
</body>
</html>
`, html.EscapeString(title), cols, html.EscapeString(title), bodyHTML)
}

// ExportSVG wraps the rendered ANSI TUI frame inside an SVG foreignObject so it
// opens directly in browsers or embeds cleanly into Markdown/reports.
func ExportSVG(frame string, title string, cols, rows int) string {
	widthPx := int(float64(cols)*7.85) + 64
	heightPx := int(float64(rows)*17.2) + 86
	bodyHTML := ansiToHTML(frame)
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">
  <foreignObject width="100%%" height="100%%">
    <div xmlns="http://www.w3.org/1999/xhtml" style="background:#0B0E14;color:#E2E8F0;border:1px solid #1E293B;border-radius:10px;overflow:hidden;font-family:'JetBrains Mono','DejaVu Sans Mono','Liberation Mono',ui-monospace,monospace;">
      <div style="height:28px;background:#0F141E;border-bottom:1px solid #1B2333;display:flex;align-items:center;padding:0 12px;gap:6px;font-size:12px;color:#94A3B8;">
        <span style="width:9px;height:9px;border-radius:50%%;background:#EF4444;display:inline-block;"></span>
        <span style="width:9px;height:9px;border-radius:50%%;background:#F59E0B;display:inline-block;"></span>
        <span style="width:9px;height:9px;border-radius:50%%;background:#10B981;display:inline-block;"></span>
        <span style="margin-left:8px;">%s</span>
      </div>
      <pre style="margin:0;padding:12px 14px;font-size:13px;line-height:1.32;white-space:pre;font-variant-ligatures:none;">%s</pre>
    </div>
  </foreignObject>
</svg>
`, widthPx, heightPx, widthPx, heightPx, html.EscapeString(title), bodyHTML)
}

func ansiToHTML(s string) string {
	var out strings.Builder
	var st ansiState
	spanOpen := false

	closeSpan := func() {
		if spanOpen {
			out.WriteString("</span>")
			spanOpen = false
		}
	}
	openSpan := func() {
		if st.fg == "" && st.bg == "" && !st.bold {
			return
		}
		var css strings.Builder
		if st.fg != "" {
			css.WriteString("color:")
			css.WriteString(st.fg)
			css.WriteByte(';')
		}
		if st.bg != "" {
			css.WriteString("background:")
			css.WriteString(st.bg)
			css.WriteByte(';')
		}
		if st.bold {
			css.WriteString("font-weight:700;")
		}
		out.WriteString(`<span style="`)
		out.WriteString(css.String())
		out.WriteString(`">`)
		spanOpen = true
	}

	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
				j++
			}
			if j < len(s) {
				if s[j] == 'm' {
					closeSpan()
					applySGR(&st, s[i+2:j])
					openSpan()
				}
				i = j + 1
				continue
			}
		}
		switch s[i] {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '"':
			out.WriteString("&quot;")
		default:
			out.WriteByte(s[i])
		}
		i++
	}
	closeSpan()
	return out.String()
}

func applySGR(st *ansiState, params string) {
	if params == "" || params == "0" {
		*st = ansiState{}
		return
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		code, err := strconv.Atoi(parts[i])
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			*st = ansiState{}
		case code == 1:
			st.bold = true
		case code == 22:
			st.bold = false
		case code == 39:
			st.fg = ""
		case code == 49:
			st.bg = ""
		case code == 38 && i+4 < len(parts) && parts[i+1] == "2":
			r, _ := strconv.Atoi(parts[i+2])
			g, _ := strconv.Atoi(parts[i+3])
			b, _ := strconv.Atoi(parts[i+4])
			st.fg = fmt.Sprintf("#%02X%02X%02X", r, g, b)
			i += 4
		case code == 48 && i+4 < len(parts) && parts[i+1] == "2":
			r, _ := strconv.Atoi(parts[i+2])
			g, _ := strconv.Atoi(parts[i+3])
			b, _ := strconv.Atoi(parts[i+4])
			st.bg = fmt.Sprintf("#%02X%02X%02X", r, g, b)
			i += 4
		case code == 38 && i+2 < len(parts) && parts[i+1] == "5":
			idx, _ := strconv.Atoi(parts[i+2])
			st.fg = ansi256Hex(idx)
			i += 2
		case code == 48 && i+2 < len(parts) && parts[i+1] == "5":
			idx, _ := strconv.Atoi(parts[i+2])
			st.bg = ansi256Hex(idx)
			i += 2
		case code >= 30 && code <= 37:
			st.fg = ansi16Hex(code - 30)
		case code >= 90 && code <= 97:
			st.fg = ansi16Hex(code - 90 + 8)
		case code >= 40 && code <= 47:
			st.bg = ansi16Hex(code - 40)
		case code >= 100 && code <= 107:
			st.bg = ansi16Hex(code - 100 + 8)
		}
	}
}

func ansi16Hex(idx int) string {
	tbl := []string{
		"#0F172A", "#EF4444", "#10B981", "#F59E0B", "#3B82F6", "#A855F7", "#38BDF8", "#E2E8F0",
		"#64748B", "#F87171", "#34D399", "#FBBF24", "#60A5FA", "#C084FC", "#7DD3FC", "#F8FAFC",
	}
	if idx >= 0 && idx < len(tbl) {
		return tbl[idx]
	}
	return "#E2E8F0"
}

func ansi256Hex(idx int) string {
	if idx < 16 {
		return ansi16Hex(idx)
	}
	if idx >= 232 && idx <= 255 {
		v := 8 + (idx-232)*10
		return fmt.Sprintf("#%02X%02X%02X", v, v, v)
	}
	n := idx - 16
	r := (n / 36) % 6
	g := (n / 6) % 6
	b := n % 6
	lvl := []int{0, 95, 135, 175, 215, 255}
	return fmt.Sprintf("#%02X%02X%02X", lvl[r], lvl[g], lvl[b])
}
