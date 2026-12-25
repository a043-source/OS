//go:build !linux

package vmm

// freeDiskBytes reports free disk space only on Linux.
func freeDiskBytes(string) (uint64, bool) { return 0, false }
