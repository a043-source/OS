//go:build !linux

package updater

// FreeBytes reports free disk space only on Linux.
func FreeBytes(string) (uint64, bool) { return 0, false }
