//go:build darwin

package mem

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// Reader reads memory usage on macOS: total size from the hw.memsize
// sysctl, free pages from vm_stat.
type Reader struct {
	total uint64 // total physical memory in bytes (0 if unknown)
}

// NewReader creates a memory reader; total size is read once via sysctl.
func NewReader() *Reader {
	r := &Reader{}
	// hw.memsize = {CTL_HW=6, HW_MEMSIZE=24}
	mib := []int32{6, 24}
	var v uint64
	sz := uintptr(unsafe.Sizeof(v))
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno == 0 && sz == 8 {
		r.total = v
	}
	return r
}

// Total returns the total memory size in bytes (0 if unavailable).
func (r *Reader) Total() uint64 {
	if r == nil {
		return 0
	}
	return r.total
}

// Load returns the used memory percentage (0..100).
// "Used" = total - (free + speculative pages); macOS cache/purgeable
// memory is treated as available, like MemAvailable on Linux.
func (r *Reader) Load() float64 {
	if r.total == 0 {
		return 0
	}
	out, err := exec.Command("vm_stat").Output()
	if err != nil {
		return 0
	}
	pageSize := uint64(4096)
	var free, speculative uint64
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// header: "Mach Virtual Memory Statistics: (page size of 16384 bytes)"
		if fields[0] == "Mach" {
			for i, f := range fields {
				if f == "of" && i+1 < len(fields) {
					if v, err := strconv.ParseUint(fields[i+1], 10, 64); err == nil && v > 0 {
						pageSize = v
					}
				}
			}
			continue
		}
		if len(fields) >= 3 && fields[0] == "Pages" {
			v, err := strconv.ParseUint(strings.TrimSuffix(fields[2], "."), 10, 64)
			if err != nil {
				continue
			}
			switch fields[1] {
			case "free:":
				free = v
			case "speculative:":
				speculative = v
			}
		}
	}
	available := (free + speculative) * pageSize
	load := (1 - float64(available)/float64(r.total)) * 100
	if load < 0 {
		load = 0
	}
	if load > 100 {
		load = 100
	}
	return load
}
