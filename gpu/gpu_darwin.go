//go:build darwin

// Package gpu is a stub on macOS: GPU load and VRAM usage are only
// readable through privileged tools (powermetrics), so NewReader returns
// nil and the monitor hides the GPU charts.
package gpu

// Reader is an unusable placeholder on macOS.
type Reader struct{}

// NewReader always returns nil on macOS (unsupported).
func NewReader() *Reader { return nil }

// Load returns 0 (unsupported on macOS).
func (r *Reader) Load() float64 { return 0 }

// VramLoad returns 0 (unsupported on macOS).
func (r *Reader) VramLoad() float64 { return 0 }

// Name returns "" (unsupported on macOS).
func (r *Reader) Name() string { return "" }

// VramTotal returns 0 (unsupported on macOS).
func (r *Reader) VramTotal() uint64 { return 0 }

// Engines returns zero values (unsupported on macOS).
func (r *Reader) Engines() Engines { return Engines{} }

// FanSpeed returns (0, false) (unsupported on macOS).
func (r *Reader) FanSpeed() (float64, bool) { return 0, false }

// FanUnit returns " RPM" (unsupported on macOS).
func (r *Reader) FanUnit() string { return " RPM" }
