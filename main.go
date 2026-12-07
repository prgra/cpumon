package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/prgra/cpumon/cpu"
	"github.com/prgra/cpumon/disk"
	"github.com/prgra/cpumon/gpu"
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
	cpuReader := cpu.NewReader()
	memReader := mem.NewReader()
	gpuReader := gpu.NewReader()
	cpuTemp := temp.NewSensor("k10temp", "Tctl")
	gpuTemp := temp.NewSensor("amdgpu", "junction")
	nvmeTemp := temp.NewSensor("nvme", "Composite")
	sysTemp := temp.NewSensor("acpitz", "")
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

	// sensors are collected in a separate goroutine at 10 Hz; the render
	// loop averages the samples received since its previous frame
	samplesCh, stopCollector := startCollector(cpuReader, memReader, gpuReader,
		cpuTemp, gpuTemp, nvmeTemp, sysTemp, netReader, len(nicNames),
		diskReader, len(diskNames))

	keys, restoreKeys := startKeys()
	// alternate screen buffer + hidden cursor while running
	fmt.Print("\x1b[?1049h\x1b[?25l")
	exit := func() {
		stopCollector()
		restoreKeys()
		// restore main screen buffer + cursor
		fmt.Print("\x1b[?25h\x1b[?1049l")
	}
	// Ctrl+C / terminate: run exit() before quitting (defer doesn't run
	// on default signal exit)
	sigC := make(chan os.Signal, 1)
	signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)
	stepIdx := 2 // 500ms default
	scroll := 0  // first visible frame line when the frame exceeds H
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
			switch k {
			case '+', '=':
				if stepIdx < len(refreshSteps)-1 {
					stepIdx++
				}
			case '-':
				if stepIdx > 0 {
					stepIdx--
				}
			case 'j': // down
				scroll++
			case 'k': // up
				scroll--
			}
			timer.Reset(time.Duration(refreshSteps[stepIdx]) * time.Millisecond)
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
		cpuB := cur.CPU
		cpuLoad := cpuB.User + cpuB.System + cpuB.IOWait + cpuB.IRQ
		memLoad := cur.Mem
		gpuLoad := cur.GPU.GFX
		vramLoad := cur.VRAM
		cpuT := cur.CPUT
		gpuT := cur.GPUT
		nvmeT := cur.NVMET
		sysT := cur.SysT
		rxPer, txPer := cur.RX, cur.TX
		rdPer, wrPer := cur.RD, cur.WR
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
		// net/disk scales: one pair per chart pair. Each scale grows when
		// its own traffic needs it and stays put until that graph is empty —
		// every drawn column must scroll out or decay below netIdleRate
		// (the current rate alone is not enough: the peak may still be
		// visible mid-graph). Independent scales keep a burst on one disk
		// or NIC from rescaling the others.
		for i := range rxSamples {
			graphPeak, peak := 0.0, 0.0
			for _, v := range rxSamples[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			for _, v := range txSamples[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			if i < len(cur.RX) && cur.RX[i] > peak {
				peak = cur.RX[i]
			}
			if i < len(cur.TX) && cur.TX[i] > peak {
				peak = cur.TX[i]
			}
			netScales[i] = updateScale(netScales[i], graphPeak, peak, &netZeroFrames[i])
		}
		for i := range rdSamples {
			graphPeak, peak := 0.0, 0.0
			for _, v := range rdSamples[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			for _, v := range wrSamples[i] {
				if v > graphPeak {
					graphPeak = v
				}
			}
			if i < len(cur.RD) && cur.RD[i] > peak {
				peak = cur.RD[i]
			}
			if i < len(cur.WR) && cur.WR[i] > peak {
				peak = cur.WR[i]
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
				{Color: render.StackUserColor, Value: cpuSamples[0][i]},
				{Color: render.StackSysColor, Value: cpuSamples[1][i]},
				{Color: render.StackIOColor, Value: cpuSamples[2][i]},
				{Color: render.StackIRQColor, Value: cpuSamples[3][i]},
			}
		}
		cpuChart := render.FramedStackedRows(cpuSegSamples, cpuW,
			fmt.Sprintf("CPU %3.0f%%", cpuLoad)+infoSuffix(cpuModel),
			cpuRows, strings.TrimRight(cpuLegend, " "))
		memW := half
		if !hasGPU {
			memW = W // no GPU: the Memory chart spans the full terminal width
		}
		memTitle := fmt.Sprintf("Memory %3.0f%%", memLoad) + infoSuffix(memInfo)
		var memChart string
		if len(cur.Procs) > 0 && cur.ProcTotal > 0 {
			// stacked by process: top-10 apps + grey "other"
			memLegend := ""
			for i, p := range cur.Procs {
				memLegend += render.LegendDot(procColors[i%len(procColors)], shortProcName(p.Name, 6))
			}
			memLegend += render.LegendDot(render.StackOtherColor, "other")
			memChart = render.FramedStackedRows(memStacks, memW, memTitle,
				memR, strings.TrimRight(memLegend, " "))
		} else {
			memChart = render.FramedChartRows(memSamples, memW, memTitle, memR)
		}
		var gpuChart, vramChart string
		if hasGPU {
			gpuSegSamples := make([][]render.StackSegment, barW)
			for i := range gpuSegSamples {
				gpuSegSamples[i] = []render.StackSegment{
					{Color: render.StackGFXColor, Value: gpuSamples[0][i]},
					{Color: render.StackVIDColor, Value: gpuSamples[1][i]},
					{Color: render.StackMEMColor, Value: gpuSamples[2][i]},
				}
			}
			gpuChart = render.FramedStackedRows(gpuSegSamples, half,
				fmt.Sprintf("GPU %3.0f%%", gpuLoad)+infoSuffix(gpuName),
				cpuRows, strings.TrimRight(gpuLegend, " "))
			vramChart = render.FramedChartRows(vramSamples, half, fmt.Sprintf("GPU Memory %3.0f%%", vramLoad)+infoSuffix(vramInfo), memR)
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
		hdr := strings.Repeat(" ", W-utf8.RuneCountInString(ctrl)) + ctrl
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
			cpuTempChart := render.FramedTempChartRows(cpuTempSamples, half, fmt.Sprintf("CPU Temp %3.0f°C", cpuT), cpuT, tempRows)
			gpuTempChart := render.FramedTempChartRows(gpuTempSamples, half, fmt.Sprintf("GPU Temp %3.0f°C", gpuT), gpuT, tempRows)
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
			addBlock(sideBySide(
				render.FramedNetChartRows(rdSamples[i], half, diskScales[i], fmt.Sprintf("%s RD %5.1fM", diskTitle(i), rdv), netR),
				render.FramedNetChartRows(wrSamples[i], half, diskScales[i], fmt.Sprintf("%s WR %5.1fM", diskTitle(i), wrv), netR),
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
			addBlock(sideBySide(
				render.FramedNetChartRows(rxSamples[i], half, netScales[i], fmt.Sprintf("%s RX %5.1fM", prefix, rxv), netR),
				render.FramedNetChartRows(txSamples[i], half, netScales[i], fmt.Sprintf("%s TX %5.1fM", prefix, txv), netR),
				W-2*half))
		}
		// bottom line: other sensors as sparklines (green)
		if hasSpark {
			frame = append(frame, render.GreenColor+sensorLine("NVMe", nvmeT, nvmeSamples, "System", sysT, sysSamples, W))
		}

		// scrolling: when the frame is taller than the terminal, up/down
		// keys shift the visible window; a "pos/total" indicator appears in
		// the header while scrolling is possible
		maxOff := len(frame) - H
		if maxOff < 0 {
			maxOff = 0
		}
		if scroll > maxOff {
			scroll = maxOff
		}
		if scroll < 0 {
			scroll = 0
		}
		// lines to draw: when scrolling is possible, the control header stays
		// pinned at the top (with a "pos/total" indicator) and the frame
		// body scrolls under it; otherwise the whole frame is drawn as-is
		draw := frame
		if maxOff > 0 {
			pos := fmt.Sprintf(" %d/%d", scroll+1, maxOff+1)
			shift := W - utf8.RuneCountInString(ctrl+pos)
			if shift < 0 {
				shift = 0
			}
			last := scroll + H - 1 // header line takes one row
			if last > len(frame)-1 {
				last = len(frame) - 1
			}
			draw = make([]string, 0, last)
			draw = append(draw, render.FrameColor+strings.Repeat(" ", shift)+ctrl+pos)
			draw = append(draw, frame[1:last+1]...)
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
