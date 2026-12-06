//go:build darwin

// Package temp is a stub on macOS: temperatures are only readable through
// the Apple SMC, which requires privileged tools (smc, iStats), so
// NewSensor returns nil and the monitor hides the temperature charts.
package temp

// Sensor is an unusable placeholder on macOS.
type Sensor struct{}

// NewSensor always returns nil on macOS (unsupported).
func NewSensor(hwmonName, label string) *Sensor { return nil }

// Load returns 0 (unsupported on macOS). Safe on a nil receiver.
func (s *Sensor) Load() float64 {
	if s == nil {
		return 0
	}
	return 0
}
