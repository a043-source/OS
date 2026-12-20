//go:build linux

package updater

import "syscall"

// FreeBytes returns the free bytes available to the current user on the
// filesystem that holds dir. When dir does not exist yet, the closest
// existing parent directory is queried.
func FreeBytes(dir string) (uint64, bool) {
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
