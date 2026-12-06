package render

import "testing"

func TestChart(t *testing.T) {
	samples := []float64{50, 50, 50, 50, 50, 50, 50, 50, 50, 50}
	out := Chart(samples, 10)
	t.Log(out)
}
