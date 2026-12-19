package main

import (
	"time"

	"github.com/prgra/cpumon/cpu"
	"github.com/prgra/cpumon/disk"
	"github.com/prgra/cpumon/fan"
	"github.com/prgra/cpumon/gpu"
	"github.com/prgra/cpumon/history"
	"github.com/prgra/cpumon/mem"
	"github.com/prgra/cpumon/net"
	"github.com/prgra/cpumon/temp"
)

// Sample is one instant snapshot of every sensor. Samples are collected at
// a fixed rate (collectInterval); the render loop averages the samples
// received since its previous frame.
type Sample struct {
	At    time.Time // when the snapshot was taken
	CPU   cpu.Breakdown
	GPU   gpu.Engines
	Mem   float64
	VRAM  float64
	CPUT  float64
	GPUT  float64
	NVMET float64
	SysT  float64
	CPFan float64   // CPU fan speed (RPM)
	GPFan float64   // GPU fan speed (RPM, or % on NVIDIA)
	RX    []float64 // MB/s per NIC
	TX    []float64
	RD    []float64 // MB/s read per disk
	WR    []float64 // MB/s write per disk
	// Procs is the latest per-process memory breakdown; not averaged
	// (process sets change), always taken from the newest sample.
	ProcTotal uint64 // total RAM in bytes, for percentages
	Procs     []mem.Proc
}

// collectInterval is how often the collector goroutine samples sensors.
const collectInterval = 100 * time.Millisecond // 10 Hz

// procInterval is how often the per-process memory breakdown is rescanned
// (it walks /proc and is far heavier than the sensor reads).
const procInterval = time.Second

// procTop is how many processes go into the memory chart stack.
const procTop = 10

// add accumulates another instant sample into the accumulator.
func (a *Sample) add(s Sample) {
	a.CPU.User += s.CPU.User
	a.CPU.System += s.CPU.System
	a.CPU.IOWait += s.CPU.IOWait
	a.CPU.IRQ += s.CPU.IRQ
	a.GPU.GFX += s.GPU.GFX
	a.GPU.VCN += s.GPU.VCN
	a.GPU.MEM += s.GPU.MEM
	a.Mem += s.Mem
	a.VRAM += s.VRAM
	a.CPUT += s.CPUT
	a.GPUT += s.GPUT
	a.NVMET += s.NVMET
	a.SysT += s.SysT
	a.CPFan += s.CPFan
	a.GPFan += s.GPFan
	for i := range a.RX {
		if i < len(s.RX) {
			a.RX[i] += s.RX[i]
			a.TX[i] += s.TX[i]
		}
	}
	for i := range a.RD {
		if i < len(s.RD) {
			a.RD[i] += s.RD[i]
			a.WR[i] += s.WR[i]
		}
	}
}

// div scales the accumulated values by 1/n, turning the sum into an
// average over n samples.
func (a *Sample) div(n int) {
	if n <= 0 {
		return
	}
	f := float64(n)
	a.CPU.User /= f
	a.CPU.System /= f
	a.CPU.IOWait /= f
	a.CPU.IRQ /= f
	a.GPU.GFX /= f
	a.GPU.VCN /= f
	a.GPU.MEM /= f
	a.Mem /= f
	a.VRAM /= f
	a.CPUT /= f
	a.GPUT /= f
	a.NVMET /= f
	a.SysT /= f
	a.CPFan /= f
	a.GPFan /= f
	for i := range a.RX {
		a.RX[i] /= f
		a.TX[i] /= f
	}
	for i := range a.RD {
		a.RD[i] /= f
		a.WR[i] /= f
	}
}

// carryProcs copies the process breakdown fields between samples; add()
// and div() must not touch them.
func (a *Sample) carryProcs(s Sample) {
	if len(s.Procs) > 0 {
		a.Procs = s.Procs
		a.ProcTotal = s.ProcTotal
	}
}

// histInterval is the resolution of the persisted history: the samples
// of each wall-clock 500 ms bucket are averaged and pushed to histCh.
const histInterval = 500 * time.Millisecond

// startCollector spawns the collection goroutine: it reads every sensor
// every collectInterval and pushes the snapshots into the returned channel
// (buffered; a sample is dropped if the consumer falls behind). Every
// histInterval the samples of the elapsed bucket are averaged into a
// history.Point and pushed to histCh (closed when the goroutine exits).
// The returned stop function shuts the goroutine down.
func startCollector(cpuReader *cpu.Reader, memReader *mem.Reader, gpuReader *gpu.Reader,
	cpuTemp, gpuTemp, nvmeTemp, sysTemp *temp.Sensor, cpuFan *fan.Fan, netReader *net.Reader, nNics int,
	diskReader *disk.Reader, nDisks int) (chan Sample, chan history.Point, func()) {
	ch := make(chan Sample, 16)
	histCh := make(chan history.Point, 32)
	stop := make(chan struct{})
	go func() {
		defer close(histCh)
		t := time.NewTicker(collectInterval)
		defer t.Stop()
		procT := time.NewTicker(procInterval)
		defer procT.Stop()
		// latest per-process breakdown, rescanned at procInterval
		var procs []mem.Proc
		var procTotal uint64
		// slow sensors (temperatures, VRAM) change slowly: refresh them
		// every 5th tick (2 Hz) and hold the last value in between, instead
		// of paying 6 sysfs reads per 100 ms tick.
		var tickN int
		var cput, gput, nvmet, syst, vram, cpfan, gpfan float64
		// 500 ms history bucket being accumulated (see flushHist)
		var histAcc Sample
		var histBucket int64 = -1 // bucket start, unix ms
		var histCount int
		flushHist := func() {
			if histCount == 0 {
				return
			}
			histAcc.div(histCount)
			histAcc.At = time.UnixMilli(histBucket)
			p := history.Point{
				At:      histAcc.At,
				CPUUser: histAcc.CPU.User, CPUSys: histAcc.CPU.System,
				CPUIOWait: histAcc.CPU.IOWait, CPUIRQ: histAcc.CPU.IRQ,
				GFX: histAcc.GPU.GFX, VCN: histAcc.GPU.VCN, MEM: histAcc.GPU.MEM,
				Mem: histAcc.Mem, VRAM: histAcc.VRAM,
				CPUT: histAcc.CPUT, GPUT: histAcc.GPUT,
				NVMET: histAcc.NVMET, SysT: histAcc.SysT,
				RX: append([]float64(nil), histAcc.RX...),
				TX: append([]float64(nil), histAcc.TX...),
				RD: append([]float64(nil), histAcc.RD...),
				WR: append([]float64(nil), histAcc.WR...),
			}
			select {
			case histCh <- p:
			default: // history writer behind: drop this bucket
			}
			histAcc = Sample{}
			histCount = 0
		}
		for {
			select {
			case <-stop:
				flushHist()
				return
			case <-procT.C:
				if p, _, tot := mem.TopProcs(procTop); len(p) > 0 {
					procs, procTotal = p, tot
				}
			case <-t.C:
				now := time.Now()
				if tickN%5 == 0 {
					cput, gput = cpuTemp.Load(), gpuTemp.Load()
					nvmet, syst = nvmeTemp.Load(), sysTemp.Load()
					cpfan = cpuFan.Load()
					if gpuReader != nil {
						vram = gpuReader.VramLoad()
						if rpm, ok := gpuReader.FanSpeed(); ok {
							gpfan = rpm
						}
					}
				}
				tickN++
				s := Sample{
					At:    now,
					CPU:   cpuReader.Breakdown(),
					Mem:   memReader.Load(),
					CPUT:  cput,
					GPUT:  gput,
					NVMET: nvmet,
					SysT:  syst,
					CPFan: cpfan,
					GPFan: gpfan,
					RX:    make([]float64, nNics),
					TX:    make([]float64, nNics),
					RD:    make([]float64, nDisks),
					WR:    make([]float64, nDisks),
				}
				if gpuReader != nil {
					s.GPU = gpuReader.Engines()
					s.VRAM = vram
				}
				rx, tx := netReader.LoadPer()
				copy(s.RX, rx)
				copy(s.TX, tx)
				rd, wr := diskReader.LoadPer()
				copy(s.RD, rd)
				copy(s.WR, wr)
				s.Procs = procs
				s.ProcTotal = procTotal
				// history: fold the sample into its wall-clock 500 ms
				// bucket; flush the previous bucket when it rolls over
				bucket := now.UnixMilli() / int64(histInterval/time.Millisecond) * int64(histInterval/time.Millisecond)
				if bucket != histBucket {
					flushHist()
					histBucket = bucket
					histAcc = Sample{
						RX: make([]float64, nNics), TX: make([]float64, nNics),
						RD: make([]float64, nDisks), WR: make([]float64, nDisks),
					}
				}
				histAcc.add(s)
				histCount++
				select {
				case ch <- s:
				default: // consumer behind: drop this sample
				}
			}
		}
	}()
	return ch, histCh, func() { close(stop) }
}

// drainSamples pulls every pending sample from ch and returns their
// average plus the count (count 0 means nothing arrived yet).
func drainSamples(ch chan Sample, nNics, nDisks int) (Sample, int) {
	var acc Sample
	var last Sample // process breakdown taken from the newest sample
	haveLast := false
	n := 0
	for {
		select {
		case s := <-ch:
			if n == 0 {
				acc.RX = make([]float64, nNics)
				acc.TX = make([]float64, nNics)
				acc.RD = make([]float64, nDisks)
				acc.WR = make([]float64, nDisks)
			}
			acc.add(s)
			last = s
			haveLast = true
			n++
		default:
			acc.div(n)
			if haveLast {
				acc.carryProcs(last)
			}
			return acc, n
		}
	}
}
