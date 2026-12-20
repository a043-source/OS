//go:build linux

package system

import "syscall"

// statfsT is the platform statfs result used by the collector.
type statfsT = syscall.Statfs_t

// statfsDefault reads filesystem usage from the host.
func statfsDefault(path string, buf *statfsT) error {
	return syscall.Statfs(path, buf)
}
