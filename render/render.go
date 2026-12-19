package render

import (
	"fmt"
	"math"
	"strings"
)

const (
	eighths    = 8  // sub-cell levels per row (partial bar blocks)
	rows       = 10 // fixed: 10 rows = 100%
	labelChars = 5  // "%3d%% " label width per chart line (e.g. "100% ")
)

// Partial-fill block characters: index = fill level (0 = empty .. 8 = full).
// Effective vertical resolution: rows*eighths = 80 levels (1.25% per step).
var blocks = []rune(" \u2581\u2582\u2583\u2584\u2585\u2586\u2587\u2588") // space ▁▂▃▄▅▆▇█

// ANSI SGR colors used by the monitor:
// GreenColor — green foreground for chart bars/interior.
// FrameColor — cyan foreground for box-drawing frame borders.
// ResetColor — resets foreground+background to terminal default.
const (
	GreenColor = "\x1b[32m"
	FrameColor = "\x1b[36m"
	ResetColor = "\x1b[0m"
	// FgResetColor — resets foreground only, keeping the background set
	// by the caller (e.g. black) intact.
	FgResetColor = "\x1b[39m"
)

// heatColor returns an ANSI truecolor foreground for a value 0..100:
// dark green (low) → dark yellow/olive (mid) → dark red (high).
// Colors are muted (max channel ~170) to be easy on the eyes.
func heatColor(value float64) string {
	if value < 0 {
		value = 0
	}
	if value > 100 {
		value = 100
	}
	// stops: 0 → (0,140) dark green; 50 → (140,140) olive; 100 → (170,50) dark red
	var r, g int
	if value <= 50 {
		r = int(value * 140 / 50) // 0..140
		g = 140
	} else {
		r = 140 + int((value-50)*30/50) // 140..170
		g = 140 - int((value-50)*90/50) // 140..50
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;0m", r, g)
}

// barColumn returns one bar column (nr runes, top-to-bottom) for a load
// percentage. Fill is quantized to eighths of a row, so values like 37%
// render as a partial block instead of snapping to 40%. nr is the chart
// height in rows; the fill is scaled to it (a 42% load fills ~42% of nr
// rows, not a fixed 10-row scale).
func barColumn(load float64, nr int) []rune {
	if nr < 1 {
		nr = 1
	}
	total := int(math.Round(load / 100 * float64(nr) * eighths)) // 0..nr*8 filled eighths
	col := make([]rune, nr)
	for r := nr - 1; r >= 0; r-- { // r: 0 = top row
		lo := (nr - 1 - r) * eighths // first eighth index in this row
		n := total - lo              // filled eighths in this row
		if n < 0 {
			n = 0
		}
		if n > eighths {
			n = eighths
		}
		col[r] = blocks[n]
	}
	return col
}

// StackSegment is one colored piece of a stacked bar. Value is a
// percentage of the full chart height (0..100).
type StackSegment struct {
	Color string
	Value float64
}

// Colors for stacked CPU bars: user (green), system (yellow),
// iowait (bright blue), irq (magenta); GPU engines: gfx (green),
// video (bright red), memory (bright cyan).
const (
	StackUserColor = "\x1b[32m"
	StackSysColor  = "\x1b[33m"
	StackIOColor   = "\x1b[94m"
	StackIRQColor  = "\x1b[35m"
	StackGFXColor  = "\x1b[32m"
	StackVIDColor  = "\x1b[91m"
	StackMEMColor  = "\x1b[96m"
	// StackOtherColor — grey for the "everything else" segment.
	StackOtherColor = "\x1b[90m"
)

// FramedStackedRows renders a stacked bar chart inside a frame: each
// column's segments are drawn bottom-up in slice order. Frame, scale
// labels and height match FramedChartRows.
func FramedStackedRows(samples [][]StackSegment, width int, title string, nr int, legend string) string {
	if nr < 1 {
		nr = 1
	}
	inner := width - 2
	barCols := inner - labelChars
	if barCols < 1 {
		barCols = 1
	}

	// pad columns to barCols with empty stacks
	for len(samples) < barCols {
		samples = append(samples, nil)
	}
	samples = samples[:barCols]

	// cells[r][i] = filled eighths in that row; cols[r][i] = color of the
	// topmost segment covering the row
	cells := make([][]int, nr)
	cols := make([][]string, nr)
	for r := range cells {
		cells[r] = make([]int, barCols)
		cols[r] = make([]string, barCols)
	}
	for i, segs := range samples {
		bottom := 0 // eighth index from the bottom of the chart
		for _, seg := range segs {
			f := int(math.Round(seg.Value / 100 * float64(nr) * eighths))
			for e := 0; e < f && bottom+e < nr*eighths; e++ {
				abs := bottom + e
				r := nr - 1 - abs/eighths // r: 0 = top row
				cells[r][i]++
				cols[r][i] = seg.Color
			}
			bottom += f
			if bottom >= nr*eighths {
				break
			}
		}
	}

	lines := make([]string, nr)
	for r := 0; r < nr; r++ {
		var b strings.Builder
		for i := 0; i < barCols; i++ {
			b.WriteString(cols[r][i])
			b.WriteRune(blocks[cells[r][i]])
		}
		lines[r] = b.String()
	}

	out := make([]string, nr+2)
	out[0] = chartTop(title, width)
	for r := 0; r < nr; r++ {
		pct := int(float64(nr-r) * 100 / float64(nr))
		out[r+1] = FrameColor + "│" + GreenColor +
			fmt.Sprintf("%3d%% ", pct) + lines[r] + FrameColor + "│"
	}
	out[nr+1] = frameBottom(legend, width)

	return strings.Join(out, "\n")
}

// Chart renders a plain CPU load chart (no frame, no color — used by tests).
// samples — load percentages (0..100), width — bar columns.
func Chart(samples []float64, width int) string {
	// pad samples to width with zeros
	for len(samples) < width {
		samples = append(samples, 0)
	}
	samples = samples[:width]

	lines := make([]string, rows)
	for i := 0; i < width; i++ {
		col := barColumn(samples[i], rows)
		for r := 0; r < rows; r++ {
			lines[r] += string(col[r])
		}
	}

	out := make([]string, rows+1)
	for r := 0; r < rows; r++ {
		pct := (rows - r) * 10 // row 0 = 100%, row 9 = 10%
		out[r] = fmt.Sprintf("%3d%% %s", pct, lines[r])
	}
	out[rows] = "  0% +" + strings.Repeat("-", width-1) + "->"

	return strings.Join(out, "\n")
}

// FramedChart renders a percentage chart (0..100%) inside a frame.
// The title is embedded into the top frame border (legend style).
func FramedChart(samples []float64, width int, title string) string {
	return framedChart(samples, width, "%", 0, 100, rows, title)
}

// FramedChartRows renders a percentage chart with a custom height in rows
// (e.g. 5 for compact memory charts) inside a frame.
func FramedChartRows(samples []float64, width int, title string, nr int) string {
	return framedChart(samples, width, "%", 0, 100, nr, title)
}

// tempScaleMin is the default bottom of the temperature scale (°C).
const tempScaleMin = 30.0

// FramedTempChartRows renders a temperature chart with a custom height
// inside a frame; scale labels use "°" instead of "%". The scale bottom is
// tempScaleMin (30°C), unless the current temperature is lower — then the
// bottom is curT - 10 so cold sensors are still visible.
func FramedTempChartRows(samples []float64, width int, title string, curT float64, nr int) string {
	bottom := tempScaleMin
	if curT < tempScaleMin {
		bottom = curT - 10
	}
	return framedChart(samples, width, "°", bottom, 100, nr, title)
}

// FramedRateChart renders a rate chart (e.g. MB/s) inside a frame.
// Scale is 0..maxVal; scale labels are int(maxVal * fraction) + unit.
// Values above maxVal clamp to the top.
func FramedRateChart(samples []float64, width int, unit string, maxVal float64, title string) string {
	return framedChart(samples, width, unit, 0, maxVal, rows, title)
}

// chartTop renders the top frame border with an embedded legend title:
// ┌─ Title ───────┐ (green title inside the cyan frame). The title may
// contain ANSI SGR color codes (e.g. a colored legend); they are not
// counted toward the display width. Returns exactly width columns; a
// too-long title is truncated by display width.
func chartTop(title string, width int) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return FrameColor + "┌" + strings.Repeat("─", width-2) + "┐"
	}
	// layout: ┌─ <title> ───…───┐, one space + at least one dash after title
	tr, dw := fitANSI(t, width-6)
	dashes := width - 5 - dw // 1(┌) + 3(─,space) + title + 1(space) + dashes + 1(┐)
	return FrameColor + "┌─ " + GreenColor + tr + FrameColor +
		" " + strings.Repeat("─", dashes) + "┐"
}

// fitANSI truncates s to maxDW display columns, keeping whole ANSI SGR
// sequences verbatim (they occupy no columns). Returns the truncated
// string and its display width.
func fitANSI(s string, maxDW int) (string, int) {
	var b strings.Builder
	r := []rune(s)
	dw := 0
	for i := 0; i < len(r) && dw < maxDW; {
		// copy a whole SGR sequence verbatim (\x1b[...m)
		if r[i] == '\x1b' && i+1 < len(r) && r[i+1] == '[' {
			j := i + 2
			for j < len(r) && r[j] != 'm' {
				j++
			}
			if j < len(r) {
				b.WriteString(string(r[i : j+1]))
				i = j + 1
				continue
			}
		}
		b.WriteRune(r[i])
		i++
		dw++
	}
	return b.String(), dw
}

// frameBottom renders the bottom frame border with an embedded colored
// legend: └─ ●user ●sys ───┘. The legend may contain ANSI SGR codes
// (not counted toward the display width); it is truncated to fit.
func frameBottom(legend string, width int) string {
	l := strings.TrimSpace(legend)
	if l == "" {
		return FrameColor + "└" + strings.Repeat("─", width-2) + "┘"
	}
	lr, dw := fitANSI(l, width-6)
	dashes := width - 5 - dw
	return FrameColor + "└─ " + lr + FrameColor +
		" " + strings.Repeat("─", dashes) + "┘"
}

// LegendDot renders one legend entry: a colored "●" followed by the name
// in the default color. Use it to build colored legends for stacked
// chart titles.
func LegendDot(color, name string) string {
	return color + "●" + FgResetColor + name + " "
}

const (
	netLeftW  = 7 // left rate label width ("%5.1fM "), fixed budget
	netRightW = 7 // right rate label width (" %4dMb"), fixed budget
)

// NetLabelW is the total width of the fixed rate labels inside a net/disk
// chart (left MB/s + right Mbit/s). Callers should size their sample
// buffers as chartWidth - 2 (frame borders) - NetLabelW so the newest
// samples are not cut off when the chart is drawn.
const NetLabelW = netLeftW + netRightW

// mbLabel formats a MB/s scale value into exactly netLeftW columns. The
// unit switches to G above 999 MB/s and the precision drops above 99 MB/s:
// an overflowing label used to push the bars one column to the right and
// tear the chart apart whenever the scale grew.
func mbLabel(v, maxValMB float64) string {
	switch {
	case maxValMB >= 1000:
		return fmt.Sprintf("%5.1fG ", v/1000)
	case maxValMB >= 100:
		return fmt.Sprintf("%5.0fM ", v)
	default:
		return fmt.Sprintf("%5.1fM ", v)
	}
}

// mbitLabel formats the same value as Mbit/s (× 8) into exactly netRightW
// columns, switching to Gbit above 9999 Mbit/s.
func mbitLabel(v, maxValMB float64) string {
	if maxValMB >= 1000 {
		gb := v * 8 / 1000
		if maxValMB >= 12500 { // 100 Gbit/s and above: drop the decimal
			return fmt.Sprintf(" %4.0fGb", gb)
		}
		return fmt.Sprintf(" %4.1fGb", gb)
	}
	return fmt.Sprintf(" %4dMb", int(v*8))
}

// FramedNetChartRows renders a network rate chart (MB/s) with a dual
// scale: left labels in MB/s, right labels in Mbit/s (value × 8), and a
// custom height in rows. The scale belongs to a single chart pair, so
// different disks or NICs keep independent scales.
// maxValMB — top of the scale in MB/s.
func FramedNetChartRows(samples []float64, width int, maxValMB float64, title string, nr int) string {
	if maxValMB <= 0 {
		maxValMB = 1
	}
	if nr < 1 {
		nr = 1
	}
	inner := width - 2
	barCols := inner - netLeftW - netRightW
	if barCols < 1 {
		barCols = 1
	}

	// keep the most recent samples: pad with zeros if too few, drop the
	// oldest columns if the buffer is wider than barCols
	for len(samples) < barCols {
		samples = append(samples, 0)
	}
	if len(samples) > barCols {
		samples = samples[len(samples)-barCols:]
	}

	colors := make([]string, barCols)
	lines := make([]string, nr)
	for i := 0; i < barCols; i++ {
		norm := samples[i] / maxValMB * 100
		colors[i] = heatColor(norm)
		col := barColumn(norm, nr)
		for r := 0; r < nr; r++ {
			lines[r] += colors[i] + string(col[r])
		}
	}

	out := make([]string, nr+2)
	out[0] = chartTop(title, width)
	for r := 0; r < nr; r++ {
		mbf := maxValMB * float64(nr-r) / float64(nr)
		out[r+1] = FrameColor + "│" + GreenColor +
			mbLabel(mbf, maxValMB) + lines[r] + GreenColor +
			mbitLabel(mbf, maxValMB) + FrameColor + "│"
	}
	out[nr+1] = FrameColor + "└" + strings.Repeat("─", width-2) + "┘"

	return strings.Join(out, "\n")
}

// framedChart renders a chart inside a box-drawing frame.
//
// samples — values in 0..maxVal (percent, °C, MB/s, …; clamped).
// width   — total columns per chart line (frame borders included).
// unit    — scale suffix in labels (1 column wide: "%", "°", "M", …).
// minVal  — bottom of the scale (usually 0); values below clamp to bottom.
// maxVal  — top of the scale; labels are int(minVal + span * fraction).
// nr      — chart height in rows.
// Bar columns are heat-colored by fraction of the scale;
// scale labels are green, borders are cyan.
// Background black is set by the caller (main); no resets embedded here.
// Every line display width = exactly width columns.
func framedChart(samples []float64, width int, unit string, minVal, maxVal float64, nr int, title string) string {
	if maxVal <= minVal {
		maxVal = minVal + 100
	}
	span := maxVal - minVal
	inner := width - 2            // columns inside frame (left/right borders)
	barCols := inner - labelChars // bar columns (label "%3d%% " = 5)

	// pad samples to barCols with zeros
	for len(samples) < barCols {
		samples = append(samples, 0)
	}
	samples = samples[:barCols]

	// normalize to 0..100 for bar fill and heat color; prefix per column
	colors := make([]string, barCols)
	lines := make([]string, nr)
	for i := 0; i < barCols; i++ {
		norm := (samples[i] - minVal) / span * 100
		colors[i] = heatColor(norm)
		col := barColumn(norm, nr)
		for r := 0; r < nr; r++ {
			lines[r] += colors[i] + string(col[r])
		}
	}

	out := make([]string, nr+2) // frame top + chart rows + frame bottom
	out[0] = chartTop(title, width)
	for r := 0; r < nr; r++ {
		pct := int(minVal + span*float64(nr-r)/float64(nr)) // row 0 = max
		out[r+1] = FrameColor + "│" + GreenColor +
			fmt.Sprintf("%3d%s ", pct, unit) + lines[r] + FrameColor + "│"
	}
	out[nr+1] = FrameColor + "└" + strings.Repeat("─", width-2) + "┘"

	return strings.Join(out, "\n")
}

// Sparkline renders samples as a compact one-line chart of exactly width
// columns using ▁▂▃▄▅▆▇█. Values are scaled by max and quantized to 8 levels.
func Sparkline(samples []float64, max float64, width int) string {
	// pad with zeros to width
	for len(samples) < width {
		samples = append(samples, 0)
	}
	samples = samples[:width]
	var b strings.Builder
	for _, v := range samples {
		lvl := 0
		if max > 0 {
			lvl = int(math.Round(v / max * 8))
		}
		if lvl < 0 {
			lvl = 0
		}
		if lvl > 8 {
			lvl = 8
		}
		b.WriteString(heatColor(v / max * 100))
		b.WriteRune(blocks[lvl])
	}
	return b.String()
}

// OverlayBottom draws text over the bottom data row of a framed chart,
// right-aligned inside the frame (replacing the rightmost bar cells).
// The bottom border and all other rows are left untouched. If the text
// does not fit inside the frame, the chart is returned unchanged.
func OverlayBottom(chart, text string) string {
	lines := strings.Split(chart, "\n")
	if len(lines) < 3 {
		return chart
	}
	i := len(lines) - 2 // last data row, just above the bottom border
	cells := splitCells(lines[i])
	if len(cells) < 3 { // need both borders plus at least one inner cell
		return chart
	}
	t := []rune(text)
	inner := cells[1 : len(cells)-1] // drop left/right borders
	if len(t) > len(inner) {
		return chart
	}
	var b strings.Builder
	b.WriteString(cells[0].prefix)
	b.WriteRune(cells[0].r)
	for _, c := range inner[:len(inner)-len(t)] {
		b.WriteString(c.prefix)
		b.WriteRune(c.r)
	}
	b.WriteString("\x1b[97m") // bright white: stands out over the bars
	b.WriteString(text)
	b.WriteString(FrameColor)
	b.WriteRune(cells[len(cells)-1].r)
	lines[i] = b.String()
	return strings.Join(lines, "\n")
}

// cell is one display column of an ANSI-colored line: the SGR sequence
// preceding it plus the rune itself.
type cell struct {
	prefix string
	r      rune
}

// splitCells parses s into display cells, keeping ANSI SGR sequences
// attached to the rune that follows them.
func splitCells(s string) []cell {
	r := []rune(s)
	var out []cell
	pending := ""
	for i := 0; i < len(r); i++ {
		if r[i] == '\x1b' && i+1 < len(r) && r[i+1] == '[' {
			j := i + 2
			for j < len(r) && r[j] != 'm' {
				j++
			}
			if j < len(r) {
				pending += string(r[i : j+1])
				i = j
				continue
			}
		}
		out = append(out, cell{pending, r[i]})
		pending = ""
	}
	return out
}

// TimeAxis renders a time axis of exactly width columns.
// Labels "%2ds" placed at columns 0, axisStep, 2*axisStep, ... over an
// all-spaces buffer, so total length is exactly width.
func TimeAxis(width, axisStep int) string {
	numLabels := (width + axisStep - 1) / axisStep
	buf := make([]byte, width)
	for i := range buf {
		buf[i] = ' '
	}
	for i := 0; i < numLabels; i++ {
		pos := i * axisStep
		lbl := fmt.Sprintf("%2ds", i*axisStep/2)
		if pos+len(lbl) <= width {
			copy(buf[pos:], lbl)
		}
	}
	return string(buf)
}
