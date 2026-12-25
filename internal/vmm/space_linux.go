//go:build linux

package vmm

import "syscall"

// freeDiskBytes returns the free bytes available on the filesystem that holds
// dir. The closest existing parent is used when dir does not exist yet.
func freeDiskBytes(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err == nil {
		return uint64(st.Bavail) * uint64(st.Bsize), true
	}
	for i := len(dir) - 1; i > 0; i-- {
		if dir[i] != '/' {
			continue
		}
		if err := syscall.Statfs(dir[:i], &st); err == nil {
			return uint64(st.Bavail) * uint64(st.Bsize), true
		}
	}
	return 0, false
}
