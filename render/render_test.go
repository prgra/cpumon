package render

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChart(t *testing.T) {
	samples := []float64{50, 50, 50, 50, 50, 50, 50, 50, 50, 50}
	out := Chart(samples, 10)
	t.Log(out)
}

func TestRateLabelsFitFixedBudget(t *testing.T) {
	for _, maxMB := range []float64{1.25, 10, 99.9, 100, 640, 999, 1000, 3200, 12800} {
		for _, v := range []float64{0, maxMB / 2, maxMB} {
			if got := mbLabel(v, maxMB); len(got) != netLeftW {
				t.Errorf("mbLabel(%v, %v) = %q (len %d), want %d columns", v, maxMB, got, len(got), netLeftW)
			}
			if got := mbitLabel(v, maxMB); len(got) != netRightW {
				t.Errorf("mbitLabel(%v, %v) = %q (len %d), want %d columns", v, maxMB, got, len(got), netRightW)
			}
		}
	}
}

// FramedNetChartRows must emit exactly width columns on every row for any
// scale: an overflowing scale label shifted the bars sideways.
func TestNetChartWidthIsStable(t *testing.T) {
	const w = 60
	samples := []float64{10, 200, 3000}
	for _, maxMB := range []float64{1.25, 10, 640, 3200} {
		rows := strings.Split(FramedNetChartRows(samples, w, maxMB, "net0 RX 1.0M", 5), "\n")
		if len(rows) != 7 {
			t.Fatalf("scale %v: got %d rows, want 7", maxMB, len(rows))
		}
		for i, r := range rows {
			if n := utf8.RuneCountInString(stripANSI(r)); n != w {
				t.Errorf("scale %v row %d: width %d, want %d (%q)", maxMB, i, n, w, r)
			}
		}
	}
}

// stripANSI removes SGR escape sequences so display width can be measured.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			i++
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func TestOverlayBottom(t *testing.T) {
	samples := make([]float64, 40)
	for i := range samples {
		samples[i] = float64(i % 50)
	}
	chart := OverlayBottom(FramedChartRows(samples, 48, "CPU 12%", 5), "max 45% · 1h 82%")
	lines := strings.Split(chart, "\n")
	if len(lines) != 7 { // top + 5 rows + bottom
		t.Fatalf("got %d lines, want 7", len(lines))
	}
	for _, l := range lines {
		if w := len([]rune(stripANSI(l))); w != 48 {
			t.Fatalf("line width %d, want 48: %q", w, stripANSI(l))
		}
	}
	bottom := stripANSI(lines[len(lines)-2])
	if !strings.Contains(bottom, "max 45% · 1h 82%") {
		t.Fatalf("bottom row %q does not contain overlay", bottom)
	}
	if strings.Contains(stripANSI(lines[1]), "max 45%") {
		t.Fatal("overlay leaked into a row above the bottom one")
	}
	// too-long text leaves the chart untouched
	if got := OverlayBottom(FramedChartRows(samples, 12, "X", 3), "max 45% · 1h 82%"); got != FramedChartRows(samples, 12, "X", 3) {
		t.Fatal("overlong overlay changed the chart")
	}
}
