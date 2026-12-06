//go:build linux

package cpu

import (
	"os"
	"strconv"
	"strings"
)

// Reader reads CPU load from /proc/stat (Linux), aggregating all cores.
type Reader struct {
	prev [7]uint64 // ticks: user, nice, system, idle, iowait, irq, softirq
	init bool
}

// Model returns the CPU model name from /proc/cpuinfo ("" if unknown).
func Model() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if _, v, ok := strings.Cut(line, ":"); ok && strings.HasPrefix(line, "model name") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// readProcStat sums the "cpu" line counters:
// user, nice, system, idle, iowait, irq, softirq (jiffies).
func readProcStat() ([7]uint64, error) {
	var sum [7]uint64
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return sum, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		// only process the aggregate "cpu" line, skip "cpuN" lines
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] != "cpu" {
			continue
		}
		for i := 0; i < 7 && i+1 < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return sum, err
			}
			sum[i] += v
		}
	}
	return sum, nil
}

// NewReader creates a new CPU load reader.
func NewReader() *Reader {
	r := &Reader{}
	if v, err := readProcStat(); err == nil {
		r.prev = v
		r.init = true
	}
	return r
}

// Breakdown returns load split by activity since the previous call:
// user (+nice), system and iowait as percentages of elapsed time.
func (r *Reader) Breakdown() Breakdown {
	if r == nil {
		return Breakdown{}
	}
	cur, err := readProcStat()
	if err != nil {
		return Breakdown{}
	}
	var b Breakdown
	if r.init {
		var d [7]uint64
		for i := range cur {
			d[i] = cur[i] - r.prev[i]
		}
		total := d[0] + d[1] + d[2] + d[3] + d[4] + d[5] + d[6]
		if total > 0 {
			b.User = 100 * float64(d[0]+d[1]) / float64(total)
			b.System = 100 * float64(d[2]) / float64(total)
			b.IOWait = 100 * float64(d[4]) / float64(total)
			b.IRQ = 100 * float64(d[5]+d[6]) / float64(total)
		}
	}
	r.prev = cur
	r.init = true
	return b
}

// Load returns the total busy CPU percentage since the last call
// (user + system + iowait + irq, 0..100).
func (r *Reader) Load() float64 {
	b := r.Breakdown()
	load := b.User + b.System + b.IOWait + b.IRQ
	if load < 0 {
		load = 0
	}
	if load > 100 {
		load = 100
	}
	return load
}
