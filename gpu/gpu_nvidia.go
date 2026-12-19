//go:build linux

package gpu

import (
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// nvidiaPollInterval is how often nvidia-smi is invoked at most; it takes
// ~50–200 ms per call, so the result is cached and served to the 10 Hz
// collector from memory.
const nvidiaPollInterval = time.Second

// nvidiaQueryFields are the CSV fields requested from nvidia-smi:
// utilization (GPU/encoder/decoder, %), memory used/total (MiB), fan speed (%).
const nvidiaQueryFields = "utilization.gpu,utilization.encoder,utilization.decoder,memory.used,memory.total,fan.speed"

// nvidiaSample is the cached nvidia-smi result.
type nvidiaSample struct {
	mu    sync.Mutex
	last  time.Time
	ok    bool
	gpu   float64 // % of utilization.gpu
	enc   float64 // % of utilization.encoder
	dec   float64 // % of utilization.decoder
	memU  float64 // MiB used
	memT  float64 // MiB total
	fan   float64 // fan speed (%)
	fanOK bool    // fan.speed parsed ("N/A" on some cards)
}

// probeNvidia checks that nvidia-smi exists and answers, caching the
// first sample and the model name. Returns false when NVIDIA is absent.
func probeNvidia() (*Reader, bool) {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return nil, false
	}
	r := &Reader{kind: backendNV}
	r.nvidiaQuery()
	r.nv.mu.Lock()
	ok := r.nv.ok
	r.nv.mu.Unlock()
	if !ok {
		return nil, false
	}
	if out, err := exec.Command("nvidia-smi", "--query-gpu=name", "--format=csv,noheader").Output(); err == nil {
		r.name = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	}
	return r, true
}

// nvidiaQuery refreshes the cached sample at most once per
// nvidiaPollInterval. Unparseable values (e.g. "N/A" on consumer cards)
// read as 0.
func (r *Reader) nvidiaQuery() {
	r.nv.mu.Lock()
	defer r.nv.mu.Unlock()
	if time.Since(r.nv.last) < nvidiaPollInterval {
		return
	}
	r.nv.last = time.Now()
	out, err := exec.Command("nvidia-smi",
		"--query-gpu="+nvidiaQueryFields, "--format=csv,noheader,nounits").Output()
	if err != nil {
		return
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	f := strings.Split(line, ",")
	if len(f) < 5 {
		return
	}
	pct := func(s string) float64 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil || v < 0 {
			return 0
		}
		if v > 100 {
			v = 100
		}
		return v
	}
	mib := func(s string) float64 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil || v < 0 {
			return 0
		}
		return v
	}
	r.nv.ok = true
	r.nv.gpu = pct(f[0])
	r.nv.enc = pct(f[1])
	r.nv.dec = pct(f[2])
	r.nv.memU = mib(f[3])
	r.nv.memT = mib(f[4])
	if len(f) > 5 {
		if v, err := strconv.ParseFloat(strings.TrimSpace(f[5]), 64); err == nil && v >= 0 {
			r.nv.fan, r.nv.fanOK = v, true
		}
	}
}
