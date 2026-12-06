package gpu

// Engines holds per-engine GPU busy percentages (0..100 each). The values
// come from separate hardware blocks, so they are independent activity
// levels, not parts of one whole.
type Engines struct {
	GFX float64 // 3D/graphics engine (gpu_busy_percent)
	VCN float64 // video encode/decode engine (vcn_busy_percent)
	MEM float64 // memory controller busy (mem_busy_percent)
}
