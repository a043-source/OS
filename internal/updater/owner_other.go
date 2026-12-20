//go:build !linux

package updater

import "io/fs"

// fileOwner has no owner information outside Linux.
func fileOwner(fs.FileInfo) (int, int, bool) { return 0, 0, false }

func applyOwner(string, int, int, bool)         {}
func applyLchown(string, int, int, bool)        {}
func recreateSpecial(string, fs.FileMode) error { return nil }
