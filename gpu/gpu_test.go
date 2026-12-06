package gpu

import "testing"

func TestReaderLoad(t *testing.T) {
	r := NewReader()
	if r == nil {
		t.Skip("no AMD GPU sysfs available")
	}
	load := r.Load()
	if load < 0 || load > 100 {
		t.Errorf("load = %v, want 0..100", load)
	}
	vram := r.VramLoad()
	if vram < 0 || vram > 100 {
		t.Errorf("vram = %v, want 0..100", vram)
	}
}
