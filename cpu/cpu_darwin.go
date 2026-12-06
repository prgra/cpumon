//go:build darwin

package cpu

import (
	"bufio"
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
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

// sysctlByName resolves a sysctl name ("machdep.cpu.brand_string") to its
// MIB using the old-style CTLNAME interface.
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

// macOS exposes no CPU tick counters through sysctl (kern.cp_times exists
// on FreeBSD but never on XNU), and the Mach host_statistics API needs a
// C toolchain. Reading the `top` stream is the only portable pure-Go way:
// a background `top -l 0 -s 1 -n 0` process prints one aggregate
// "CPU usage: x% user, y% sys, z% idle" line per second.
const (
	// topSamples bounds a single top run so an orphaned process can never
	// outlive the machine for long; the reader restarts it right away.
	topSamples  = 60
	topInterval = "1"
)

var cpuUsageRe = regexp.MustCompile(`([\d.]+)% user, ([\d.]+)% sys`)

// Reader tracks aggregate CPU load by tailing a `top` stream.
type Reader struct {
	mu     sync.Mutex
	user   float64 // latest top sample: user %
	sys    float64 // latest top sample: system %
	cancel context.CancelFunc
}

// NewReader starts the top stream in the background. If top cannot run,
// the reader keeps yielding 0% like a failed sysctl would.
func NewReader() *Reader {
	r := &Reader{}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go r.tail(ctx)
	return r
}

// tail runs top repeatedly until the reader is cancelled. Each run is
// bounded by -l so a stuck child cannot linger forever.
func (r *Reader) tail(ctx context.Context) {
	for ctx.Err() == nil {
		samples, err := r.runOnce(ctx)
		if err == nil && ctx.Err() == nil && samples == 0 {
			// top exited immediately (crash, sandbox): back off a little.
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
}

// runOnce starts one bounded `top` run and consumes its output until the
// process exits or ctx is cancelled. It returns the number of samples used.
func (r *Reader) runOnce(ctx context.Context) (int, error) {
	cctx, ccancel := context.WithCancel(ctx)
	defer ccancel()
	cmd := exec.CommandContext(cctx, "top",
		"-l", strconv.Itoa(topSamples),
		"-s", topInterval,
		"-n", "0")
	cmd.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	samples := 0
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	first := true
	for scan.Scan() {
		line := scan.Text()
		if !strings.HasPrefix(line, "CPU usage:") {
			continue
		}
		// The first sample averages over the whole uptime; skip it.
		if first {
			first = false
			continue
		}
		m := cpuUsageRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		u, e1 := strconv.ParseFloat(m[1], 64)
		s, e2 := strconv.ParseFloat(m[2], 64)
		if e1 != nil || e2 != nil {
			continue
		}
		r.mu.Lock()
		r.user, r.sys = u, s
		r.mu.Unlock()
		samples++
	}
	_ = cmd.Wait()
	return samples, nil
}

// Close stops the background top process. Safe on a nil receiver.
func (r *Reader) Close() {
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}

// Breakdown returns load split by activity since the previous sample.
// top reports machine-wide percentages per 1s window; macOS has no iowait
// or irq counters here, so those stay 0.
func (r *Reader) Breakdown() Breakdown {
	if r == nil {
		return Breakdown{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return Breakdown{User: r.user, System: r.sys}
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
