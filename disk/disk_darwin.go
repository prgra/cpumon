//go:build darwin

package disk

// Reader is a no-op stub on macOS: disk I/O charts are not supported.
type Reader struct{}

// NewReader creates a disk reader (always empty on macOS).
func NewReader() *Reader { return &Reader{} }

// Names returns no device names on macOS.
func (r *Reader) Names() []string { return nil }

// Models returns no model names on macOS.
func (r *Reader) Models() []string { return nil }

// Sizes returns no capacities on macOS.
func (r *Reader) Sizes() []uint64 { return nil }

// LoadPer returns no rates on macOS.
func (r *Reader) LoadPer() (rd, wr []float64) { return nil, nil }

// Load returns zero rates on macOS.
func (r *Reader) Load() (rd, wr float64) { return 0, 0 }
