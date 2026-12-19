package main

import (
	"testing"
	"time"
)

func TestSampleAvg(t *testing.T) {
	ch := make(chan Sample, 4)
	mk := func(v float64, rx float64) Sample {
		s := Sample{
			Mem: v, CPUT: v + 10,
			RX: []float64{rx}, TX: []float64{rx * 2},
		}
		return s
	}
	ch <- mk(40, 1)
	ch <- mk(60, 3)
	ch <- mk(50, 2)
	avg, n := drainSamples(ch, 1, 0)
	if n != 3 {
		t.Fatalf("n = %d, want 3", n)
	}
	if avg.Mem != 50 || avg.CPUT != 60 {
		t.Fatalf("avg.Mem = %v, avg.CPUT = %v; want 50/60", avg.Mem, avg.CPUT)
	}
	if avg.RX[0] != 2 || avg.TX[0] != 4 {
		t.Fatalf("avg.RX = %v, avg.TX = %v; want 2/4", avg.RX[0], avg.TX[0])
	}
	if _, n := drainSamples(ch, 1, 0); n != 0 {
		t.Fatalf("empty drain n = %d, want 0", n)
	}
}

func TestCollectorPushes(t *testing.T) {
	// smoke: the collector goroutine starts, pushes and stops cleanly
	ch, _, stop := startCollector(nil, nil, nil, nil, nil, nil, nil, nil, nil, 1, nil, 0)
	defer stop()
	time.Sleep(250 * time.Millisecond)
	if len(ch) == 0 {
		t.Fatal("no samples collected")
	}
}

func TestCollectorHistoryBuckets(t *testing.T) {
	_, histCh, stop := startCollector(nil, nil, nil, nil, nil, nil, nil, nil, nil, 1, nil, 0)
	// first 500 ms bucket flushes on rollover; wait for a point
	select {
	case p := <-histCh:
		if p.At.IsZero() {
			t.Fatal("history point has zero At")
		}
		if len(p.RX) != 1 || len(p.TX) != 1 {
			t.Fatalf("history point RX/TX = %v/%v, want len 1", p.RX, p.TX)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no history point within 2s")
	}
	stop()
}
