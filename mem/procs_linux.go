//go:build linux

package mem

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// TopProcs returns the n processes with the largest memory footprint
// (proportional set size, Pss, so shared pages are counted once),
// plus the system used and total memory in bytes. Processes we cannot
// read (other users, kernel threads) are skipped.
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
		pss  uint64
	}
	var list []cand
	for _, e := range entries {
		pid := e.Name()
		if pid == "" || pid[0] < '0' || pid[0] > '9' {
			continue // numeric dirs only
		}
		name, pss, ok := readProcMem(pid)
		if !ok || pss == 0 {
			continue
		}
		list = append(list, cand{name: name, pss: pss})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].pss > list[j].pss })
	if len(list) > n {
		list = list[:n]
	}
	procs = make([]Proc, 0, len(list))
	for _, c := range list {
		procs = append(procs, Proc{Name: c.name, RSS: c.pss})
	}
	return procs, used, total
}

// readProcMem reads one process: comm (name) and Pss in bytes. Prefers
// smaps_rollup (exact proportional size); falls back to statm resident
// pages when smaps_rollup is unavailable.
func readProcMem(pid string) (name string, pss uint64, ok bool) {
	base := filepath.Join("/proc", pid)
	if data, err := os.ReadFile(filepath.Join(base, "comm")); err == nil {
		name = sanitizeName(string(data))
	}
	if data, err := os.ReadFile(filepath.Join(base, "smaps_rollup")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			f, v, found := strings.Cut(line, ":")
			if found && f == "Pss" {
				if kb, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
					return name, kb * 1024, true
				}
			}
		}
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
