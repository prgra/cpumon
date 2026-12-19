package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/prgra/cpumon/cpu"
	"github.com/prgra/cpumon/disk"
	"github.com/prgra/cpumon/fan"
	"github.com/prgra/cpumon/gpu"
	"github.com/prgra/cpumon/history"
	"github.com/prgra/cpumon/mem"
	"github.com/prgra/cpumon/net"
	"github.com/prgra/cpumon/render"
	"github.com/prgra/cpumon/temp"
)

const (
	labelW        = 5   // "%3d%% " label width per chart line (e.g. "100% ")
	frameW        = 2   // box-drawing borders per chart (left + right)
	memRows       = 10  // memory chart height in rows (same as other charts)
	tempChartRows = 5   // temperature chart height: half of the other charts
	tempMax       = 100 // sparkline scale for °C
	sparkPrefixW  = 17  // "%-10s %3.0f°C " prefix width (runes)
)

// refresh steps in milliseconds; index 2 (500ms) is the default.
var refreshSteps = []int{100, 200, 500, 1000, 2000, 5000}

// terminalSize returns the terminal width and height via ioctl
// TIOCGWINSZ on stdout. Works on any terminal regardless of TERM/COLUMNS.
func terminalSize() (int, int) {
	var winsz struct {
		row, col, xpixel, ypixel uint16
	}
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL,
		uintptr(os.Stdout.Fd()),
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&winsz)))
	if err == 0 && winsz.col > 0 {
		return int(winsz.col), int(winsz.row)
	}
	return 80, 24 // fallback
}

// fitChartRows shrinks chart heights until the whole frame fits the
// terminal height. chartRows are the bar-row heights of the drawn chart
// pairs; each pair adds 2 lines (top/bottom frame). The control line and
// an optional sparkline line (spark) take spark+1 lines. Minimum height
// = 3 rows: on terminals that are still too short the frame is scrolled
// with up/down keys instead of shrinking further.
func fitChartRows(H, spark int, floors []int, chartRows ...int) []int {
	const minRows = 3
	fixed := 1 + spark + 2*len(chartRows) // control + sparkline + frame borders
	floor := func(i int) int {
		if i < len(floors) && floors[i] > minRows {
			return floors[i]
		}
		return minRows
	}
	for {
		total := fixed
		biggest := -1
		for i, r := range chartRows {
			total += r
			if r > floor(i) && (biggest < 0 || r > chartRows[biggest]) {
				biggest = i
			}
		}
		if total <= H || biggest < 0 {
			return chartRows
		}
		chartRows[biggest]--
	}
}

// sideBySide merges two charts horizontally (CPU left, Memory right).
// Each chart line = frame border + label + bars = half columns.
// pad = W - 2*half covers odd terminal width so total = W exactly.
func sideBySide(cpuChart, memChart string, pad int) string {
	if pad < 0 {
		pad = 0
	}
	cpuLines := strings.Split(cpuChart, "\n")
	memLines := strings.Split(memChart, "\n")
	out := ""
	for i := 0; i < len(cpuLines); i++ {
		cpuLine := cpuLines[i]
		memLine := ""
		if i < len(memLines) {
			memLine = memLines[i]
		}
		out += cpuLine + memLine + strings.Repeat(" ", pad) + "\n"
	}
	return out
}

// resizeSamples resizes a sample buffer to n, keeping the most recent
// samples right-aligned (new columns appear on the left as zeros).
func resizeSamples(s []float64, n int) []float64 {
	if n < 1 {
		n = 1
	}
	if len(s) == n {
		return s
	}
	out := make([]float64, n)
	if len(s) >= n {
		copy(out, s[len(s)-n:]) // keep the newest n samples
	} else {
		copy(out[n-len(s):], s) // right-align, zero-fill the rest
	}
	return out
}

// defaultDBPath is the history database location: the user cache dir
// (~/.cache/cpumon/history.db), overridable with -db (empty disables).
func defaultDBPath() string {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "cpumon", "history.db")
	}
	return "cpumon-history.db"
}

// histFill returns the last n values of s. When s is shorter than n
// (zoomed-in history window), each value is repeated to stretch the
// window across the full chart width instead of padding with zeros,
// so the trace always fills the chart and stays anchored at the
// rightmost (cursor) column.
func histFill(s []float64, n int) []float64 {
	if n < 1 {
		return nil
	}
	out := make([]float64, n)
	if len(s) >= n {
		copy(out, s[len(s)-n:])
		return out
	}
	if len(s) == 0 {
		return out
	}
	for i := range out {
		out[i] = s[i*len(s)/n]
	}
	return out
}

// histZoomParams maps a zoom level 1..9 (5 = default, one point per
// column) to how many stored points to fetch and how many to average
// into one chart column. Zooming out (6..9) doubles the aggregation per
// level; zooming in (1..4) halves the fetched window per level.
func histZoomParams(zoom, need int) (fetch, group int) {
	if zoom >= 5 {
		group = 1 << (zoom - 5)
		return need * group, group
	}
	fetch = need >> (5 - zoom)
	if fetch < 1 {
		fetch = 1
	}
	return fetch, 1
}

// averagePoints returns the element-wise average of pts (used to
// downsample a fetched history window when zoomed out).
func averagePoints(pts []history.Point) history.Point {
	if len(pts) == 0 {
		return history.Point{}
	}
	avg := pts[0]
	for _, p := range pts[1:] {
		avg.CPUUser += p.CPUUser
		avg.CPUSys += p.CPUSys
		avg.CPUIOWait += p.CPUIOWait
		avg.CPUIRQ += p.CPUIRQ
		avg.GFX += p.GFX
		avg.VCN += p.VCN
		avg.MEM += p.MEM
		avg.Mem += p.Mem
		avg.VRAM += p.VRAM
		avg.CPUT += p.CPUT
		avg.GPUT += p.GPUT
		avg.NVMET += p.NVMET
		avg.SysT += p.SysT
		for i := range avg.RX {
			if i < len(p.RX) {
				avg.RX[i] += p.RX[i]
				avg.TX[i] += p.TX[i]
			}
		}
		for i := range avg.RD {
			if i < len(p.RD) {
				avg.RD[i] += p.RD[i]
				avg.WR[i] += p.WR[i]
			}
		}
	}
	f := float64(len(pts))
	avg.CPUUser /= f
	avg.CPUSys /= f
	avg.CPUIOWait /= f
	avg.CPUIRQ /= f
	avg.GFX /= f
	avg.VCN /= f
	avg.MEM /= f
	avg.Mem /= f
	avg.VRAM /= f
	avg.CPUT /= f
	avg.GPUT /= f
	avg.NVMET /= f
	avg.SysT /= f
	for i := range avg.RX {
		avg.RX[i] /= f
		avg.TX[i] /= f
	}
	for i := range avg.RD {
		avg.RD[i] /= f
		avg.WR[i] /= f
	}
	return avg
}

// maxOf returns the largest value in s (0 for an empty slice).
func maxOf(s []float64) float64 {
	m := 0.0
	for _, v := range s {
		if v > m {
			m = v
		}
	}
	return m
}

// stackedMax returns the largest per-column total across stacked
// segment slices (e.g. CPU user+sys+io+irq).
func stackedMax(segs [][]float64) float64 {
	m := 0.0
	for i := 0; i < len(segs[0]); i++ {
		sum := 0.0
		for _, seg := range segs {
			if i < len(seg) {
				sum += seg[i]
			}
		}
		if sum > m {
			m = sum
		}
	}
	return m
}

// fmtRate formats a MB/s rate compactly: "12.3M" or "1.2G".
func fmtRate(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.1fG", v/1000)
	}
	return fmt.Sprintf("%.1fM", v)
}

// maxOverlay builds the overlay text for a chart: "max X · 1h Y" (or
// just "max X" when no hour data is available). format renders one value.
func maxOverlay(chartMax, hourMax float64, haveHour bool, format func(float64) string) string {
	if haveHour {
		return fmt.Sprintf("max %s · 1h %s", format(chartMax), format(hourMax))
	}
	return fmt.Sprintf("max %s", format(chartMax))
}

// pointToSample converts a stored history point back into a Sample for
// chart titles (process breakdown is not persisted).
func pointToSample(p history.Point) Sample {
	return Sample{
		At:  p.At,
		CPU: cpu.Breakdown{User: p.CPUUser, System: p.CPUSys, IOWait: p.CPUIOWait, IRQ: p.CPUIRQ},
		GPU: gpu.Engines{GFX: p.GFX, VCN: p.VCN, MEM: p.MEM},
		Mem: p.Mem, VRAM: p.VRAM,
		CPUT: p.CPUT, GPUT: p.GPUT, NVMET: p.NVMET, SysT: p.SysT,
		RX: p.RX, TX: p.TX, RD: p.RD, WR: p.WR,
	}
}

// procColors colors the memory chart stack by process rank (top 10).
var procColors = []string{
	"\x1b[32m", // green
	"\x1b[33m", // yellow
	"\x1b[94m", // bright blue
	"\x1b[35m", // magenta
	"\x1b[36m", // cyan
	"\x1b[91m", // bright red
	"\x1b[96m", // bright cyan
	"\x1b[93m", // bright yellow
	"\x1b[95m", // bright magenta
	"\x1b[97m", // bright white
}

// resizeStackSamples resizes a stacked-sample history, keeping the most
// recent columns right-aligned (same semantics as resizeSamples).
func resizeStackSamples(s [][]render.StackSegment, n int) [][]render.StackSegment {
	if n < 1 {
		n = 1
	}
	if len(s) == n {
		return s
	}
	out := make([][]render.StackSegment, n)
	if len(s) >= n {
		copy(out, s[len(s)-n:])
	} else {
		copy(out[n-len(s):], s)
	}
	return out
}

// shortProcName truncates a process name to at most max runes for the
// chart legend.
func shortProcName(name string, max int) string {
	r := []rune(name)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return name
}

// updateScale maintains a sticky MB/s chart scale: it doubles when the
// current peak needs headroom and resets to netMinScale after the graph
// stayed idle (every visible sample below the idle threshold or too
// small to see at the current scale) for netZeroReset frames. The
// zeroFrames counter is kept in the caller.
func updateScale(scale float64, graphPeak, curPeak float64, zeroFrames *int) float64 {
	const netZeroReset = 10
	const netIdleRate = 0.05
	const netMinScale = 1.25
	graphEmpty := graphPeak < netIdleRate || graphPeak*2 < scale/float64(10)
	if !graphEmpty {
		*zeroFrames = 0
		if curPeak*1.2 > scale {
			for scale < curPeak*1.2 {
				scale *= 2
			}
		}
	} else {
		*zeroFrames++
		if *zeroFrames >= netZeroReset && scale > netMinScale {
			scale = netMinScale
		}
	}
	return scale
}

// labelLine was removed: chart captions now live inside the frame tops.

// fanSparkLine builds the bottom fan line: one segment per existing fan
// with its speed and sparkline, total width exactly W (like sensorLine).
// Values are live readings (not history). gpuUnit is " RPM" or "%"
// (NVIDIA fan.speed); sparklines scale to 5000 RPM (or 100%).
func fanSparkLine(cpuFan float64, cpuS []float64, gpuFan float64, gpuS []float64, hasCPU, hasGPU bool, gpuUnit string, W int) string {
	const fanMaxRPM = 5000.0
	var parts []string
	pw := 0
	n := 0
	if hasCPU {
		p := fmt.Sprintf("%-8s %5.0f RPM ", "CPU fan", cpuFan)
		parts = append(parts, p)
		pw += utf8.RuneCountInString(p)
		n++
	}
	if hasGPU {
		p := fmt.Sprintf("%-8s %5.0f%s ", "GPU fan", gpuFan, gpuUnit)
		parts = append(parts, p)
		pw += utf8.RuneCountInString(p)
		n++
	}
	if n == 0 {
		return ""
	}
	sw := (W - pw) / n
	if sw < 0 {
		sw = 0
	}
	var b strings.Builder
	i := 0
	if hasCPU {
		b.WriteString(parts[i])
		b.WriteString(render.Sparkline(cpuS, fanMaxRPM, sw))
		i++
	}
	if hasGPU {
		gpuMax := fanMaxRPM
		if gpuUnit == "%" {
			gpuMax = 100
		}
		b.WriteString(parts[i])
		b.WriteString(render.Sparkline(gpuS, gpuMax, sw))
	}
	return b.String()
}

// sensorLine builds the bottom line: two sensors with temperature and
// sparkline each, total width exactly W.
func sensorLine(name1 string, t1 float64, s1 []float64, name2 string, t2 float64, s2 []float64, W int) string {
	p1 := fmt.Sprintf("%-10s %3.0f°C ", name1, t1)
	p2 := fmt.Sprintf("%-10s %3.0f°C ", name2, t2)
	pw := utf8.RuneCountInString(p1) + utf8.RuneCountInString(p2)
	sw := (W - pw) / 2
	if sw < 0 {
		sw = 0
	}
	return p1 + render.Sparkline(s1, tempMax, sw) + p2 + render.Sparkline(s2, tempMax, sw)
}

// startKeys opens the terminal in raw mode (no echo, no line buffering)
// and feeds '+','='/'-' keys plus arrow keys (as 'k'/'j') into a channel.
// Returns the channel and a restore function that puts the terminal back
// and closes the handle. If /dev/tty is unavailable, falls back to stdin;
// if raw mode fails, keys simply never arrive (monitor still works on a
// timer).
func main() {
	dbPath := flag.String("db", defaultDBPath(), "history database path (empty disables history)")
	flag.Parse()

	cpuReader := cpu.NewReader()
	memReader := mem.NewReader()
	gpuReader := gpu.NewReader()
	cpuTemp := temp.NewSensor("k10temp", "Tctl")
	gpuTemp := temp.NewSensor("amdgpu", "junction")
	nvmeTemp := temp.NewSensor("nvme", "Composite")
	sysTemp := temp.NewSensor("acpitz", "")
	cpuFan := fan.NewCPUFan()
	_, gpuFanAvail := gpuReader.FanSpeed() // probe once: caches the hwmon path
	gpuFanUnit := gpuReader.FanUnit()
	netReader := net.NewReader()
	diskReader := disk.NewReader()

	// static system info, shown inside the chart frame legends
	cpuModel := cpu.Model()
	gpuName := gpuReader.Name()
	memInfo := ""
	if t := memReader.Total(); t > 0 {
		memInfo = fmt.Sprintf("%.0f GiB", float64(t)/(1<<30))
	}
	vramInfo := ""
	if v := gpuReader.VramTotal(); v > 0 {
		vramInfo = fmt.Sprintf("%.0f GB", float64(v)/(1<<30))
	}
	// legend suffix helper: " · info" or empty
	infoSuffix := func(info string) string {
		if info == "" {
			return ""
		}
		return " · " + info
	}
	// SIGWINCH arrives on terminal resize
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)

	W, _ := terminalSize()
	// GPU availability decides the CPU chart layout: half width when a GPU
	// is present (side-by-side), full width when there is no GPU.
	hasGPU := gpuReader != nil
	half := W / 2
	barW := half - frameW - labelW // bar columns (samples length)
	// disk/net charts reserve wider fixed labels (MB/s left + Mbit/s right),
	// so their sample buffers are narrower than the others
	netBarW := half - frameW - render.NetLabelW
	if netBarW < 1 {
		netBarW = 1
	}
	sw := (W - 2*sparkPrefixW) / 2 // sparkline columns per sensor
	cpuBarW := barW                // CPU chart bar columns (full width w/o GPU)
	if !hasGPU {
		cpuBarW = W - frameW - labelW
	}
	// CPU history: one buffer per stacked segment (user, system, iowait, irq)
	cpuSamples := make([][]float64, 4)
	for i := range cpuSamples {
		cpuSamples[i] = make([]float64, cpuBarW)
	}
	memBarW := barW // Memory chart bar columns (full width w/o GPU)
	if !hasGPU {
		memBarW = W - frameW - labelW
	}
	memSamples := make([]float64, memBarW)
	// Memory stack history: per-column segments (top-10 processes + other)
	memStacks := make([][]render.StackSegment, memBarW)
	// GPU history: one buffer per engine segment (gfx, video, memory)
	gpuSamples := make([][]float64, 3)
	for i := range gpuSamples {
		gpuSamples[i] = make([]float64, barW)
	}
	vramSamples := make([]float64, barW)
	cpuTempSamples := make([]float64, barW)
	gpuTempSamples := make([]float64, barW)
	nvmeSamples := make([]float64, sw)
	sysSamples := make([]float64, sw)
	cpuFanSamples := make([]float64, sw)
	gpuFanSamples := make([]float64, sw)
	// one RX/TX history per physical network interface
	nicNames := netReader.Names()
	if len(nicNames) == 0 {
		nicNames = []string{""} // no NICs found: still draw one empty pair
	}
	rxSamples := make([][]float64, len(nicNames))
	txSamples := make([][]float64, len(nicNames))
	for i := range rxSamples {
		rxSamples[i] = make([]float64, netBarW)
		txSamples[i] = make([]float64, netBarW)
	}
	// disk names and capacities for the chart titles
	diskNames := diskReader.Names()
	diskModels := diskReader.Models()
	if len(diskNames) == 0 {
		diskNames = []string{""} // no disks found: still draw one empty pair
	}
	// disk capacities for the chart titles (" · 1 TB" suffix)
	diskSizes := diskReader.Sizes()
	diskTitles := make([]string, len(diskNames))
	for i := range diskNames {
		title := diskNames[i]
		if i < len(diskModels) && diskModels[i] != "" {
			title = diskModels[i] // prefer the human-readable model name
		}
		if i < len(diskSizes) && diskSizes[i] > 0 {
			gb := float64(diskSizes[i]) / (1 << 30)
			if gb >= 1000 {
				diskTitles[i] = title + fmt.Sprintf(" · %.1f TB", gb/1024)
			} else {
				diskTitles[i] = title + fmt.Sprintf(" · %.0f GB", gb)
			}
		} else {
			diskTitles[i] = title
		}
	}
	rdSamples := make([][]float64, len(diskNames))
	wrSamples := make([][]float64, len(diskNames))
	for i := range rdSamples {
		rdSamples[i] = make([]float64, netBarW)
		wrSamples[i] = make([]float64, netBarW)
	}
	const netMinScale = 1.25 // minimum scale in MB/s = 10 Mbit/s
	const netIdleRate = 0.05 // below this (MB/s) traffic counts as idle (50 KB/s)
	// sticky MB/s scale top and idle-frame counters, one pair per chart
	// pair: each disk's RD/WR and each NIC's RX/TX scale independently, so
	// a burst on one disk no longer shrinks the charts of the others
	netScales := make([]float64, len(nicNames))
	for i := range netScales {
		netScales[i] = netMinScale
	}
	netZeroFrames := make([]int, len(nicNames))
	diskScales := make([]float64, len(diskNames))
	for i := range diskScales {
		diskScales[i] = netMinScale
	}
	diskZeroFrames := make([]int, len(diskNames))

	// history store: 500 ms points are persisted (plus 10 s / 1 min
	// tiers derived from them) so ←/→ can rewind through the past.
	// A failed open degrades to live-only mode.
	var histStore *history.Store
	if *dbPath != "" {
		if s, err := history.Open(*dbPath, nicNames, diskNames); err != nil {
			fmt.Fprintf(os.Stderr, "cpumon: history disabled: %v\n", err)
		} else {
			histStore = s
		}
	}

	// sensors are collected in a separate goroutine at 10 Hz; the render
	// loop averages the samples received since its previous frame
	samplesCh, histCh, stopCollector := startCollector(cpuReader, memReader, gpuReader,
		cpuTemp, gpuTemp, nvmeTemp, sysTemp, cpuFan, netReader, len(nicNames),
		diskReader, len(diskNames))
	var histWriterDone chan struct{}
	if histStore != nil {
		histWriterDone = make(chan struct{})
		go func() {
			defer close(histWriterDone)
			for p := range histCh {
				_ = histStore.Record(p) // a failed write must not stop the monitor
			}
		}()
	}

	keys, restoreKeys := startKeys()
	// alternate screen buffer + hidden cursor while running
	fmt.Print("\x1b[?1049h\x1b[?25l")
	exit := func() {
		stopCollector()
		if histWriterDone != nil {
			<-histWriterDone // drain remaining 500 ms buckets
		}
		if histStore != nil {
			_ = histStore.Close()
		}
		restoreKeys()
		// restore main screen buffer + cursor
		fmt.Print("\x1b[?25h\x1b[?1049l")
	}
	// Ctrl+C / terminate: run exit() before quitting (defer doesn't run
	// on default signal exit)
	sigC := make(chan os.Signal, 1)
	signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)
	stepIdx := 2                // 500ms default
	scroll := 0                 // first visible frame line when the frame exceeds H
	lastMaxOff := 0             // max scroll offset of the last drawn frame (0 = frame fits)
	histMode := false           // browsing stored history, not live data
	var histCursor time.Time    // rightmost visible history point
	histZoom := 5               // history scale 1..9 (5 = one point per column)
	var hourMax history.HourMax // per-metric maxima over the last hour
	var hourMaxAt time.Time     // last HourMax refresh (5 s throttle)
	// histFetchN is the number of tier points in the visible history
	// window at the current zoom (one page for ←/→).
	histFetchN := func() int {
		fetch, _ := histZoomParams(histZoom, max(cpuBarW, barW, netBarW, sw))
		return fetch
	}
	histEnter := func() bool {
		if histStore == nil {
			return false
		}
		if !histMode {
			if latest, ok, _ := histStore.Latest(); ok {
				histMode, histCursor = true, latest
			}
		}
		return histMode
	}
	// histBack moves the cursor back by units tier points (entering
	// history mode at the latest point first). Returns whether the view
	// actually changed (history available and entered/moved).
	histBack := func(units int) bool {
		if histEnter() {
			histCursor = histCursor.Add(-time.Duration(units) * history.StepFor(histCursor))
			return true
		}
		return false
	}
	// histFwd moves the cursor forward by units tier points; reaching
	// the latest point returns to live mode. Returns whether the view
	// actually changed (was in history mode and moved/exited).
	histFwd := func(units int) bool {
		if !histMode {
			return false
		}
		if latest, ok, _ := histStore.Latest(); ok {
			if next := histCursor.Add(time.Duration(units) * history.StepFor(histCursor)); next.Before(latest) {
				histCursor = next
			} else {
				histMode = false
			}
		} else {
			histMode = false
		}
		return true
	}
	timer := time.NewTimer(time.Duration(refreshSteps[stepIdx]) * time.Millisecond)
	defer timer.Stop()
	prevW, prevH := -1, -1 // last drawn frame size (for full clear on resize)
	var cur Sample         // latest averaged snapshot (rendered every frame)

	for {
		select {
		case <-timer.C:
		case <-sigC:
			exit()
			os.Exit(0)
		case k := <-keys:
			// changed tracks whether the key altered the view; a no-op
			// key (e.g. → in live mode, digits outside history) must not
			// force an immediate redraw ahead of the refresh timer.
			changed := true
			stepChanged := false // only a step change needs a new timer interval
			switch k {
			case '+', '=':
				if stepIdx < len(refreshSteps)-1 {
					stepIdx++
					stepChanged = true
				} else {
					changed = false
				}
			case '-':
				if stepIdx > 0 {
					stepIdx--
					stepChanged = true
				} else {
					changed = false
				}
			case 'j': // down
				if scroll < lastMaxOff {
					scroll++
				} else {
					changed = false // already at the bottom (or frame fits)
				}
			case 'k': // up
				if scroll > 0 {
					scroll--
				} else {
					changed = false // already at the top
				}
			case '<': // history: one page (window) back
				changed = histBack(histFetchN())
			case '>': // history: one page (window) forward
				changed = histFwd(histFetchN())
			case 'z': // history: one point back
				changed = histBack(1)
			case 'x': // history: one point forward
				changed = histFwd(1)
			case '1', '2', '3', '4', '5', '6', '7', '8', '9': // history: scale 1..9
				if histMode {
					histZoom = int(k - '0')
				} else {
					changed = false
				}
			case '\r', '0': // history: return to realtime
				if histMode {
					histMode = false
				} else {
					changed = false
				}
			}
			if stepChanged {
				// new interval: restart the timer. Other keys must NOT
				// reset it — a continuous stream of wheel/scroll events
				// would otherwise starve the refresh ticks and freeze
				// the charts while scrolling.
				timer.Reset(time.Duration(refreshSteps[stepIdx]) * time.Millisecond)
			}
			if !changed {
				continue // nothing changed: wait for the refresh timer
			}
		}

		// dynamic resize: recompute layout on terminal width change,
		// keeping the newest samples right-aligned in the buffers
		select {
		case <-winch:
			if w, _ := terminalSize(); w != W && w > 0 {
				W = w
				half = W / 2
				if half < 17 {
					half = 17 // keep both half-charts usable on tiny terminals
				}
				if ncf := W - frameW - labelW; !hasGPU && ncf != cpuBarW {
					for i := range cpuSamples {
						cpuSamples[i] = resizeSamples(cpuSamples[i], ncf)
					}
					cpuBarW = ncf
				}
				if ncf := W - frameW - labelW; !hasGPU && ncf != memBarW {
					memSamples = resizeSamples(memSamples, ncf)
					memStacks = resizeStackSamples(memStacks, ncf)
					memBarW = ncf
				}
				if nb := half - frameW - labelW; nb != barW {
					if hasGPU {
						for i := range cpuSamples {
							cpuSamples[i] = resizeSamples(cpuSamples[i], nb)
						}
						cpuBarW = nb
						memSamples = resizeSamples(memSamples, nb)
						memStacks = resizeStackSamples(memStacks, nb)
						memBarW = nb
					}
					for i := range gpuSamples {
						gpuSamples[i] = resizeSamples(gpuSamples[i], nb)
					}
					vramSamples = resizeSamples(vramSamples, nb)
					cpuTempSamples = resizeSamples(cpuTempSamples, nb)
					gpuTempSamples = resizeSamples(gpuTempSamples, nb)
					barW = nb
				}
				if nnb := half - frameW - render.NetLabelW; nnb != netBarW {
					if nnb < 1 {
						nnb = 1
					}
					for i := range rxSamples {
						rxSamples[i] = resizeSamples(rxSamples[i], nnb)
						txSamples[i] = resizeSamples(txSamples[i], nnb)
					}
					for i := range rdSamples {
						rdSamples[i] = resizeSamples(rdSamples[i], nnb)
						wrSamples[i] = resizeSamples(wrSamples[i], nnb)
					}
					netBarW = nnb
				}
				if ns := (W - 2*sparkPrefixW) / 2; ns != sw {
					if ns < 0 {
						ns = 0
					}
					nvmeSamples = resizeSamples(nvmeSamples, ns)
					sysSamples = resizeSamples(sysSamples, ns)
					cpuFanSamples = resizeSamples(cpuFanSamples, ns)
					gpuFanSamples = resizeSamples(gpuFanSamples, ns)
					sw = ns
				}
			}
		default:
		}

		// average the samples collected since the previous frame; when the
		// refresh is faster than the collector, redraw the last average
		avg, nSamples := drainSamples(samplesCh, len(nicNames), len(diskNames))
		if nSamples > 0 {
			cur = avg
		}
		if nSamples > 0 {
			// shift left, add the averaged sample at end
			cpuSegs := [4]float64{cur.CPU.User, cur.CPU.System, cur.CPU.IOWait, cur.CPU.IRQ}
			for i := range cpuSamples {
				copy(cpuSamples[i], cpuSamples[i][1:])
				cpuSamples[i][cpuBarW-1] = cpuSegs[i]
			}
			copy(memSamples, memSamples[1:])
			memSamples[memBarW-1] = cur.Mem
			// memory stack: top-10 process segments + "other" (used - top10)
			if len(cur.Procs) > 0 && cur.ProcTotal > 0 {
				seg := make([]render.StackSegment, 0, len(cur.Procs)+1)
				var sum float64
				for i, p := range cur.Procs {
					pct := 100 * float64(p.RSS) / float64(cur.ProcTotal)
					seg = append(seg, render.StackSegment{Color: procColors[i%len(procColors)], Value: pct})
					sum += pct
				}
				if other := cur.Mem - sum; other > 0 {
					seg = append(seg, render.StackSegment{Color: render.StackOtherColor, Value: other})
				}
				memStacks = append(memStacks[1:], seg)
			}
			gpuSegs := [3]float64{cur.GPU.GFX, cur.GPU.VCN, cur.GPU.MEM}
			for i := range gpuSamples {
				copy(gpuSamples[i], gpuSamples[i][1:])
				gpuSamples[i][barW-1] = gpuSegs[i]
			}
			copy(vramSamples, vramSamples[1:])
			vramSamples[barW-1] = cur.VRAM
			copy(cpuTempSamples, cpuTempSamples[1:])
			cpuTempSamples[barW-1] = cur.CPUT
			copy(gpuTempSamples, gpuTempSamples[1:])
			gpuTempSamples[barW-1] = cur.GPUT
			copy(nvmeSamples, nvmeSamples[1:])
			nvmeSamples[sw-1] = cur.NVMET
			copy(sysSamples, sysSamples[1:])
			sysSamples[sw-1] = cur.SysT
			copy(cpuFanSamples, cpuFanSamples[1:])
			cpuFanSamples[sw-1] = cur.CPFan
			copy(gpuFanSamples, gpuFanSamples[1:])
			gpuFanSamples[sw-1] = cur.GPFan
			for i := range rxSamples {
				copy(rxSamples[i], rxSamples[i][1:])
				copy(txSamples[i], txSamples[i][1:])
				if i < len(cur.RX) {
					rxSamples[i][netBarW-1] = cur.RX[i]
					txSamples[i][netBarW-1] = cur.TX[i]
				}
			}
			for i := range rdSamples {
				copy(rdSamples[i], rdSamples[i][1:])
				copy(wrSamples[i], wrSamples[i][1:])
				if i < len(cur.RD) {
					rdSamples[i][netBarW-1] = cur.RD[i]
					wrSamples[i][netBarW-1] = cur.WR[i]
				}
			}
		}
		// View selection: live buffers, or a stored-history window when
		// browsing. Live buffers keep shifting in the background either
		// way, so returning to live is seamless.
		viewCPU := cpuSamples
		viewMem := memSamples
		viewMemStacks := memStacks
		viewGPU := gpuSamples
		viewVRAM := vramSamples
		viewCPUt := cpuTempSamples
		viewGPUt := gpuTempSamples
		viewNVME := nvmeSamples
		viewSYS := sysSamples
		viewRX := rxSamples
		viewTX := txSamples
		viewRD := rdSamples
		viewWR := wrSamples
		viewCur := cur
		viewHasProcs := len(cur.Procs) > 0 && cur.ProcTotal > 0
		if histMode && histStore != nil {
			fetch, group := histZoomParams(histZoom, max(cpuBarW, barW, netBarW, sw))
			pts, _, err := histStore.Window(histCursor, fetch)
			if err == nil && len(pts) > 0 {
				if group > 1 { // zoomed out: average groups into one column
					grouped := make([]history.Point, 0, (len(pts)+group-1)/group)
					for i := 0; i < len(pts); i += group {
						grouped = append(grouped, averagePoints(pts[i:min(i+group, len(pts))]))
					}
					pts = grouped
				}
				col := func(get func(history.Point) float64) []float64 {
					out := make([]float64, len(pts))
					for i, p := range pts {
						out[i] = get(p)
					}
					return out
				}
				devCol := func(idx int, get func(history.Point) []float64) []float64 {
					out := make([]float64, len(pts))
					for i, p := range pts {
						if idx < len(get(p)) {
							out[i] = get(p)[idx]
						}
					}
					return out
				}
				viewCPU = [][]float64{
					histFill(col(func(p history.Point) float64 { return p.CPUUser }), cpuBarW),
					histFill(col(func(p history.Point) float64 { return p.CPUSys }), cpuBarW),
					histFill(col(func(p history.Point) float64 { return p.CPUIOWait }), cpuBarW),
					histFill(col(func(p history.Point) float64 { return p.CPUIRQ }), cpuBarW),
				}
				viewMem = histFill(col(func(p history.Point) float64 { return p.Mem }), memBarW)
				viewHasProcs = false // process breakdown is not persisted
				viewGPU = [][]float64{
					histFill(col(func(p history.Point) float64 { return p.GFX }), barW),
					histFill(col(func(p history.Point) float64 { return p.VCN }), barW),
					histFill(col(func(p history.Point) float64 { return p.MEM }), barW),
				}
				viewVRAM = histFill(col(func(p history.Point) float64 { return p.VRAM }), barW)
				viewCPUt = histFill(col(func(p history.Point) float64 { return p.CPUT }), barW)
				viewGPUt = histFill(col(func(p history.Point) float64 { return p.GPUT }), barW)
				viewNVME = histFill(col(func(p history.Point) float64 { return p.NVMET }), sw)
				viewSYS = histFill(col(func(p history.Point) float64 { return p.SysT }), sw)
				viewRX = make([][]float64, len(nicNames))
				viewTX = make([][]float64, len(nicNames))
				for i := range viewRX {
					viewRX[i] = histFill(devCol(i, func(p history.Point) []float64 { return p.RX }), netBarW)
					viewTX[i] = histFill(devCol(i, func(p history.Point) []float64 { return p.TX }), netBarW)
				}
				viewRD = make([][]float64, len(diskNames))
				viewWR = make([][]float64, len(diskNames))
				for i := range viewRD {
					viewRD[i] = histFill(devCol(i, func(p history.Point) []float64 { return p.RD }), netBarW)
					viewWR[i] = histFill(devCol(i, func(p history.Point) []float64 { return p.WR }), netBarW)
				}
				viewCur = pointToSample(pts[len(pts)-1])
			}
		}
		cpuB := viewCur.CPU
		cpuLoad := cpuB.User + cpuB.System + cpuB.IOWait + cpuB.IRQ
		memLoad := viewCur.Mem
		gpuLoad := viewCur.GPU.GFX
		vramLoad := viewCur.VRAM
		cpuT := viewCur.CPUT
		gpuT := viewCur.GPUT
		nvmeT := viewCur.NVMET
		sysT := viewCur.SysT
		rxPer, txPer := viewCur.RX, viewCur.TX
		rdPer, wrPer := viewCur.RD, viewCur.WR
		// net/disk scales: one pair per chart pair. Each scale grows when
		// its own traffic needs it and stays put until that graph is empty —
		// every drawn column must scroll out or decay below netIdleRate
		// (the current rate alone is not enough: the peak may still be
		// visible mid-graph). Independent scales keep a burst on one disk
		// or NIC from rescaling the others.
		for i := range viewRX {
			graphPeak, peak := 0.0, 0.0
			for _, v := range viewRX[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			for _, v := range viewTX[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			if i < len(rxPer) && rxPer[i] > peak {
				peak = rxPer[i]
			}
			if i < len(txPer) && txPer[i] > peak {
				peak = txPer[i]
			}
			netScales[i] = updateScale(netScales[i], graphPeak, peak, &netZeroFrames[i])
		}
		for i := range viewRD {
			graphPeak, peak := 0.0, 0.0
			for _, v := range viewRD[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			for _, v := range viewWR[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			if i < len(rdPer) && rdPer[i] > peak {
				peak = rdPer[i]
			}
			if i < len(wrPer) && wrPer[i] > peak {
				peak = wrPer[i]
			}
			diskScales[i] = updateScale(diskScales[i], graphPeak, peak, &diskZeroFrames[i])
		}

		// availability flags: temperatures are unsupported on macOS
		hasTemp := cpuTemp != nil || gpuTemp != nil
		hasSpark := nvmeTemp != nil || sysTemp != nil

		// vertical fit: shrink charts (min 3 rows) if they don't fit H
		_, H := terminalSize()
		sparkLines := 0
		if hasSpark {
			sparkLines = 1
		}
		hasFan := cpuFan != nil || gpuFanAvail
		if hasFan {
			sparkLines++ // fan-speed line below the sparkline
		}
		var pairs []int  // base rows per drawn chart pair, in draw order
		var floors []int // per-pair shrink floors (0 = default 3)
		if hasGPU {
			pairs = append(pairs, 10)
			floors = append(floors, 0)
		}
		if hasTemp {
			pairs = append(pairs, tempChartRows) // half the height of other charts
			floors = append(floors, 0)
		}
		pairs = append(pairs, memRows)
		floors = append(floors, 0) // memory chart shrinks like the others
		for range diskNames {
			pairs = append(pairs, 10) // one disk RD|WR pair per device
			floors = append(floors, 0)
		}
		for range nicNames {
			pairs = append(pairs, 10) // one net RX|TX pair per interface
			floors = append(floors, 0)
		}
		shrunk := fitChartRows(H, sparkLines, floors, pairs...)
		ri := 0
		cpuRows, tempRows, memR, netR := 10, tempChartRows, memRows, 10

		if hasGPU {
			cpuRows = shrunk[ri]
			ri++
		}
		if hasTemp {
			tempRows = shrunk[ri]
			ri++
		}
		memR = shrunk[ri]
		ri++
		for ; ri < len(shrunk); ri++ {
			if shrunk[ri] < netR {
				netR = shrunk[ri]
			}
		}

		// hour maxima are recomputed at most every 5 s (one scan of the
		// fast tier) and overlaid on the bottom row of every chart.
		if histStore != nil && time.Since(hourMaxAt) > 5*time.Second {
			if m, err := histStore.HourMax(); err == nil {
				hourMax = m
			}
			hourMaxAt = time.Now()
		}
		pctFmt := func(v float64) string { return fmt.Sprintf("%.0f%%", v) }
		tempFmt := func(v float64) string { return fmt.Sprintf("%.0f°C", v) }

		cpuW := half
		if !hasGPU {
			cpuW = W // no GPU: the CPU chart spans the full terminal width
		}
		// colored legends: dots match the bar colors, drawn in the bottom
		// frame border of each stacked chart
		cpuLegend := render.LegendDot(render.StackUserColor, "user") +
			render.LegendDot(render.StackSysColor, "sys") +
			render.LegendDot(render.StackIOColor, "io") +
			render.LegendDot(render.StackIRQColor, "irq")
		gpuLegend := render.LegendDot(render.StackGFXColor, "gfx") +
			render.LegendDot(render.StackVIDColor, "vid") +
			render.LegendDot(render.StackMEMColor, "mem")
		// CPU chart: stacked segments (user / system / iowait / irq)
		cpuSegSamples := make([][]render.StackSegment, cpuBarW)
		for i := range cpuSegSamples {
			cpuSegSamples[i] = []render.StackSegment{
				{Color: render.StackUserColor, Value: viewCPU[0][i]},
				{Color: render.StackSysColor, Value: viewCPU[1][i]},
				{Color: render.StackIOColor, Value: viewCPU[2][i]},
				{Color: render.StackIRQColor, Value: viewCPU[3][i]},
			}
		}
		cpuChart := render.OverlayBottom(render.FramedStackedRows(cpuSegSamples, cpuW,
			fmt.Sprintf("CPU %3.0f%%", cpuLoad)+infoSuffix(cpuModel),
			cpuRows, strings.TrimRight(cpuLegend, " ")),
			maxOverlay(stackedMax(viewCPU), hourMax.CPUTotal, hourMax.Have, pctFmt))
		memW := half
		if !hasGPU {
			memW = W // no GPU: the Memory chart spans the full terminal width
		}
		memTitle := fmt.Sprintf("Memory %3.0f%%", memLoad) + infoSuffix(memInfo)
		var memChart string
		if viewHasProcs {
			// stacked by process: top-10 apps + grey "other"
			memLegend := ""
			for i, p := range viewCur.Procs {
				memLegend += render.LegendDot(procColors[i%len(procColors)], shortProcName(p.Name, 6))
			}
			memLegend += render.LegendDot(render.StackOtherColor, "other")
			memChart = render.OverlayBottom(render.FramedStackedRows(viewMemStacks, memW, memTitle,
				memR, strings.TrimRight(memLegend, " ")),
				maxOverlay(maxOf(viewMem), hourMax.Mem, hourMax.Have, pctFmt))
		} else {
			memChart = render.OverlayBottom(render.FramedChartRows(viewMem, memW, memTitle, memR),
				maxOverlay(maxOf(viewMem), hourMax.Mem, hourMax.Have, pctFmt))
		}
		var gpuChart, vramChart string
		if hasGPU {
			gpuSegSamples := make([][]render.StackSegment, barW)
			for i := range gpuSegSamples {
				gpuSegSamples[i] = []render.StackSegment{
					{Color: render.StackGFXColor, Value: viewGPU[0][i]},
					{Color: render.StackVIDColor, Value: viewGPU[1][i]},
					{Color: render.StackMEMColor, Value: viewGPU[2][i]},
				}
			}
			gpuChart = render.OverlayBottom(render.FramedStackedRows(gpuSegSamples, half,
				fmt.Sprintf("GPU %3.0f%%", gpuLoad)+infoSuffix(gpuName),
				cpuRows, strings.TrimRight(gpuLegend, " ")),
				// GPU engines are independent blocks (gfx/vid/mem), so their
			// stacked sum can exceed 100; the chart clips at 100, so do
			// the same for the overlay instead of reporting e.g. 143%.
			maxOverlay(math.Min(stackedMax(viewGPU), 100), hourMax.GPUSum, hourMax.Have, pctFmt))
			vramChart = render.OverlayBottom(render.FramedChartRows(viewVRAM, half, fmt.Sprintf("GPU Memory %3.0f%%", vramLoad)+infoSuffix(vramInfo), memR),
				maxOverlay(maxOf(viewVRAM), hourMax.VRAM, hourMax.Have, pctFmt))
		}
		// build the whole frame in a buffer, then emit it with a single
		// write — no intermediate states, no flicker. Cursor jumps home;
		// each line is padded with \x1b[K (erase to end) so stale pixels
		// from a wider previous frame are cleared. A full clear is done
		// only when the terminal size changes. The last line has NO trailing
		// newline (a newline on the bottom screen row would scroll the
		// terminal and make the frame jump); \x1b[J erases everything below.
		var frame []string
		ctrl := fmt.Sprintf(" = %dms - ", refreshSteps[stepIdx])
		histHdr := ""
		if histMode {
			span := time.Duration(histFetchN()) * history.StepFor(histCursor)
			histHdr = fmt.Sprintf("HIST %s · %s · zoom %d · span %s · ←/→ page · z/x ±1 ", histCursor.Format("15:04:05.000"), history.StepFor(histCursor), histZoom, span)
		}
		hdr := histHdr + strings.Repeat(" ", max(0, W-utf8.RuneCountInString(histHdr)-utf8.RuneCountInString(ctrl))) + ctrl
		frame = append(frame, render.FrameColor+hdr)
		addBlock := func(block string) {
			frame = append(frame, strings.Split(strings.TrimSuffix(block, "\n"), "\n")...)
		}
		// charts side-by-side, padded to W exactly (no blank lines between)
		if hasGPU {
			addBlock(sideBySide(cpuChart, gpuChart, W-2*half))
		} else {
			addBlock(cpuChart) // full-width CPU chart, no right half
		}
		// temperature charts: CPU Tctl | GPU junction (same order as the
		// main CPU | GPU row above)
		if hasTemp {
			cpuTempChart := render.OverlayBottom(render.FramedTempChartRows(viewCPUt, half, fmt.Sprintf("CPU Temp %3.0f°C", cpuT), cpuT, tempRows),
				maxOverlay(maxOf(viewCPUt), hourMax.CPUT, hourMax.Have, tempFmt))
			gpuTempChart := render.OverlayBottom(render.FramedTempChartRows(viewGPUt, half, fmt.Sprintf("GPU Temp %3.0f°C", gpuT), gpuT, tempRows),
				maxOverlay(maxOf(viewGPUt), hourMax.GPUT, hourMax.Have, tempFmt))
			addBlock(sideBySide(cpuTempChart, gpuTempChart, W-2*half))
		}
		// compact memory charts: Memory | VRAM
		if hasGPU {
			addBlock(sideBySide(memChart, vramChart, W-2*half))
		} else {
			addBlock(memChart) // full-width Memory chart, no right half
		}
		// disk charts: one RD | WR pair per physical disk
		diskTitle := func(i int) string {
			if i < len(diskTitles) {
				return diskTitles[i]
			}
			return "Disk"
		}
		for i := range diskNames {
			rdv, wrv := 0.0, 0.0
			if i < len(rdPer) {
				rdv, wrv = rdPer[i], wrPer[i]
			}
			hv, hw := hourMax.RD[diskNames[i]], hourMax.WR[diskNames[i]]
			addBlock(sideBySide(
				render.OverlayBottom(render.FramedNetChartRows(viewRD[i], half, diskScales[i], fmt.Sprintf("%s RD %5.1fM", diskTitle(i), rdv), netR),
					maxOverlay(maxOf(viewRD[i]), hv, hourMax.Have && hv > 0, fmtRate)),
				render.OverlayBottom(render.FramedNetChartRows(viewWR[i], half, diskScales[i], fmt.Sprintf("%s WR %5.1fM", diskTitle(i), wrv), netR),
					maxOverlay(maxOf(viewWR[i]), hw, hourMax.Have && hw > 0, fmtRate)),
				W-2*half))
		}
		// network charts: one RX | TX pair per physical interface
		for i, name := range nicNames {
			rxv, txv := 0.0, 0.0
			if i < len(rxPer) {
				rxv, txv = rxPer[i], txPer[i]
			}
			prefix := "Net"
			if name != "" {
				prefix = name
			}
			hv, hw := hourMax.RX[name], hourMax.TX[name]
			addBlock(sideBySide(
				render.OverlayBottom(render.FramedNetChartRows(viewRX[i], half, netScales[i], fmt.Sprintf("%s RX %5.1fM", prefix, rxv), netR),
					maxOverlay(maxOf(viewRX[i]), hv, hourMax.Have && hv > 0, fmtRate)),
				render.OverlayBottom(render.FramedNetChartRows(viewTX[i], half, netScales[i], fmt.Sprintf("%s TX %5.1fM", prefix, txv), netR),
					maxOverlay(maxOf(viewTX[i]), hw, hourMax.Have && hw > 0, fmtRate)),
				W-2*half))
		}
		// bottom line: other sensors as sparklines (green)
		if hasSpark {
			frame = append(frame, render.GreenColor+sensorLine("NVMe", nvmeT, viewNVME, "System", sysT, viewSYS, W))
		}
		// fan speeds: live values from the latest snapshot (not history),
		// with sparklines like the NVMe/System line above
		if hasFan {
			frame = append(frame, render.GreenColor+fanSparkLine(cur.CPFan, cpuFanSamples, cur.GPFan, gpuFanSamples, cpuFan != nil, gpuFanAvail, gpuFanUnit, W))
		}

		// scrolling: when the frame is taller than the terminal, up/down
		// keys shift the visible window; a "pos/total" indicator appears in
		// the header while scrolling is possible
		maxOff := len(frame) - H
		if maxOff < 0 {
			maxOff = 0
		}
		lastMaxOff = maxOff
		if scroll > maxOff {
			scroll = maxOff
		}
		if scroll < 0 {
			scroll = 0
		}
		// lines to draw: when scrolling is possible, the control header stays
		// pinned at the top (with a "pos/total" indicator) and the bottom
		// line (sparkline / fan speeds) stays pinned at the bottom; the
		// frame body scrolls between them. Otherwise the whole frame is
		// drawn as-is.
		draw := frame
		if maxOff > 0 {
			pos := fmt.Sprintf(" %d/%d", scroll+1, maxOff+1)
			shift := W - utf8.RuneCountInString(histHdr+ctrl+pos)
			if shift < 0 {
				shift = 0
			}
			last := scroll + H - 2 // header + pinned bottom line take two rows
			if last > len(frame)-2 {
				last = len(frame) - 2
			}
			if last < 1 {
				last = 1
			}
			draw = make([]string, 0, H)
			draw = append(draw, render.FrameColor+histHdr+strings.Repeat(" ", shift)+ctrl+pos)
			draw = append(draw, frame[1:last+1]...)
			draw = append(draw, frame[len(frame)-1])
		}

		var b strings.Builder
		b.WriteString("\x1b[H")
		if W != prevW || H != prevH {
			b.WriteString("\x1b[2J")
			prevW, prevH = W, H
		}
		b.WriteString("\x1b[40m")
		for i, line := range draw {
			b.WriteString(line)
			b.WriteString("\x1b[K")
			if i < len(draw)-1 {
				b.WriteString("\n")
			}
		}
		b.WriteString("\x1b[J") // erase everything below the frame
		// reset colors at end of frame
		b.WriteString(render.ResetColor)
		os.Stdout.WriteString(b.String())

		// re-arm the one-shot timer for the next frame
		timer.Reset(time.Duration(refreshSteps[stepIdx]) * time.Millisecond)
	}
}
