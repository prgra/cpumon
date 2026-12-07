//go:build darwin

package mem

import (
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// TopProcs returns the n processes with the largest resident set size,
// plus the system used and total memory in bytes.
//
// macOS has no cheap /proc-style per-process accounting accessible from
// userspace (task_for_pid requires root and special entitlements), so we
// shell out to `ps -axo rss=,comm=` once per rescan. The ps RSS column is
// in kilobytes and counts shared pages in full for every process; the
// trade-off is the same as on Linux and the top-N ranking is unaffected.
func TopProcs(n int) (procs []Proc, used, total uint64) {
	total = darwinMemSize()
	if total == 0 {
		return nil, 0, 0
	}
	out, err := exec.Command("ps", "-axo", "rss=,comm=").Output()
	if err != nil {
		return nil, 0, total
	}
	type cand struct {
		name string
		rss  uint64 // bytes
	}
	var list []cand
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		rss := kb * 1024
		if rss == 0 {
			continue
		}
		// comm is the command path; keep the base name like Linux's comm.
		name := path.Base(strings.Join(fields[1:], " "))
		list = append(list, cand{name: sanitizeName(name), rss: rss})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].rss > list[j].rss })
	if len(list) > n {
		list = list[:n]
	}
	procs = make([]Proc, 0, len(list))
	for _, c := range list {
		procs = append(procs, Proc{Name: c.name, RSS: c.rss})
	}
	return procs, 0, total
}

// darwinMemSize returns total physical memory in bytes via the
// hw.memsize sysctl.
func darwinMemSize() uint64 {
	mib := []int32{6, 24} // CTL_HW, HW_MEMSIZE
	var v uint64
	sz := uintptr(unsafe.Sizeof(v))
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&sz)), 0, 0)
	if errno == 0 && sz == 8 {
		return v
	}
	return 0
}

// sanitizeName keeps a process name printable and single-line.
func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}
