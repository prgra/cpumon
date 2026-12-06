package main

import (
	"time"

	"github.com/prgra/cpumon/cpu"
	"github.com/prgra/cpumon/disk"
	"github.com/prgra/cpumon/gpu"
	"github.com/prgra/cpumon/mem"
	"github.com/prgra/cpumon/net"
	"github.com/prgra/cpumon/temp"
)

// Sample is one instant snapshot of every sensor. Samples are collected at
// a fixed rate (collectInterval); the render loop averages the samples
// received since its previous frame.
type Sample struct {
	CPU   cpu.Breakdown
	GPU   gpu.Engines
	Mem   float64
	VRAM  float64
	CPUT  float64
	GPUT  float64
	NVMET float64
	SysT  float64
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

// startCollector spawns the collection goroutine: it reads every sensor
// every collectInterval and pushes the snapshots into the returned channel
// (buffered; a sample is dropped if the consumer falls behind). The
// returned stop function shuts the goroutine down.
func startCollector(cpuReader *cpu.Reader, memReader *mem.Reader, gpuReader *gpu.Reader,
	cpuTemp, gpuTemp, nvmeTemp, sysTemp *temp.Sensor, netReader *net.Reader, nNics int,
	diskReader *disk.Reader, nDisks int) (chan Sample, func()) {
	ch := make(chan Sample, 16)
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(collectInterval)
		defer t.Stop()
		procT := time.NewTicker(procInterval)
		defer procT.Stop()
		// latest per-process breakdown, rescanned at procInterval
		var procs []mem.Proc
		var procTotal uint64
		for {
			select {
			case <-stop:
				return
			case <-procT.C:
				if p, _, tot := mem.TopProcs(procTop); len(p) > 0 {
					procs, procTotal = p, tot
				}
			case <-t.C:
				s := Sample{
					CPU:   cpuReader.Breakdown(),
					Mem:   memReader.Load(),
					CPUT:  cpuTemp.Load(),
					GPUT:  gpuTemp.Load(),
					NVMET: nvmeTemp.Load(),
					SysT:  sysTemp.Load(),
					RX:    make([]float64, nNics),
					TX:    make([]float64, nNics),
					RD:    make([]float64, nDisks),
					WR:    make([]float64, nDisks),
				}
				if gpuReader != nil {
					s.GPU = gpuReader.Engines()
					s.VRAM = gpuReader.VramLoad()
				}
				rx, tx := netReader.LoadPer()
				copy(s.RX, rx)
				copy(s.TX, tx)
				rd, wr := diskReader.LoadPer()
				copy(s.RD, rd)
				copy(s.WR, wr)
				s.Procs = procs
				s.ProcTotal = procTotal
				select {
				case ch <- s:
				default: // consumer behind: drop this sample
				}
			}
		}
	}()
	return ch, func() { close(stop) }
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
