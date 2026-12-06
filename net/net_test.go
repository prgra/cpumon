package net

import "testing"

func TestIsVirtual(t *testing.T) {
	for _, name := range []string{"lo", "veth123", "docker0", "virbr0", "br-abc", "tun0", "tap0", "wg0"} {
		if isVirtual(name) == "" {
			t.Errorf("isVirtual(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"enp5s0", "eth0", "wlan0"} {
		if isVirtual(name) != "" {
			t.Errorf("isVirtual(%q) = true, want false", name)
		}
	}
}

func TestReaderLoad(t *testing.T) {
	r := NewReader()
	if r == nil {
		t.Skip("no physical network interface found")
	}
	rx, tx := r.Load()
	if rx < 0 || tx < 0 {
		t.Errorf("rates = (%v, %v), want >= 0", rx, tx)
	}
	rx, tx = r.Load() // second call must not panic / go negative
	if rx < 0 || tx < 0 {
		t.Errorf("rates = (%v, %v), want >= 0", rx, tx)
	}
}
