//go:build linux

package fan

import (
	"os"
	"path/filepath"
	"testing"
)

// writeHwmon creates one fake hwmon chip under root with the given name
// and fan inputs (index → RPM value).
func writeHwmon(t *testing.T, root, chip, name string, fans map[int]int) {
	t.Helper()
	dir := filepath.Join(root, chip)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "name"), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for n, rpm := range fans {
		if err := os.WriteFile(filepath.Join(dir, "fan"+itoa(n)+"_input"), []byte(itoa(rpm)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func TestFindFirstFanSkipsGPUChips(t *testing.T) {
	root := t.TempDir()
	writeHwmon(t, root, "hwmon0", "acpitz", nil)                  // no fans
	writeHwmon(t, root, "hwmon1", "amdgpu", map[int]int{1: 1526}) // GPU fan
	writeHwmon(t, root, "hwmon2", "it8689", map[int]int{1: 2343, 2: 0})

	f := findFirstFan(root, map[string]bool{"amdgpu": true, "nvidia": true})
	if f == nil {
		t.Fatal("expected a CPU fan, got nil")
	}
	if got, want := f.Load(), 2343.0; got != want {
		t.Errorf("Load() = %v, want %v (hwmon2 fan1)", got, want)
	}
}

func TestFindFirstFanNone(t *testing.T) {
	root := t.TempDir()
	writeHwmon(t, root, "hwmon0", "acpitz", nil)
	writeHwmon(t, root, "hwmon1", "amdgpu", map[int]int{1: 1526})
	if f := findFirstFan(root, map[string]bool{"amdgpu": true, "nvidia": true}); f != nil {
		t.Errorf("expected nil, got fan at %s", f.input)
	}
}

func TestFanLoadMissingFile(t *testing.T) {
	f := &Fan{input: filepath.Join(t.TempDir(), "fan1_input")}
	if got := f.Load(); got != 0 {
		t.Errorf("Load() = %v, want 0", got)
	}
	var nilFan *Fan
	if got := nilFan.Load(); got != 0 {
		t.Errorf("nil Load() = %v, want 0", got)
	}
}
