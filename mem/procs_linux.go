//go:build linux

package mem

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// TopProcs returns the n processes with the largest resident set size
// (RSS), plus the system used and total memory in bytes. Processes we
// cannot read (other users, kernel threads) are skipped.
//
// RSS is read from /proc/<pid>/statm instead of smaps_rollup: statm is
// ~80x cheaper (a single small file per process, no page-table walk by
// the kernel), keeping the per-second rescan at a few milliseconds even
// with hundreds of processes. The trade-off is that shared pages are
// counted in full for every process, so totals run slightly high; the
// top-N ranking is unaffected in practice.
func TopProcs(n int) (procs []Proc, used, total uint64) {
	available, total, err := readProcMemInfo()
	if err != nil || total == 0 {
		return nil, 0, 0
	}
	if available < total {
		used = total - available
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, used, total
	}
	type cand struct {
		name string
		rss  uint64
	}
	var list []cand
	for _, e := range entries {
		pid := e.Name()
		if pid == "" || pid[0] < '0' || pid[0] > '9' {
			continue // numeric dirs only
		}
		name, rss, ok := readProcMem(pid)
		if !ok || rss == 0 {
			continue
		}
		list = append(list, cand{name: name, rss: rss})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].rss > list[j].rss })
	if len(list) > n {
		list = list[:n]
	}
	procs = make([]Proc, 0, len(list))
	for _, c := range list {
		procs = append(procs, Proc{Name: c.name, RSS: c.rss})
	}
	return procs, used, total
}

// readProcMem reads one process: comm (name) and RSS in bytes from
// statm (resident pages, field 2).
func readProcMem(pid string) (name string, rss uint64, ok bool) {
	base := filepath.Join("/proc", pid)
	if data, err := os.ReadFile(filepath.Join(base, "comm")); err == nil {
		name = sanitizeName(string(data))
	}
	if data, err := os.ReadFile(filepath.Join(base, "statm")); err == nil {
		f := strings.Fields(string(data))
		if len(f) >= 2 {
			if pages, err := strconv.ParseUint(f[1], 10, 64); err == nil {
				return name, pages * uint64(os.Getpagesize()), true
			}
		}
	}
	return "", 0, false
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
