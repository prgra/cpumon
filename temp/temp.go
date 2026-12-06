//go:build linux

package temp

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Sensor reads a temperature (°C) from a Linux hwmon sysfs entry.
type Sensor struct {
	input string // path to tempN_input
}

// Find locates a hwmon sensor: driver name (e.g. "amdgpu", "k10temp", "nvme")
// plus optional sensor label (e.g. "junction", "Tctl", "Composite").
// Empty label selects the first temp*_input of the matching driver.
func Find(hwmonName, label string) (string, error) {
	dirs, err := filepath.Glob("/sys/class/hwmon/hwmon*")
	if err != nil {
		return "", err
	}
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil || strings.TrimSpace(string(data)) != hwmonName {
			continue
		}
		inputs, _ := filepath.Glob(filepath.Join(dir, "temp*_input"))
		sort.Strings(inputs)
		for _, in := range inputs {
			if label == "" {
				return in, nil
			}
			lbl, err := os.ReadFile(strings.TrimSuffix(in, "_input") + "_label")
			if err == nil && strings.TrimSpace(string(lbl)) == label {
				return in, nil
			}
		}
	}
	return "", os.ErrNotExist
}

// NewSensor creates a sensor by hwmon driver name and sensor label.
// Returns nil if the sensor is not found (Load() then returns 0).
func NewSensor(hwmonName, label string) *Sensor {
	path, err := Find(hwmonName, label)
	if err != nil {
		return nil
	}
	return &Sensor{input: path}
}

// Load returns the current temperature in °C, or 0 if unavailable.
// Safe to call on a nil receiver.
func (s *Sensor) Load() float64 {
	if s == nil {
		return 0
	}
	data, err := os.ReadFile(s.input)
	if err != nil {
		return 0
	}
	milli, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return float64(milli) / 1000
}
