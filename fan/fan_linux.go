//go:build linux

package fan

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// NewCPUFan finds the CPU fan: the fan1_input of the first hwmon chip
// that is not a GPU chip (amdgpu/nvidia). Chips without fan inputs are
// skipped. Returns nil when no such fan exists.
func NewCPUFan() *Fan {
	return findFirstFan("/sys/class/hwmon", map[string]bool{"amdgpu": true, "nvidia": true})
}

// findFirstFan scans hwmon chips under root in numeric order and returns
// the fan1_input of the first chip whose name is not in skip.
func findFirstFan(root string, skip map[string]bool) *Fan {
	dirs, err := filepath.Glob(filepath.Join(root, "hwmon*"))
	if err != nil {
		return nil
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil || skip[strings.TrimSpace(string(data))] {
			continue
		}
		input := filepath.Join(dir, "fan1_input")
		if _, err := os.Stat(input); err == nil {
			return &Fan{input: input}
		}
	}
	return nil
}
