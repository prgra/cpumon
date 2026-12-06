//go:build darwin

package net

import (
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// virtual prefixes that are never counted (loopback, tunnels, VPN,
// bridges, wireless peer links, virtualization, container/veth leftovers).
var virtualPrefixes = []string{
	"lo", "utun", "pp", "gif", "stf", "any", "xci",
	"bridge", "awdl", "llw", "vmnet", "anpi", "anpc",
	"veth", "virbr", "br-", "docker", "tun", "tap", "wg",
	"ap", "bp", "ep", "ipsec", "racoon",
}

// hardwareTTL is how long the networksetup hardware port list is cached;
// networksetup spawns a helper process, so it must not run at 10 Hz.
const hardwareTTL = 30 * time.Second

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

	ifMu   sync.Mutex
	active map[string]bool // interface names that own an IPv4 address
	actAt  time.Time
	actOK  bool

	hwMu    sync.Mutex
	hw      map[string]string // device name -> hardware port ("Wi-Fi", "Ethernet")
	hwAt    time.Time
	hwTried bool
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
	names, rx, tx := r.scanInterfaces()
	r.ifaces = names
	r.prevNames, r.prevRx, r.prevTx = names, rx, tx
	return r
}

// hardwarePorts returns the map of physical device names reported by
// `networksetup -listallhardwareports`, cached for hardwareTTL. The map is
// empty when the helper is unavailable (then netstat alone decides).
func (r *Reader) hardwarePorts() map[string]string {
	r.hwMu.Lock()
	defer r.hwMu.Unlock()
	if r.hwTried && time.Since(r.hwAt) < hardwareTTL {
		return r.hw
	}
	out, err := exec.Command("networksetup", "-listallhardwareports").Output()
	if err != nil {
		r.hw, r.hwAt, r.hwTried = nil, time.Now(), true
		return r.hw
	}
	hw := parseHardwarePorts(string(out))
	r.hw, r.hwAt, r.hwTried = hw, time.Now(), true
	return hw
}

// parseHardwarePorts extracts "Device: enX" -> hardware port name pairs
// from `networksetup -listallhardwareports` output.
func parseHardwarePorts(out string) map[string]string {
	hw := make(map[string]string)
	port := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Hardware Port:"):
			port = strings.TrimSpace(strings.TrimPrefix(line, "Hardware Port:"))
		case strings.HasPrefix(line, "Device:"):
			dev := strings.TrimSpace(strings.TrimPrefix(line, "Device:"))
			if dev != "" {
				hw[dev] = port
			}
		}
	}
	return hw
}

// parseIfconfig extracts the names of interfaces that own at least one
// IPv4 address. `ifconfig` prints one block per interface starting at
// column 0 ("en0: flags=...") with indented attribute lines; only blocks
// containing an "inet " line are considered configured.
func parseIfconfig(out string) map[string]bool {
	active := make(map[string]bool)
	cur := ""
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			name, _, _ := strings.Cut(line, ":")
			cur = strings.TrimSpace(name)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if cur != "" && strings.HasPrefix(trimmed, "inet ") {
			active[cur] = true
		}
	}
	return active
}

// activeIfaces returns the set of interfaces that own an IPv4 address,
// cached for hardwareTTL; ifconfig is too expensive to run at 10 Hz.
// An empty map means "ifconfig unavailable — don't filter by address".
func (r *Reader) activeIfaces() map[string]bool {
	r.ifMu.Lock()
	defer r.ifMu.Unlock()
	if r.actOK && time.Since(r.actAt) < hardwareTTL {
		return r.active
	}
	out, err := exec.Command("ifconfig").Output()
	if err != nil {
		r.active, r.actAt, r.actOK = nil, time.Now(), true
		return r.active
	}
	act := parseIfconfig(string(out))
	r.active, r.actAt, r.actOK = act, time.Now(), true
	return act
}

// parseNetstat filters `netstat -ib` output down to physical interfaces.
// hw (when non-empty) is the whitelist of hardware port devices; an empty
// map means "accept everything that is not obviously virtual". active
// (when non-empty) additionally requires the interface to own an IPv4
// address, which drops the many unconfigured Thunderbolt/USB-C en ports.
// netstat prints several rows per interface (one per address family), so
// rows are collapsed by name and the one with the largest byte counters —
// i.e. the link-level row — wins. Interfaces with mtu 0 (down ports,
// Thunderbolt/USB-C bridges without a cable) are dropped.
func parseNetstat(out string, hw map[string]string, active map[string]bool) (names []string, rx, tx []uint64) {
	type entry struct {
		rx, tx uint64
	}
	seen := make(map[string]*entry)
	var order []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		// name mtu network address ipkts ierrs ibytes opkts oerrs obytes [coll ...]
		if len(f) < 10 || f[0] == "Name" {
			continue
		}
		name := f[0]
		if isVirtual(name) != "" {
			continue
		}
		mtu, err := strconv.Atoi(f[1])
		if err != nil || mtu <= 0 {
			continue // interface is down
		}
		if len(hw) > 0 {
			if _, ok := hw[name]; !ok {
				continue // not a hardware port
			}
		}
		if len(active) > 0 {
			if _, ok := active[name]; !ok {
				continue // no IPv4 address: unconfigured hardware port
			}
		}
		nums := f[4:]
		rxV, e1 := strconv.ParseUint(nums[2], 10, 64) // Ibytes
		txV, e2 := strconv.ParseUint(nums[4], 10, 64) // Obytes
		if e1 != nil || e2 != nil {
			continue
		}
		e, ok := seen[name]
		if !ok {
			e = &entry{}
			seen[name] = e
			order = append(order, name)
		}
		if rxV > e.rx {
			e.rx = rxV
		}
		if txV > e.tx {
			e.tx = txV
		}
	}
	sort.Strings(order)
	for _, n := range order {
		names = append(names, n)
		rx = append(rx, seen[n].rx)
		tx = append(tx, seen[n].tx)
	}
	return names, rx, tx
}

// scanInterfaces lists physical interfaces and returns their names with
// the current cumulative rx/tx byte counters.
func (r *Reader) scanInterfaces() (names []string, rx, tx []uint64) {
	out, err := exec.Command("netstat", "-ib").Output()
	if err != nil {
		return nil, nil, nil
	}
	return parseNetstat(string(out), r.hardwarePorts(), r.activeIfaces())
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
	names, crx, ctx := r.scanInterfaces()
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
