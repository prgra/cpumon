package history

import (
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "hist.db"),
		[]string{"eth0"}, []string{"sda"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func fastPoint(at time.Time, mem float64) Point {
	return Point{
		At: at, Mem: mem, CPUUser: mem, CPUT: 40 + mem,
		RX: []float64{mem}, TX: []float64{mem * 2},
		RD: []float64{mem}, WR: []float64{mem * 3},
	}
}

func TestRecordFastAndWindow(t *testing.T) {
	s := openTestStore(t)
	base := time.Now().Truncate(FastInterval).Add(-59 * time.Minute) // inside fast retention
	for i := 0; i < 5; i++ {
		if err := s.Record(fastPoint(base.Add(time.Duration(i)*FastInterval), float64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	pts, step, err := s.Window(base.Add(4*FastInterval), 10)
	if err != nil {
		t.Fatal(err)
	}
	if step != FastInterval {
		t.Fatalf("step = %v, want %v", step, FastInterval)
	}
	if len(pts) != 5 {
		t.Fatalf("got %d points, want 5", len(pts))
	}
	if pts[0].Mem != 1 || pts[4].Mem != 5 {
		t.Fatalf("Mem = %v..%v, want 1..5", pts[0].Mem, pts[4].Mem)
	}
	if pts[2].RX[0] != 3 || pts[2].TX[0] != 6 || pts[2].RD[0] != 3 || pts[2].WR[0] != 9 {
		t.Fatalf("device rates wrong: %+v", pts[2])
	}
	if pts[0].At.After(pts[4].At) {
		t.Fatal("points not ascending")
	}
}

func TestMidTierDownsampled(t *testing.T) {
	s := openTestStore(t)
	// 21 fast points spanning two 10 s buckets: bucket 1 gets 20 points
	// (Mem 1..20), bucket 2 gets one point (Mem 21). The mid row for
	// bucket 1 is flushed when the first bucket-2 point arrives.
	now := time.Now().Truncate(MidInterval)
	for i := 0; i < 20; i++ {
		if err := s.Record(fastPoint(now.Add(time.Duration(i)*FastInterval), float64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Record(fastPoint(now.Add(MidInterval), 21)); err != nil {
		t.Fatal(err)
	}
	// mid tier should hold exactly one row: average of 1..20 = 10.5
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM metrics WHERE tier = ?`, TierMid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("mid rows = %d, want 1", n)
	}
	var mem float64
	if err := s.db.QueryRow(`SELECT mem FROM metrics WHERE tier = ?`, TierMid).Scan(&mem); err != nil {
		t.Fatal(err)
	}
	if mem != 10.5 {
		t.Fatalf("mid Mem = %v, want 10.5", mem)
	}
}

func TestSlowTierDownsampled(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().Truncate(SlowInterval)
	// 120 fast points fill one minute bucket (Mem 1..120, avg 60.5),
	// one point in the next bucket flushes it.
	for i := 0; i < 120; i++ {
		if err := s.Record(fastPoint(now.Add(time.Duration(i)*FastInterval), float64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Record(fastPoint(now.Add(SlowInterval), 121)); err != nil {
		t.Fatal(err)
	}
	var mem float64
	if err := s.db.QueryRow(`SELECT mem FROM metrics WHERE tier = ?`, TierSlow).Scan(&mem); err != nil {
		t.Fatal(err)
	}
	if mem != 60.5 {
		t.Fatalf("slow Mem = %v, want 60.5", mem)
	}
}

func TestFastRetentionPruned(t *testing.T) {
	s := openTestStore(t)
	old := time.Now().Add(-2 * time.Hour) // beyond fast retention
	if err := s.Record(fastPoint(old, 1)); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(fastPoint(time.Now(), 2)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM metrics WHERE tier = ? AND ts < ?`,
		TierFast, old.Add(time.Minute).UnixMilli()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("stale fast rows = %d, want 0", n)
	}
}

func TestWindowTierByAge(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().Truncate(MidInterval)
	for i := 0; i < 20; i++ {
		if err := s.Record(fastPoint(now.Add(time.Duration(i)*FastInterval), float64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	// Querying an end 2 h ago selects the mid tier (step 10 s); there is
	// no mid data that old, so the window is empty but step is reported.
	pts, step, err := s.Window(time.Now().Add(-2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if step != MidInterval {
		t.Fatalf("step = %v, want %v", step, MidInterval)
	}
	if len(pts) != 0 {
		t.Fatalf("got %d points, want 0", len(pts))
	}
}

func TestLatest(t *testing.T) {
	s := openTestStore(t)
	if _, ok, err := s.Latest(); err != nil || ok {
		t.Fatalf("Latest on empty = ok %v err %v, want false/nil", ok, err)
	}
	now := time.Now().Truncate(FastInterval)
	if err := s.Record(fastPoint(now, 1)); err != nil {
		t.Fatal(err)
	}
	latest, ok, err := s.Latest()
	if err != nil || !ok {
		t.Fatalf("Latest = ok %v err %v", ok, err)
	}
	if !latest.Equal(now) {
		t.Fatalf("Latest = %v, want %v", latest, now)
	}
}

func TestHourMax(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().Truncate(FastInterval)
	for i := 0; i < 4; i++ {
		p := fastPoint(now.Add(time.Duration(i)*FastInterval), float64(i+1))
		p.CPUUser, p.CPUSys = 10, 5 // total 15
		p.RX = []float64{float64(i + 1)}
		p.TX = []float64{float64(10 + i)}
		if err := s.Record(p); err != nil {
			t.Fatal(err)
		}
	}
	m, err := s.HourMax()
	if err != nil {
		t.Fatal(err)
	}
	if !m.Have || m.CPUTotal != 15 || m.Mem != 4 {
		t.Fatalf("HourMax = %+v, want Have, CPUTotal 15, Mem 4", m)
	}
	if m.RX["eth0"] != 4 || m.TX["eth0"] != 13 {
		t.Fatalf("HourMax RX/TX = %v/%v, want 4/13", m.RX["eth0"], m.TX["eth0"])
	}
}
