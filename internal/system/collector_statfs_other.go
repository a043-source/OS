//go:build !linux

package system

import "errors"

// statfsT mirrors the fields the collector reads from the Linux statfs
// structure so the package compiles and its tests run on other systems.
type statfsT struct {
	Bsize  int64
	Blocks uint64
	Bfree  uint64
	Bavail uint64
}

// statfsDefault always fails outside Linux: filesystem usage is read from
// Linux procfs and statfs in production.
func statfsDefault(string, *statfsT) error {
	return errors.New("statfs is only supported on Linux")
}
