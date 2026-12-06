package cpu

import (
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	r := NewReader()
	// busy loop 1 sec (not sleep)
	for i := 0; i < 100000000; i++ {
		_ = i
	}
	time.Sleep(500 * time.Millisecond)
	load := r.Load()
	t.Logf("load %.2f%%", load)
	if load > 0 {
		t.Logf("load > 0")
	}
}
