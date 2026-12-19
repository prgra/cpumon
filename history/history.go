// Package history persists metric samples in a local SQLite database
// (pure-Go driver, no CGO) in three resolution tiers, so the monitor can
// rewind through the past:
//
//	fast: every 500 ms, kept for the last hour
//	mid:  every 10 s (average of the fast points), kept for the last day
//	slow: every minute (average of the fast points), kept for the last month
//
// The collector feeds fast points via Record; coarser tiers are derived
// from them on the fly by in-memory accumulators, so no separate
// downsampling pass is needed. Retention is enforced by pruning old
// rows whenever a tier is written.
package history

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Resolution tiers.
const (
	TierFast = 0 // 500 ms
	TierMid  = 1 // 10 s
	TierSlow = 2 // 1 minute
)

const (
	FastInterval = 500 * time.Millisecond
	MidInterval  = 10 * time.Second
	SlowInterval = time.Minute

	FastRetention = time.Hour
	MidRetention  = 24 * time.Hour
	SlowRetention = 30 * 24 * time.Hour
)

// Point is one averaged snapshot of every metric. RX/TX are per-NIC
// rates (MB/s) aligned with the store's NIC names; RD/WR are per-disk
// rates aligned with the store's disk names.
type Point struct {
	At time.Time
	// CPU breakdown, percent 0..100.
	CPUUser, CPUSys, CPUIOWait, CPUIRQ float64
	// GPU engines, percent 0..100.
	GFX, VCN, MEM float64
	// Memory / VRAM usage, percent 0..100.
	Mem, VRAM float64
	// Temperatures, °C.
	CPUT, GPUT, NVMET, SysT float64
	RX, TX                  []float64 // per NIC, MB/s
	RD, WR                  []float64 // per disk, MB/s
}

func (p *Point) add(q Point) {
	p.CPUUser += q.CPUUser
	p.CPUSys += q.CPUSys
	p.CPUIOWait += q.CPUIOWait
	p.CPUIRQ += q.CPUIRQ
	p.GFX += q.GFX
	p.VCN += q.VCN
	p.MEM += q.MEM
	p.Mem += q.Mem
	p.VRAM += q.VRAM
	p.CPUT += q.CPUT
	p.GPUT += q.GPUT
	p.NVMET += q.NVMET
	p.SysT += q.SysT
	for i := range p.RX {
		if i < len(q.RX) {
			p.RX[i] += q.RX[i]
			p.TX[i] += q.TX[i]
		}
	}
	for i := range p.RD {
		if i < len(q.RD) {
			p.RD[i] += q.RD[i]
			p.WR[i] += q.WR[i]
		}
	}
}

// average returns the mean of the n points accumulated in p.
func (p Point) average(n int) Point {
	if n <= 0 {
		return p
	}
	f := float64(n)
	p.CPUUser /= f
	p.CPUSys /= f
	p.CPUIOWait /= f
	p.CPUIRQ /= f
	p.GFX /= f
	p.VCN /= f
	p.MEM /= f
	p.Mem /= f
	p.VRAM /= f
	p.CPUT /= f
	p.GPUT /= f
	p.NVMET /= f
	p.SysT /= f
	for i := range p.RX {
		p.RX[i] /= f
		p.TX[i] /= f
	}
	for i := range p.RD {
		p.RD[i] /= f
		p.WR[i] /= f
	}
	return p
}

// bucketOf returns the start (unix ms) of the interval-sized bucket
// containing ts.
func bucketOf(ts int64, interval time.Duration) int64 {
	ms := int64(interval / time.Millisecond)
	return ts / ms * ms
}

// tierForAge picks the resolution tier for data of the given age and
// returns the tier together with its sampling interval.
func tierForAge(age time.Duration) (int, time.Duration) {
	switch {
	case age < FastRetention:
		return TierFast, FastInterval
	case age < MidRetention:
		return TierMid, MidInterval
	default:
		return TierSlow, SlowInterval
	}
}

// StepFor returns the sampling interval of the tier that holds data at
// the given moment (used to step the history cursor).
func StepFor(end time.Time) time.Duration {
	_, step := tierForAge(time.Since(end))
	return step
}

// accumulator sums fast points of one coarse bucket; when a point from
// a newer bucket arrives, the completed bucket is handed back as an
// average.
type accumulator struct {
	bucket int64 // bucket start, unix ms; -1 = empty
	count  int
	sum    Point
}

func (a *accumulator) reset(bucket int64, nNics, nDisks int) {
	a.bucket = bucket
	a.count = 0
	a.sum = Point{
		RX: make([]float64, nNics), TX: make([]float64, nNics),
		RD: make([]float64, nDisks), WR: make([]float64, nDisks),
	}
}

// add folds p into the current bucket. If p belongs to a newer bucket
// than the one being accumulated, it returns the completed bucket's
// average (ok=true) and starts a fresh bucket with p.
func (a *accumulator) add(p Point, bucket int64, nNics, nDisks int) (avg Point, ok bool) {
	if a.count > 0 && bucket != a.bucket {
		avg = a.sum.average(a.count)
		avg.At = time.UnixMilli(a.bucket)
		a.reset(bucket, nNics, nDisks)
		a.sum.add(p)
		a.count = 1
		return avg, true
	}
	if a.count == 0 {
		a.reset(bucket, nNics, nDisks)
	}
	a.sum.add(p)
	a.count++
	return Point{}, false
}

// flush returns the average of the currently open bucket (if any) and
// resets the accumulator. Used on shutdown so a partially filled bucket
// is not lost.
func (a *accumulator) flush(nNics, nDisks int) (Point, bool) {
	if a.count == 0 {
		return Point{}, false
	}
	avg := a.sum.average(a.count)
	avg.At = time.UnixMilli(a.bucket)
	a.reset(-1, nNics, nDisks)
	return avg, true
}

// Store owns the SQLite database and the coarse-tier accumulators.
// Writes are serialized by mu; reads go through a single-connection
// pool, so they interleave safely with in-flight write transactions.
type Store struct {
	db        *sql.DB
	mu        sync.Mutex
	nicNames  []string
	diskNames []string
	midAcc    accumulator
	slowAcc   accumulator
	lastPrune [3]time.Time
}

// Open creates (if needed) and opens the history database at path.
// nicNames/diskNames fix the alignment of the per-device rate columns
// for the lifetime of the store.
func Open(path string, nicNames, diskNames []string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("history: mkdir %s: %w", dir, err)
		}
	}
	db, err := sql.Open("sqlite", fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)", path))
	if err != nil {
		return nil, fmt.Errorf("history: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{
		db:        db,
		nicNames:  append([]string(nil), nicNames...),
		diskNames: append([]string(nil), diskNames...),
	}
	s.midAcc.bucket = -1
	s.slowAcc.bucket = -1
	if err := s.initSchema(); err != nil {
		db.Close()
		return nil, err
	}
	// Drop anything that aged out while the monitor was not running.
	// lastPrune stays zero so the first Record prunes again right away.
	now := time.Now()
	for tier, ret := range map[int]time.Duration{
		TierFast: FastRetention, TierMid: MidRetention, TierSlow: SlowRetention,
	} {
		if err := s.prune(tier, now.Add(-ret)); err != nil {
			db.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) initSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS metrics (
			tier INTEGER NOT NULL,
			ts INTEGER NOT NULL, -- unix ms, bucket start
			cpu_user REAL, cpu_sys REAL, cpu_iowait REAL, cpu_irq REAL,
			gpu_gfx REAL, gpu_vcn REAL, gpu_mem REAL,
			mem REAL, vram REAL,
			cpu_temp REAL, gpu_temp REAL, nvme_temp REAL, sys_temp REAL,
			PRIMARY KEY (tier, ts)
		)`,
		`CREATE TABLE IF NOT EXISTS nic_rates (
			tier INTEGER NOT NULL, ts INTEGER NOT NULL,
			name TEXT NOT NULL, rx REAL, tx REAL,
			PRIMARY KEY (tier, ts, name)
		)`,
		`CREATE TABLE IF NOT EXISTS disk_rates (
			tier INTEGER NOT NULL, ts INTEGER NOT NULL,
			name TEXT NOT NULL, rd REAL, wr REAL,
			PRIMARY KEY (tier, ts, name)
		)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("history: schema: %w", err)
		}
	}
	return nil
}

// Close flushes any partially filled coarse buckets and closes the DB.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if avg, ok := s.midAcc.flush(len(s.nicNames), len(s.diskNames)); ok {
		_ = s.insertTier(TierMid, avg)
	}
	if avg, ok := s.slowAcc.flush(len(s.nicNames), len(s.diskNames)); ok {
		_ = s.insertTier(TierSlow, avg)
	}
	return s.db.Close()
}

// Record stores p as a fast-tier point and feeds the mid/slow
// accumulators, flushing (and pruning) a coarse bucket whenever its
// interval elapses.
func (s *Store) Record(p Point) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.insertTier(TierFast, p); err != nil {
		return err
	}
	s.pruneMaybe(TierFast, time.Now().Add(-FastRetention))
	ts := p.At.UnixMilli()
	if avg, ok := s.midAcc.add(p, bucketOf(ts, MidInterval), len(s.nicNames), len(s.diskNames)); ok {
		if err := s.insertTier(TierMid, avg); err == nil {
			s.pruneMaybe(TierMid, time.Now().Add(-MidRetention))
		}
	}
	if avg, ok := s.slowAcc.add(p, bucketOf(ts, SlowInterval), len(s.nicNames), len(s.diskNames)); ok {
		if err := s.insertTier(TierSlow, avg); err == nil {
			s.pruneMaybe(TierSlow, time.Now().Add(-SlowRetention))
		}
	}
	return nil
}

func (s *Store) insertTier(tier int, p Point) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT OR REPLACE INTO metrics
		(tier, ts, cpu_user, cpu_sys, cpu_iowait, cpu_irq,
		 gpu_gfx, gpu_vcn, gpu_mem, mem, vram,
		 cpu_temp, gpu_temp, nvme_temp, sys_temp)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tier, p.At.UnixMilli(),
		p.CPUUser, p.CPUSys, p.CPUIOWait, p.CPUIRQ,
		p.GFX, p.VCN, p.MEM, p.Mem, p.VRAM,
		p.CPUT, p.GPUT, p.NVMET, p.SysT)
	if err != nil {
		return err
	}
	for i, name := range s.nicNames {
		var rxv, txv float64
		if i < len(p.RX) {
			rxv, txv = p.RX[i], p.TX[i]
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO nic_rates (tier, ts, name, rx, tx)
			VALUES (?, ?, ?, ?, ?)`, tier, p.At.UnixMilli(), name, rxv, txv); err != nil {
			return err
		}
	}
	for i, name := range s.diskNames {
		var rdv, wrv float64
		if i < len(p.RD) {
			rdv, wrv = p.RD[i], p.WR[i]
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO disk_rates (tier, ts, name, rd, wr)
			VALUES (?, ?, ?, ?, ?)`, tier, p.At.UnixMilli(), name, rdv, wrv); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// pruneMaybe deletes rows older than cutoff, at most once per 20 s per
// tier, so hot paths do not scan the index on every write.
func (s *Store) pruneMaybe(tier int, cutoff time.Time) {
	if time.Since(s.lastPrune[tier]) < 20*time.Second {
		return
	}
	if err := s.prune(tier, cutoff); err == nil {
		s.lastPrune[tier] = time.Now()
	}
}

func (s *Store) prune(tier int, cutoff time.Time) error {
	cutoffMs := cutoff.UnixMilli()
	if _, err := s.db.Exec(`DELETE FROM metrics WHERE tier = ? AND ts < ?`, tier, cutoffMs); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM nic_rates WHERE tier = ? AND ts < ?`, tier, cutoffMs); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM disk_rates WHERE tier = ? AND ts < ?`, tier, cutoffMs); err != nil {
		return err
	}
	return nil
}

// HourMax holds the per-metric maxima over the last hour of fast-tier
// data (500 ms points, the full retention of that tier).
type HourMax struct {
	Have     bool // at least one fast-tier row in the last hour
	CPUTotal float64
	GPUSum   float64 // sum of all GPU engines per point, capped at 100 (engines are independent blocks, their sum is not a load)
	GFX      float64
	Mem      float64
	VRAM     float64
	CPUT     float64
	GPUT     float64
	NVMET    float64
	SysT     float64
	RX       map[string]float64 // per NIC name, MB/s
	TX       map[string]float64
	RD       map[string]float64 // per disk name, MB/s
	WR       map[string]float64
}

// HourMax scans the fast tier of the last hour and returns the maxima.
func (s *Store) HourMax() (HourMax, error) {
	cutoff := time.Now().Add(-FastRetention).UnixMilli()
	var m HourMax
	var cpuTotal, gpuSum, gfx, mem, vram, cpuT, gpuT, nvmeT, sysT sql.NullFloat64
	err := s.db.QueryRow(`SELECT
		MAX(cpu_user+cpu_sys+cpu_iowait+cpu_irq),
		MAX(min(gpu_gfx+gpu_vcn+gpu_mem, 100)), MAX(gpu_gfx),
		MAX(mem), MAX(vram),
		MAX(cpu_temp), MAX(gpu_temp), MAX(nvme_temp), MAX(sys_temp)
		FROM metrics WHERE tier = ? AND ts >= ?`, TierFast, cutoff).
		Scan(&cpuTotal, &gpuSum, &gfx, &mem, &vram, &cpuT, &gpuT, &nvmeT, &sysT)
	if err != nil {
		return m, err
	}
	if cpuTotal.Valid || mem.Valid {
		m.Have = true
	}
	if cpuTotal.Valid {
		m.CPUTotal = cpuTotal.Float64
	}
	if gpuSum.Valid {
		m.GPUSum = gpuSum.Float64
	}
	if gfx.Valid {
		m.GFX = gfx.Float64
	}
	if mem.Valid {
		m.Mem = mem.Float64
	}
	if vram.Valid {
		m.VRAM = vram.Float64
	}
	if cpuT.Valid {
		m.CPUT = cpuT.Float64
	}
	if gpuT.Valid {
		m.GPUT = gpuT.Float64
	}
	if nvmeT.Valid {
		m.NVMET = nvmeT.Float64
	}
	if sysT.Valid {
		m.SysT = sysT.Float64
	}
	m.RX = make(map[string]float64)
	m.TX = make(map[string]float64)
	if nic, err := s.deviceRows(`SELECT ts, name, rx, tx FROM nic_rates
		WHERE tier = ? AND ts >= ?`, TierFast, cutoff); err == nil {
		for _, byName := range nic {
			for name, v := range byName {
				if v[0] > m.RX[name] {
					m.RX[name] = v[0]
				}
				if v[1] > m.TX[name] {
					m.TX[name] = v[1]
				}
			}
		}
	}
	m.RD = make(map[string]float64)
	m.WR = make(map[string]float64)
	if disk, err := s.deviceRows(`SELECT ts, name, rd, wr FROM disk_rates
		WHERE tier = ? AND ts >= ?`, TierFast, cutoff); err == nil {
		for _, byName := range disk {
			for name, v := range byName {
				if v[0] > m.RD[name] {
					m.RD[name] = v[0]
				}
				if v[1] > m.WR[name] {
					m.WR[name] = v[1]
				}
			}
		}
	}
	return m, nil
}

// Latest returns the newest stored timestamp across all tiers.
func (s *Store) Latest() (time.Time, bool, error) {
	var ts sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(ts) FROM metrics`).Scan(&ts); err != nil {
		return time.Time{}, false, err
	}
	if !ts.Valid {
		return time.Time{}, false, nil
	}
	return time.UnixMilli(ts.Int64), true, nil
}

// Window returns up to n points ending at (and including the last point
// at or before) end, in ascending time order, plus the tier's sampling
// interval. The tier is chosen by the age of end: <1 h fast, <24 h mid,
// otherwise slow.
func (s *Store) Window(end time.Time, n int) ([]Point, time.Duration, error) {
	if n <= 0 {
		return nil, 0, nil
	}
	tier, step := tierForAge(time.Since(end))
	endMs := end.UnixMilli()
	rows, err := s.db.Query(`SELECT ts, cpu_user, cpu_sys, cpu_iowait, cpu_irq,
		gpu_gfx, gpu_vcn, gpu_mem, mem, vram,
		cpu_temp, gpu_temp, nvme_temp, sys_temp
		FROM metrics WHERE tier = ? AND ts <= ? ORDER BY ts DESC LIMIT ?`, tier, endMs, n)
	if err != nil {
		return nil, step, err
	}
	var desc []Point
	for rows.Next() {
		var p Point
		var ts int64
		if err := rows.Scan(&ts, &p.CPUUser, &p.CPUSys, &p.CPUIOWait, &p.CPUIRQ,
			&p.GFX, &p.VCN, &p.MEM, &p.Mem, &p.VRAM,
			&p.CPUT, &p.GPUT, &p.NVMET, &p.SysT); err != nil {
			rows.Close()
			return nil, step, err
		}
		p.At = time.UnixMilli(ts)
		desc = append(desc, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, step, err
	}
	if len(desc) == 0 {
		return nil, step, nil
	}
	pts := make([]Point, len(desc))
	for i, p := range desc {
		pts[len(desc)-1-i] = p
	}
	// Per-device rows for the whole window in two queries.
	nicByTS, err := s.deviceRows(`SELECT ts, name, rx, tx FROM nic_rates
		WHERE tier = ? AND ts >= ? AND ts <= ?`, tier, pts[0].At.UnixMilli(), endMs)
	if err != nil {
		return nil, step, err
	}
	diskByTS, err := s.deviceRows(`SELECT ts, name, rd, wr FROM disk_rates
		WHERE tier = ? AND ts >= ? AND ts <= ?`, tier, pts[0].At.UnixMilli(), endMs)
	if err != nil {
		return nil, step, err
	}
	for i := range pts {
		pts[i].RX = make([]float64, len(s.nicNames))
		pts[i].TX = make([]float64, len(s.nicNames))
		for j, name := range s.nicNames {
			if v, ok := nicByTS[pts[i].At.UnixMilli()][name]; ok {
				pts[i].RX[j], pts[i].TX[j] = v[0], v[1]
			}
		}
		pts[i].RD = make([]float64, len(s.diskNames))
		pts[i].WR = make([]float64, len(s.diskNames))
		for j, name := range s.diskNames {
			if v, ok := diskByTS[pts[i].At.UnixMilli()][name]; ok {
				pts[i].RD[j], pts[i].WR[j] = v[0], v[1]
			}
		}
	}
	return pts, step, nil
}

// deviceRows collects (ts -> name -> [a, b]) for one device table.
func (s *Store) deviceRows(query string, args ...any) (map[int64]map[string][2]float64, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]map[string][2]float64)
	for rows.Next() {
		var ts int64
		var name string
		var a, b float64
		if err := rows.Scan(&ts, &name, &a, &b); err != nil {
			return nil, err
		}
		if out[ts] == nil {
			out[ts] = make(map[string][2]float64)
		}
		out[ts][name] = [2]float64{a, b}
	}
	return out, rows.Err()
}
