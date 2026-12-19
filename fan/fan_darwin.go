//go:build darwin

package fan

// NewCPUFan returns nil on macOS (fan speeds need SMC access).
func NewCPUFan() *Fan { return nil }
