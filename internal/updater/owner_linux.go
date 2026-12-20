//go:build linux

package updater

import (
	"io/fs"
	"os"
	"syscall"
)

// fileOwner returns the numeric owner of a file.
func fileOwner(info fs.FileInfo) (int, int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

func applyOwner(path string, uid, gid int, ok bool) {
	if ok {
		_ = os.Chown(path, uid, gid)
	}
}

func applyLchown(path string, uid, gid int, ok bool) {
	if ok {
		_ = os.Lchown(path, uid, gid)
	}
}

// recreateSpecial recreates a device node (overlayfs whiteouts are 0/0
// character devices). Errors are ignored by the caller.
func recreateSpecial(dst string, mode fs.FileMode) error {
	_ = os.Remove(dst)
	if mode&os.ModeCharDevice != 0 {
		return syscall.Mknod(dst, syscall.S_IFCHR, 0)
	}
	if mode&os.ModeDevice != 0 {
		return syscall.Mknod(dst, syscall.S_IFBLK, 0)
	}
	return nil
}
