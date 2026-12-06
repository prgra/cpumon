//go:build darwin

package mem

// TopProcs is unsupported on macOS: returns no processes and zero sizes.
func TopProcs(n int) (procs []Proc, used, total uint64) {
	return nil, 0, 0
}
