package cpu

// Breakdown holds CPU load split by activity type (percent 0..100).
// The sum is the total busy time; the rest is idle.
type Breakdown struct {
	User   float64 // user processes (user + nice)
	System float64 // kernel time
	IOWait float64 // waiting for I/O (0 on platforms without the counter)
	IRQ    float64 // hardware + software interrupts (0 on platforms without the counter)
}
