//go:build !linux && !darwin && !windows

// Go-only: platforms without a physical-memory probe report none.

package frameforwarding

func totalMemory() int64 { return 0 }
