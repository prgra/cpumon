//go:build darwin

package net

import (
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// virtual prefixes that are never counted (loopback, tunnels, VPN,
// bridges, wireless peer links, virtualization, container/veth leftovers).
var virtualPrefixes = []string{
	"lo", "utun", "pp", "p2p", "gif", "stf", "any",
	"bridge", "awdl", "llw", "vmnet", "anpi", "anpc",
	"veth", "virbr", "br-", "docker", "tun", "tap", "wg",
}

// Reader tracks RX/TX rates of physical network interfaces individually
// using `netstat -ib` byte counters.
type Reader struct {
	ifaces []string // current physical interface names
	// previous tick state, kept for per-name rate computation
	prevNames []string
	prevRx    []uint64
	prevTx    []uint64
	last      time.Time
	init      bool
}

// isVirtual reports whether an interface name looks virtual
// (returns the matched prefix; same signature as the Linux version).
func isVirtual(name string) string {
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(name, p) {
			return name
		}
	}
	return ""
}

// NewReader creates a network rate reader over physical interfaces.
// Interfaces are enumerated immediately via netstat.
func NewReader() *Reader {
	r := &Reader{last: time.Now()}
	names, rx, tx := scanInterfaces()
	r.ifaces = names
	r.prevNames, r.prevRx, r.prevTx = names, rx, tx
	return r
}

// scanInterfaces lists physical interfaces via netstat -ib and returns
// their names with current cumulative rx/tx byte counters.
func scanInterfaces() (names []string, rx, tx []uint64) {
	out, err := exec.Command("netstat", "-ib").Output()
	if err != nil {
		return nil, nil, nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		// name mtu network address ipkts ierrs ibytes opkts oerrs obytes [coll ...]
		if len(f) < 10 || isVirtual(f[0]) != "" {
			continue
		}
		nums := f[4:]
		rxV, e1 := strconv.ParseUint(nums[2], 10, 64) // Ibytes
		txV, e2 := strconv.ParseUint(nums[4], 10, 64) // Obytes
		if e1 != nil || e2 != nil {
			continue
		}
		names = append(names, f[0])
		rx = append(rx, rxV)
		tx = append(tx, txV)
	}
	return names, rx, tx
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

// LoadPer returns current RX and TX rates in MB/s per interface since the
// previous call, in the order of Names(). Interfaces that appeared since
// the last tick report 0. Counter resets yield 0 for that interface.
func (r *Reader) LoadPer() (rxr, txr []float64) {
	names, crx, ctx := scanInterfaces()
	r.ifaces = names
	now := time.Now()
	rxr = make([]float64, len(names))
	txr = make([]float64, len(names))
	if r.init && now.After(r.last) {
		dt := now.Sub(r.last).Seconds()
		for i, n := range names {
			// match by name: interfaces may come and go
			for j, pn := range r.prevNames {
				if pn != n {
					continue
				}
				if crx[i] >= r.prevRx[j] {
					rxr[i] = float64(crx[i]-r.prevRx[j]) / dt / 1e6
				}
				if ctx[i] >= r.prevTx[j] {
					txr[i] = float64(ctx[i]-r.prevTx[j]) / dt / 1e6
				}
				break
			}
		}
	}
	r.prevNames, r.prevRx, r.prevTx = names, crx, ctx
	r.last, r.init = now, true
	return rxr, txr
}

// Load returns current RX and TX rates in MB/s summed over all physical
// interfaces. Returns 0, 0 on the first call.
func (r *Reader) Load() (rx, tx float64) {
	rxr, txr := r.LoadPer()
	for i := range rxr {
		rx += rxr[i]
		tx += txr[i]
	}
	return rx, tx
}
