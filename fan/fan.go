// Package fan reads fan speeds (RPM) from Linux hwmon sysfs entries.
package fan

import (
	"os"
	"strconv"
	"strings"
)

// Fan reads a fan speed in RPM from a hwmon fan*_input file.
type Fan struct {
	input string // path to fanN_input
}

// Load returns the current fan speed in RPM, or 0 if unavailable.
// Safe to call on a nil receiver.
func (f *Fan) Load() float64 {
	if f == nil {
		return 0
	}
	data, err := os.ReadFile(f.input)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return float64(v)
}
