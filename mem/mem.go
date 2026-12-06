//go:build linux

package mem

import (
	"os"
	"strconv"
	"strings"
)

// Reader reads memory usage from /proc/meminfo (Linux).
type Reader struct {
	available uint64
	total     uint64
}

// readProcMemInfo reads MemAvailable and MemTotal from /proc/meminfo.
func readProcMemInfo() (available, total uint64, err error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				val, err := strconv.ParseUint(fields[1], 10, 64)
				if err != nil {
					return 0, 0, err
				}
				total = val * 1024 // kB → bytes
			}
		}
		if strings.HasPrefix(line, "MemAvailable:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				val, err := strconv.ParseUint(fields[1], 10, 64)
				if err != nil {
					return 0, 0, err
				}
				available = val * 1024 // kB → bytes
			}
		}
	}
	return available, total, nil
}

// NewReader creates a new memory usage reader.
func NewReader() *Reader {
	available, total, err := readProcMemInfo()
	if err != nil {
		return nil
	}
	return &Reader{available: available, total: total}
}

// Total returns the total memory size in bytes (0 if unavailable).
func (r *Reader) Total() uint64 {
	if r == nil {
		return 0
	}
	return r.total
}

// Load returns the current memory usage percentage.
func (r *Reader) Load() float64 {
	available, total, err := readProcMemInfo()
	if err != nil {
		return 0
	}
	if total == 0 {
		return 0
	}
	// used = total - available
	used := total - available
	load := 100 * float64(used) / float64(total)
	if load < 0 {
		load = 0
	}
	if load > 100 {
		load = 100
	}
	return load
}
