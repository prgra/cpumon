//go:build linux

package gpu

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Reader reads GPU load and VRAM usage. Three backends are supported:
//
//   - amdgpu: per-engine busy sysfs (gpu_busy_percent, vcn_busy_percent,
//     mem_busy_percent);
//   - DRM scheduler engines (Intel i915/xe and others): per-engine
//     busy_percent files under /sys/class/drm/cardN/engine/;
//   - NVIDIA: nvidia-smi queries, cached and polled at nvidiaPollInterval
//     because the utility takes ~100 ms per call.
type Reader struct {
	kind        backendKind
	dir         string // amdgpu: card device dir
	enginesDir  string // DRM: card engine dir
	name        string // cached human-readable model name
	nv          nvidiaSample
	vramTotal   uint64 // cached mem_info_vram_total (never changes)
	vramTotalOK bool
	fanPath     string // cached hwmon fan1_input under the card device
	fanSearched bool
}

type backendKind int

const (
	backendAMD backendKind = iota // amdgpu sysfs
	backendDRM                    // DRM scheduler engines (Intel etc.)
	backendNV                     // NVIDIA via nvidia-smi
)

// findCardDir locates the first amdgpu card's sysfs device directory.
func findCardDir() (string, error) {
	matches, err := filepath.Glob("/sys/class/drm/card[0-9]*/device/gpu_busy_percent")
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", os.ErrNotExist
	}
	return filepath.Dir(matches[0]), nil
}

// findDRMCard locates the first card exposing DRM scheduler engine
// busy_percent files (Intel i915/xe and others). Returns the card dir
// and its engine dir.
func findDRMCard() (cardDir, enginesDir string, err error) {
	matches, err := filepath.Glob("/sys/class/drm/card[0-9]*/engine/*/busy_percent")
	if err != nil {
		return "", "", err
	}
	if len(matches) == 0 {
		return "", "", os.ErrNotExist
	}
	enginesDir = filepath.Dir(filepath.Dir(matches[0])) // strip engine/<name>/busy_percent
	return filepath.Dir(enginesDir), enginesDir, nil
}

// readSysfsUint reads a uint value from a sysfs file.
func readSysfsUint(path string) (uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
}

// Name returns a human-readable GPU model name, e.g. "AMD Radeon RX 9070".
// Uses lspci when available, falls back to "GPU <pci id>". Cached.
func (r *Reader) Name() string {
	if r == nil {
		return ""
	}
	if r.name == "" {
		r.name = detectGPUName(r.dir)
	}
	return r.name
}

// detectGPUName resolves the GPU model: lspci by PCI address, else PCI ID.
func detectGPUName(dir string) string {
	// PCI ID from uevent (fallback)
	pciID := ""
	if data, err := os.ReadFile(filepath.Join(dir, "uevent")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if v, ok := strings.CutPrefix(line, "PCI_ID="); ok {
				pciID = strings.TrimSpace(v)
			}
		}
	}
	// device symlink resolves to /sys/bus/pci/devices/<addr>
	if target, err := os.Readlink(dir); err == nil {
		addr := filepath.Base(target)
		if out, err := exec.Command("lspci", "-s", addr).Output(); err == nil {
			if name := cleanLspciName(string(out)); name != "" {
				return name
			}
		}
	}
	if pciID != "" {
		return "GPU " + pciID
	}
	return ""
}

// cleanLspciName extracts a short model name from an lspci line, e.g.
// "05:00.0 VGA compatible controller: Advanced Micro Devices, Inc.
// [AMD/ATI] Navi 48 [Radeon RX 9070]" → "AMD Radeon RX 9070".
func cleanLspciName(out string) string {
	line := strings.SplitN(out, "\n", 2)[0]
	_, rest, ok := strings.Cut(line, ": ")
	if !ok {
		return ""
	}
	// strip the vendor segment "Vendor Corp. [ABBREV] "
	vendor := ""
	if j := strings.Index(rest, "] "); j >= 0 && strings.Contains(rest[:j], "[") {
		vend := rest[:j]
		rest = rest[j+2:]
		if k := strings.LastIndex(vend, "["); k >= 0 {
			vendor = vend[k+1:]
		}
	}
	switch vendor {
	case "AMD/ATI":
		vendor = "AMD"
	case "NVIDIA Corporation":
		vendor = "NVIDIA"
	}
	// model: prefer the last bracketed segment, e.g. "[Radeon RX 9070]"
	if k := strings.LastIndex(rest, "]"); k >= 0 {
		if l := strings.LastIndex(rest[:k], "["); l >= 0 {
			rest = rest[l+1 : k]
		}
	}
	rest = strings.TrimSpace(rest)
	// strip a short trailing revision like " [a1]"
	if l := strings.LastIndex(rest, " ["); l > 0 && strings.HasSuffix(rest, "]") {
		if rev := rest[l+2 : len(rest)-1]; len(rev) <= 4 {
			rest = rest[:l]
		}
	}
	rest = strings.TrimSpace(rest)
	if vendor != "" && !strings.Contains(rest, vendor) {
		rest = vendor + " " + rest
	}
	return rest
}

// NewReader creates a new GPU reader, trying amdgpu sysfs first, then
// DRM scheduler engines (Intel), then NVIDIA via nvidia-smi. Returns nil
// when no GPU backend is available.
func NewReader() *Reader {
	if dir, err := findCardDir(); err == nil {
		return &Reader{kind: backendAMD, dir: dir}
	}
	if cardDir, enginesDir, err := findDRMCard(); err == nil {
		r := &Reader{kind: backendDRM, dir: cardDir, enginesDir: enginesDir}
		return r
	}
	if r, ok := probeNvidia(); ok {
		return r
	}
	return nil
}

// Load returns the current GPU (3D/graphics) load percentage (0..100).
func (r *Reader) Load() float64 {
	if r == nil {
		return 0
	}
	switch r.kind {
	case backendDRM:
		return readDRMEngines(r.enginesDir).GFX
	case backendNV:
		r.nvidiaQuery()
		r.nv.mu.Lock()
		defer r.nv.mu.Unlock()
		return r.nv.gpu
	}
	// amdgpu
	load, err := readSysfsUint(filepath.Join(r.dir, "gpu_busy_percent"))
	if err != nil {
		return 0
	}
	if load > 100 {
		load = 100
	}
	return float64(load)
}

// readDRMEngines reads DRM scheduler per-engine busy_percent files
// (Intel i915/xe and others) and maps them onto Engines: render+compute
// engines sum into GFX (capped at 100), encode/decode engines take the
// max into VCN.
func readDRMEngines(enginesDir string) Engines {
	matches, _ := filepath.Glob(filepath.Join(enginesDir, "*", "busy_percent"))
	var e Engines
	vid := 0.0
	for _, m := range matches {
		name := filepath.Base(filepath.Dir(m))
		v, err := readSysfsUint(m)
		if err != nil {
			continue
		}
		p := float64(v)
		switch {
		case strings.Contains(name, "render") || strings.Contains(name, "compute"):
			e.GFX += p
		case strings.Contains(name, "encode") || strings.Contains(name, "decode"):
			if p > vid {
				vid = p
			}
		}
	}
	if e.GFX > 100 {
		e.GFX = 100
	}
	e.VCN = vid
	return e
}

// Engines returns per-engine busy percentages. Each backend reads its own
// source; a missing engine yields 0.
func (r *Reader) Engines() Engines {
	if r == nil {
		return Engines{}
	}
	switch r.kind {
	case backendDRM:
		return readDRMEngines(r.enginesDir)
	case backendNV:
		r.nvidiaQuery()
		r.nv.mu.Lock()
		defer r.nv.mu.Unlock()
		vid := r.nv.enc
		if r.nv.dec > vid {
			vid = r.nv.dec
		}
		return Engines{GFX: r.nv.gpu, VCN: vid}
	}
	// amdgpu
	var e Engines
	if v, err := readSysfsUint(filepath.Join(r.dir, "gpu_busy_percent")); err == nil {
		e.GFX = float64(v)
	}
	if v, err := readSysfsUint(filepath.Join(r.dir, "vcn_busy_percent")); err == nil {
		e.VCN = float64(v)
	}
	if v, err := readSysfsUint(filepath.Join(r.dir, "mem_busy_percent")); err == nil {
		e.MEM = float64(v)
	}
	for _, p := range []*float64{&e.GFX, &e.VCN, &e.MEM} {
		if *p > 100 {
			*p = 100
		}
	}
	return e
}

// FanSpeed returns the GPU fan speed in RPM and whether a fan sensor
// exists. amdgpu/DRM: hwmon fan1_input under the card device; NVIDIA:
// nvidia-smi fan.speed (cached). Returns (0, false) when no fan sensor
// is available (e.g. fanless Intel GPUs).
func (r *Reader) FanSpeed() (float64, bool) {
	if r == nil {
		return 0, false
	}
	if r.kind == backendNV {
		r.nvidiaQuery()
		r.nv.mu.Lock()
		defer r.nv.mu.Unlock()
		return r.nv.fan, r.nv.fanOK
	}
	if !r.fanSearched {
		r.fanSearched = true
		if m, _ := filepath.Glob(filepath.Join(r.dir, "hwmon", "*", "fan1_input")); len(m) > 0 {
			r.fanPath = m[0]
		}
	}
	if r.fanPath == "" {
		return 0, false
	}
	v, err := readSysfsUint(r.fanPath)
	if err != nil {
		return 0, true // sensor exists but unreadable: report 0 RPM
	}
	return float64(v), true
}

// FanUnit returns the unit FanSpeed values are reported in: " RPM" for
// sysfs hwmon fans, "%" for NVIDIA (nvidia-smi fan.speed is a percent).
func (r *Reader) FanUnit() string {
	if r != nil && r.kind == backendNV {
		return "%"
	}
	return " RPM"
}

// VramLoad returns the current VRAM usage percentage (0..100).
// Returns 0 if VRAM info is unavailable.
func (r *Reader) VramLoad() float64 {
	if r == nil {
		return 0
	}
	if r.kind == backendNV {
		r.nvidiaQuery()
		r.nv.mu.Lock()
		defer r.nv.mu.Unlock()
		if r.nv.memT == 0 {
			return 0
		}
		return 100 * r.nv.memU / r.nv.memT
	}
	used, err := readSysfsUint(filepath.Join(r.dir, "mem_info_vram_used"))
	if err != nil {
		return 0
	}
	if !r.vramTotalOK {
		total, err := readSysfsUint(filepath.Join(r.dir, "mem_info_vram_total"))
		if err != nil || total == 0 {
			return 0
		}
		r.vramTotal, r.vramTotalOK = total, true
	}
	total := r.vramTotal
	load := 100 * float64(used) / float64(total)
	if load < 0 {
		load = 0
	}
	if load > 100 {
		load = 100
	}
	return load
}

// VramTotal returns the total VRAM size in bytes (0 if unavailable).
func (r *Reader) VramTotal() uint64 {
	if r == nil {
		return 0
	}
	if r.kind == backendNV {
		r.nvidiaQuery()
		r.nv.mu.Lock()
		defer r.nv.mu.Unlock()
		return uint64(r.nv.memT) * (1 << 20) // MiB → bytes
	}
	if r.vramTotalOK {
		return r.vramTotal
	}
	total, err := readSysfsUint(filepath.Join(r.dir, "mem_info_vram_total"))
	if err != nil {
		return 0
	}
	r.vramTotal, r.vramTotalOK = total, true
	return total
}
