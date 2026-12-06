//go:build linux

package net

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// virtual prefixes that are never counted even if they have a device link.
var virtualPrefixes = []string{"lo", "veth", "virbr", "br-", "docker", "tun", "tap", "wg", "vmnet", "awdl", "llw"}

// Reader tracks RX/TX rates of physical network interfaces individually.
type Reader struct {
	ifaces []string
	rx     []uint64 // last cumulative rx bytes per interface
	tx     []uint64 // last cumulative tx bytes per interface
	last   time.Time
	init   bool
}

// isVirtual reports whether an interface name looks virtual.
func isVirtual(name string) string {
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(name, p) {
			return name
		}
	}
	return ""
}

// readUint reads a uint64 from a sysfs file.
func readUint(path string) uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// NewReader creates a network rate reader over physical interfaces only.
// An interface is physical if it has a backing device (PCI/USB etc.) in
// sysfs; loopback, docker, veth, tun/tap, bridges etc. are excluded.
// Returns nil if no physical interface is found.
func NewReader() *Reader {
	r := &Reader{last: time.Now()}
	dirs, err := filepath.Glob("/sys/class/net/*")
	if err != nil {
		return nil
	}
	for _, d := range dirs {
		name := filepath.Base(d)
		if isVirtual(name) != "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, "device")); err != nil {
			continue // no backing device → virtual
		}
		r.ifaces = append(r.ifaces, name)
	}
	if len(r.ifaces) == 0 {
		return nil
	}
	r.rx, r.tx = r.counters()
	return r
}

// counters returns cumulative rx/tx bytes per tracked interface.
func (r *Reader) counters() (rx, tx []uint64) {
	rx = make([]uint64, len(r.ifaces))
	tx = make([]uint64, len(r.ifaces))
	for i, n := range r.ifaces {
		base := filepath.Join("/sys/class/net", n, "statistics")
		rx[i] = readUint(filepath.Join(base, "rx_bytes"))
		tx[i] = readUint(filepath.Join(base, "tx_bytes"))
	}
	return rx, tx
}

// Names returns the tracked physical interface names (a copy).
func (r *Reader) Names() []string {
	if r == nil {
		return nil
	}
	out := make([]string, len(r.ifaces))
	copy(out, r.ifaces)
	return out
}

// Ifaces returns the names of counted physical interfaces, comma-separated.
func (r *Reader) Ifaces() string {
	if r == nil {
		return ""
	}
	return strings.Join(r.ifaces, ", ")
}

// LoadPer returns current RX and TX rates in MB/s (decimal, 1e6 bytes)
// per interface since the previous call, in the order of Names().
// Returns 0 rates on the first call or on error.
func (r *Reader) LoadPer() (rxr, txr []float64) {
	if r == nil {
		return nil, nil
	}
	crx, ctx := r.counters()
	now := time.Now()
	dt := now.Sub(r.last).Seconds()
	rxr = make([]float64, len(r.ifaces))
	txr = make([]float64, len(r.ifaces))
	if r.init && dt > 0 {
		for i := range rxr {
			if crx[i] >= r.rx[i] {
				rxr[i] = float64(crx[i]-r.rx[i]) / dt / 1e6
			}
			if ctx[i] >= r.tx[i] {
				txr[i] = float64(ctx[i]-r.tx[i]) / dt / 1e6
			}
		}
	}
	r.rx, r.tx, r.last, r.init = crx, ctx, now, true
	return rxr, txr
}

// Load returns current RX and TX rates in MB/s summed over all physical
// interfaces since the previous call. Returns 0, 0 on the first call.
func (r *Reader) Load() (rx, tx float64) {
	rxr, txr := r.LoadPer()
	for i := range rxr {
		rx += rxr[i]
		tx += txr[i]
	}
	return rx, tx
}
