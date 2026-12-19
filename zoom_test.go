package main

import (
	"testing"

	"github.com/prgra/cpumon/history"
)

func TestHistZoomParams(t *testing.T) {
	cases := []struct {
		zoom, need, fetch, group int
	}{
		{5, 100, 100, 1}, // default: one point per column
		{6, 100, 200, 2}, // zoom out: 2 points averaged per column
		{7, 100, 400, 4},
		{9, 100, 1600, 16},
		{4, 100, 50, 1}, // zoom in: half the window
		{3, 100, 25, 1},
		{1, 100, 6, 1}, // 100 >> 4
		{1, 4, 1, 1},   // never below one point
	}
	for _, c := range cases {
		fetch, group := histZoomParams(c.zoom, c.need)
		if fetch != c.fetch || group != c.group {
			t.Errorf("histZoomParams(%d, %d) = (%d, %d), want (%d, %d)",
				c.zoom, c.need, fetch, group, c.fetch, c.group)
		}
	}
}

func TestHistFill(t *testing.T) {
	// Enough values: keep the last n.
	if got := histFill([]float64{1, 2, 3, 4, 5}, 3); len(got) != 3 || got[0] != 3 || got[2] != 5 {
		t.Errorf("histFill([1..5], 3) = %v, want [3 4 5]", got)
	}
	// Fewer values than columns: stretch across the full width, anchored
	// at the rightmost column (no zero padding on the left).
	if got := histFill([]float64{1, 2}, 4); len(got) != 4 || got[0] != 1 || got[1] != 1 || got[2] != 2 || got[3] != 2 {
		t.Errorf("histFill([1 2], 4) = %v, want [1 1 2 2]", got)
	}
	if got := histFill([]float64{1, 2, 3}, 6); len(got) != 6 || got[0] != 1 || got[1] != 1 || got[2] != 2 || got[3] != 2 || got[4] != 3 || got[5] != 3 {
		t.Errorf("histFill([1 2 3], 6) = %v, want [1 1 2 2 3 3]", got)
	}
	// Empty input stays all zeros; non-positive width is nil.
	if got := histFill(nil, 3); len(got) != 3 || got[0] != 0 || got[2] != 0 {
		t.Errorf("histFill(nil, 3) = %v, want [0 0 0]", got)
	}
	if got := histFill([]float64{1}, 0); got != nil {
		t.Errorf("histFill([1], 0) = %v, want nil", got)
	}
}

func TestAveragePoints(t *testing.T) {
	pts := []history.Point{
		{Mem: 10, CPUUser: 20, RX: []float64{1, 2}, TX: []float64{3, 4}},
		{Mem: 20, CPUUser: 40, RX: []float64{3, 4}, TX: []float64{5, 6}},
		{Mem: 30, CPUUser: 60, RX: []float64{5, 6}, TX: []float64{7, 8}},
	}
	avg := averagePoints(pts)
	if avg.Mem != 20 || avg.CPUUser != 40 {
		t.Fatalf("avg Mem/CPUUser = %v/%v, want 20/40", avg.Mem, avg.CPUUser)
	}
	if avg.RX[0] != 3 || avg.RX[1] != 4 || avg.TX[0] != 5 || avg.TX[1] != 6 {
		t.Fatalf("avg RX/TX = %v/%v, want [3 4]/[5 6]", avg.RX, avg.TX)
	}
	if got := averagePoints(nil); got.Mem != 0 {
		t.Fatalf("averagePoints(nil) = %+v, want zero", got)
	}
}
