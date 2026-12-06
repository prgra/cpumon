//go:build linux

package disk

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// diskNameRE matches whole-disk device names in /proc/diskstats:
// sda, nvme0n1, vdX, xvdX, mmcblk0, hdX. Partitions (sda1, nvme0n1p1)
// and virtual block devices (loop, ram, zram, dm-) are excluded.
var diskNameRE = regexp.MustCompile(`^(sd[a-z]+|hd[a-z]+|nvme\d+n\d+|vd[a-z]+|xvd[a-z]+|mmcblk\d+)$`)

// Reader tracks read/write rates of physical disks individually from
// /proc/diskstats (sector counters, 512-byte sectors).
type Reader struct {
	devs []string
	rd   []uint64 // last cumulative read bytes per device
	wr   []uint64 // last cumulative write bytes per device
	last time.Time
	init bool
}

// NewReader creates a disk rate reader over physical disks. Returns a
// reader with an empty device list when /proc/diskstats is unreadable.
func NewReader() *Reader {
	r := &Reader{last: time.Now()}
	r.devs, r.rd, r.wr = r.counters()
	return r
}

// counters returns per-device cumulative read/write bytes.
func (r *Reader) counters() (devs []string, rd, wr []uint64) {
	data, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return nil, nil, nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		// fields: major minor name reads merged sectors_read ... writes merged sectors_write
		if len(f) < 10 {
			continue
		}
		name := f[2]
		if !diskNameRE.MatchString(name) {
			continue
		}
		rdV, e1 := strconv.ParseUint(f[5], 10, 64)
		wrV, e2 := strconv.ParseUint(f[9], 10, 64)
		if e1 != nil || e2 != nil {
			continue
		}
		devs = append(devs, name)
		rd = append(rd, rdV*512)
		wr = append(wr, wrV*512)
	}
	return devs, rd, wr
}

// Names returns the tracked physical disk names (a copy).
func (r *Reader) Names() []string {
	if r == nil {
		return nil
	}
	out := make([]string, len(r.devs))
	copy(out, r.devs)
	return out
}

// LoadPer returns current read and write rates in MB/s (decimal, 1e6
// bytes) per disk since the previous call, in the order of Names().
// Devices that appeared since the last tick report 0. Returns 0 rates
// on the first call or on error.
func (r *Reader) LoadPer() (rdr, wrr []float64) {
	if r == nil {
		return nil, nil
	}
	devs, crd, cwr := r.counters()
	now := time.Now()
	rdr = make([]float64, len(devs))
	wrr = make([]float64, len(devs))
	if r.init {
		if dt := now.Sub(r.last).Seconds(); dt > 0 {
			for i, d := range devs {
				// match by name: devices may come and go
				for j, pd := range r.devs {
					if pd != d {
						continue
					}
					if crd[i] >= r.rd[j] {
						rdr[i] = float64(crd[i]-r.rd[j]) / dt / 1e6
					}
					if cwr[i] >= r.wr[j] {
						wrr[i] = float64(cwr[i]-r.wr[j]) / dt / 1e6
					}
					break
				}
			}
		}
	}
	r.devs, r.rd, r.wr, r.last, r.init = devs, crd, cwr, now, true
	return rdr, wrr
}

// Models returns the device model strings (from /sys/block/<name>/device/model,
// whitespace-trimmed), in the order of Names(). Missing entries yield
// empty strings.
func (r *Reader) Models() []string {
	if r == nil {
		return nil
	}
	out := make([]string, len(r.devs))
	for i, d := range r.devs {
		data, err := os.ReadFile("/sys/block/" + d + "/device/model")
		if err != nil {
			continue
		}
		out[i] = strings.TrimSpace(string(data))
	}
	return out
}

// Sizes returns the capacity in bytes per device, in the order of
// Names(). Read from /sys/block/<name>/size (512-byte sectors); missing
// entries yield 0.
func (r *Reader) Sizes() []uint64 {
	if r == nil {
		return nil
	}
	out := make([]uint64, len(r.devs))
	for i, d := range r.devs {
		data, err := os.ReadFile("/sys/block/" + d + "/size")
		if err != nil {
			continue
		}
		if sec, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil {
			out[i] = sec * 512
		}
	}
	return out
}

// Load returns current read and write rates in MB/s summed over all
// physical disks since the previous call. Returns 0, 0 on the first call.
func (r *Reader) Load() (rd, wr float64) {
	rdr, wrr := r.LoadPer()
	for i := range rdr {
		rd += rdr[i]
		wr += wrr[i]
	}
	return rd, wr
}
