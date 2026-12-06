package mem

// Proc is one process memory sample.
type Proc struct {
	Name string // truncated command name (/proc/<pid>/comm on Linux)
	RSS  uint64 // proportional memory in bytes (Pss on Linux)
}
