//go:build linux

package mem

import "testing"

func BenchmarkTopProcs(b *testing.B) {
	for i := 0; i < b.N; i++ {
		TopProcs(10)
	}
}
