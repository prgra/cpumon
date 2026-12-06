//go:build darwin

package cpu

import (
	"encoding/binary"
	"strings"
	"syscall"
	"unsafe"
)

// Model returns the CPU brand string ("" if unknown).
func Model() string {
	s, err := sysctlString("machdep.cpu.brand_string")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

// sysctlString reads a sysctl value as a NUL-terminated string.
func sysctlString(name string) (string, error) {
	mib, err := sysctlByName(name)
	if err != nil {
		return "", err
	}
	var sz uintptr
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		0, uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno != 0 || sz == 0 {
		return "", errno
	}
	buf := make([]byte, sz)
	_, _, errno = syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno != 0 {
		return "", errno
	}
	return strings.TrimRight(string(buf), "\x00"), nil
}

// Reader reads CPU load from the kern.cp_times sysctl (per-CPU tick counts).
type Reader struct {
	mib  []int32 // resolved kern.cp_times MIB; nil if unavailable
	ncpu int
	prev [3]uint64 // ticks: user+nice, system, idle
	init bool
}

// sysctlByName resolves a sysctl name ("kern.cp_times") to its MIB using
// the old-style CTLNAME interface.
func sysctlByName(name string) ([]int32, error) {
	op := int32(10) // CTLNAME
	mib := make([]int32, 32)
	sz := uintptr(len(mib) * 4)
	nb := []byte(name)
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&op)), 1,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(unsafe.Pointer(&sz)),
		uintptr(unsafe.Pointer(&nb[0])), uintptr(len(nb)))
	if errno != 0 {
		return nil, errno
	}
	return mib[:sz/4], nil
}

// sysctlU32 reads a single uint32 sysctl value.
func sysctlU32(mib []int32) (uint32, error) {
	var v uint32
	sz := uintptr(unsafe.Sizeof(v))
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return v, nil
}

// sysctlU64s reads a sysctl value as an array of uint64 (little endian).
func sysctlU64s(mib []int32) ([]uint64, error) {
	var sz uintptr
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		0, uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno != 0 || sz == 0 {
		if errno == 0 {
			errno = syscall.EIO
		}
		return nil, errno
	}
	buf := make([]byte, sz)
	_, _, errno = syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno != 0 {
		return nil, errno
	}
	out := make([]uint64, len(buf)/8)
	for i := range out {
		out[i] = binary.LittleEndian.Uint64(buf[i*8:])
	}
	return out, nil
}

// NewReader creates a CPU load reader via kern.cp_times sysctl.
// Returns a Reader that yields 0% if sysctl is unavailable.
func NewReader() *Reader {
	r := &Reader{ncpu: 1}
	mib, err := sysctlByName("kern.cp_times")
	if err == nil {
		r.mib = mib
	}
	if n, err := sysctlU32([]int32{1, 2}); err == nil && n > 0 { // hw.ncpu
		r.ncpu = int(n)
	}
	return r
}

// sumTimes aggregates per-CPU tick counts into classes:
// [0] = user+nice, [1] = system (incl. intr when present), [2] = idle.
// States per CPU: user, nice, system, (intr,) idle — idle is last.
func sumTimes(vals []uint64, states int, out *[3]uint64) {
	for i, v := range vals {
		c := i % states
		switch {
		case c <= 1:
			out[0] += v
		case c == states-1:
			out[2] += v
		default:
			out[1] += v
		}
	}
}

// Breakdown returns load split by activity since the previous call.
// macOS has no iowait counter, so IOWait is always 0.
func (r *Reader) Breakdown() Breakdown {
	if r == nil || r.mib == nil {
		return Breakdown{}
	}
	vals, err := sysctlU64s(r.mib)
	if err != nil || len(vals) == 0 {
		return Breakdown{}
	}
	states := len(vals) / r.ncpu
	if states < 1 {
		states = len(vals)
	}
	var cur [3]uint64
	sumTimes(vals, states, &cur)
	var b Breakdown
	if r.init {
		dUser := cur[0] - r.prev[0]
		dSys := cur[1] - r.prev[1]
		dTotal := dUser + dSys + cur[2] - r.prev[2]
		if dTotal > 0 {
			b.User = 100 * float64(dUser) / float64(dTotal)
			b.System = 100 * float64(dSys) / float64(dTotal)
		}
	}
	r.prev = cur
	r.init = true
	return b
}

// Load returns the aggregate CPU load percentage across all cores.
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
