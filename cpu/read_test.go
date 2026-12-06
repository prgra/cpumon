//go:build linux

package cpu

import (
	"os"
	"testing"
)

func TestRead(t *testing.T) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		t.Fatalf("read error: %v", err)
	}
	t.Logf("data length=%d", len(data))
	t.Logf("first line=%s", string(data[:50]))
	sum, err := readProcStat()
	t.Logf("user=%d nice=%d system=%d idle=%d iowait=%d irq=%d softirq=%d err=%v",
		sum[0], sum[1], sum[2], sum[3], sum[4], sum[5], sum[6], err)
}
