package temp

import "testing"

func TestSensorLoad(t *testing.T) {
	// amdgpu junction — present on this machine, but test must pass everywhere
	s := NewSensor("amdgpu", "junction")
	if s == nil {
		t.Skip("amdgpu junction sensor not found")
	}
	temp := s.Load()
	if temp < 0 || temp > 120 {
		t.Errorf("temp = %v, want sane 0..120 range", temp)
	}
}

func TestNilSensor(t *testing.T) {
	var s *Sensor
	if got := s.Load(); got != 0 {
		t.Errorf("nil sensor Load() = %v, want 0", got)
	}
}
